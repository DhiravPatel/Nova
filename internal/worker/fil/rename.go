package fil

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// newName applies a pattern to one name. i counts from 0.
func newName(p filapi.Pattern, n Name, st safefs.Info, i int) (Name, error) {
	stem, ext := string(n), ""
	if p.KeepEnding && st.Kind != safefs.Folder {
		stem, ext = safefs.SplitExt(n)
	}
	switch p.Mode {
	case "replace":
		if p.Find == "" {
			return "", fault.Invalid("find", "Enter the text to look for.")
		}
		if p.IgnoreCase {
			stem = replaceFold(stem, p.Find, p.With)
		} else {
			stem = strings.ReplaceAll(stem, p.Find, p.With)
		}
	case "text":
		if p.Behind {
			stem += p.Text
		} else {
			stem = p.Text + stem
		}
	case "counter":
		if p.Digits < 0 || p.Digits > 9 || p.Start < 0 || p.Start > 1_000_000_000 {
			return "", fault.Invalid("digits", "Choose 1 to 9 digits and a start that is not negative.")
		}
		stem = p.Text + fmt.Sprintf("%0*d", max(1, p.Digits), p.Start+i)
	case "date":
		stem = st.Modified.Format("2006-01-02") + " " + stem
	default:
		return "", fault.Invalid("mode", "Choose text, counter, date, or find and replace.")
	}
	return Name(stem + ext), nil
}

