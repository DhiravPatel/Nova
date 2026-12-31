package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/db/wire"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Real databases in real containers. They fetch large images, so they run only
// when asked for:
//
//	tools/vm testroot ./internal/broker/ -test.run RealDBS -test.timeout 30m -databases all
func databases(t *testing.T) *client {
	t.Helper()
	if _, err := os.Stat("/usr/bin/" + *engineName); err != nil || os.Getuid() != 0 || *wanted == "" {
		t.Skip("not asked for")
	}
	return serve(t, here())
}

const (
	bossWord = "boss-Password_0123456789"
	appWord  = "shop-Password_0123456789"
)

func install(t *testing.T, c *client, in api.DbInstallIn) (out *api.DbInstalled, steps []string, err error) {
	t.Helper()
	call, err := rpc.Open(t.Context(), c.dial, c.request(api.OpDbInstall, in))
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
		var s api.DbStep
		if err := json.Unmarshal(m.Message, &s); err != nil {
			t.Fatal(err)
		}
		if len(steps) == 0 || steps[len(steps)-1] != s.Step {
			steps = append(steps, s.Step)
		}
		if s.Installed != nil {
			out = s.Installed
		}
	}
}

func dump(t *testing.T, c *client, in api.DbDumpIn) ([]byte, error) {
	t.Helper()
	call, err := rpc.Open(t.Context(), c.dial, c.request(api.OpDbDump, in))
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	return io.ReadAll(call.Reader())
}

// load sends a copy; whole says whether the end is told.
func load(t *testing.T, c *client, in api.DbLoadIn, content []byte, whole bool) error {
	t.Helper()
	call, err := rpc.Open(t.Context(), c.dial, c.request(api.OpDbLoad, in))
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
		call.Close()
		return errors.New("cut")
	}
	_ = call.CloseSend()
	_, err = call.Result()
	return err
}

