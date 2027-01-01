package fil

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/fil/rights"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

const (
	pageUsual = 500
	pageMax   = 5000
	// firstLook: what was read until then is shown at once.
	firstLook = 150 * time.Millisecond
	slowAfter = 3 * time.Second
)

// CompareNames orders names as people expect: without regard to capital
// letters, and numbers by their value. It is a complete order; names that
// people see as equal are ordered by their bytes. The interface uses the same
// rules (web/src/apps/files/names.ts).
func CompareNames(a, b Name) int {
	x, y := string(a), string(b)
	for len(x) > 0 && len(y) > 0 {
		if digit(x[0]) && digit(y[0]) {
			i, j := digits(x), digits(y)
			p, q := strings.TrimLeft(x[:i], "0"), strings.TrimLeft(y[:j], "0")
			if len(p) != len(q) {
				return sign(len(p) - len(q))
			}
			if c := strings.Compare(p, q); c != 0 {
				return c
			}
			x, y = x[i:], y[j:]
			continue
		}
		r, i := utf8.DecodeRuneInString(x)
		q, j := utf8.DecodeRuneInString(y)
		if r != q {
			if r, q = unicode.ToLower(r), unicode.ToLower(q); r != q {
				return sign(int(r) - int(q))
			}
		}
		x, y = x[i:], y[j:]
	}
	if len(x) != len(y) {
		return sign(len(x) - len(y))
	}
	return strings.Compare(string(a), string(b))
}

func digit(c byte) bool { return c >= '0' && c <= '9' }

func digits(s string) int {
	i := 0
	for i < len(s) && digit(s[i]) {
		i++
	}
	return i
}

func sign(n int) int { return min(1, max(-1, n)) }

type item struct {
	filapi.Cursor
	kind safefs.Kind
}

// order is the complete order of a listing.
func order(in filapi.Listing) func(a, b item) int {
	return func(a, b item) int {
		if !in.Mixed && a.Folder != b.Folder {
			if a.Folder {
				return -1
			}
			return 1
		}
		c := 0
		switch in.Sort {
		case filapi.BySize, filapi.ByDate:
			c = sign(int(min(1, max(-1, a.Value-b.Value))))
		case filapi.ByKind:
			c = strings.Compare(endingOf(a), endingOf(b))
		}
		if c == 0 {
			c = CompareNames(a.Name, b.Name)
		}
		if in.Descending {
			return -c
		}
		return c
	}
}

func endingOf(i item) string {
	if i.Folder {
		return ""
	}
	_, e := safefs.SplitExt(i.Name)
	return strings.ToLower(e)
}

// best keeps only the first entries of the order, so that memory does not
// grow with the folder.
type best struct {
	cmp  func(a, b item) int
	list []item
}

func (b *best) Len() int           { return len(b.list) }
func (b *best) Less(i, j int) bool { return b.cmp(b.list[i], b.list[j]) > 0 }
func (b *best) Swap(i, j int)      { b.list[i], b.list[j] = b.list[j], b.list[i] }
func (b *best) Push(x any)         { b.list = append(b.list, x.(item)) }
func (b *best) Pop() any {
	x := b.list[len(b.list)-1]
	b.list = b.list[:len(b.list)-1]
	return x
}

type scan struct {
	in    filapi.Listing
	d     *safefs.Dir
	limit int
	fits  func(Name) bool

	mu     sync.Mutex
	best   best
	total  int
	behind int // entries that come after the cursor
	hidden int
	parts  []Name // unfinished files of NOVA
}

func check(in *filapi.Listing) error {
	switch in.Sort {
	case "":
		in.Sort = filapi.ByName
	case filapi.ByName, filapi.BySize, filapi.ByDate, filapi.ByKind:
	default:
		return fault.Invalid("sort", "Choose name, size, date or kind.")
	}
	if in.Limit <= 0 {
		in.Limit = pageUsual
	}
	in.Limit = min(in.Limit, pageMax)
	if len(in.Filter) > 1000 {
		return fault.Invalid("filter", "This text is too long.")
	}
	return in.Path.CheckPath()
}

func newScan(d *safefs.Dir, in filapi.Listing) *scan {
	s := &scan{in: in, d: d, limit: in.Limit, fits: matcher(in.Filter)}
	s.best.cmp = order(in)
	return s
}

