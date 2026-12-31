package dbs

import (
	"cmp"
	"context"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/db/lite"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	findTime    = 2500 * time.Millisecond
	foldersMax  = 100
	depthMax    = 8
	foundMax    = 200
	entriesSeen = 200_000
)

// Folders full of files that do not belong to the project itself.
var passed = map[safefs.Name]bool{"node_modules": true, ".git": true, ".hg": true, ".svn": true, ".cache": true, "__pycache__": true, ".venv": true, "venv": true}

var likeCopy = regexp.MustCompile(`(?i)(^|[^a-z])(backups?|baks?|snapshots?|dumps?|archives?|copy|copies|old)([^a-z]|$)`)

type finder struct {
	ctx  context.Context
	out  Found
	seen map[string]bool // folders and files, by what they are and not by name
	n    int
}

// find looks at the content of the files, because their names say nothing. It
// goes level by level, so that a deep folder does not use up the time.
func find(ctx context.Context, in FindIn, limit time.Duration) (Found, error) {
	if len(in.Folders) == 0 || len(in.Folders) > foldersMax {
		return Found{}, fault.Invalid("folders", "Between 1 and 100 folders can be searched.")
	}
	for _, p := range in.Folders {
		if p.CheckPath() != nil {
			return Found{}, fault.Invalid("folders", "This is not the path of a folder.")
		}
	}
	all := ctx
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	f := &finder{ctx: ctx, out: Found{Files: []FoundFile{}}, seen: map[string]bool{}}
	type place struct {
		root int
		rel  safefs.Name // below the root
		copy bool
	}
	roots := make([]*safefs.Dir, len(in.Folders))
	defer func() {
		for _, d := range roots {
			if d != nil {
				d.Close()
			}
		}
	}()
	var level []place
	for i, p := range in.Folders {
		if d, err := safefs.Open(p); err == nil { // one that is gone is no reason to stop
			roots[i] = d
			level = append(level, place{root: i})
		}
	}
	for depth := 0; len(level) > 0 && !f.out.Cut; depth++ {
		if depth > depthMax {
			f.out.Cut = true
			break
		}
		var next []place
		for _, p := range level {
			d, err := roots[p.root].Reopen()
			if p.rel != "" && err == nil {
				d.Close()
				d, err = roots[p.root].Walk(p.rel, nil)
			}
			if err != nil {
				continue
			}
			path := in.Folders[p.root]
			if p.rel != "" {
				path = path.Join(p.rel)
			}
			for _, n := range f.folder(d, path, p.copy) {
				rel := n
				if p.rel != "" {
					rel = p.rel.Join(n)
				}
				next = append(next, place{p.root, rel, p.copy || likeCopy.MatchString(string(n))})
			}
			d.Close()
			if f.out.Cut {
				break
			}
		}
		level = next
	}
	if err := all.Err(); err != nil {
		return Found{}, err
	}
	slices.SortFunc(f.out.Files, func(a, b FoundFile) int { return cmp.Compare(a.Path, b.Path) })
	return f.out, nil
}

// folder looks at the files of d and returns the folders in it.
func (f *finder) folder(d *safefs.Dir, path safefs.Name, isCopy bool) (folders []safefs.Name) {
	if st, err := d.Stat(); err != nil || f.seen[st.Ident()] {
		return nil
	} else {
		f.seen[st.Ident()] = true
	}
	_ = d.Each(func(e safefs.Entry) error {
		if f.n++; f.n > entriesSeen || f.ctx.Err() != nil || len(f.out.Files) >= foundMax {
			f.out.Cut = true
			return fs.SkipAll
		}
		switch {
		case e.Kind == safefs.Folder:
			if !passed[e.Name] {
				folders = append(folders, e.Name)
			}
		case e.Kind == safefs.File && !strings.HasPrefix(string(e.Name), safefs.TempPrefix):
			st, err := d.Lstat(e.Name)
			// Every database has whole pages, so most files need not be opened.
			if err != nil || st.Size < 512 || st.Size%512 != 0 || f.seen[st.Ident()] || !begins(d, e.Name) {
				return nil //nolint:nilerr // gone, or no database
			}
			f.seen[st.Ident()] = true
			f.out.Files = append(f.out.Files, FoundFile{Path: path.Join(e.Name), Size: st.Size, Modified: st.Modified, Copy: isCopy || likeCopy.MatchString(string(e.Name))})
		}
		return nil
	})
	return folders
}

func begins(d *safefs.Dir, n safefs.Name) bool {
	f, _, err := d.OpenFile(n)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, len(lite.Magic))
	_, err = io.ReadFull(f, b)
	return err == nil && string(b) == lite.Magic
}
