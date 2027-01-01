package fil

import (
	"context"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	indexMax   = 150_000 // names, in all places together
	indexFresh = time.Minute
	indexIdle  = 20 * time.Minute
	rootsMax   = 200
)

// index knows the names in the home folder and in projects, so that the
// global search has an answer at once. It lies only in memory, is read again
// in the background when it is used, and goes when nobody uses it.
type index struct {
	mu    sync.Mutex
	roots map[Name]*names
	drop  *time.Timer
}

type names struct {
	list     []indexed
	folders  []Name
	at       time.Time
	took     time.Duration
	building bool
}

type indexed struct {
	folder uint32 // number of the folder that holds it
	dir    bool
	name   Name
}

// read walks one place. What holds most files and almost never the answer is
// left out.
func (s *Service) readNames(ctx context.Context, root Name, room int) *names {
	out := &names{folders: []Name{root}}
	d, err := safefs.Open(root)
	if err != nil {
		return out
	}
	defer d.Close()
	var walk func(d *safefs.Dir, at uint32, depth int)
	walk = func(d *safefs.Dir, at uint32, depth int) {
		if depth > 100 {
			return
		}
		var below []Name
		_ = d.Each(func(e safefs.Entry) error {
			if len(out.list) >= room {
				return context.Canceled
			}
			if own(e.Name) {
				return ctx.Err()
			}
			dir := e.Kind == safefs.Folder
			out.list = append(out.list, indexed{at, dir, e.Name})
			if dir && heavy(d, e.Name) == "" && !slices.Contains(versionData, string(e.Name)) {
				below = append(below, e.Name)
			}
			return ctx.Err()
		})
		for _, n := range below {
			if ctx.Err() != nil || len(out.list) >= room {
				return
			}
			sub, err := d.Sub(n, true)
			if err != nil {
				continue
			}
			out.folders = append(out.folders, out.folders[at].Join(n))
			walk(sub, uint32(len(out.folders)-1), depth+1) //nolint:gosec // at most indexMax
			sub.Close()
		}
	}
	walk(d, 0, 0)
	return out
}

// want returns what is known about a place and has it read again if it is
// old. Reading takes at most a twentieth of the time.
func (s *Service) want(root Name, room int) *names {
	x := &s.index
	n := x.roots[root]
	if n == nil {
		n = &names{}
		x.roots[root] = n
	}
	if !n.building && time.Since(n.at) > max(indexFresh, 20*n.took) {
		n.building = true
		go func() {
			runtime.LockOSThread() // the thread ends with this work
			gentle()
			begun := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			fresh := s.readNames(ctx, root, room)
			x.mu.Lock()
			defer x.mu.Unlock()
			n.list, n.folders, n.at, n.took, n.building = fresh.list, fresh.folders, time.Now(), time.Since(begun), false
		}()
	}
	return n
}

func (s *Service) find(c *ops.Call, in filapi.FindIn) (*filapi.FindOut, error) {
	if len(in.Text) > 200 || len(in.Roots) > rootsMax {
		return nil, fault.Invalid("text", "Search for at most 200 characters.")
	}
	in.Limit = min(200, max(1, in.Limit))
	// A project inside of another place is part of that.
	roots := []Name{s.home}
	for _, r := range in.Roots {
		if r.CheckPath() == nil && !slices.ContainsFunc(roots, r.Within) {
			roots = append(roots, r)
		}
	}
	out := &filapi.FindOut{Found: []filapi.FoundName{}}
	var l []filapi.FoundName
	l, out.Building = s.known(c, roots, strings.ToLower(in.Text), in.Limit)
	for _, f := range l {
		if len(out.Found) >= in.Limit {
			break
		}
		if _, err := os.Lstat(string(f.Path)); err == nil { // it may be gone
			out.Found = append(out.Found, f)
		}
	}
	return out, nil
}

// known collects fitting names. Those that begin with the text go first; the
// caller ranks the rest.
func (s *Service) known(ctx context.Context, roots []Name, text string, limit int) (found []filapi.FoundName, building bool) {
	x := &s.index
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.roots == nil {
		x.roots = map[Name]*names{}
	}
	if x.drop == nil {
		x.drop = time.AfterFunc(indexIdle, func() { x.mu.Lock(); defer x.mu.Unlock(); x.roots, x.drop = nil, nil })
	} else {
		x.drop.Reset(indexIdle)
	}
	var first, rest []filapi.FoundName
	for _, r := range roots {
		n := s.want(r, indexMax/len(roots))
		building = building || n.at.IsZero()
		for i, e := range n.list {
			if i%8192 == 0 && ctx.Err() != nil {
				return append(first, rest...), building
			}
			low := strings.ToLower(string(e.name))
			at := strings.Index(low, text)
			if at < 0 || (at > 0 && len(rest) >= limit) {
				continue
			}
			f := filapi.FoundName{Path: n.folders[e.folder].Join(e.name), Folder: e.dir}
			if at > 0 {
				rest = append(rest, f)
			} else if first = append(first, f); len(first) >= limit {
				break
			}
		}
	}
	return append(first, rest...), building
}
