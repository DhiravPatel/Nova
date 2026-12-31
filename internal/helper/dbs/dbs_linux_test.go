package dbs

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Real services from the packages of the system, installed and removed again.
// Only on a machine that can be thrown away:
//
//	tools/vm testroot ./internal/helper/dbs/ -test.run Real -test.timeout 30m -databases all

func sh(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	x := exec.Command(args[0], args[1:]...)
	x.Stdin = strings.NewReader(stdin)
	b, err := x.CombinedOutput()
	if err != nil {
		t.Fatalf("%.200q: %v %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

func install(t *testing.T, c *client, in InstallIn) (out *Found, steps []string, err error) {
	t.Helper()
	call, err := rpc.Open(t.Context(), c.dial, c.request(OpInstall, in))
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	for {
		m, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return out, steps, nil
		} else if err != nil {
			return nil, steps, err
		}
		var s Step
		if err := json.Unmarshal(m.Message, &s); err != nil {
			t.Fatal(err)
		}
		if steps = append(steps, s.Step); s.Installed != nil {
			out = s.Installed
		}
	}
}

func dump(t *testing.T, c *client, in DumpIn) ([]byte, error) {
	t.Helper()
	call, err := rpc.Open(t.Context(), c.dial, c.request(OpDump, in))
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	return io.ReadAll(call.Reader())
}

func load(t *testing.T, c *client, in LoadIn, content []byte, whole bool) error {
	t.Helper()
	call, err := rpc.Open(t.Context(), c.dial, c.request(OpLoad, in))
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	if _, err := call.Recv(); err != nil {
		return err
	}
	_, _ = call.Write(content)
	if !whole {
		time.Sleep(time.Second)
		return errors.New("cut")
	}
	_ = call.CloseSend()
	_, err = call.Result()
	return err
}

// speak uses the network of this server, as an application does. systemd runs
// it, because the test may have the limits of the helper, which has no network.
func speak(kind string, port int, db, user, password, text string) (string, error) {
	p := strconv.Itoa(port)
	args := []string{"/usr/bin/mysql", "--no-defaults", "-N", "-h", "127.0.0.1", "-P", p, "-u", user, db}
	switch kind {
	case recipe.Postgres:
		args = []string{"/usr/bin/psql", "-XqAt", "-v", "ON_ERROR_STOP=1", "-h", "127.0.0.1", "-p", p, "-U", user, "-d", db}
	case recipe.Valkey, recipe.Redis:
		args = []string{"/usr/bin/" + kind + "-cli", "-p", p, "--no-auth-warning", "--user", user}
	}
	x := exec.Command("systemd-run", append([]string{"--quiet", "--wait", "--pipe", "--collect",
		"--setenv=PGPASSWORD=" + password, "--setenv=MYSQL_PWD=" + password, "--setenv=REDISCLI_AUTH=" + password, "--setenv=VALKEYCLI_AUTH=" + password}, args...)...)
	x.Stdin = strings.NewReader(text)
	b, err := x.CombinedOutput()
	return strings.TrimSpace(string(b)), err
}

var content = map[string][2]string{
	recipe.Postgres: {"CREATE TABLE goods(id int primary key, name text); INSERT INTO goods SELECT g, 'thing ü '||g FROM generate_series(1,20000) g; CREATE VIEW cheap AS SELECT * FROM goods WHERE id<10; CREATE FUNCTION two() RETURNS int LANGUAGE sql AS 'SELECT 2';",
		"SELECT count(*)||' '||two()||' '||(SELECT count(*) FROM cheap)||' '||md5(string_agg(name,',' ORDER BY id)) FROM goods"},
	recipe.MariaDB: mysqlContent, recipe.MySQL: mysqlContent,
}

var mysqlContent = [2]string{`CREATE TABLE goods(id int primary key auto_increment, name varchar(100), b varbinary(20)); INSERT INTO goods(name,b) VALUES('thing ü',x'00ff0a5c27'),('\\! touch /tmp/evil',x'00');
CREATE VIEW cheap AS SELECT * FROM goods WHERE id<3; CREATE TRIGGER t BEFORE INSERT ON goods FOR EACH ROW SET NEW.name=UPPER(NEW.name); CREATE EVENT ev ON SCHEDULE EVERY 1 YEAR DO DELETE FROM goods WHERE id<0; CREATE PROCEDURE p() SELECT 2;`,
	"SELECT count(*), (SELECT count(*) FROM cheap), md5(group_concat(hex(name),hex(b) ORDER BY id)), (SELECT count(*) FROM information_schema.triggers WHERE trigger_schema=database()), (SELECT count(*) FROM information_schema.routines WHERE routine_schema=database()), (SELECT count(*) FROM information_schema.events WHERE event_schema=database()) FROM goods"}

func TestRealDBS03_Service(t *testing.T) {
	if os.Getuid() != 0 || *wanted == "" || here() == nil {
		t.Skip("not asked for")
	}
	for i, kind := range []string{recipe.Postgres, recipe.MariaDB, recipe.Valkey, recipe.Redis} {
		if *wanted != "all" && !slices.Contains(strings.Split(*wanted, ","), kind) {
			continue
		}
		t.Run(kind, func(t *testing.T) { service1(t, kind, 19500+i) })
	}
}

// TestRealDBS01_Foreign speaks with services that were there before NOVA. They
// have to be installed by hand; "-databases foreign".
func TestRealDBS01_Foreign(t *testing.T) {
	if os.Getuid() != 0 || *wanted != "foreign" {
		t.Skip("not asked for")
	}
	c := serve(t)
	out, err := do[LookOut](c, OpLook, struct{}{})
	if err != nil || len(out.Found) == 0 {
		t.Fatal(why(err))
	}
	for _, f := range out.Found {
		t.Logf("%+v", f)
		if content[f.Kind][0] == "" || !f.Running {
			continue
		}
		t.Run(f.Unit, func(t *testing.T) {
			w := Which{f.Kind, f.Port}
			e, err := c.h.enter(t.Context(), w)
			if err != nil {
				t.Fatal(why(err))
			}
			text, _ := recipe.Application(f.Kind, "shop_data", "shop", word, "localhost", "127.0.0.1")
			if _, err := e.script(t.Context(), text); err != nil {
				t.Fatal(why(err))
			}
			serviceContent(t, c, w)
			if _, err := do[RemoveOut](c, OpRemove, RemoveIn{Kind: f.Kind, Data: true, Packages: true}); err == nil {
				t.Error("a foreign database was removed")
			}
		})
	}
}

// The caller goes away while the packages arrive: they are finished, and then
// everything is taken back.
func TestRealDBS03_Cancelled(t *testing.T) {
	if os.Getuid() != 0 || *wanted != "all" || here() == nil {
		t.Skip("not asked for")
	}
	c := serve(t)
	in := InstallIn{Kind: recipe.Redis, Port: 19510, Size: recipe.Small, MemoryMB: 128, User: "shop", Password: word, AdminPassword: word}
	call, err := rpc.Open(t.Context(), c.dial, c.request(OpInstall, in))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := call.Recv(); err != nil {
		t.Fatal(why(err))
	}
	time.Sleep(time.Second)
	if _, _, err := install(t, c, in); err == nil || fault.From(err).Code != "BUSY" {
		t.Error("two at once: ", why(err))
	}
	// Not earlier: before the packages arrive there is nothing to take back.
	for end := time.Now().Add(time.Minute); !present(recipe.Redis); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the packages do not arrive")
		}
	}
	call.Close()
	c.h.one.Lock()   // free when it is finished
	c.h.one.Unlock() //nolint:staticcheck // only waits
	unit := here()[recipe.Redis].unit
	if exec.Command("systemctl", "is-active", unit).Run() == nil || c.h.installed(recipe.Redis) != "" || !slices.Contains(c.h.offers(), recipe.Redis) {
		m, _ := c.h.notes()
		t.Errorf("not taken back: %+v", m)
	}
	if exists(here()[recipe.Redis].drop) || exists(overrides(unit)+"/90-nova.conf") {
		t.Error("files are left")
	}
	// The packages stayed and are known, so they can still go.
	if r, err := do[RemoveOut](c, OpRemove, RemoveIn{Kind: recipe.Redis, Packages: true}); err != nil || !r.Packages {
		t.Error(r, why(err))
	}
}