// matcher finds a part of the name, or a pattern with * and ?.
func matcher(filter string) func(Name) bool {
	f := strings.ToLower(filter)
	switch {
	case f == "":
		return func(Name) bool { return true }
	case strings.ContainsAny(f, "*?"):
		p := strings.NewReplacer(`\`, `\\`, `[`, `\[`).Replace(f)
		return func(n Name) bool { ok, _ := path.Match(p, strings.ToLower(n.Display())); return ok }
	}
	return func(n Name) bool { return strings.Contains(strings.ToLower(n.Display()), f) }
}

// own names of NOVA are never shown: unfinished files and the trash.
func own(n Name) bool {
	return strings.HasPrefix(string(n), safefs.TempPrefix) || strings.HasPrefix(string(n), trashPrefix)
}

// partsLife is far longer than an interrupted upload can be continued.
const partsLife = 30 * 24 * time.Hour

// dropParts removes unfinished files that a crash or a power cut left behind.
// They are hidden in every list, so nobody else would find them. Only plain
// files of this account go that nothing has touched for a long time.
func dropParts(d *safefs.Dir, names []Name, now time.Time) (n int) {
	for _, name := range names {
		i, err := d.Lstat(name)
		if err == nil && i.Kind == safefs.File && int(i.UID) == os.Getuid() && i.Links == 1 &&
			now.Sub(i.Modified) > partsLife && now.Sub(i.Changed) > partsLife && d.Unlink(name) == nil {
			n++
		}
	}
	return n
}

func (s *scan) run(ctx context.Context) error {
	n := 0
	return s.d.Each(func(e safefs.Entry) error {
		if n++; n%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if own(e.Name) {
			if len(s.parts) < 100 && strings.HasPrefix(string(e.Name), safefs.TempPrefix) {
				s.parts = append(s.parts, e.Name)
			}
			return nil
		}
		it := item{Cursor: filapi.Cursor{Name: e.Name, Folder: e.Kind == safefs.Folder}, kind: e.Kind}
		if e.Kind == safefs.Link {
			t, err := s.d.Target(e.Name)
			it.Folder = err == nil && t.Kind == safefs.Folder
		}
		if s.in.FoldersOnly && !it.Folder {
			return nil
		}
		hidden := !s.in.Hidden && e.Name.Hidden()
		if hidden || !s.fits(e.Name) {
			if hidden {
				s.mu.Lock()
				s.hidden++
				s.mu.Unlock()
			}
			return nil
		}
		if s.in.Sort == filapi.BySize || s.in.Sort == filapi.ByDate {
			st, err := s.d.Lstat(e.Name)
			if err != nil {
				return nil // gone in the meantime
			}
			it.Value = value(s.in.Sort, st, it.Folder)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.total++
		if s.in.After != nil && s.best.cmp(it, item{Cursor: *s.in.After}) <= 0 {
			return nil
		}
		s.behind++
		if len(s.best.list) < s.limit {
			heap.Push(&s.best, it)
		} else if s.best.cmp(it, s.best.list[0]) < 0 {
			s.best.list[0] = it
			heap.Fix(&s.best, 0)
		}
		return nil
	})
}

func value(by filapi.Sort, st safefs.Info, folder bool) int64 {
	if by == filapi.ByDate {
		return st.Modified.UnixNano()
	}
	if folder {
		return 0 // the size of a folder entry says nothing
	}
	return st.Size
}

// page turns the present state into an answer.
func (s *Service) page(sc *scan) (*filapi.Page, error) {
	sc.mu.Lock()
	list := slices.Clone(sc.best.list)
	p := &filapi.Page{Path: sc.in.Path, Total: sc.total, Hidden: sc.hidden, Entries: make([]filapi.Entry, 0, len(list))}
	more := sc.behind > len(list)
	sc.mu.Unlock()
	slices.SortFunc(list, sc.best.cmp)
	st, err := sc.d.Stat()
	if err != nil {
		return nil, err
	}
	p.Owner, p.Group = s.names.of(st.UID, st.GID)
	p.Mode, p.Writable = mode(st), sc.d.Access(".", unix.W_OK|unix.X_OK)
	p.Disk = diskOf(sc.d)
	l := s.look(sc.d, sc.in.Path, st)
	for _, it := range list {
		if e, err := l.entry(it.Name); err == nil {
			p.Entries = append(p.Entries, e)
		}
	}
	if more && len(list) > 0 {
		p.Next = &list[len(list)-1].Cursor
	}
	return p, nil
}

func mode(st safefs.Info) string { return fmt.Sprintf("%04o", st.Mode) }

func diskOf(d *safefs.Dir) *filapi.Disk {
	sp, err := disks.Of(d.FD())
	if err != nil {
		return nil
	}
	return &filapi.Disk{Free: sp.Free, Total: sp.Total, Type: sp.Type, Network: sp.Network(), ReadOnly: sp.ReadOnly, Percent: sp.Percent(),
		NearlyFull: nearlyFull(sp)}
}

func nearlyFull(sp disks.Space) bool { return sp.Total > 0 && sp.Percent() >= 98 }

// looker describes the entries of one folder.
type looker struct {
	s      *Service
	d      *safefs.Dir
	dev    uint64
	guard  *safefs.Guard
	inside bool // the whole folder is protected
	mounts map[Name]bool
}

func (s *Service) look(d *safefs.Dir, at Name, st safefs.Info) *looker {
	l := &looker{s: s, d: d, dev: st.Dev, guard: s.guard(), mounts: map[Name]bool{}}
	l.inside = l.guard.Inside(d) != nil
	if real, err := d.Path(); err == nil {
		at = real
	}
	ms, _ := disks.Mounts()
	for _, m := range ms {
		if m != "/" && m.Parent() == at {
			l.mounts[m.Base()] = true
		}
	}
	return l
}

func (l *looker) entry(n Name) (filapi.Entry, error) {
	st, err := l.d.Lstat(n)
	if err != nil {
		return filapi.Entry{}, err
	}
	e := filapi.Entry{Name: n, Kind: st.Kind, Size: st.Size, Modified: st.Modified.UTC(), Mode: mode(st), Version: st.Version(),
		Protected: l.inside || l.guard.Is(st)}
	e.Owner, e.Group = l.s.names.of(st.UID, st.GID)
	switch st.Kind {
	case safefs.Folder:
		e.Size = 0
		e.Locked = !l.d.Access(n, unix.R_OK|unix.X_OK)
		e.ReadOnly = !l.d.Access(n, unix.W_OK)
		e.Mount = st.Dev != l.dev || l.mounts[n]
	case safefs.Link:
		e.Target, _ = l.d.Readlink(n)
		if t, err := l.d.Target(n); err == nil {
			e.Leads = t.Kind
			e.Locked = !l.d.Access(n, unix.R_OK)
		}
	default:
		e.Locked = !l.d.Access(n, unix.R_OK)
		e.ReadOnly = !l.d.Access(n, unix.W_OK)
	}
	return e, nil
}

// openListed opens a folder for looking at it, with the errors of FIL-01.
func (s *Service) openListed(p Name) (*safefs.Dir, error) {
	d, err := safefs.Open(p)
	if err == nil && !d.Access(".", unix.R_OK) {
		st, _ := d.Stat()
		d.Close()
		return nil, s.notReadable(st)
	}
	switch {
	case err == nil:
		return d, nil
	case errors.Is(err, fs.ErrPermission):
		var st safefs.Info
		if up, n, err := safefs.Locate(p); err == nil {
			if st, err = up.Lstat(n); err == nil && st.Kind == safefs.Link {
				st, _ = up.Target(n)
			}
			up.Close()
		}
		return nil, s.notReadable(st)
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, unix.ENOTDIR):
		return nil, gone(p)
	}
	return nil, safefs.Fault(err, p.Base())
}

// gone is FIL-01-E2 and names the nearest folder that still exists.
func gone(p Name) error {
	at := p
	for at != "/" {
		at = at.Parent()
		if d, err := safefs.Open(at); err == nil {
			d.Close()
			break
		}
	}
	return fault.Spec("FIL-01-E2").WithStatus(404).With("parent", at.Wire())
}

// notReadable is FIL-01-E1. Raised rights (PRM-08) are not part of this
// version, so the two ways that do exist are named.
func (s *Service) notReadable(st safefs.Info) error {
	owner, group := "another account", ""
	if st.Kind != "" {
		owner, group = s.names.of(st.UID, st.GID)
	}
	f := fault.Spec("FIL-01-E1").WithStatus(403)
	f.Message = "This folder belongs to " + owner + ". Your Linux account may not open it."
	f.Next = "Ask an administrator to add your account to its group, or open it in a terminal with sudo if your account may do that."
	if st.Kind != "" {
		f = f.With("owner", owner).With("group", group).With("mode", mode(st))
	}
	return f
}

func (s *Service) list(c *ops.Call, in filapi.Listing) (*filapi.Page, error) {
	if err := check(&in); err != nil {
		return nil, err
	}
	d, err := s.openListed(in.Path)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	sc := newScan(d, in)
	if err := sc.run(c); err != nil {
		return nil, safefs.Fault(err, in.Path.Base())
	}
	return s.page(sc)
}

// change is what a watcher reports. An empty one means "look again".
type change struct {
	names  []Name
	inside []Name // folders in which something changed, further down
	gone   bool
	deep   *filapi.Deep
}

// folder shows the first page as soon as possible and then every change.
func (s *Service) folder(c *ops.Call, in filapi.Listing, st *rpc.Stream) error {
	if err := check(&in); err != nil {
		return err
	}
	in.After = nil
	d, err := s.openListed(in.Path)
	if err != nil {
		return err
	}
	defer d.Close()
	ctx, cancel := context.WithCancel(c)
	// The watcher begins before the reading, so that nothing falls between.
	changes := make(chan change, 256)
	polling, setting := watch(ctx, d, changes)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()

	sc := newScan(d, in)
	ready := make(chan error, 1)
	wg.Go(func() { ready <- sc.run(ctx) })
	begun := time.Now()
	wait := time.NewTimer(firstLook)
	defer wait.Stop()
	for reading := true; reading; {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-ready:
			if err != nil {
				return safefs.Fault(err, in.Path.Base())
			}
			reading = false
			dropParts(d, sc.parts, time.Now())
		case <-wait.C:
			p, err := s.page(sc)
			if err != nil {
				return safefs.Fault(err, in.Path.Base())
			}
			p.Partial, p.Next, p.Slow = true, nil, time.Since(begun) > slowAfter
			if err := st.Send(filapi.FolderMessage{Page: p}); err != nil {
				return err
			}
			wait.Reset(time.Second)
		}
	}
	p, err := s.page(sc)
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	if err := st.Send(filapi.FolderMessage{Page: p}); err != nil {
		return err
	}
	if polling != "" {
		if err := st.Send(filapi.FolderMessage{Polling: polling, Setting: setting, Value: settingValue(setting)}); err != nil {
			return err
		}
	}
	if in.Deep {
		watchBelow(ctx, d, changes)
	}
	return s.live(ctx, d, in, sc.fits, changes, st)
}

const (
	settle    = 150 * time.Millisecond
	manyNames = 300
	// calmPace: a build with thousands of files must not make the list flicker.
	calmPace = 500 * time.Millisecond
)

// settingValue reads a limit of the kernel.
func settingValue(name string) int {
	if name == "" {
		return 0
	}
	b, _ := os.ReadFile("/proc/sys/" + strings.ReplaceAll(name, ".", "/"))
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

func (s *Service) live(ctx context.Context, d *safefs.Dir, in filapi.Listing, fits func(Name) bool, changes <-chan change, st *rpc.Stream) error {
	var last time.Time
	for {
		names, inside := map[Name]bool{}, map[Name]bool{}
		reload := false
		var deep *filapi.Deep
		take := func(ch change) bool {
			for _, n := range ch.names {
				if !own(n) {
					names[n] = true
				}
			}
			for _, n := range ch.inside {
				if !own(n) {
					names[n], inside[n] = true, true
				}
			}
			if ch.deep != nil {
				deep = ch.deep
			}
			reload = reload || (len(ch.names)+len(ch.inside) == 0 && ch.deep == nil && !ch.gone) || len(names) > manyNames
			return ch.gone
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ch := <-changes:
			if take(ch) {
				return gone(in.Path)
			}
		}
		// Changes come in groups. They are collected for a moment.
		t := time.NewTimer(max(settle, calmPace-time.Since(last)))
		for collecting := true; collecting; {
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case ch := <-changes:
				if take(ch) {
					t.Stop()
					return gone(in.Path)
				}
			case <-t.C:
				collecting = false
			}
		}
		last = time.Now()
		if deep != nil {
			if err := st.Send(filapi.FolderMessage{Deep: deep}); err != nil {
				return err
			}
		}
		if reload {
			if err := st.Send(filapi.FolderMessage{Reload: true}); err != nil {
				return err
			}
			select { // a busy folder must not keep everybody busy
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			continue
		}
		info, err := d.Stat()
		if err != nil {
			return safefs.Fault(err, in.Path.Base())
		}
		l := s.look(d, in.Path, info)
		out := filapi.Changes{Put: []filapi.Entry{}, Gone: []Name{}}
		for n := range names {
			e, err := l.entry(n)
			folder := e.Kind == safefs.Folder || e.Leads == safefs.Folder
			switch {
			case err != nil:
				out.Gone = append(out.Gone, n)
			case (!in.Hidden && n.Hidden()) || !fits(n) || (in.FoldersOnly && !folder):
			default:
				out.Put = append(out.Put, e)
				if inside[n] {
					out.Inside = append(out.Inside, n)
				}
			}
		}
		if len(out.Put)+len(out.Gone) > 0 {
			if err := st.Send(filapi.FolderMessage{Changes: &out}); err != nil {
				return err
			}
		}
	}
}

// poll compares the folder with its former state every few seconds.
func poll(ctx context.Context, d *safefs.Dir, every time.Duration, out chan<- change) {
	const most = 5000
	look := func() (map[Name]string, safefs.Info, bool) {
		st, err := d.Stat()
		if err != nil || st.Links == 0 {
			return nil, st, false
		}
		m := map[Name]string{}
		stop := errors.New("many")
		err = d.Each(func(e safefs.Entry) error {
			if len(m) >= most {
				return stop
			}
			if i, err := d.Lstat(e.Name); err == nil {
				m[e.Name] = i.Version() + mode(i)
			}
			return nil
		})
		if err != nil {
			m = nil
		}
		return m, st, true
	}
	send := func(ch change) {
		select {
		case out <- ch:
		case <-ctx.Done():
		}
	}
	old, was, _ := look()
	where, _ := d.Path()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now, st, ok := look()
		if at, err := d.Path(); !ok || (err == nil && where != "" && at != where) {
			send(change{gone: true})
			return
		}
		if now == nil || old == nil {
			if !st.Changed.Equal(was.Changed) {
				send(change{})
			}
		} else {
			var names []Name
			for n, v := range now {
				if old[n] != v {
					names = append(names, n)
				}
			}
			for n := range old {
				if _, ok := now[n]; !ok {
					names = append(names, n)
				}
			}
			if len(names) > 0 {
				send(change{names: names})
			}
		}
		old, was = now, st
	}
}

func (s *Service) places(c *ops.Call, _ struct{}) ([]filapi.Place, error) {
	out := []filapi.Place{}
	add := func(p Name, kind string) {
		d, err := safefs.Open(p)
		if err != nil {
			return
		}
		defer d.Close()
		out = append(out, filapi.Place{Path: p, Kind: kind, Disk: diskOf(d)})
	}
	add(s.home, "home")
	add("/", "root")
	ds, err := disks.List()
	for _, d := range ds {
		if d.Mount != "/" && !d.Silent && !strings.HasPrefix(string(d.Mount), "/boot") && !strings.HasPrefix(string(d.Mount), "/System/") {
			add(d.Mount, "disk")
		}
	}
	return out, err
}

// Properties of one item.
type Properties struct {
	filapi.Entry
	Path   Name             `json:"path"`
	Real   Name             `json:"real"`
	Used   int64            `json:"used"`
	Links  uint64           `json:"links"`
	Disk   *filapi.Disk     `json:"disk"`
	OpenBy []filapi.Program `json:"openBy"`
	// Lists are extra access lists beside the rights.
	Lists []string `json:"lists"`
}

func (s *Service) stat(c *ops.Call, in filapi.PathIn) (Properties, error) {
	if in.Path == "/" {
		d, err := safefs.Open("/")
		if err != nil {
			return Properties{}, safefs.Fault(err, "/")
		}
		defer d.Close()
		st, _ := d.Stat()
		e, err := s.look(d, "/", st).entry(".")
		e.Name = "/"
		return Properties{Entry: e, Path: "/", Real: "/", Links: st.Links, Disk: diskOf(d), OpenBy: []filapi.Program{}, Lists: []string{}}, err
	}
	d, n, err := safefs.Locate(in.Path)
	if err != nil {
		return Properties{}, safefs.Fault(err, in.Path.Base())
	}
	defer d.Close()
	st, err := d.Lstat(n)
	if err != nil {
		return Properties{}, safefs.Fault(err, n)
	}
	dst, err := d.Stat()
	if err != nil {
		return Properties{}, safefs.Fault(err, n)
	}
	e, err := s.look(d, in.Path.Parent(), dst).entry(n)
	if err != nil {
		return Properties{}, safefs.Fault(err, n)
	}
	real, err := d.Path()
	if err == nil {
		real = real.Join(n)
	}
	return Properties{Entry: e, Path: in.Path, Real: real, Used: st.Used, Links: st.Links, Disk: diskOf(d), OpenBy: openBy([]Name{real}), Lists: rights.Lists(d, n)}, nil
}

// pollCopy polls with its own handle, because the caller closes d.
func pollCopy(ctx context.Context, d *safefs.Dir, every time.Duration, out chan<- change) {
	own, err := d.Reopen()
	if err != nil {
		return
	}
	go func() {
		defer own.Close()
		poll(ctx, own, every, out)
	}()
}
