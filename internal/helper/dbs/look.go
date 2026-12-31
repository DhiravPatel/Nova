package dbs

import (
	"bufio"
	"context"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
)

// sort of server, by its program.
type sort struct {
	kind   string
	server string   // name of the program
	units  []string // of a server of which there is one
	config []string // patterns of its settings
	data   []string // words for the folder in them
	folder string   // the usual one
	port   int
}

var sorts = []sort{
	{recipe.Postgres, "postgres", []string{"postgresql.service"}, []string{"/var/lib/pgsql/data/postgresql.conf"}, nil, "/var/lib/pgsql/data", 5432},
	{recipe.MariaDB, "mariadbd", []string{"mariadb.service"}, mysqlConfig, []string{"datadir"}, "/var/lib/mysql", 3306},
	{recipe.MySQL, "mysqld", []string{"mysql.service", "mysqld.service"}, mysqlConfig, []string{"datadir"}, "/var/lib/mysql", 3306},
	{recipe.Valkey, "valkey-server", []string{"valkey-server.service", "valkey.service"}, []string{"/etc/valkey/valkey.conf", "/etc/valkey/nova.conf"}, []string{"dir"}, "/var/lib/valkey", 6379},
	{recipe.Redis, "redis-server", []string{"redis-server.service", "redis.service"}, []string{"/etc/redis.conf", "/etc/redis/redis.conf", "/etc/redis/nova.conf"}, []string{"dir"}, "/var/lib/redis", 6379},
	{recipe.MongoDB, "mongod", []string{"mongod.service", "mongodb.service"}, []string{"/etc/mongod.conf", "/etc/mongodb.conf"}, []string{"dbPath", "dbpath"}, "/var/lib/mongodb", 27017},
}

var mysqlConfig = []string{"/etc/my.cnf", "/etc/my.cnf.d/*.cnf", "/etc/mysql/*.cnf", "/etc/mysql/*/*.cnf"}

func sortOf(kind string) *sort {
	return &sorts[slices.IndexFunc(sorts, func(s sort) bool { return s.kind == kind })]
}