// replaceFold replaces without regard to capital letters. Only letters whose
// two forms have the same length are treated alike, so positions fit.
func replaceFold(s, find, with string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if i+len(find) <= len(s) && strings.EqualFold(s[i:i+len(find)], find) {
			b.WriteString(with)
			i += len(find)
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func (s *Service) renamePlan(c *ops.Call, in filapi.PlanIn) ([]filapi.Planned, error) {
	if len(in.Names) == 0 || len(in.Names) > maxPaths {
		return nil, fault.Invalid("names", "Choose 1 to 10,000 items.")
	}
	d, err := s.openListed(in.Folder)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	out := make([]filapi.Planned, 0, len(in.Names))
	from, count := map[Name]bool{}, map[Name]int{}
	for i, n := range in.Names {
		if err := n.Check(); err != nil {
			return nil, err
		}
		st, err := d.Lstat(n)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, safefs.Fault(err, n)
		}
		to, err := newName(in.Pattern, n, st, i)
		if err != nil {
			return nil, err
		}
		from[n] = true
		count[to]++
		out = append(out, filapi.Planned{From: n, To: to})
	}
	used := map[Name]bool{}
	for i := range out {
		p := &out[i]
		switch {
		case p.To.Check() != nil || own(p.To):
			p.Problem = "invalid"
			continue
		case p.To == p.From:
			p.Problem = "same"
			continue
		case count[p.To] > 1:
			p.Problem = "duplicate"
		case !from[p.To]:
			if a, err := d.Lstat(p.To); err == nil {
				if b, err := d.Lstat(p.From); err != nil || !a.Same(b) || !strings.EqualFold(string(p.To), string(p.From)) {
					p.Problem = "taken"
				}
			}
		}
		if p.Problem != "" {
			// A counter is suggested that fits with all others.
			stem, ext := safefs.SplitExt(p.To)
			for k := 1; k < 100_000; k++ {
				v := Name(stem + "-" + strconv.Itoa(k) + ext)
				if used[v] || count[v] > 0 || v.Check() != nil {
					continue
				}
				if _, err := d.Lstat(v); err != nil {
					p.Suggestion, used[v] = v, true
					break
				}
			}
		}
	}
	if len(out) <= 1000 {
		real, err := d.Path()
		if err == nil {
			for _, n := range in.Names {
				if len(in.Names) > 50 {
					break
				}
				for _, pr := range openBy([]Name{real.Join(n)}) {
					for i := range out {
						if out[i].From == n {
							out[i].InUse = pr.Name
						}
					}
				}
			}
		}
	}
	return out, nil
}

// rename gives many items new names in an order that never overwrites one.
// Either all get their name or, after a failure, all have the old one.
func (s *Service) rename(c *ops.Call, in filapi.RenameIn) (*filapi.Renamed, error) {
	if len(in.Items) == 0 || len(in.Items) > maxPaths {
		return nil, fault.Invalid("items", "Rename 1 to 10,000 items at once.")
	}
	if len(in.Idents) > 0 && len(in.Idents) != len(in.Items) {
		return nil, fault.Invalid("idents", "This way back is incomplete.")
	}
	if err := in.Folder.CheckPath(); err != nil {
		return nil, err
	}
	d, err := safefs.Open(in.Folder)
	if err != nil {
		return nil, safefs.Fault(err, in.Folder.Base())
	}
	defer d.Close()
	g := s.guard()
	if err := g.Inside(d); err != nil {
		return nil, safefs.Fault(err, in.Folder.Base())
	}
	byFrom := map[Name]int{}
	wants := map[Name]int{} // new name -> item
	out := &filapi.Renamed{Idents: make([]string, len(in.Items))}
	for i, it := range in.Items {
		if err := errors.Join(it.From.Check(), it.To.Check()); err != nil {
			return nil, fault.From(err)
		}
		if own(it.From) || own(it.To) {
			return nil, fault.Invalid("name", "Names of this form are used by NOVA itself. Choose another one.")
		}
		if _, dup := byFrom[it.From]; dup {
			return nil, fault.Invalid("items", "An item is named twice.")
		}
		if _, dup := wants[it.To]; dup {
			f := fault.Spec("FIL-06-E1").With("name", it.To.Wire())
			f.Message = fmt.Sprintf("Two files would both become \"%s\".", it.To.Display())
			return nil, f
		}
		st, err := d.Lstat(it.From)
		if err != nil {
			return nil, safefs.Fault(err, it.From)
		}
		if g.Is(st) {
			return nil, safefs.Fault(safefs.ErrProtected, it.From)
		}
		if len(in.Idents) > 0 && in.Idents[i] != st.Ident() {
			return nil, safefs.Fault(safefs.ErrChanged, it.From)
		}
		out.Idents[i] = st.Ident()
		byFrom[it.From], wants[it.To] = i, i
	}
	type step struct{ from, to Name }
	var done []step
	move := func(from, to Name) error {
		err := d.Rename(from, d, to)
		if errors.Is(err, fs.ErrExist) && from != to && strings.EqualFold(string(from), string(to)) {
			// A disk that ignores capital letters finds the item itself.
			a, err1 := d.Lstat(from)
			b, err2 := d.Lstat(to)
			if err1 == nil && err2 == nil && a.Same(b) {
				tmp := safefs.TempName()
				if err = d.Rename(from, d, tmp); err == nil {
					if err = d.Rename(tmp, d, to); err != nil {
						_ = d.Rename(tmp, d, from)
					}
				}
			}
		}
		if err == nil {
			done = append(done, step{from, to})
		}
		return err
	}
	back := func(cause error, n Name) error {
		for i := len(done) - 1; i >= 0; i-- {
			if err := d.Rename(done[i].to, d, done[i].from); err != nil {
				c.Log.Error("a rename could not be taken back", "err", err)
			}
		}
		f := fault.From(safefs.Fault(cause, n))
		if len(in.Items) > 1 {
			f = f.WithWork("All items have their old names.")
		}
		return f
	}
	finished := make([]bool, len(in.Items))
	// follow renames item i and then those that waited for its old name.
	follow := func(i int) (Name, error) {
		for !finished[i] {
			it := in.Items[i]
			if it.From != it.To {
				if err := move(it.From, it.To); err != nil {
					return it.To, err
				}
				out.Count++
			}
			finished[i] = true
			next, ok := wants[it.From]
			if !ok {
				break
			}
			i = next
		}
		return "", nil
	}
	for i, it := range in.Items {
		if _, waits := byFrom[it.To]; !waits || it.From == it.To {
			if n, err := follow(i); err != nil {
				return nil, back(err, n)
			}
		}
	}
	// What is left are circles. One of each steps aside.
	for i, it := range in.Items {
		if finished[i] {
			continue
		}
		tmp := safefs.TempName()
		if err := move(it.From, tmp); err != nil {
			return nil, back(err, it.From)
		}
		finished[i] = true
		if j, ok := wants[it.From]; ok {
			if n, err := follow(j); err != nil {
				return nil, back(err, n)
			}
		}
		if err := move(tmp, it.To); err != nil {
			return nil, back(err, it.To)
		}
		out.Count++
	}
	d.Sync()
	return out, nil
}
