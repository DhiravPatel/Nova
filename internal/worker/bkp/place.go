package bkp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/worker/fil"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	mostOut   = 1000   // names in an answer
	mostSteps = 20_000 // as in the File Manager
	stepBytes = 2 << 20
)

// placer moves the content of the stage into its place. Until here nothing of
// the person was touched, and from here on there are only renames.
type placer struct {
	order   []Name        // folders that were sent
	lost    map[Name]bool // entries that could not be placed, with all below
	steps   []filapi.Step
	size    int
	gathers map[uint64]*fil.Gathering // for each disk
}

func (p *placer) close() {
	for _, g := range p.gathers {
		g.Close()
	}
}

func (w *writer) commit() error {
	w.dir.Close()
	w.dir = nil
	// The new files lie safely on the disk before older ones are set aside.
	_ = w.stage.SyncDisk()
	w.order, w.lost, w.gathers = w.sorted(), map[Name]bool{}, map[uint64]*fil.Gathering{}
	to, err := w.base.Walk(w.rest, func(d *safefs.Dir, n Name) error { return d.NewFolder(n) })
	if err != nil {
		return safefs.Fault(err, w.in.To.Base())
	}
	defer to.Close()
	at := w.at
	if w.rest != "" {
		at = at.Join(w.rest)
	}
	switch {
	case w.name != "":
		n := w.name
		back := func() {}
		if _, e := to.Lstat(n); e == nil && w.in.How == "exchange" {
			b, err := w.aside(to, n, "", at, false)
			if err != nil {
				return safefs.Fault(err, n)
			}
			back = b
		}
		err := w.base.Rename(w.temp, to, n)
		if err != nil && w.in.How == "exchange" {
			back()
			return safefs.Fault(err, n)
		}
		for range 5 {
			if !errors.Is(err, fs.ErrExist) || w.in.How == "new" {
				break
			}
			if n, err = w.labelled(to, w.name, true); err == nil {
				err = w.base.Rename(w.temp, to, n)
			}
		}
		if errors.Is(err, fs.ErrExist) {
			return exists(w.in.To)
		}
		if err != nil {
			return safefs.Fault(err, n)
		}
		w.temp = ""
		w.settle(to, n, "")
		w.did(to, n, at.Join(n), true, false)
	case w.folders[""].Kind != "":
		w.named(at)
		w.merge(w.stage, to, "", at, true, false)
	default:
		w.merge(w.stage, to, "", at, false, false)
	}
	to.Sync()
	for p, size := range w.files {
		if !w.isLost(p) {
			w.out.Files++
			w.out.Bytes += max(0, size)
		}
	}
	slices.Reverse(w.steps)
	if len(w.steps) <= mostSteps && w.size < stepBytes {
		w.out.Steps = w.steps
	}
	return nil
}

func (w *writer) isLost(p Name) bool {
	for ; p != "" && len(w.lost) > 0; p = parent(p) {
		if w.lost[p] {
			return true
		}
	}
	return false
}

func (w *writer) lose(p Name, why string) {
	w.lost[p] = true
	w.fail(p, why)
}

func (w *writer) named(at Name) {
	if len(w.out.Names) < mostOut {
		w.out.Names = append(w.out.Names, at)
	}
}

func (w *writer) step(s filapi.Step) {
	if w.size += len(s.Item.Path) + len(s.To) + len(s.Root); len(w.steps) <= mostSteps {
		w.steps = append(w.steps, s)
	}
}

// did notes a new thing. It is quiet inside of a folder that is new itself.
func (w *writer) did(d *safefs.Dir, n, at Name, top, quiet bool) {
	if top {
		w.named(at)
	}
	if st, err := d.Lstat(n); err == nil && !quiet {
		w.step(filapi.Step{Do: "trash", Item: filapi.Item{Path: at, Ident: st.Ident()}})
	}
}

// merge puts the content of a folder of the stage into a real one. inside: the
// folder itself belongs to the copy, so what lies in it is not topmost.
func (w *writer) merge(from, to *safefs.Dir, rel, at Name, inside, quiet bool) {
	names, err := list(from)
	if err != nil {
		w.lose(rel, word(err))
	}
	for _, e := range names {
		w.put(from, to, e.Name, join(rel, e.Name), at, inside, quiet)
	}
}