func (h *helper) look(c *ops.Call, _ struct{}) (LookOut, error) {
	out := LookOut{Found: []Found{}, Offers: h.offers()}
	l, err := h.find(c)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(c, 700*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for i := range l {
		wg.Go(func() { l[i].Bytes = size(ctx, l[i].Data) })
	}
	wg.Wait()
	for _, f := range l {
		out.Partial = out.Partial || f.Bytes < 0 && f.Data != ""
	}
	out.Found = append(out.Found, l...)
	return out, c.Err()
}

// find joins three views: what listens, which services systemd knows, and
// which clusters Debian has set up. An entry is one service, so nothing
// appears twice.
func (h *helper) find(ctx context.Context) ([]Found, error) {
	l := map[string]*Found{}
	add := func(unit, kind string) *Found {
		if l[unit] == nil {
			l[unit] = &Found{Unit: unit, Kind: kind, Bytes: -1, Addresses: []string{}}
		}
		return l[unit]
	}
	open, err := ports.Scan()
	if err != nil {
		return nil, err
	}
	for _, e := range open {
		i := slices.IndexFunc(sorts, func(s sort) bool { return s.server == e.Program })
		if e.Unit.Kind != "service" || i < 0 {
			continue // containers belong to the Engine Broker
		}
		f := add(e.Unit.Name, sorts[i].kind)
		// The lowest port is the usual one; MySQL has a second one far above.
		if f.Running = true; f.Port == 0 || e.Port < f.Port {
			f.Port, f.Addresses = e.Port, e.Addresses
		}
	}
	for _, c := range clusters("/etc/postgresql") {
		f := add("postgresql@"+strings.ReplaceAll(c.name, "/", "-")+".service", recipe.Postgres)
		f.Cluster, f.Data, f.Version = c.name, c.data, c.version
		if f.Port == 0 {
			f.Port = c.port
		}
	}
	if b, err := units.OpenRoot(ctx); err == nil {
		known(ctx, b, add)
		b.Close()
	}
	var out []Found
	for _, f := range l {
		s := sortOf(f.Kind)
		if f.Kind == recipe.Postgres && f.Data == "" {
			f.Data = s.folder
			if v, ok := strings.CutPrefix(strings.TrimSuffix(f.Unit, ".service"), "postgresql-"); ok && numeral(v) { // of PostgreSQL's own packages for Red Hat
				f.Version, f.Data = v, "/var/lib/pgsql/"+v+"/data"
			}
		}
		if f.Data == "" {
			if f.Data = setting(s.config, s.data); !filepath.IsAbs(f.Data) {
				f.Data = s.folder
			}
		}
		if f.Port == 0 && !f.Running {
			f.Port = s.port
		}
		f.Version = version(ctx, f)
		f.Open = slices.ContainsFunc(f.Addresses, func(a string) bool {
			x, err := netip.ParseAddr(a)
			return err != nil || !x.Unmap().IsLoopback()
		})
		f.Installed = h.installed(f.Kind) == f.Unit
		out = append(out, *f)
	}
	slices.SortFunc(out, func(a, b Found) int { return strings.Compare(a.Kind+a.Unit, b.Kind+b.Unit) })
	return out, nil
}

// known adds services that do not listen: stopped ones, and those that only
// open a socket.
func known(ctx context.Context, b *units.Bus, add func(unit, kind string) *Found) {
	names, kinds := []string{"postgresql-[0-9]*.service"}, map[string]string{}
	for _, s := range sorts {
		for _, n := range s.units {
			names, kinds[n] = append(names, n), s.kind
		}
	}
	files, err := b.Files(ctx, names)
	if err != nil {
		return
	}
	loaded, _ := b.Find(ctx, nil, append(names, "postgresql@*.service"))
	active := map[string]bool{}
	for _, u := range loaded {
		active[u.Name] = u.Active == "active" && u.Sub == "running"
	}
	debian := len(clusters("/etc/postgresql")) > 0 || exists("/usr/bin/pg_lsclusters")
	for n, f := range files {
		// An alias is a second name. On Debian postgresql.service is only the
		// switch for all clusters.
		if f.State == "alias" || f.State == "masked" || debian && n == "postgresql.service" {
			continue
		}
		kind := kinds[n]
		if kind == "" {
			kind = recipe.Postgres
		}
		if x := add(n, kind); active[n] {
			x.Running = true
		}
	}
	for n, on := range active {
		if on && strings.HasPrefix(n, "postgresql@") {
			add(n, recipe.Postgres).Running = true
		}
	}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

type cluster struct {
	name, version, data string
	port                int
}

var clusterName = regexp.MustCompile(`^[0-9]{1,2}(?:\.[0-9])?/[A-Za-z0-9_.-]{1,60}$`)

// clusters reads the layout of Debian and Ubuntu, where several versions run
// side by side: /etc/postgresql/16/main.
func clusters(root string) (l []cluster) {
	files, _ := filepath.Glob(root + "/*/*/postgresql.conf")
	for _, p := range files {
		name, _ := filepath.Rel(root, filepath.Dir(p))
		if !clusterName.MatchString(name) {
			continue
		}
		at := []string{p, filepath.Dir(p) + "/conf.d/*.conf"}
		c := cluster{name: name, data: setting(at, []string{"data_directory"})}
		c.version, _, _ = strings.Cut(name, "/")
		if c.data == "" {
			c.data = "/var/lib/postgresql/" + name
		}
		if c.port, _ = strconv.Atoi(setting(at, []string{"port"})); c.port == 0 {
			c.port = 5432
		}
		l = append(l, c)
	}
	return l
}

// setting looks for the last line "word value", "word = value" or
// "word: value" in files of settings.
func setting(patterns, words []string) (v string) {
	for _, p := range patterns {
		files, _ := filepath.Glob(p)
		for _, n := range files {
			f, err := os.OpenFile(n, os.O_RDONLY|syscall.O_NONBLOCK, 0) // never waits for a pipe
			if err != nil {
				continue
			}
			s := bufio.NewScanner(io.LimitReader(f, 1<<20))
			for s.Scan() {
				l := strings.TrimSpace(s.Text())
				i := strings.IndexAny(l, " \t=:")
				if i < 0 || !slices.Contains(words, l[:i]) {
					continue
				}
				l, _, _ = strings.Cut(strings.TrimLeft(l[i:], " \t=:"), "#")
				if l = strings.Trim(strings.TrimSpace(l), `'"`); l != "" {
					v = l
				}
			}
			f.Close()
		}
	}
	return v
}

var number = regexp.MustCompile(`[0-9]+(?:\.[0-9]+)+`)

// version asks the program, with the rights of nobody. A cluster of Debian
// says its main version in its name, which finds the right program.
func version(ctx context.Context, f *Found) string {
	path, err := program(f.Kind, f.Version, sortOf(f.Kind).server)
	if err != nil {
		return f.Version
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	out := &outside.Tail{Most: 4 << 10}
	if child(ctx, "nobody", path, recipe.Command{Argv: []string{path, "--version"}}, nil, out) != nil {
		return f.Version
	}
	if f.Kind == recipe.MySQL && strings.Contains(string(out.B), "MariaDB") {
		f.Kind = recipe.MariaDB // it still answers to the old name
	}
	if v := number.FindString(string(out.B)); v != "" {
		return v
	}
	return f.Version
}

// size adds up a folder, without following links, or gives -1 if time is over.
func size(ctx context.Context, dir string) (n int64) {
	if !filepath.IsAbs(dir) {
		return -1
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case d == nil:
			return err // the folder itself
		case err != nil || !d.Type().IsRegular():
			return nil //nolint:nilerr // a table that was removed meanwhile
		}
		if i, err := d.Info(); err == nil {
			n += i.Size()
		}
		return nil
	})
	if err != nil {
		return -1
	}
	return n
}