func docker(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	x := exec.Command("/usr/bin/"+*engineName, args...)
	x.Stdin = strings.NewReader(stdin)
	out, err := x.CombinedOutput()
	if err != nil {
		t.Fatalf("docker %.300q: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func why(err error) string {
	if err == nil {
		return ""
	}
	f := fault.From(err)
	return f.Code + " " + f.Message + " " + f.Detail
}

// speak runs something in the database as the application or the boss would.
func speak(t *testing.T, name, kind, db, user, word, text string) string {
	t.Helper()
	switch kind {
	case recipe.Postgres:
		return docker(t, text, "exec", "-i", "-e", "PGPASSWORD="+word, name, "psql", "-qAt", "-v", "ON_ERROR_STOP=1", "-h", "127.0.0.1", "-U", user, "-d", db)
	case recipe.MySQL:
		return docker(t, text, "exec", "-i", "-e", "MYSQL_PWD="+word, name, "mysql", "-N", "-h", "127.0.0.1", "-u", user, db)
	case recipe.MariaDB:
		return docker(t, text, "exec", "-i", "-e", "MYSQL_PWD="+word, name, "mariadb", "-N", "-h", "127.0.0.1", "-u", user, db)
	case recipe.MongoDB:
		auth := "admin"
		if user == "shop" {
			auth = "shop_data"
		}
		return docker(t, "", "exec", name, "mongosh", "--quiet", "mongodb://"+user+":"+word+"@127.0.0.1/"+db+"?authSource="+auth, "--eval", text)
	}
	return docker(t, text, "exec", "-i", "-e", "REDISCLI_AUTH="+word, name, kind+"-cli", "--no-auth-warning", "--user", user)
}

var content = map[string][2]string{ // what the application writes; how its rows are counted
	recipe.Postgres: {"CREATE TABLE goods(id int primary key, name text, blob bytea); INSERT INTO goods SELECT g, 'thing ü '||g, decode(md5(g::text),'hex') FROM generate_series(1,20000) g; CREATE VIEW cheap AS SELECT * FROM goods WHERE id<10; CREATE FUNCTION two() RETURNS int LANGUAGE sql AS 'SELECT 2';",
		"SELECT count(*)||' '||two()||' '||(SELECT count(*) FROM cheap)||' '||md5(string_agg(name||encode(blob,'hex'),',' ORDER BY id)) FROM goods"},
	recipe.MySQL:   mysqlContent,
	recipe.MariaDB: mysqlContent,
	recipe.MongoDB: {"for (let i=0;i<2000;i++) db.goods.insertOne({_id:i,name:'thing ü '+i}); db.goods.createIndex({name:1}); 1", "db.goods.countDocuments()+' '+db.goods.getIndexes().length"},
}

var mysqlContent = [2]string{`CREATE TABLE goods(id int primary key auto_increment, name varchar(100), b varbinary(20)); INSERT INTO goods(name,b) VALUES('thing ü',x'00ff0a5c27'),('\\! touch /tmp/evil',x'00');
INSERT INTO goods(name,b) SELECT a.name,a.b FROM goods a, goods b, goods c, goods d, goods e; CREATE VIEW cheap AS SELECT * FROM goods WHERE id<3;
CREATE TRIGGER t BEFORE INSERT ON goods FOR EACH ROW SET NEW.name=UPPER(NEW.name); CREATE EVENT ev ON SCHEDULE EVERY 1 YEAR DO DELETE FROM goods WHERE id<0; CREATE PROCEDURE p() SELECT 2;`,
	"SELECT count(*), (SELECT count(*) FROM cheap), md5(group_concat(hex(name),hex(b) ORDER BY id)), (SELECT count(*) FROM information_schema.triggers WHERE trigger_schema=database()), (SELECT count(*) FROM information_schema.routines WHERE routine_schema=database()), (SELECT count(*) FROM information_schema.events WHERE event_schema=database()) FROM goods"}

func TestRealDBS03_T01_InstallCopyRestoreRemove(t *testing.T) {
	c := databases(t)
	for i, img := range recipe.Images {
		if *wanted != "all" && !strings.Contains(","+*wanted+",", ","+img.Kind+img.Version+",") {
			continue
		}
		t.Run(img.Kind+img.Version, func(t *testing.T) {
			whole(t, c, img, 19400+i)
		})
	}
}

func whole(t *testing.T, c *client, img recipe.Image, port int) {
	memory := img.Kind == recipe.Valkey || img.Kind == recipe.Redis
	name := "dbs-test-" + img.Kind
	in := api.DbInstallIn{Engine: *engineName, Kind: img.Kind, Version: img.Version, Name: name, Port: port, Size: recipe.Small, MemoryMB: max(img.NeedsMB, 128),
		AdminPassword: bossWord, Database: "shop_data", User: "shop", Password: appWord, Project: "shop", Rules: rules}
	if memory {
		in.Database = ""
	}
	start := time.Now()
	t.Cleanup(func() {
		_ = exec.Command("/usr/bin/"+*engineName, "rm", "-fv", api.DbPrefix+name).Run()
		_ = exec.Command("/usr/bin/"+*engineName, "volume", "rm", api.DbPrefix+name).Run()
	})
	got, steps, err := install(t, c, in)
	if err != nil {
		t.Fatal(steps, why(err))
	}
	t.Logf("%v %+v in %v", steps, got, time.Since(start))
	if !strings.HasPrefix(got.Version, img.Version) || !strings.Contains(got.Image, "@sha256:") {
		t.Errorf("%+v", got)
	}

	// Nothing of the passwords is visible, and only this server gets in.
	all := docker(t, "", "inspect", got.Name)
	if strings.Contains(all, bossWord) || strings.Contains(all, appWord) {
		t.Error("a password is visible by inspecting")
	}
	if p := docker(t, "", "port", got.Name); p != strconv.Itoa(img.Port)+"/tcp -> 127.0.0.1:"+strconv.Itoa(port) {
		t.Error(p)
	}
	if out, _ := exec.Command("/usr/bin/"+*engineName, "exec", "-u", "nobody", got.Name, "cat", recipe.SecretFile).CombinedOutput(); strings.Contains(string(out), bossWord) {
		t.Error("everybody inside reads the password")
	}
	list := must[[]api.DbFound](c, api.OpDbLook, api.DbLookIn{Engine: *engineName})
	if len(list) != 1 || list[0].Installed != name || list[0].Kind != img.Kind || list[0].Version != got.Version || list[0].Project != "shop" || list[0].Ports[0].Address != "127.0.0.1" || len(list[0].Inner) != 1 {
		t.Errorf("%+v", list)
	}
	if _, _, err := install(t, c, in); fault.From(err).Code != "DBS-NAME-TAKEN" {
		t.Error("the same name twice: ", why(err))
	}
	// Another one on the same port takes back only itself.
	again := in
	again.Name = "dbs-test-second"
	if _, _, err := install(t, c, again); fault.From(err).Code != "DBS-03-E2" {
		t.Error("the same port twice: ", why(err))
	}
	if left := docker(t, "", "ps", "-aq", "-f", "name=dbs-test-second") + docker(t, "", "volume", "ls", "-q", "-f", "name=dbs-test-second"); left != "" {
		t.Error("left: ", left)
	}

	boss := recipe.Access{User: img.Admin, Password: bossWord}
	wrong := recipe.Access{User: "nobody_here", Password: "wrong-word"}
	if memory {
		if s := speak(t, got.Name, img.Kind, "", "shop", appWord, "set a 1\nget a\nconfig get requirepass\n"); !strings.Contains(s, "OK") || !strings.Contains(s, "NOPERM") {
			t.Error("the application: ", s)
		}
		if s := speak(t, got.Name, img.Kind, "", "default", bossWord, "config get maxmemory\n"); !strings.Contains(s, strconv.Itoa(in.MemoryMB*7/10<<20)) {
			t.Error(s)
		}
		b, err := dump(t, c, api.DbDumpIn{Ref: got.Ref, Access: boss})
		if err != nil || !bytes.HasPrefix(b, []byte("REDIS")) && !bytes.HasPrefix(b, []byte("VALKEY")) {
			t.Errorf("%d bytes %.20q %s", len(b), b, why(err))
		}
		if b, err := dump(t, c, api.DbDumpIn{Ref: got.Ref, Access: wrong}); err == nil {
			t.Errorf("a dump without the right password: %q", b)
		}
		if err := load(t, c, api.DbLoadIn{Ref: got.Ref, Access: boss, To: "other"}, b, true); fault.From(err).Code != "DBS-KIND" {
			t.Error(why(err))
		}
	} else {
		words := content[img.Kind]
		speak(t, got.Name, img.Kind, "shop_data", "shop", appWord, words[0])
		count := func(db string) string { return speak(t, got.Name, img.Kind, db, img.Admin, bossWord, words[1]) }
		before := count("shop_data")
		b, err := dump(t, c, api.DbDumpIn{Ref: got.Ref, Access: boss, Database: "shop_data"})
		if err != nil {
			t.Fatal(len(b), why(err))
		}
		if b, err := dump(t, c, api.DbDumpIn{Ref: got.Ref, Access: wrong, Database: "shop_data"}); err == nil && img.Kind != recipe.Postgres {
			t.Error("a dump without the right password", len(b))
		} else {
			t.Log(why(err))
		}
		if _, err := dump(t, c, api.DbDumpIn{Ref: got.Ref, Access: boss, Database: "not_there"}); err == nil && img.Kind != recipe.MongoDB {
			t.Error("a dump of nothing succeeded")
		}
		in := api.DbLoadIn{Ref: got.Ref, Access: boss, From: "shop_data", To: "shop_beside", Like: "shop_data"}
		at := time.Now()
		if err := load(t, c, in, b, true); err != nil {
			t.Fatal(why(err))
		}
		t.Logf("%d bytes read back in %v: %s", len(b), time.Since(at), before)
		if after := count("shop_beside"); after != before {
			t.Errorf("%s, but %s", before, after)
		}
		if err := load(t, c, in, b, true); fault.From(err).Code != "DBS-EXISTS" {
			t.Error("over a present one: ", why(err))
		}
		for what, x := range map[string]struct {
			b     []byte
			whole bool
		}{"half": {b[:len(b)/2], true}, "cut": {b[:len(b)-10], false}, "none": {nil, true}} {
			in.To = "shop_" + what
			if err := load(t, c, in, x.b, x.whole); err == nil {
				t.Errorf("%s was accepted", what)
			} else {
				t.Log(what, ": ", why(err))
			}
		}
		gone := func() (left []string) {
			for _, what := range []string{"half", "cut", "none"} {
				e, _ := here().open(context.Background(), *engineName)
				if s, _ := e.script(context.Background(), got.ID, img.Kind, recipe.Exists(img.Kind, "shop_"+what), boss); s != "" {
					left = append(left, what+" "+s)
				}
			}
			return left
		}
		left := gone()
		for i := 0; i < 40 && len(left) > 0; i++ { // the cut one is taken back after its caller has gone
			time.Sleep(500 * time.Millisecond)
			left = gone()
		}
		if len(left) > 0 {
			t.Error("half-read databases were left: ", left)
		}
		if out, _ := exec.Command("/usr/bin/"+*engineName, "exec", got.Name, "ls", "/tmp/evil").CombinedOutput(); !strings.Contains(string(out), "No such file") {
			t.Error("a line of the copy ran a program")
		}
		if s := docker(t, "", "top", got.Name); strings.Contains(s, "dump") || strings.Contains(s, "restore") {
			t.Error("still running: ", s)
		}
	}

	signIn(t, c, got, img, "shop", appWord, in.Database)
	signIn(t, c, got, img, img.Admin, bossWord, "")

	// It comes back with its data after a restart.
	docker(t, "", "restart", got.Name)
	for i := 0; ; i++ {
		if exec.Command("/usr/bin/"+*engineName, append([]string{"exec", got.Name}, img.Check...)...).Run() == nil {
			break
		} else if i > 60 {
			t.Fatal("it did not come back")
		}
		time.Sleep(500 * time.Millisecond)
	}
	if memory {
		if s := speak(t, got.Name, img.Kind, "", "shop", appWord, "get a\n"); s != "1" {
			t.Error(s)
		}
	} else if s := speak(t, got.Name, img.Kind, "shop_beside", img.Admin, bossWord, content[img.Kind][1]); s != speak(t, got.Name, img.Kind, "shop_data", img.Admin, bossWord, content[img.Kind][1]) {
		t.Error(s)
	}
	if u := docker(t, "", "stats", "--no-stream", "--format", "{{.MemUsage}}", got.Name); true {
		t.Log("memory", u)
	}

	docker(t, "", "stop", got.Name) // also a stopped one is found and removed
	if s := docker(t, "", "inspect", "--format", "{{.State.ExitCode}}", got.Name); s != "0" && s != "143" {
		t.Error("it did not end by itself, but with ", s)
	}
	list = must[[]api.DbFound](c, api.OpDbLook, api.DbLookIn{Engine: *engineName})
	if len(list) != 1 || list[0].Running || list[0].Installed != name || len(list[0].Ports) != 1 || list[0].Ports[0].Address != "127.0.0.1" || list[0].Ports[0].Port != port {
		t.Errorf("stopped: %+v", list)
	}
	if out := must[api.DbRemoved](c, api.OpDbRemove, api.DbRemoveIn{Engine: *engineName, Name: name}); !out.Container || out.Data {
		t.Error(out)
	}
	if docker(t, "", "volume", "ls", "-q", "-f", "name="+got.Volume) != got.Volume {
		t.Error("the data are gone although nobody asked")
	}
	if _, _, err := install(t, c, in); fault.From(err).Code != "DBS-DATA-LEFT" {
		t.Error(why(err))
	}
	if out := must[api.DbRemoved](c, api.OpDbRemove, api.DbRemoveIn{Engine: *engineName, Name: name, Data: true}); out.Container || !out.Data {
		t.Error(out)
	}
	if out := must[api.DbRemoved](c, api.OpDbRemove, api.DbRemoveIn{Engine: *engineName, Name: name, Data: true}); out.Container || out.Data {
		t.Error(out)
	}
	// Container and data at once.
	if _, _, err := install(t, c, in); err != nil {
		t.Fatal(why(err))
	}
	docker(t, "", "stop", got.Name)
	if out := must[api.DbRemoved](c, api.OpDbRemove, api.DbRemoveIn{Engine: *engineName, Name: name, Data: true}); !out.Container || !out.Data {
		t.Error(out)
	}
}

// signIn comes from this server through the published port, with the code that
// Core uses. For the database, the caller is then the gateway of the engine.
func signIn(t *testing.T, c *client, got *api.DbInstalled, img recipe.Image, user, password, database string) {
	t.Helper()
	try := func(password string) (string, error) {
		switch img.Kind {
		case recipe.Valkey, recipe.Redis:
			n, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(got.Port))
			if err != nil {
				return "", err
			}
			defer n.Close()
			_ = n.SetDeadline(time.Now().Add(5 * time.Second))
			_, _ = io.WriteString(n, "AUTH "+user+" "+password+"\r\nPING\r\nQUIT\r\n")
			b, _ := io.ReadAll(n)
			if !strings.HasPrefix(string(b), "+OK\r\n+PONG") {
				return "", errors.New(string(b))
			}
			return "PONG", nil
		case recipe.MongoDB: // Core has no sessions there, so its own client does it
			if database == "" {
				database = "admin"
			}
			b, err := exec.Command("/usr/bin/"+*engineName, "run", "--rm", "--network", "host", got.Image, "mongosh", "--quiet",
				"mongodb://"+user+":"+password+"@127.0.0.1:"+strconv.Itoa(got.Port)+"/"+database, "--eval", "db.runCommand({connectionStatus:1}).authInfo.authenticatedUsers[0].user").CombinedOutput()
			if err != nil {
				return "", errors.New(string(b))
			}
			return strings.TrimSpace(string(b)), nil
		}
		if database == "" && img.Kind == recipe.Postgres {
			database = "postgres"
		}
		e, err := wire.Open(t.Context(), db.Address{Kind: img.Kind, Host: "127.0.0.1", Port: got.Port, Database: database, User: user, Password: password, TLS: db.Plain})
		if err != nil {
			return "", err
		}
		defer e.Close()
		return fmt.Sprintf("%+v", e.Hello()), nil
	}
	if s, err := try(password); err != nil {
		t.Errorf("%s cannot sign in: %v", user, err)
	} else {
		t.Logf("%s signed in: %s", user, s)
	}
	if _, err := try("wrong-Password_0123456789"); err == nil {
		t.Errorf("%s signs in with a wrong password", user)
	}
}
