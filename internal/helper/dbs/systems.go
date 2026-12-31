package dbs

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// system is how one kind is installed on one family of systems. Everything
// that the helper installs, writes, starts and deletes is in this table.
type system struct {
	packages []string
	account  string // of the system
	unit     string // "" for clusters of Debian, whose names have a version
	data     string // the only folder that is ever emptied
	// drop is the file with NOVA's settings. Files of the packages stay as
	// they are.
	drop string
	// base is what the file of Valkey and Redis includes.
	base string
	// setup makes an empty folder of data usable, if the package or the start
	// of the service does not do it.
	setup []string
}

var debian = map[string]system{
	recipe.Postgres: {packages: []string{"postgresql"}, account: "postgres"},
	recipe.MariaDB: {packages: []string{"mariadb-server"}, account: "mysql", unit: "mariadb.service", data: "/var/lib/mysql", drop: "/etc/mysql/mariadb.conf.d/90-nova.cnf",
		setup: []string{"/usr/bin/mariadb-install-db", "--user=mysql", "--auth-root-authentication-method=socket", "--skip-test-db", "--rpm"}},
	recipe.Valkey: {packages: []string{"valkey-server"}, account: "valkey", unit: "valkey-server.service", data: "/var/lib/valkey", drop: "/etc/valkey/nova.conf", base: "/etc/valkey/valkey.conf"},
	recipe.Redis:  {packages: []string{"redis-server"}, account: "redis", unit: "redis-server.service", data: "/var/lib/redis", drop: "/etc/redis/nova.conf", base: "/etc/redis/redis.conf"},
}

var fedora = map[string]system{
	recipe.Postgres: {packages: []string{"postgresql-server"}, account: "postgres", unit: "postgresql.service", data: "/var/lib/pgsql/data", drop: "/var/lib/pgsql/data/nova.conf",
		setup: []string{"/usr/bin/postgresql-setup", "--initdb"}},
	recipe.MariaDB: {packages: []string{"mariadb-server"}, account: "mysql", unit: "mariadb.service", data: "/var/lib/mysql", drop: "/etc/my.cnf.d/90-nova.cnf"},
	recipe.Valkey:  {packages: []string{"valkey"}, account: "valkey", unit: "valkey.service", data: "/var/lib/valkey", drop: "/etc/valkey/nova.conf", base: "/etc/valkey/valkey.conf"},
	recipe.Redis:   {packages: []string{"redis"}, account: "redis", unit: "redis.service", data: "/var/lib/redis", drop: "/etc/redis/nova.conf", base: "/etc/redis/redis.conf"},
}

// here chooses the family by its package manager.
func here() map[string]system {
	switch {
	case exists("/usr/bin/apt-get"):
		return debian
	case exists("/usr/bin/dnf"):
		return fedora
	}
	return nil
}

// present finds a server that is already on this machine. NOVA never takes
// one over that it did not install.
func present(kind string) bool {
	for _, p := range map[string][]string{
		recipe.Postgres: {"/usr/lib/postgresql/*/bin/postgres", "/usr/pgsql-*/bin/postgres", "/usr/bin/postgres"},
		// These two share their folders and cannot live side by side.
		recipe.MariaDB: {"/usr/sbin/mariadbd", "/usr/sbin/mysqld", "/usr/libexec/mariadbd", "/usr/libexec/mysqld"},
		recipe.Valkey:  {"/usr/bin/valkey-server"},
		recipe.Redis:   {"/usr/bin/redis-server"},
	}[kind] {
		if l, _ := filepath.Glob(p); len(l) > 0 {
			return true
		}
	}
	return false
}

// ---- What NOVA has installed -----------------------------------------------

const (
	begun = "begun" // and not finished
	ready = "ready"
	bare  = "removed" // the service is gone, the data or the packages are here
)

type entry struct {
	State    string   `json:"state"`
	Unit     string   `json:"unit"`
	Packages []string `json:"packages"` // that came with it
	Data     bool     `json:"data"`     // are here
}

// rest is what has to be remembered of a service that is gone.
func (e entry) rest() *entry {
	if e.State == begun {
		e.Data = false
	}
	if e.State = bare; len(e.Packages) == 0 && !e.Data {
		return nil
	}
	return &e
}

func (h *helper) notes() (map[string]entry, error) {
	m := map[string]entry{}
	b, err := os.ReadFile(h.note)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	return m, json.Unmarshal(b, &m)
}

func (h *helper) set(kind string, e *entry) error {
	m, err := h.notes()
	if err != nil {
		return err
	}
	if delete(m, kind); e != nil {
		m[kind] = *e
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(h.note), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(h.note), ".databases-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), h.note)
}

// installed is the service of a kind that NOVA installed and that is here, at
// least with its data, or "".
func (h *helper) installed(kind string) string {
	if m, err := h.notes(); err == nil && (m[kind].State != bare || m[kind].Data) {
		return m[kind].Unit
	}
	return ""
}

func (h *helper) offers() []string {
	out := []string{}
	m, err := h.notes()
	for _, s := range sorts {
		if _, ok := here()[s.kind]; ok && err == nil && (!present(s.kind) && m[s.kind].State != bare || m[s.kind].State == bare && !m[s.kind].Data) {
			out = append(out, s.kind)
		}
	}
	return out
}

// ---- Files -----------------------------------------------------------------

// folder opens a folder of the table above. Some belong to the account of the
// database, so the way there must not lead over a link.
func folder(p string) (*safefs.Dir, error) {
	d, err := safefs.Open(safefs.Name(p))
	if err != nil {
		return nil, err
	}
	if real, err := d.Path(); err != nil || string(real) != p {
		d.Close()
		return nil, fault.New(409, "DBS-LINK", "The folder "+p+" is a link on this server, so NOVA does not change it.", "Choose a database in a container.").With("path", p)
	}
	return d, nil
}

// place writes one of NOVA's files anew.
func place(p, content, account string, mode uint32) error {
	c, err := credential(account)
	if err != nil {
		return err
	}
	d, err := folder(filepath.Dir(p))
	if err != nil {
		return err
	}
	defer d.Close()
	n := safefs.Name(filepath.Base(p))
	if err := d.Unlink(n); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := d.Create(n, mode)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	return errors.Join(err, f.Chown(int(c.Uid), int(c.Gid)), f.Chmod(os.FileMode(mode)), f.Close())
}

func unplace(p string) error {
	d, err := folder(filepath.Dir(p))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Unlink(safefs.Name(filepath.Base(p))); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// clear empties a folder of data and leaves the folder itself.
func clear(p string) error {
	d, err := folder(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.Close()
	r, err := os.OpenRoot(p) // removes without ever leaving this folder
	if err != nil {
		return err
	}
	defer r.Close()
	f, err := r.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	l, err := f.Readdirnames(-1)
	for _, n := range l {
		err = errors.Join(err, r.RemoveAll(n))
	}
	return err
}

func empty(p string) bool {
	l, err := os.ReadDir(p)
	return errors.Is(err, fs.ErrNotExist) || err == nil && len(l) == 0
}
