package sto

import (
	"cmp"
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

const (
	share     = 2000 // parts below 1/2000 of the whole are not named
	mostNames = 60   // in one folder
	mostLinks = 2_000_000
	mostDepth = 1500
)

// frame is a folder that is being counted.
type frame struct {
	node *stoapi.Node
	rest stoapi.Node
	own  int64 // entries directly inside
}

type counter struct {
	ctx   context.Context
	m     *stoapi.Map
	least int64
	stack []*frame
	links map[[2]uint64]struct{}
	tell  func(*stoapi.Map)
	last  time.Time
	ticks int
}

// count adds up a folder without leaving its disk. The tree that it keeps is
// bounded: only parts that matter get a name, everything else is summed up.
func (s *Service) count(c *ops.Call, in stoapi.MapIn, st *rpc.Stream) error {
	if err := in.Path.CheckPath(); err != nil {
		return err
	}
	d, err := safefs.Open(in.Path)
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	defer d.Close()
	sp, err := disks.Of(d.FD())
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	m := &stoapi.Map{Path: in.Path, UnreadPaths: []Name{}, OtherDisks: []Name{}, Crowded: []stoapi.Crowd{}}
	if l, err := disks.Mounts(); err == nil && slices.Contains(l, in.Path) {
		m.Used = sp.Used
	}
	ctx, cancel := context.WithCancel(c)
	defer cancel()
	k := &counter{ctx: ctx, m: m, least: max(1<<20, sp.Used/share), links: map[[2]uint64]struct{}{}, last: time.Now(),
		tell: func(m *stoapi.Map) {
			if st.Send(m) != nil {
				cancel()
			}
		}}
	done := make(chan error, 1)
	go func() {
		// The thread gets a low priority and ends with this goroutine, because
		// it is never unlocked.
		runtime.LockOSThread()
		gentle()
		done <- k.whole(d)
	}()
	if err := <-done; err != nil {
		return err
	}
	return st.Send(m)
}

func (k *counter) whole(d *safefs.Dir) error {
	st, err := d.Stat()
	if err != nil {
		return safefs.Fault(err, k.m.Path.Base())
	}
	k.m.Folders = 1
	f := &frame{node: &stoapi.Node{Name: k.m.Path.Base(), Kind: "folder", Size: st.Used, Newest: st.Modified.UTC(), Label: label(k.m.Path)}}
	k.stack = []*frame{f}
	if err := k.folder(d, k.m.Path, f); err != nil {
		return err
	}
	close1(f, k.least)
	k.m.Tree, k.m.Done, k.m.Now = f.node, true, ""
	return nil
}

func (k *counter) folder(d *safefs.Dir, path Name, f *frame) error {
	err := d.Each(func(e safefs.Entry) error { return k.entry(d, e.Name, path, f) })
	k.crowd(path, f.own)
	if k.ctx.Err() != nil {
		return k.ctx.Err()
	}
	if err != nil {
		k.unread(path)
	}
	return nil
}

func (k *counter) unread(p Name) {
	if k.m.Unread++; len(k.m.UnreadPaths) < 50 {
		k.m.UnreadPaths = append(k.m.UnreadPaths, p)
	}
}

func (k *counter) entry(d *safefs.Dir, n, path Name, f *frame) error {
	if k.ticks++; k.ticks%256 == 0 {
		if err := k.ctx.Err(); err != nil {
			return err
		}
		if time.Since(k.last) > time.Second {
			k.last = time.Now()
			k.m.Now = path
			k.tell(k.snapshot())
		}
	}
	st, err := d.Lstat(n)
	if err != nil {
		return nil //nolint:nilerr // gone in the meantime
	}
	f.own++
	if st.Kind != safefs.Folder {
		k.m.Files++
		used := st.Used
		if st.Links > 1 {
			id := [2]uint64{st.Dev, st.Ino}
			if _, seen := k.links[id]; seen {
				used = 0
			} else if len(k.links) < mostLinks {
				k.links[id] = struct{}{}
			}
		}
		add(f, &stoapi.Node{Name: n, Kind: "file", Size: used, Files: 1, Newest: st.Modified.UTC(), Label: labelFile(n)}, k.least)
		return nil
	}
	at := path.Join(n)
	k.m.Folders++
	node := &stoapi.Node{Name: n, Kind: "folder", Size: st.Used, Newest: st.Modified.UTC(), Label: label(at)}
	var sub *safefs.Dir
	if len(k.stack) >= mostDepth {
		err = safefs.ErrSpecial
	} else {
		sub, err = d.Sub(n, true)
	}
	switch {
	case errors.Is(err, safefs.ErrOtherDisk):
		if len(k.m.OtherDisks) < 100 {
			k.m.OtherDisks = append(k.m.OtherDisks, at)
		}
		return nil
	case err != nil:
		k.unread(at)
		add(f, node, k.least)
		return nil //nolint:nilerr // told as unread
	}
	in := &frame{node: node}
	k.stack = append(k.stack, in)
	err = k.folder(sub, at, in)
	k.stack = k.stack[:len(k.stack)-1]
	sub.Close()
	if err != nil {
		return err
	}
	close1(in, k.least)
	add(f, node, k.least)
	return nil
}

func (k *counter) crowd(p Name, n int64) {
	c := &k.m.Crowded
	if n < 1000 || (len(*c) == 5 && n <= (*c)[4].Files) {
		return
	}
	*c = append(*c, stoapi.Crowd{Path: p, Files: n})
	slices.SortFunc(*c, func(a, b stoapi.Crowd) int { return cmp.Compare(b.Files, a.Files) })
	*c = (*c)[:min(5, len(*c))]
}

func sum(to *stoapi.Node, n *stoapi.Node) {
	to.Size += n.Size
	to.Files += n.Files
	if n.Newest.After(to.Newest) {
		to.Newest = n.Newest
	}
}

// add counts a finished part of a folder.
func add(f *frame, n *stoapi.Node, least int64) {
	sum(f.node, n)
	if n.Size < least {
		sum(&f.rest, n)
		return
	}
	f.node.Inside = append(f.node.Inside, n)
	if len(f.node.Inside) > 2*mostNames {
		shorten(f)
	}
}

func shorten(f *frame) {
	l := f.node.Inside
	slices.SortStableFunc(l, func(a, b *stoapi.Node) int { return cmp.Compare(b.Size, a.Size) })
	for _, n := range l[min(mostNames, len(l)):] {
		sum(&f.rest, n)
	}
	f.node.Inside = l[:min(mostNames, len(l)):min(mostNames, len(l))]
}

// close1 finishes a folder: the rest becomes one part, and a folder with
// nothing but a rest needs no parts.
func close1(f *frame, least int64) {
	shorten(f)
	if len(f.node.Inside) == 0 {
		f.node.Inside = nil
		return
	}
	if f.rest.Files > 0 || f.rest.Size > 0 {
		r := f.rest
		r.Kind = "rest"
		f.node.Inside = append(f.node.Inside, &r)
	}
}

// snapshot is the present state with all open folders as they are now.
func (k *counter) snapshot() *stoapi.Map {
	m := *k.m
	var below *stoapi.Node
	for i := len(k.stack) - 1; i >= 0; i-- {
		c := &frame{node: new(stoapi.Node), rest: k.stack[i].rest}
		*c.node = *k.stack[i].node
		c.node.Inside = slices.Clone(c.node.Inside)
		if below != nil {
			add(c, below, k.least)
		}
		close1(c, k.least)
		below = c.node
	}
	m.Tree = below
	m.UnreadPaths, m.OtherDisks, m.Crowded = slices.Clone(m.UnreadPaths), slices.Clone(m.OtherDisks), slices.Clone(m.Crowded)
	return &m
}

var places = map[Name]string{
	"/var/lib/docker": "containers", "/var/lib/containerd": "containers", "/var/lib/containers": "containers", "/var/lib/podman": "containers",
	"/var/log": "logs", "/var/lib/postgresql": "databases", "/var/lib/mysql": "databases", "/var/lib/mariadb": "databases", "/var/lib/mongodb": "databases",
	"/var/lib/redis": "databases", "/var/lib/clickhouse": "databases", "/var/lib/influxdb": "databases", "/var/lib/elasticsearch": "databases",
	"/var/cache": "caches", "/var/backups": "backups", "/backup": "backups", "/backups": "backups", "/usr": "packages", "/snap": "packages", "/var/lib/snapd": "packages",
}

// label gives an area its meaning.
func label(p Name) string {
	if l := places[p]; l != "" {
		return l
	}
	n := string(p.Base())
	switch n {
	case ".cache", "_cacache", ".npm", "__pycache__":
		return "caches"
	case "node_modules", ".venv", "bower_components", ".pnpm-store":
		return "dependencies"
	}
	switch {
	case strings.HasPrefix(n, ".nova-trash-"), strings.HasSuffix(string(p), "/.local/share/nova/trash"), strings.HasSuffix(string(p), "/.local/share/Trash"):
		return "trash"
	case strings.HasSuffix(string(p), "/.local/share/docker"), strings.HasSuffix(string(p), "/.local/share/containers"):
		return "containers"
	}
	return ""
}

func labelFile(n Name) string {
	if isLog(n) || isOldLog(n) {
		return "logs"
	}
	return ""
}
