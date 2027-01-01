package logs

import (
	"cmp"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

var (
	likeLog = regexp.MustCompile(`(?i)(\.log|[._-]log|\.out|\.err)$|^(access|error|debug|production)[._-]`)
	digits  = regexp.MustCompile(`\d+`)
	leftOut = []string{"node_modules", "vendor", ".git", "dist", "build", "target", "__pycache__", "venv"}
)

const (
	mostFound   = 300
	mostVisited = 20_000
	deepest     = 6
	lookFor     = 5 * time.Second
	grows       = time.Second
)

// open is a file that a program holds for writing.
type held struct {
	path, program string
	size          int64
}

// find looks at usual places and at files that are being written. Only what
// the account of the person can see is found; the folder of /proc of others is
// closed to it.
func find(c *ops.Call, folders []safefs.Name) []logapi.Candidate {
	end := time.Now().Add(lookFor)
	all := map[string]*logapi.Candidate{}
	add := func(p string, st fs.FileInfo) *logapi.Candidate {
		if !utf8.ValidString(p) || !st.Mode().IsRegular() || scan.Base(filepath.Base(p)) != filepath.Base(p) || len(all) >= 20*mostFound {
			return nil
		}
		if all[p] == nil {
			all[p] = &logapi.Candidate{Path: p, Size: st.Size(), Mod: st.ModTime().UnixNano()}
		}
		return all[p]
	}
	writing := written()
	visited := 0
	walk := func(root string, named bool) {
		_ = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
			if visited++; visited > mostVisited || time.Now().After(end) || c.Err() != nil {
				return filepath.SkipAll
			}
			if err != nil {
				return nil //nolint:nilerr // closed to this account
			}
			if e.IsDir() {
				rel, _ := filepath.Rel(root, p)
				if p != root && (strings.HasPrefix(e.Name(), ".") || slices.Contains(leftOut, e.Name()) || strings.Count(rel, "/") >= deepest) || p == "/var/log/journal" {
					return filepath.SkipDir
				}
				return nil
			}
			folder := strings.ToLower(filepath.Base(filepath.Dir(p)))
			if named && !likeLog.MatchString(e.Name()) && folder != "log" && folder != "logs" {
				return nil
			}
			if st, err := e.Info(); err == nil {
				add(p, st)
			}
			return nil
		})
	}
	walk("/var/log", false)
	for _, f := range folders {
		if f.CheckPath() == nil {
			walk(string(f), true)
		}
	}
	if len(writing) > 0 {
		select {
		case <-time.After(grows):
		case <-c.Done():
		}
	}
	for _, h := range writing {
		st, err := os.Stat(h.path)
		if err != nil {
			continue
		}
		if x := add(h.path, st); x != nil {
			x.Program, x.Growing = h.program, st.Size() > h.size
		}
	}
	// Thousands of similar files become one pattern.
	out := []logapi.Candidate{}
	rows := map[string]*logapi.Candidate{}
	for p, x := range all {
		if f, err := open(safefs.Name(p)); err == nil {
			x.Readable = scan.Plain(f) == nil
			f.Close()
			if !x.Readable {
				continue // a database or a key
			}
		}
		dir, base := filepath.Split(p)
		k := dir + digits.ReplaceAllString(base, "*")
		if y := rows[k]; y == nil || x.Mod > y.Mod {
			if y != nil {
				x.Like = y.Like
			}
			rows[k] = x
		}
		rows[k].Like++
	}
	for k, x := range rows {
		if x.Like > 3 {
			for strings.Contains(k, "**") || strings.Contains(k, "*-*") || strings.Contains(k, "*_*") || strings.Contains(k, "*.*") {
				k = strings.NewReplacer("**", "*", "*-*", "*", "*_*", "*", "*.*", "*").Replace(k)
			}
			if strings.Count(filepath.Base(k), "*") <= 2 {
				x.Path = k
			}
		}
		out = append(out, *x)
	}
	slices.SortFunc(out, func(a, b logapi.Candidate) int {
		if a.Growing != b.Growing {
			if a.Growing {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.Mod, a.Mod), cmp.Compare(a.Path, b.Path))
	})
	return out[:min(len(out), mostFound)]
}
