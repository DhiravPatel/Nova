package dbs

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/ticket"
)

// client speaks with the operations as Core does.
type client struct {
	t    *testing.T
	h    *helper
	dial rpc.Dialer
	key  *ticket.Issuer
}

func serve(t *testing.T) *client {
	t.Helper()
	pub, key, _ := ed25519.GenerateKey(nil)
	dir, err := os.MkdirTemp("/tmp", "dbs")
	if err != nil {
		t.Fatal(err)
	}
	l, err := rpc.Listen(filepath.Join(dir, "s"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	h := &helper{note: filepath.Join(dir, "state", "databases.json")}
	r := ops.New("helper")
	h.register(r)
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	ctx, cancel := context.WithCancel(context.Background())
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: r.Handler(ticket.NewVerifier(pub, "helper", ""), log), Log: log}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done; os.RemoveAll(dir) })
	return &client{t: t, h: h, dial: rpc.Unix(filepath.Join(dir, "s")), key: ticket.NewIssuer(key)}
}

func (c *client) request(op string, in any) rpc.Request {
	p, _ := json.Marshal(in)
	tk, err := c.key.Issue(ticket.Claims{Audience: "helper", Person: "p", Op: op, Audit: "a"}, p)
	if err != nil {
		c.t.Fatal(err)
	}
	return rpc.Request{Op: op, Params: p, Ticket: tk}
}

