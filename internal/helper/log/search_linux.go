package logs

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/ops"
)

// located turns a checked source into a folder and a name in it.
func located(kind, name string) (dir, base string) {
	if kind == logapi.File {
		k, base, _ := find(name)
		return k.dir, base
	}
	dir, base, _ = place(name)
	return dir, base
}

func files(dir, base string, days int) scan.Lister {
	return func() ([]scan.File, error) {
		fd, err := unix.Openat2(unix.AT_FDCWD, dir, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_CLOEXEC | unix.O_DIRECTORY, Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS})
		if err != nil {
			return nil, &os.PathError{Op: "open", Path: dir, Err: err}
		}
		d := os.NewFile(uintptr(fd), dir)
		defer d.Close()
		return scan.Gather(d, func(n string) (*os.File, error) {
			if neverName.MatchString(n) || neverEnd.MatchString(strings.TrimSuffix(n, ".gz")) { // a pattern may fit to them
				return nil, fs.ErrPermission
			}
			f, err := openFile(filepath.Join(dir, n))
			if err != nil {
				return nil, err
			}
			if err := scan.Plain(f); err != nil && filepath.Ext(n) != ".gz" {
				f.Close()
				return nil, err
			}
			return f, nil
		}, base, days)
	}
}

func gone(err error) error {
	var f *fault.Fault
	switch {
	case errors.As(err, &f):
		return err
	case errors.Is(err, unix.ELOOP):
		return refusedPath("There is a link on the way to it.")
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, unix.ENOTDIR):
		return fault.NotFound().WithDetail(err.Error())
	}
	return refusedPath("It is not an ordinary file with one name.").(*fault.Fault).WithDetail(err.Error())
}

func search(c *ops.Call, in logapi.SearchIn, send func(scan.Part) error) error {
	hide := in.Hide.Redactor()
	until := time.Now().Add(time.Duration(in.Seconds) * time.Second)
	var mu sync.Mutex
	begin := func(i int) (*scan.Search, error) {
		r, err := logapi.Reader(in.Targets[i])
		if err != nil {
			return nil, err
		}
		return scan.New(in.Query, hide, r, i, until, func(p scan.Part) error {
			mu.Lock()
			defer mu.Unlock()
			return send(p)
		})
	}
	// Two readers at a time: one of the journal, one of files.
	var work [2][]func() error
	units := map[string]int{}
	for i, t := range in.Targets {
		switch {
		case t.Kind == logapi.File || t.Kind == logapi.Added:
			work[0] = append(work[0], func() error {
				x, err := begin(i)
				if err != nil {
					return err
				}
				zone, err := scan.ZoneBy(t.Zone)
				if err != nil {
					return err
				}
				dir, base := located(t.Kind, t.Name)
				done := make(chan error, 1)
				go func() { // its thread is not used again
					done <- x.Run(c, func() ([]scan.File, error) {
						l, err := files(dir, base, t.Age)()
						if err != nil {
							err = gone(err)
						}
						return l, err
					}, base, zone, t.After)
				}()
				return <-done
			})
		case t.Kind == logapi.Service && t.After == "" && units[t.Name] == 0 && !in.Query.Group:
			units[t.Name] = i + 1
		default:
			work[1] = append(work[1], func() error {
				x, err := begin(i)
				if err != nil {
					return err
				}
				return journal(c, in, which(t.Kind, t.Name), t.After, func(logline.Raw) *scan.Search { return x }, []*scan.Search{x})
			})
		}
	}
	if len(units) > 0 { // all services in one pass
		work[1] = append(work[1], func() error {
			var args []string
			all := make([]*scan.Search, 0, len(units))
			by := map[string]*scan.Search{}
			for name, i := range units {
				x, err := begin(i - 1)
				if err != nil {
					return err
				}
				args = append(args, which(logapi.Service, name)...)
				all, by[name] = append(all, x), x
			}
			slices.Sort(args)
			return journal(c, in, args, "", func(r logline.Raw) *scan.Search {
				if len(all) == 1 {
					return all[0]
				}
				return by[r.Unit]
			}, all)
		})
	}
	errs := make(chan error, 2)
	for _, w := range work {
		go func() {
			for _, f := range w {
				if err := f(); err != nil {
					errs <- err
					return
				}
			}
			errs <- nil
		}()
	}
	return errors.Join(<-errs, <-errs)
}

