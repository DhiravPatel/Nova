package dbs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/outside"
)

// folders where the programs of a kind lie, in this order. PostgreSQL comes
// first with the folder of its version: /usr/bin has only switches there.
func folders(kind, version string) []string {
	l := []string{"/usr/bin", "/usr/sbin", "/usr/libexec"}
	if major, _, _ := strings.Cut(version, "."); kind == recipe.Postgres && numeral(major) {
		l = append([]string{"/usr/lib/postgresql/" + major + "/bin", "/usr/pgsql-" + major + "/bin"}, l...)
	}
	return l
}

func numeral(s string) bool {
	return s != "" && len(s) < 4 && strings.Trim(s, "0123456789") == ""
}

// program finds the file of a program. name comes from package recipe.
func program(kind, version, name string) (string, error) {
	for _, d := range folders(kind, version) {
		p := filepath.Join(d, name)
		if i, err := os.Stat(p); err == nil && i.Mode().IsRegular() && i.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fault.New(409, "DBS-NO-TOOL", "The program "+name+" is missing on this server.", "Install the client programs of this database.").With("program", name)
}

// credential is an account of a database.
func credential(account string) (*syscall.Credential, error) { return outside.Credential(account) }

// child runs a command of package recipe as another account.
func child(ctx context.Context, account, path string, c recipe.Command, in io.Reader, out io.Writer) error {
	cred, err := credential(account)
	if err != nil {
		return err
	}
	env := append([]string{"PGREQUIREPEER=postgres"}, c.Env...)
	return outside.Child(ctx, cred, outside.Command{Path: path, Args: c.Argv[1:], Env: env, Stdin: c.Stdin}, in, out)
}

// apart runs a program that needs more than the helper has.
func apart(ctx context.Context, limit time.Duration, argv ...string) (string, error) {
	return outside.Run(ctx, limit, outside.As{}, argv...)
}

func fetch(ctx context.Context, names []string) ([]string, error) {
	came, err := outside.Fetch(ctx, names)
	if err != nil {
		err = told(err, "DBS-PACKAGES", "The packages of the database could not be installed.")
	}
	return came, err
}

// dismiss leaves the settings, because data may stay as well.
func dismiss(ctx context.Context, names []string) error { return outside.Dismiss(ctx, names, false) }

// told turns the failure of a program into a fault, with its last words as a
// detail and without passwords.
func told(err error, code, message string, secrets ...string) error {
	var x *outside.ExitError
	if !errors.As(err, &x) {
		return err
	}
	s := recipe.Words(x.Said)
	for _, p := range secrets {
		if len(p) >= 4 {
			s = strings.ReplaceAll(s, p, "•••")
		}
	}
	if len(s) > 1000 {
		s = "…" + strings.ToValidUTF8(s[len(s)-1000:], "")
	}
	return fault.New(502, code, message, words).WithDetail(s)
}

// ---- The local entrance ----------------------------------------------------

// entrance is a running database with the way in that needs no password: its
// socket, and the account of the system that it trusts.
type entrance struct {
	Found
	at      []string // arguments that name the socket
	account string   // of the system, that administers it
	runs    string   // of the system, for programs that read or write copies
	user    string   // in the database
}

var sockets = map[string][]string{
	recipe.Postgres: {"/run/postgresql", "/tmp"},
	recipe.MySQL:    {"/run/mysqld/mysqld.sock", "/var/lib/mysql/mysql.sock"},
	recipe.MariaDB:  {"/run/mysqld/mysqld.sock", "/var/lib/mysql/mysql.sock"},
}

// isSocket also looks at whose it is: in /tmp everybody could put one.
func isSocket(p, account string) bool {
	i, err := os.Lstat(p)
	if err != nil || i.Mode()&fs.ModeSocket == 0 {
		return false
	}
	c, err := credential(account)
	st, ok := i.Sys().(*syscall.Stat_t)
	return err == nil && ok && st.Uid == c.Uid
}

func (h *helper) enter(ctx context.Context, w Which) (e entrance, err error) {
	if w.Port < 1 || w.Port > 65535 || !slices.Contains([]string{recipe.Postgres, recipe.MySQL, recipe.MariaDB, recipe.Valkey, recipe.Redis}, w.Kind) {
		return e, badKind()
	}
	l, err := h.find(ctx)
	if err != nil {
		return e, err
	}
	i := slices.IndexFunc(l, func(f Found) bool { return f.Kind == w.Kind && f.Port == w.Port && f.Running })
	if i < 0 {
		return e, fault.New(404, "DBS-GONE", "No such database runs on this port as a service of this server.", "Look for databases again.")
	}
	e.Found = l[i]
	closed := fault.New(409, "DBS-NO-ENTRANCE", "The local entrance of this database was not found.", "Enter access data instead.")
	switch w.Kind {
	case recipe.Postgres:
		e.account, e.runs, e.user = "postgres", "postgres", "postgres"
		for _, d := range sockets[w.Kind] {
			if isSocket(d+"/.s.PGSQL."+strconv.Itoa(w.Port), "postgres") {
				e.at = []string{"--host=" + d, "--port=" + strconv.Itoa(w.Port)}
				return e, nil
			}
		}
		return e, closed
	case recipe.MySQL, recipe.MariaDB:
		e.account, e.runs, e.user = "root", "mysql", "root"
		for _, s := range sockets[w.Kind] {
			if !isSocket(s, "mysql") {
				continue
			}
			e.at = []string{"--no-defaults", "--socket=" + s}
			// Several can run side by side; the socket has to be the one of the
			// port that was named.
			out, err := e.script(ctx, "SELECT @@port;\n")
			if err != nil {
				return e, told(err, "DBS-NO-ENTRANCE", "This database does not let the server's administrator in without a password.")
			}
			if out == strconv.Itoa(w.Port) {
				return e, nil
			}
		}
		return e, closed
	}
	// Valkey and Redis open a socket only if NOVA set them up.
	s := "/run/" + w.Kind + "/nova.sock"
	e.runs, e.user, e.at = w.Kind, "default", []string{"-s", s}
	if !e.Installed || !isSocket(s, w.Kind) {
		return e, closed
	}
	return e, nil
}

// script runs fixed statements through the local entrance.
func (e entrance) script(ctx context.Context, text string) (string, error) {
	c, err := recipe.Script(e.Kind, text, recipe.Access{User: e.user}, e.at...)
	if err != nil {
		return "", err
	}
	path, err := program(e.Kind, e.Version, c.Argv[0])
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out := &outside.Tail{Most: 1 << 20}
	err = child(ctx, e.account, path, c, nil, out)
	return strings.TrimSpace(string(out.B)), err
}