func do[Out any](c *client, op string, in any) (out Out, err error) {
	raw, err := rpc.Do(context.Background(), c.dial, c.request(op, in))
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

func why(err error) string {
	if err == nil {
		return "carried out"
	}
	f := fault.From(err)
	return f.Code + " " + f.Message + " " + f.Detail
}

const word = "abcdefghij-ABCDEFGHIJ_0123"

// Everything here is refused before a program is called or a file is written.
func TestRefusedInput(t *testing.T) {
	c := serve(t)
	pg, my, vk := Which{recipe.Postgres, 5432}, Which{recipe.MariaDB, 3306}, Which{recipe.Valkey, 6379}
	v := recipe.Verifier(word)
	for i, x := range []struct {
		op   string
		in   any
		code string
	}{
		{OpLook, map[string]any{"path": "/etc"}, "INVALID"},
		{OpAdmit, AdmitIn{pg, "postgres", v, "", recipe.Read}, "INVALID"},
		{OpAdmit, AdmitIn{pg, "nova_a\"; DROP", v, "", recipe.Read}, "INVALID"},
		{OpAdmit, AdmitIn{pg, "-nova_a", v, "", recipe.Read}, "INVALID"},
		{OpAdmit, AdmitIn{pg, "nova_a", word, "", recipe.Read}, "INVALID"}, // a password where a verifier belongs
		{OpAdmit, AdmitIn{pg, "nova_a", v + "'", "", recipe.Read}, "INVALID"},
		{OpAdmit, AdmitIn{pg, "nova_a", v, "", "owner"}, "INVALID"},
		{OpAdmit, AdmitIn{my, "root", "", word, recipe.Read}, "INVALID"},
		{OpAdmit, AdmitIn{my, "nova_a", "", word + "'", recipe.Read}, "INVALID"},
		{OpAdmit, AdmitIn{my, "nova_a", "", "short", recipe.Read}, "INVALID"},
		{OpAdmit, AdmitIn{vk, "nova_a", "", word, recipe.Read}, "DBS-KIND"},
		{OpAdmit, AdmitIn{Which{recipe.MongoDB, 27017}, "nova_a", "", word, recipe.Read}, "DBS-KIND"},
		{OpAdmit, AdmitIn{Which{"oracle", 1521}, "nova_a", "", word, recipe.Read}, "DBS-KIND"},
		{OpDump, DumpIn{Which: pg, Database: "--file=/etc/passwd"}, "INVALID"},
		{OpDump, DumpIn{Which: pg, Database: "host=x"}, "INVALID"},
		{OpDump, DumpIn{Which: pg}, "INVALID"},
		{OpDump, DumpIn{Which: vk, Database: "x"}, "INVALID"},
		{OpDump, DumpIn{Which: vk, Password: "a\nb"}, "INVALID"},
		{OpDump, DumpIn{Which: Which{recipe.Postgres, 0}, Database: "shop"}, "DBS-KIND"},
		{OpDump, DumpIn{Which: Which{recipe.MongoDB, 27017}, Database: "shop"}, "DBS-KIND"},
		{OpLoad, LoadIn{Which: pg, To: "postgres"}, "INVALID"},
		{OpLoad, LoadIn{Which: my, To: "mysql"}, "INVALID"},
		{OpLoad, LoadIn{Which: my, To: "-x"}, "INVALID"},
		{OpLoad, LoadIn{Which: my, To: "x", Like: "a b"}, "INVALID"},
		{OpLoad, LoadIn{Which: vk, To: "x"}, "DBS-KIND"},
		{OpRemove, RemoveIn{Kind: "../x"}, "DBS-KIND"},
		{OpInstall, InstallIn{Kind: "nginx"}, "DBS-KIND"},
	} {
		if _, err := do[any](c, x.op, x.in); err == nil || fault.From(err).Code != x.code {
			t.Errorf("%d %s: %s, expected %s", i, x.op, why(err), x.code)
		}
	}
	if _, err := os.Stat(c.h.note); err == nil {
		t.Error("a refused wish was noted")
	}
}

func TestJob(t *testing.T) {
	good := map[string]InstallIn{
		recipe.Postgres: {Kind: recipe.Postgres, Port: 5432, Size: recipe.Small, MemoryMB: 256, Database: "shop", User: "shop", Password: word},
		recipe.MariaDB:  {Kind: recipe.MariaDB, Port: 3306, Size: recipe.Small, MemoryMB: 256, Database: "shop", User: "shop", Password: word},
		recipe.Valkey:   {Kind: recipe.Valkey, Port: 6379, Size: recipe.Small, MemoryMB: 128, User: "shop", Password: word, AdminPassword: word + "x"},
		recipe.Redis:    {Kind: recipe.Redis, Port: 6379, Size: recipe.Small, MemoryMB: 128, User: "shop", Password: word, AdminPassword: word + "x"},
	}
	for _, family := range []map[string]system{debian, fedora} {
		for kind, in := range good {
			j, err := newJob(in, family)
			if err != nil {
				t.Fatal(kind, why(err))
			}
			if strings.Contains(j.settings, word) {
				t.Error("a password is in the file of settings")
			}
			if !strings.Contains(j.settings, "127.0.0.1") || strings.Contains(j.settings, "0.0.0.0") {
				t.Error(j.settings)
			}
			for what, change := range map[string]func(*InstallIn){
				"port":     func(x *InstallIn) { x.Port = 80 },
				"no port":  func(x *InstallIn) { x.Port = 0 },
				"size":     func(x *InstallIn) { x.Size = "huge\nlisten_addresses='*'" },
				"memory":   func(x *InstallIn) { x.MemoryMB = 1 },
				"user":     func(x *InstallIn) { x.User = "a b" },
				"option":   func(x *InstallIn) { x.User = "-a" },
				"password": func(x *InstallIn) { x.Password = "short" },
				"quote":    func(x *InstallIn) { x.Password = word + "'" },
				"line":     func(x *InstallIn) { x.Password = word + "\nbind 0.0.0.0" },
				"database": func(x *InstallIn) { x.Database = "a;b" },
				"kind":     func(x *InstallIn) { x.Kind = recipe.MySQL },
				"admin": func(x *InstallIn) {
					if x.AdminPassword == "" {
						x.AdminPassword = word
					} else {
						x.AdminPassword = ""
					}
				},
			} {
				bad := in
				change(&bad)
				if _, err := newJob(bad, family); err == nil {
					t.Errorf("%s: %s was accepted", kind, what)
				}
			}
		}
	}
	if _, err := newJob(good[recipe.Redis], nil); err == nil {
		t.Error("an unknown system was accepted")
	}
}

func TestDBS01_T01_Clusters(t *testing.T) {
	root := t.TempDir()
	write := func(p, s string) {
		p = filepath.Join(root, p)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("16/main/postgresql.conf", "data_directory = '/srv/pg16'\t# use data in another directory\n#port = 1\nport = 5433 # (change)\n")
	write("16/main/conf.d/x.conf", "port = 5440\n")
	write("14/old/postgresql.conf", "")
	write("16/a b/postgresql.conf", "")
	write("x/main/postgresql.conf", "")
	got := clusters(root)
	want := []cluster{{"14/old", "14", "/var/lib/postgresql/14/old", 5432}, {"16/main", "16", "/srv/pg16", 5440}}
	if !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
	write("my.cnf", "[mysqld]\ndatadir=/srv/my\n")
	write("mongod.conf", "storage:\n  dbPath: \"/srv/mongo\"\n")
	write("redis.conf", "directory x\ndir /srv/redis\n")
	for f, x := range map[string][2]string{"my.cnf": {"datadir", "/srv/my"}, "mongod.conf": {"dbPath", "/srv/mongo"}, "redis.conf": {"dir", "/srv/redis"}, "none": {"dir", ""}} {
		if v := setting([]string{filepath.Join(root, f)}, []string{x[0]}); v != x[1] {
			t.Error(f, v)
		}
	}
}

func TestNotes(t *testing.T) {
	h := &helper{note: filepath.Join(t.TempDir(), "helper", "databases.json")}
	e := entry{State: ready, Unit: "redis.service", Packages: []string{"redis"}, Data: true}
	if err := h.set(recipe.Redis, &e); err != nil {
		t.Fatal(err)
	}
	if h.installed(recipe.Redis) != "redis.service" || h.installed(recipe.Valkey) != "" {
		t.Error("wrong")
	}
	if i, err := os.Stat(h.note); err != nil || i.Mode().Perm() != 0o600 {
		t.Error(i, err)
	}
	e.State, e.Data = bare, false
	_ = h.set(recipe.Redis, &e)
	if h.installed(recipe.Redis) != "" {
		t.Error("still installed")
	}
	_ = h.set(recipe.Redis, nil)
	if m, err := h.notes(); err != nil || len(m) != 0 {
		t.Error(m, err)
	}
	// A damaged note never leads to an installation or a removal.
	_ = os.WriteFile(h.note, []byte("{"), 0o600)
	if h.installed(recipe.Redis) != "" || len(h.offers()) != 0 || h.set(recipe.Redis, nil) == nil {
		t.Error("a damaged note was used")
	}
}

func TestDismissNames(t *testing.T) {
	for _, bad := range []string{"-x", "--force-all", "a b", "", "/etc"} {
		if err := dismiss(t.Context(), []string{bad}); err == nil {
			t.Error(bad)
		}
	}
}

// broken gives some bytes and then the fault of a lost connection.
type broken struct{ n int }

func (b *broken) Read(p []byte) (int, error) {
	if b.n++; b.n > 1 {
		return 0, errors.New("connection lost")
	}
	return copy(p, "half"), nil
}

func TestChild(t *testing.T) {
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getuid() != 0 {
		t.Skip("changing the account needs root")
	}
	run := func(ctx context.Context, in io.Reader, argv ...string) (string, error) {
		out := &outside.Tail{Most: 100}
		err := child(ctx, u.Username, argv[0], recipe.Command{Argv: argv, Stdin: "first "}, in, out)
		return string(out.B), err
	}
	if s, err := run(t.Context(), strings.NewReader("second"), "/bin/cat"); s != "first second" || err != nil {
		t.Error(s, err)
	}
	// The program must not take a lost connection for the end.
	if s, err := run(t.Context(), &broken{}, "/bin/sh", "-c", "cat >/dev/null; echo ended"); s != "" || err == nil || err.Error() != "connection lost" {
		t.Error(s, err)
	}
	// Children of the program end as well.
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	at := time.Now()
	if _, err := run(ctx, nil, "/bin/sh", "-c", "sleep 71 & sleep 71"); !errors.Is(err, context.DeadlineExceeded) || time.Since(at) > 2*time.Second {
		t.Error(err, time.Since(at))
	}
	var x *outside.ExitError
	if _, err := run(t.Context(), nil, "/bin/sh", "-c", "echo no "+word+" >&2; exit 3"); !errors.As(err, &x) {
		t.Error(err)
	} else if f := fault.From(told(err, "X", "y", word)); strings.Contains(f.Detail, word) || !strings.Contains(f.Detail, "no") {
		t.Error(f.Detail)
	}
}

// What somebody else installs at the same time is not taken for NOVA's.
func TestOnlyOwnPackages(t *testing.T) {
	said := "NOTE: This is only a simulation!\nInst liblzf1 (3.6-4 Ubuntu:24.04/noble [arm64])\nInst libc6:i386 (2.39 Ubuntu [i386])\nInst valkey-server (7.2 Ubuntu [arm64])\nConf valkey-server (7.2 Ubuntu [arm64])\n"
	before := map[string]string{"bash": ""}
	after := map[string]string{"bash": "", "liblzf1": "", "valkey-server": "", "nginx": ""}
	if l := outside.Ours(before, after, outside.Planned(said), []string{"valkey-server"}); !slices.Equal(l, []string{"liblzf1", "valkey-server"}) {
		t.Fatal(l)
	}
	if l := outside.Ours(before, after, outside.Planned(""), []string{"valkey-server"}); len(l) != 0 {
		t.Fatal(l)
	}
	before = map[string]string{"bash": "1"}
	after = map[string]string{"bash": "1", "valkey": "7", "libvalkey": "7", "nginx": "6"}
	if l := outside.Ours(before, after, nil, []string{"valkey"}); !slices.Equal(l, []string{"libvalkey", "valkey"}) {
		t.Fatal(l)
	}
	before["valkey"] = "1" // it was there, so nothing is known about the rest
	if l := outside.Ours(before, after, nil, []string{"valkey"}); len(l) != 0 {
		t.Fatal(l)
	}
}