func service1(t *testing.T, kind string, port int) {
	c := serve(t)
	memory := kind == recipe.Valkey || kind == recipe.Redis
	in := InstallIn{Kind: kind, Port: port, Size: recipe.Small, MemoryMB: 256, Database: "shop_data", User: "shop", Password: word}
	if memory {
		in.Database, in.AdminPassword = "", word+"-boss"
	}
	before, err := outside.Packages(t.Context())
	if err != nil || len(before) == 0 {
		t.Fatal(err)
	}
	t.Cleanup(func() { // whatever happened, the machine is as before
		_, _ = do[RemoveOut](c, OpRemove, RemoveIn{Kind: kind, Data: true, Packages: true})
	})

	at := time.Now()
	lookAt := func() (LookOut, *Found) {
		t.Helper()
		start := time.Now()
		out, err := do[LookOut](c, OpLook, struct{}{})
		if err != nil {
			t.Fatal(why(err))
		}
		if d := time.Since(start); d > 1500*time.Millisecond {
			t.Error("looking took ", d)
		}
		units := map[string]bool{}
		for _, f := range out.Found {
			if units[f.Unit] {
				t.Error("twice: ", f.Unit)
			}
			units[f.Unit] = true
		}
		i := slices.IndexFunc(out.Found, func(f Found) bool { return f.Kind == kind })
		if i < 0 {
			return out, nil
		}
		return out, &out.Found[i]
	}
	if out, f := lookAt(); f != nil || !slices.Contains(out.Offers, kind) {
		t.Fatalf("before: %+v", out)
	}
	got, steps, err := install(t, c, in)
	if err != nil {
		t.Fatal(steps, why(err))
	}
	t.Logf("%v %+v in %v", steps, got, time.Since(at))
	out, f := lookAt()
	if f == nil || !f.Installed || !f.Running || f.Open || f.Port != port || f.Bytes < 0 || f.Version == "" || slices.Contains(out.Offers, kind) {
		t.Fatalf("%+v", out)
	}
	if s := sh(t, "", "ss", "-Hltn", "sport = :"+strconv.Itoa(port)); strings.Count(s, "\n") != 0 || !strings.Contains(s, "127.0.0.1:"+strconv.Itoa(port)) {
		t.Error(s)
	}
	if s := sh(t, "", "systemctl", "is-active", f.Unit); s != "active" {
		t.Error(s)
	}
	if _, _, err := install(t, c, in); err == nil || fault.From(err).Code != "DBS-PRESENT" {
		t.Error("twice: ", why(err))
	}
	other := InstallIn{Kind: recipe.Redis, Port: port, Size: recipe.Small, MemoryMB: 128, User: "shop", Password: word, AdminPassword: word}
	if kind != recipe.Redis {
		if _, _, err := install(t, c, other); err == nil || fault.From(err).Code != "DBS-03-E2" {
			t.Error("the same port: ", why(err))
		}
	}

	w := Which{kind, port}
	if memory {
		if s, err := speak(kind, port, "", "shop", word, "set a 1\nget a\nconfig get requirepass\n"); err != nil || !strings.Contains(s, "OK") || !strings.Contains(s, "NOPERM") {
			t.Error(s, err)
		}
		if s, _ := speak(kind, port, "", "shop", "wrong", "get a\n"); !strings.Contains(s, "WRONGPASS") {
			t.Error(s)
		}
		b, err := dump(t, c, DumpIn{Which: w, Password: in.AdminPassword})
		if err != nil || !bytes.HasPrefix(b, []byte("REDIS")) && !bytes.HasPrefix(b, []byte("VALKEY")) {
			t.Errorf("%.20q %s", b, why(err))
		}
		if b, err := dump(t, c, DumpIn{Which: w, Password: "wrong"}); err == nil {
			t.Errorf("a dump without the right password: %d bytes", len(b))
		}
		if s := sh(t, "", "systemctl", "show", "-p", "ExecStart,FragmentPath,DropInPaths", f.Unit); !strings.Contains(s, "nova.conf") {
			t.Error(s)
		}
	} else {
		serviceContent(t, c, w)
	}

	// It comes back after a restart, still only here.
	sh(t, "", "systemctl", "restart", f.Unit)
	if err := listens(t.Context(), f.Unit, port); err != nil {
		t.Error(why(err))
	}

	// First without the data, then with them.
	if r, err := do[RemoveOut](c, OpRemove, RemoveIn{Kind: kind}); err != nil || r.Data || r.Packages {
		t.Fatal(r, why(err))
	}
	if x := exec.Command("systemctl", "is-active", f.Unit); x.Run() == nil {
		t.Error("it still runs")
	}
	if l, _ := os.ReadDir(f.Data); len(l) == 0 {
		t.Error("the data are gone although nobody asked")
	}
	if _, _, err := install(t, c, in); err == nil || fault.From(err).Code != "DBS-DATA-LEFT" {
		t.Error(why(err))
	}
	if r, err := do[RemoveOut](c, OpRemove, RemoveIn{Kind: kind, Data: true}); err != nil || !r.Data {
		t.Fatal(r, why(err))
	}
	if l, _ := os.ReadDir(f.Data); len(l) != 0 {
		t.Error("data are left: ", l)
	}
	if out, _ := lookAt(); !slices.Contains(out.Offers, kind) {
		t.Errorf("not offered again: %+v", out)
	}
	if _, steps, err := install(t, c, in); err != nil { // the packages are still here
		t.Fatal("again: ", steps, why(err))
	}
	// The packages first, and the data later.
	if r, err := do[RemoveOut](c, OpRemove, RemoveIn{Kind: kind, Packages: true}); err != nil || r.Data || !r.Packages {
		t.Fatal(r, why(err))
	}
	if l, _ := os.ReadDir(f.Data); len(l) == 0 {
		t.Error("the data went with the packages")
	}
	if _, _, err := install(t, c, in); err == nil || fault.From(err).Code != "DBS-DATA-LEFT" {
		t.Error(why(err))
	}
	// Also if NOVA forgot about them, they are never taken over.
	c.h.note += "x"
	if _, _, err := install(t, c, in); err == nil || fault.From(err).Code != "DBS-DATA-LEFT" && fault.From(err).Code != "DBS-PRESENT" {
		t.Error(why(err))
	}
	c.h.note = strings.TrimSuffix(c.h.note, "x")
	if r, err := do[RemoveOut](c, OpRemove, RemoveIn{Kind: kind, Data: true}); err != nil || !r.Data {
		t.Fatal(r, why(err))
	}
	if l, _ := os.ReadDir(f.Data); len(l) != 0 {
		t.Error("data are left: ", l)
	}
	if after, _ := outside.Packages(t.Context()); !maps.Equal(before, after) {
		t.Error("packages before and after: ", len(before), len(after))
	}
	if out, f := lookAt(); f != nil {
		t.Errorf("%+v", out)
	}
	if _, err := do[RemoveOut](c, OpRemove, RemoveIn{Kind: kind}); err == nil || fault.From(err).Code != "DBS-NOT-OURS" {
		t.Error(why(err))
	}
}