// journal searches the newest entries first. After a place it goes forward, so
// that a run can go on where the last one ended.
func journal(c context.Context, in logapi.SearchIn, args []string, after string, of func(logline.Raw) *scan.Search, all []*scan.Search) error {
	forward := in.Query.Group
	a := append(slices.Clone(plain), args...)
	if !forward {
		a = append(a, "--reverse")
		if n := all[0].Needle(); n != "" { // leaves out at once what cannot fit
			a = append(a, "--grep="+regexp.QuoteMeta(n), "--case-sensitive=no")
		}
	}
	if after != "" {
		a = append(a, "--after-cursor="+after)
	} else if in.Query.From > 0 {
		a = append(a, "--since="+stamp(in.Query.From))
	}
	if in.Query.To > 0 {
		a = append(a, "--until="+stamp(in.Query.To))
	}
	ctx, cancel := context.WithCancel(c)
	defer cancel()
	cmd := command(ctx, a...)
	var said bytes.Buffer
	cmd.Stderr = &limited{&said, 4 << 10}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fault.Unavailable("The system journal").WithDetail(err.Error())
	}
	r := bufio.NewReaderSize(pipe, 256<<10)
	flows := map[string]*scan.Flow{}
	mark := after
	var end error
	n, size := int64(0), int64(0)
	for {
		l, k, inside, err := read(r, maxEntry, logline.MaxLine)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				end = err
			}
			break
		}
		if l.Pos != "" {
			mark = l.Pos
		}
		n, size = n+1, size+int64(k)
		if x := of(l); x != nil && (!inside || len(args) > 0) {
			key := ""
			if forward { // the lines of one program belong together
				key = l.Unit + "\x00" + l.From
			}
			f := flows[key]
			if f == nil || len(all) > 1 {
				f = x.Flow()
				f.Alone = !forward
				if len(all) == 1 {
					if len(flows) > 500 {
						for _, f := range flows {
							f.End()
						}
						clear(flows)
					}
					flows[key] = f
				}
			}
			f.Feed(l)
			if len(all) > 1 {
				f.End()
			}
		}
		if n >= 500 || size > 1<<20 {
			for _, x := range all {
				if !forward {
					x.Back(l.At)
				}
				if end = x.Step(ctx, n, size/int64(len(all))); end != nil {
					break
				}
			}
			if n, size = 0, 0; end != nil {
				break
			}
		}
	}
	for _, f := range flows {
		f.End()
	}
	cancel()
	if err := cmd.Wait(); end == nil && err != nil && c.Err() == nil && said.Len() > 0 {
		end = fault.Unavailable("The system journal").WithDetail(said.String())
	}
	for _, x := range all {
		if end == nil && n > 0 {
			_ = x.Step(c, n, size/int64(len(all)))
		}
		if err := x.End(end, mark); err != nil {
			return err
		}
	}
	return nil
}

func around(c *ops.Call, in logapi.AroundIn) (logapi.AroundOut, error) {
	out := logapi.AroundOut{Lines: []logline.Raw{}, At: -1}
	if in.Kind == logapi.File || in.Kind == logapi.Added {
		dir, base := located(in.Kind, in.Name)
		l, i, err := scan.Beside(files(dir, base, in.Age), in.Pos, in.Before, in.Behind, in.Full)
		if err != nil {
			return out, gone(err)
		}
		return logapi.AroundOut{Lines: append(out.Lines, scan.Clear(in.Hide, l)...), At: i}, nil
	}
	if !cursor.MatchString(in.Pos) {
		return out, fault.NotFound()
	}
	ctx, cancel := context.WithTimeout(c, 20*time.Second)
	defer cancel()
	some := func(n int, a ...string) ([]logline.Raw, error) {
		cmd := command(ctx, slices.Concat(plain, which(in.Kind, in.Name), []string{"--lines=" + strconv.Itoa(n)}, a)...)
		b, err := cmd.Output()
		if err != nil {
			return nil, fault.Unavailable("The system journal").WithDetail(err.Error())
		}
		r := bufio.NewReader(bytes.NewReader(b))
		most := logline.MaxLine
		if in.Full {
			most = scan.FullEntry
		}
		var l []logline.Raw
		for {
			x, _, _, err := read(r, 4*scan.FullEntry, most)
			if err != nil {
				return l, nil //nolint:nilerr // the end
			}
			if x.Unit = ""; x.At > 0 {
				l = append(l, x)
			}
		}
	}
	if in.Full {
		in.Before, in.Behind = 0, 0
	}
	l, err := some(in.Before+1, "--cursor="+in.Pos, "--reverse")
	if err != nil {
		return out, err
	}
	slices.Reverse(l)
	if len(l) == 0 || l[len(l)-1].Pos != in.Pos {
		return out, fault.NotFound()
	}
	i := len(l) - 1
	if in.Behind > 0 {
		more, err := some(in.Behind, "--after-cursor="+in.Pos, "--no-tail")
		if err != nil {
			return out, err
		}
		l = append(l, more[:min(len(more), in.Behind)]...)
	}
	return logapi.AroundOut{Lines: scan.Clear(in.Hide, l), At: i}, nil
}

func look(_ *ops.Call, in logapi.LookIn) (logapi.Look, error) {
	dir, base, err := place(in.Name)
	if err != nil {
		return logapi.Look{}, err
	}
	f, err := scan.Inspect(files(dir, base, 0), base, in.Hide)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) { // it may be there and be refused
			if h, err2 := openFile(filepath.Join(dir, base)); err2 == nil {
				err = scan.Plain(h)
				h.Close()
			} else {
				err = err2
			}
		}
		return logapi.Look{}, gone(err)
	}
	return logapi.LookOf(f), nil
}

func journalSize() (n int64) {
	for _, d := range []string{"/var/log/journal", "/run/log/journal"} {
		_ = filepath.WalkDir(d, func(_ string, e fs.DirEntry, err error) error {
			if err == nil && e.Type().IsRegular() {
				if st, err := e.Info(); err == nil {
					n += st.Size()
				}
			}
			return nil
		})
	}
	return n
}