func (w *writer) into(from, to *safefs.Dir, n, rel, at Name, inside, quiet bool) {
	f, err := from.Sub(n, true)
	if err != nil {
		w.lose(rel, word(err))
		return
	}
	defer f.Close()
	t, err := to.Sub(n, false)
	if err != nil {
		w.lose(rel, word(err))
		return
	}
	defer t.Close()
	w.merge(f, t, rel, at.Join(n), inside, quiet)
}

func (w *writer) put(from, to *safefs.Dir, n, rel, at Name, inside, quiet bool) {
	st, err := from.Lstat(n)
	if err != nil {
		w.lose(rel, word(err))
		return
	}
	now, err := to.Lstat(n)
	there := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		w.lose(rel, word(err))
		return
	}
	sent := st.Kind != safefs.Folder || w.folders[rel].Kind != ""
	both := there && st.Kind == safefs.Folder && now.Kind == safefs.Folder
	replace := w.in.How == "replace"
	switch {
	case both && (replace || !sent):
		if sent && !inside {
			w.named(at.Join(n))
		}
		w.into(from, to, n, rel, at, inside || sent, quiet)
		return
	case there && !sent && !replace:
		w.lose(rel, "taken")
		return
	}
	// A database would read the log of another one that lies beside it.
	var sides []Name
	if w.dbs[rel] {
		for _, s := range sideNames {
			if _, mine := w.files[rel+s]; !mine {
				if _, err := to.Lstat(n + s); err == nil {
					sides = append(sides, s)
				}
			}
		}
	}
	name := n
	if !replace && (there || len(sides) > 0) {
		if name, err = w.labelled(to, n, st.Kind == safefs.Folder); err != nil {
			w.lose(rel, word(err))
			return
		}
	}
	if replace {
		if there && len(sides) == 0 && same(from, to, n, st, now) {
			if !inside {
				w.named(at.Join(n))
			}
			return
		}
		old := sides
		if there {
			old = append([]Name{""}, sides...)
		}
		var backs []func()
		back := func() {
			for _, b := range slices.Backward(backs) {
				b()
			}
		}
		for _, s := range old {
			b, err := w.aside(to, n+s, rel+s, at, inside)
			if err != nil {
				back()
				w.lose(rel, "aside")
				return
			}
			backs = append(backs, b)
		}
		if sent {
			err = move(from, n, to, n)
		} else {
			err = to.NewFolder(n)
		}
		if err != nil {
			back()
			w.lose(rel, word(err))
			return
		}
	} else if sent {
		err = move(from, n, to, name)
	} else {
		err = to.NewFolder(n)
	}
	if err != nil {
		w.lose(rel, word(err))
		return
	}
	w.did(to, name, at.Join(name), sent && !inside, quiet)
	if !sent {
		w.into(from, to, n, rel, at, inside, true)
		return
	}
	if st.Kind == safefs.Folder {
		w.settle(to, name, rel)
	}
}

// aside brings the present item into the trash: a topmost one as an entry of
// its own, everything inside of folders into one gathering.
func (w *writer) aside(d *safefs.Dir, n, rel, at Name, inside bool) (back func(), err error) {
	root := func(r Name) {
		if !slices.Contains(w.out.Roots, r) {
			w.out.Roots = append(w.out.Roots, r)
		}
	}
	first := func(id string) {
		if w.out.Aside == "" {
			w.out.Aside = id
		}
	}
	had, steps := w.out.Aside, len(w.steps)
	undone := func() { w.out.Aside, w.steps = had, w.steps[:steps] }
	if !inside {
		e, err := w.fil.PutAway(d, n)
		if err != nil {
			return nil, err
		}
		root(e.Root)
		first(e.ID)
		w.step(filapi.Step{Do: "restore", Trash: e.ID, Root: e.Root})
		return func() { _ = w.fil.PutBack(e); undone() }, nil
	}
	st, err := d.Lstat(n)
	if err != nil {
		return nil, err
	}
	g := w.gathers[st.Dev]
	if g == nil {
		as := w.in.To
		if as != "/" {
			as = as.Parent().Join(clip(as.Base(), " (replaced "+time.Now().Format("2006-01-02 15.04.05")+")", ""))
		} else {
			as = "/replaced"
		}
		if g, err = w.fil.Gather(d, n, rel, as); err != nil {
			return nil, err
		}
		w.gathers[st.Dev] = g
	} else if err := g.Put(d, n, rel); err != nil {
		return nil, err
	}
	root(g.Root)
	first(g.ID)
	w.step(filapi.Step{Do: "move", Item: filapi.Item{Path: g.Inside(rel), Ident: st.Ident()}, To: at.Join(n)})
	return func() { _ = g.Back(d, n, rel); w.steps = w.steps[:steps] }, nil
}