func serviceContent(t *testing.T, c *client, w Which) {
	text := content[w.Kind]
	if w.Kind == recipe.MySQL { // which lets no application make triggers
		e, err := c.h.enter(t.Context(), w)
		if err == nil {
			_, err = e.script(t.Context(), "USE shop_data;\n"+text[0])
		}
		if err != nil {
			t.Fatal(why(err))
		}
	} else if s, err := speak(w.Kind, w.Port, "shop_data", "shop", word, text[0]); err != nil {
		t.Fatal(s, err)
	}
	count := func(db string) string {
		s, err := speak(w.Kind, w.Port, db, "shop", word, text[1])
		if err != nil {
			t.Error(s)
		}
		return s
	}
	const boss = word + "-nova"
	admit := func(rights string) {
		t.Helper()
		in := AdmitIn{Which: w, Account: "nova_admin", Rights: rights}
		if w.Kind == recipe.Postgres {
			in.Verifier = recipe.Verifier(boss)
		} else {
			in.Password = boss
		}
		out, err := do[AdmitOut](c, OpAdmit, in)
		if err != nil {
			t.Fatal(why(err))
		}
		t.Logf("%s %+v", rights, out)
	}
	old := false
	can := func(what string) bool {
		_, err := speak(w.Kind, w.Port, "shop_data", "nova_admin", boss, what)
		return err == nil
	}
	for _, x := range []struct {
		rights              string
		read, write, create bool
	}{{recipe.Admin, true, true, true}, {recipe.Write, true, true, false}, {recipe.Read, true, false, false}} {
		if x.rights != recipe.Admin && w.Kind == recipe.Postgres && exists("/usr/bin/postgres") && strings.Contains(sh(t, "", "/usr/bin/postgres", "--version"), " 13.") {
			_, err := do[AdmitOut](c, OpAdmit, AdmitIn{Which: w, Account: "nova_admin", Rights: x.rights, Verifier: recipe.Verifier(boss)})
			if err == nil || fault.From(err).Code != "DBS-TOO-OLD" {
				t.Error(why(err))
			}
			old = true
			continue
		}
		admit(x.rights)
		if can("SELECT * FROM goods") != x.read || can("DELETE FROM goods WHERE id=-1") != x.write || can("CREATE TABLE x"+x.rights+"(a int)") != x.create {
			t.Error(x.rights, can("SELECT * FROM goods"), can("DELETE FROM goods WHERE id=-1"), can("CREATE TABLE y(a int)"))
		}
	}
	if !old && can("SET SESSION default_transaction_read_only=off; DELETE FROM goods WHERE id=-1") {
		t.Error("the lock against writing is the only one")
	}

	before := count("shop_data")
	b, err := dump(t, c, DumpIn{Which: w, Database: "shop_data"})
	if err != nil {
		t.Fatal(why(err))
	}
	if _, err := dump(t, c, DumpIn{Which: w, Database: "not_there"}); err == nil {
		t.Error("a dump of nothing")
	} else {
		t.Log(why(err))
	}
	in := LoadIn{Which: w, To: "shop_beside", Like: "shop_data"}
	at := time.Now()
	if err := load(t, c, in, b, true); err != nil {
		t.Fatal(why(err))
	}
	t.Logf("%d bytes read back in %v: %s", len(b), time.Since(at), before)
	if after := count("shop_beside"); after != before {
		t.Errorf("%s, but %s", before, after)
	}
	if err := load(t, c, in, b, true); err == nil || fault.From(err).Code != "DBS-EXISTS" {
		t.Error(why(err))
	}
	in.To = "shop_half"
	if err := load(t, c, in, b[:len(b)/2], true); err == nil {
		t.Error("half a copy was accepted")
	} else {
		t.Log(why(err))
	}
	in.To = "shop_cut"
	_ = load(t, c, in, b[:len(b)-10], false)
	if w.Kind != recipe.Postgres {
		// A copy that reaches for another database gets nowhere.
		in.To = "shop_evil"
		evil := "DELETE FROM mysql.db;\n-- Dump completed\n"
		if err := load(t, c, in, []byte(evil), true); err == nil {
			t.Error("a copy wrote into the database mysql")
		} else {
			t.Log(why(err))
		}
	}
	e, err := c.h.enter(t.Context(), w)
	if err != nil {
		t.Fatal(why(err))
	}
	for i := 0; ; i++ {
		left := ""
		for _, d := range []string{"shop_half", "shop_cut", "shop_evil"} {
			s, err := e.script(t.Context(), recipe.Exists(w.Kind, d))
			if err != nil {
				t.Fatal(why(err))
			}
			left += s
		}
		if w.Kind != recipe.Postgres {
			s, _ := e.script(t.Context(), recipe.Carriers)
			left += s
		}
		if left == "" {
			break
		} else if i > 40 {
			t.Fatal("left: ", left)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if _, err := os.Stat("/tmp/evil"); err == nil {
		t.Error("a line of the copy ran a program")
	}
}

// Somebody installs a package of their own after NOVA has looked and before
// it gets its turn. It has to survive the removal of the database.
func TestRealDBS03_SomebodyElseInstalls(t *testing.T) {
	if os.Getuid() != 0 || *wanted != "all" || !exists("/usr/bin/apt-get") {
		t.Skip("not asked for")
	}
	const other = "sl" // a toy without dependencies of its own
	if l, err := outside.Packages(t.Context()); err != nil || has(l, other) {
		t.Skip("it is here already")
	}
	defer sh(t, "", "apt-get", "--yes", "--quiet", "purge", other)
	c := serve(t)
	in := InstallIn{Kind: recipe.Valkey, Port: 19511, Size: recipe.Small, MemoryMB: 128, User: "shop", Password: word, AdminPassword: word + "-boss"}
	over := make(chan error, 1)
	go func() { _, _, err := install(t, c, in); over <- err }()
	time.Sleep(700 * time.Millisecond) // NOVA has its list and fetches the sources
	sh(t, "", "apt-get", "--yes", "--quiet", "-o", "DPkg::Lock::Timeout=60", "install", other)
	if err := <-over; err != nil {
		t.Fatal(why(err))
	}
	m, _ := c.h.notes()
	t.Log(m[recipe.Valkey].Packages)
	if l := m[recipe.Valkey].Packages; slices.Contains(l, other) || !slices.Contains(l, "valkey-server") {
		t.Error(l)
	}
	if r, err := do[RemoveOut](c, OpRemove, RemoveIn{Kind: recipe.Valkey, Data: true, Packages: true}); err != nil || !r.Packages {
		t.Error(r, why(err))
	}
	if l, _ := outside.Packages(t.Context()); !has(l, other) || has(l, "valkey-server") {
		t.Error("the wrong packages went")
	}
}

func has(l map[string]string, n string) bool { _, ok := l[n]; return ok }
