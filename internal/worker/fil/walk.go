package fil

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const maxPaths = 10_000

// walker visits a tree without following links or entering other disks.
type walker struct {
	ctx context.Context
	// see is called for everything; for folders before their content. It may
	// return errSkip for a folder.
	see func(d *safefs.Dir, n, rel Name, st safefs.Info) error
	// after is called for a folder after its content. May be nil.
	after func(rel Name, st safefs.Info)
	// problem is told about what could not be read. May be nil.
	problem func(rel Name, err error)
	depth   int
}

var errSkip = errors.New("skip")

func (w *walker) walk(d *safefs.Dir, n, rel Name) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	st, err := d.Lstat(n)
	if err == nil {
		if err = w.see(d, n, rel, st); errors.Is(err, errSkip) {
			return nil
		} else if err != nil {
			return err
		}
		if st.Kind != safefs.Folder {
			return nil
		}
		var sub *safefs.Dir
		if w.depth > 1500 {
			err = safefs.ErrSpecial
		} else if sub, err = d.Sub(n, true); err == nil {
			w.depth++
			err = sub.Each(func(e safefs.Entry) error { return w.walk(sub, e.Name, rel.Join(e.Name)) })
			w.depth--
			sub.Close()
		}
		if w.after != nil {
			w.after(rel, st)
		}
	}
	if w.ctx.Err() != nil {
		return w.ctx.Err()
	}
	if err != nil && w.problem != nil {
		w.problem(rel, err)
	}
	return nil
}

func checkPaths(paths []Name) error {
	if len(paths) == 0 {
		return fault.Invalid("paths", "Choose at least one item.")
	}
	if len(paths) > maxPaths {
		return fault.Invalid("paths", "Choose at most 10,000 items at once.")
	}
	for _, p := range paths {
		if err := p.CheckPath(); err != nil {
			return err
		}
		if p == "/" {
			return safefs.Fault(safefs.ErrProtected, "/")
		}
	}
	return nil
}

// Folders whose content can be made again.
var (
	dependencies = []string{"node_modules", "bower_components", ".venv", "venv", "__pycache__", ".tox", "Pods", ".gradle", ".m2", ".cargo", ".pnpm-store", ".yarn"}
	builds       = []string{"dist", "build", "target", "out", ".next", ".nuxt", ".svelte-kit", ".turbo", ".cache", ".parcel-cache", "coverage", ".pytest_cache", ".mypy_cache"}
)

// heavy says whether a folder holds dependencies or build results. The names
// of build results are common words, so a project file has to lie beside it.
func heavy(d *safefs.Dir, n Name) string {
	if slices.Contains(dependencies, string(n)) {
		return "dependencies"
	}
	if slices.Contains(builds, string(n)) {
		for _, f := range []Name{"package.json", "Cargo.toml", "pom.xml", "build.gradle", "build.gradle.kts", "pyproject.toml", "setup.py", "CMakeLists.txt", "Makefile", "go.mod", "composer.json"} {
			if _, err := d.Lstat(f); err == nil {
				return "builds"
			}
		}
	}
	return ""
}

// LooksSecret judges by the name whether a file holds keys or passwords.
func LooksSecret(n Name) bool {
	s := strings.ToLower(string(n))
	switch s {
	case ".env", ".netrc", ".pgpass", ".my.cnf", ".git-credentials", ".npmrc", ".pypirc", ".htpasswd", "credentials", "credentials.json",
		"secrets.yml", "secrets.yaml", "secrets.json", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "shadow", "gshadow", "master.key", "wp-config.php", ".dockercfg":
		return true
	}
	if strings.HasPrefix(s, ".env.") {
		return !slices.Contains([]string{".env.example", ".env.sample", ".env.template", ".env.dist"}, s)
	}
	for _, e := range []string{".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".kdbx", ".ppk", ".ovpn", ".env"} {
		if strings.HasSuffix(s, e) {
			return true
		}
	}
	return false
}

func (s *Service) measureOp(c *ops.Call, in filapi.PathsIn) (*filapi.Measured, error) {
	if err := checkPaths(in.Paths); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(c, 8*time.Second)
	defer cancel()
	m, err := s.measure(ctx, in.Paths)
	if err != nil && c.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		m.Partial, err = true, nil
	}
	return m, err
}

// measure counts a selection. With an error, m holds what was counted.
func (s *Service) measure(ctx context.Context, paths []Name) (*filapi.Measured, error) {
	m := &filapi.Measured{Largest: []filapi.Sized{}, Mounts: []Name{}, Secrets: []Name{}, Heavy: []filapi.Sized{}, Unread: []Name{}, OpenBy: []filapi.Program{}, Protected: []Name{}}
	g := s.guard()
	type level struct {
		rel  Name
		size int64
	}
	var inside []level // open heavy folders
	linked := map[string]bool{}
	var real []Name
	defer func() { m.OpenBy = openBy(real) }()
	for _, p := range paths {
		d, n, err := safefs.Locate(p)
		if err != nil {
			return m, safefs.Fault(err, p.Base())
		}
		if rp, err := d.Path(); err == nil {
			real = append(real, rp.Join(n))
		}
		if err := g.Check(d, n); errors.Is(err, safefs.ErrProtected) {
			m.Protected = append(m.Protected, p)
		} else if err != nil {
			d.Close()
			return m, safefs.Fault(err, n)
		}
		if dk := diskOf(d); dk != nil && dk.Network {
			m.Network = true
		}
		w := walker{ctx: ctx}
		w.see = func(d *safefs.Dir, n, rel Name, st safefs.Info) error {
			if st.Kind == safefs.Folder {
				m.Folders++
				if len(inside) == 0 && len(m.Heavy) < 100 && heavy(d, n) != "" {
					inside = append(inside, level{rel: rel})
				}
				return nil
			}
			m.Files++
			if st.Kind == safefs.File {
				m.Bytes += st.Size
				for i := range inside {
					inside[i].size += st.Size
				}
				if len(m.Largest) < 3 || st.Size > m.Largest[2].Size {
					m.Largest = append(m.Largest, filapi.Sized{Path: rel, Size: st.Size})
					slices.SortStableFunc(m.Largest, func(a, b filapi.Sized) int { return sign(int(min(1, max(-1, b.Size-a.Size)))) })
					m.Largest = m.Largest[:min(3, len(m.Largest))]
				}
				if len(m.Secrets) < 20 && LooksSecret(n) {
					m.Secrets = append(m.Secrets, rel)
				}
			}
			if st.Links > 1 {
				if linked[st.Ident()] {
					return nil
				}
				if len(linked) < 1_000_000 {
					linked[st.Ident()] = true
				}
			}
			m.Used += st.Used
			return nil
		}
		w.after = func(rel Name, _ safefs.Info) {
			if len(inside) > 0 && inside[0].rel == rel {
				m.Heavy = append(m.Heavy, filapi.Sized{Path: rel, Size: inside[0].size})
				inside = inside[:0]
			}
		}
		w.problem = func(rel Name, err error) {
			if errors.Is(err, safefs.ErrOtherDisk) {
				m.Mounts = append(m.Mounts, rel)
			} else if len(m.Unread) < 100 {
				m.Unread = append(m.Unread, rel)
			}
		}
		err = w.walk(d, n, p)
		d.Close()
		if err != nil {
			return m, err
		}
	}
	return m, nil
}

// left explains why something stayed.
func left(p Name, err error) filapi.Left {
	f := fault.From(safefs.Fault(err, p.Base()))
	msg := f.Message
	if f.Next != "" {
		msg += " " + f.Next
	}
	return filapi.Left{Path: p, Code: f.Code, Reason: msg}
}