// settle gives the folders of a moved tree their rights and times, the inner
// ones first, because nothing can be written into some of them afterwards.
func (w *writer) settle(d *safefs.Dir, n, rel Name) {
	top, err := d.Sub(n, false)
	if err != nil {
		return
	}
	defer top.Close()
	first, _ := slices.BinarySearchFunc(w.order, rel, order)
	last := first
	for last < len(w.order) && (rel == "" || w.order[last].Within(rel)) {
		last++
	}
	for _, p := range slices.Backward(w.order[first:last]) {
		e := w.folders[p]
		f, err := top.Walk(Name(strings.TrimPrefix(string(p[len(rel):]), "/")), nil)
		if err != nil {
			continue
		}
		setTime(f.FD(), ".", e.MTime)
		_ = unix.Fchmod(f.FD(), e.Mode&0o777)
		f.Close()
	}
}

// labelled finds a free name such as "report (from 2026-12-30).txt".
func (w *writer) labelled(d *safefs.Dir, n Name, folder bool) (Name, error) {
	from := w.in.Label
	if from == "" {
		from = "a copy"
	}
	stem, ext := safefs.SplitExt(n)
	if folder {
		stem, ext = string(n), ""
	}
	c := clip(Name(stem), " (from "+from+")", ext)
	for _, s := range append([]Name{""}, sideNames...) {
		if _, err := d.Lstat(c + s); err == nil {
			return d.FreeName(c)
		}
	}
	return c, nil
}

// clip puts a name together that Linux allows.
func clip(stem Name, tail, ext string) Name {
	s := string(stem)
	if over := len(s) + len(tail) + len(ext) - safefs.MaxName; over > 0 && over < len(s) {
		s = strings.ToValidUTF8(s[:len(s)-over], "")
	}
	return Name(s + tail + ext)
}

func move(from *safefs.Dir, n Name, to *safefs.Dir, as Name) error {
	err := from.Rename(n, to, as)
	if !errors.Is(err, unix.EXDEV) {
		return err
	}
	// Another disk is mounted in here.
	tmp := safefs.TempName()
	var left error
	c := safefs.Copier{Ctx: context.Background(), Left: func(_ Name, _ safefs.Info, err error) { left = errors.Join(left, err) }}
	if err = c.Copy(from, n, to, tmp); err == nil {
		err = left
	}
	if err == nil {
		err = to.Rename(tmp, to, as)
	}
	if err != nil {
		remove(to, tmp)
	}
	return err
}

// same reports whether the present item is already what the copy holds. Then
// there is nothing to set aside.
func same(a, b *safefs.Dir, n Name, x, y safefs.Info) bool {
	if x.Kind != y.Kind {
		return false
	}
	if x.Kind == safefs.Link {
		s, err1 := a.Readlink(n)
		t, err2 := b.Readlink(n)
		return err1 == nil && err2 == nil && s == t
	}
	if x.Kind != safefs.File || x.Size != y.Size || !x.Modified.Equal(y.Modified) || x.Mode != y.Mode {
		return false
	}
	f, _, err := a.OpenFile(n)
	if err != nil {
		return false
	}
	defer f.Close()
	g, _, err := b.OpenFile(n)
	if err != nil {
		return false
	}
	defer g.Close()
	p, q := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		c, err1 := io.ReadFull(f, p)
		e, err2 := io.ReadFull(g, q)
		if !bytes.Equal(p[:c], q[:e]) {
			return false
		}
		if err1 != nil || err2 != nil {
			return err1 == err2 && (errors.Is(err1, io.EOF) || errors.Is(err1, io.ErrUnexpectedEOF)) //nolint:errorlint // both ended the same way
		}
	}
}
