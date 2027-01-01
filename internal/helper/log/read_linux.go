package logs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// The journal has no interface over a socket for following, and its library
// needs C. journalctl with `-o json` is its documented output for programs:
// one object for each entry, with the fields of the journal.
const journalctl = "/usr/bin/journalctl"

func command(ctx context.Context, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, journalctl, args...)
	c.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C.UTF-8", "TZ=UTC"}
	c.Dir = "/"
	c.WaitDelay = 2 * time.Second
	return c
}

func sources(c *ops.Call) ([]logapi.Source, error) {
	ctx, cancel := context.WithTimeout(c, 20*time.Second)
	defer cancel()
	out := []logapi.Source{{Kind: logapi.Kernel}, {Kind: logapi.Journal, Size: journalSize()}}
	// All values of one field, one in each line.
	b, err := command(ctx, "--quiet", "--no-pager", "--field=_SYSTEMD_UNIT").Output()
	if err != nil {
		return nil, fault.Unavailable("The system journal").WithDetail(err.Error())
	}
	var units []string
	for l := range strings.Lines(string(b)) {
		if u := strings.TrimSuffix(l, "\n"); strings.HasSuffix(u, ".service") && unit.MatchString(u) {
			units = append(units, u)
		}
	}
	slices.Sort(units)
	for _, u := range slices.Compact(units) {
		out = append(out, logapi.Source{Kind: logapi.Service, Name: u})
	}
	for _, k := range table {
		l, err := os.ReadDir(k.dir)
		if err != nil {
			continue
		}
		for _, e := range l {
			if !k.name.MatchString(e.Name()) || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			f, err := open(k, e.Name())
			if err != nil {
				continue
			}
			if st, err := f.Stat(); err == nil {
				out = append(out, logapi.Source{Kind: logapi.File, Name: k.id + "/" + e.Name(), Service: k.service, Path: filepath.Join(k.dir, e.Name()), Size: st.Size()})
			}
			f.Close()
		}
	}
	return out, nil
}

// open refuses every link on the way: many of these folders belong to the
// account of the service, which could point to /etc/shadow otherwise. A second
// name for the same file (a hard link) is refused for the same reason.
func open(k known, name string) (*os.File, error) { return openFile(filepath.Join(k.dir, name)) }

func openFile(p string) (*os.File, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, p, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_NOCTTY | unix.O_NOFOLLOW, Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS})
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: p, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		unix.Close(fd)
		return nil, &os.PathError{Op: "open", Path: p, Err: errors.New("not an ordinary file with one name")}
	}
	return os.NewFile(uintptr(fd), p), nil
}

func follow(c *ops.Call, in logapi.FollowIn, s *rpc.Stream) error {
	send := func(b logline.Batch) error { return s.Send(b) }
	if in.Kind == logapi.File || in.Kind == logapi.Added {
		dir, base := located(in.Kind, in.Name)
		zone, err := scan.ZoneBy(in.Zone)
		if err != nil {
			return err
		}
		next, stop, err := scan.Follow(c, files(dir, base, in.Age), base, scan.Place{Lines: in.Lines, Limit: in.Limit, Since: in.Since, At: in.At, Zone: zone, Named: in.Named})
		if err != nil {
			return gone(err)
		}
		defer stop()
		return ended(logline.Pump(c, next, send))
	}
	ctx, cancel := context.WithCancel(c)
	defer cancel()
	cmd := command(ctx, arguments(in)...)
	var said bytes.Buffer
	cmd.Stderr = &limited{&said, 4 << 10}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fault.Unavailable("The system journal").WithDetail(err.Error())
	}
	r, n := bufio.NewReaderSize(pipe, 64<<10), 0
	err = logline.Pump(ctx, func() (logline.Raw, error) {
		if n++; in.Limit > 0 && n > in.Limit {
			return logline.Raw{}, io.EOF
		}
		return entry(r)
	}, send)
	cancel()
	_ = cmd.Wait()
	if errors.Is(err, io.EOF) && in.Limit == 0 && c.Err() == nil {
		return fault.Unavailable("The system journal").WithDetail(said.String())
	}
	return ended(err)
}

func ended(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

var plain = []string{"--quiet", "--no-pager", "--all", "--output=json", "--output-fields=MESSAGE,PRIORITY,SYSLOG_IDENTIFIER,_PID,_COMM,_SYSTEMD_UNIT,UNIT,CONTAINER_ID"}

func which(kind, name string) []string {
	switch kind {
	case logapi.Kernel:
		return []string{"--dmesg", "--boot=all"}
	case logapi.Service:
		return []string{"--unit=" + name}
	}
	return nil
}

func stamp(ns int64) string { return fmt.Sprintf("@%d.%06d", ns/1e9, ns%1e9/1e3) }

func arguments(in logapi.FollowIn) []string {
	a := append(slices.Clone(plain), which(in.Kind, in.Name)...)
	if in.Since > 0 {
		a = append(a, "--since="+stamp(in.Since))
	}
	switch {
	case in.Lines > 0:
		a = append(a, "--lines="+strconv.Itoa(in.Lines))
	case in.Since > 0:
		a = append(a, "--no-tail")
	default:
		a = append(a, "--lines=0")
	}
	if in.Limit == 0 {
		a = append(a, "--follow")
	}
	return a
}

// longest entry that is read; the rest of it is skipped.
const maxEntry = 1 << 20

// entry reads one object. MESSAGE is a text, or a list of numbers if it is not
// clean UTF-8.
func entry(r *bufio.Reader) (logline.Raw, error) {
	l, _, _, err := read(r, maxEntry, logline.MaxLine)
	return l, err
}

// read returns also the size of the object, and whether it comes from a
// container, whose log has a place of its own.
func read(r *bufio.Reader, most, longest int) (l logline.Raw, size int, inside bool, err error) {
	for {
		b, more, err := row(r, most)
		if err != nil {
			return logline.Raw{}, 0, false, err
		}
		var e struct {
			Message json.RawMessage `json:"MESSAGE"`
			Time    string          `json:"__REALTIME_TIMESTAMP"`
			Cursor  string          `json:"__CURSOR"`
			Level   text            `json:"PRIORITY"`
			Program text            `json:"SYSLOG_IDENTIFIER"`
			Command text            `json:"_COMM"`
			PID     text            `json:"_PID"`
			Unit    text            `json:"_SYSTEMD_UNIT"`
			About   text            `json:"UNIT"` // systemd speaks about a service
			Box     text            `json:"CONTAINER_ID"`
		}
		if more > 0 {
			return logline.Raw{At: time.Now().UnixNano(), Text: "", Cut: len(b) + more}, len(b) + more, false, nil
		}
		if json.Unmarshal(b, &e) != nil {
			continue
		}
		us, err := strconv.ParseInt(e.Time, 10, 64)
		if err != nil {
			continue
		}
		l := logline.Raw{At: us * 1000, From: string(e.Program), Pos: e.Cursor, Unit: string(e.Unit)}
		if e.About != "" {
			l.Unit = string(e.About)
		}
		if l.From == "" {
			l.From = string(e.Command)
		}
		if e.PID != "" && l.From != "" {
			l.From += "[" + string(e.PID) + "]"
		}
		if l.Text = message(e.Message); len(l.Text) > longest {
			l.Text, l.Cut = logline.Shorten(l.Text)
		}
		switch p, err := strconv.Atoi(string(e.Level)); {
		case err != nil:
		case p <= 3:
			l.Level = logline.Error
		case p == 4:
			l.Level = logline.Warning
		case p == 7:
			l.Level = logline.Debug
		}
		return l, len(b), e.Box != "", nil //nolint:nilerr // what was read so far
	}
}

// text accepts a field that appears more than once and takes the first value.
type text string

func (t *text) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) != nil {
		var l []string
		if json.Unmarshal(b, &l) == nil && len(l) > 0 {
			s = l[0]
		}
	}
	*t = text(s)
	return nil
}

func message(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n []uint16
	if json.Unmarshal(raw, &n) == nil {
		b := make([]byte, len(n))
		for i, x := range n {
			b[i] = byte(x)
		}
		return string(b)
	}
	return ""
}

func row(r *bufio.Reader, most int) (b []byte, more int, err error) {
	for {
		p, err := r.ReadSlice('\n')
		if len(b) < most {
			b = append(b, p...)
		} else {
			more += len(p)
		}
		if err == nil {
			return b, more, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, 0, err
		}
	}
}

type limited struct {
	w    *bytes.Buffer
	left int
}

func (l *limited) Write(p []byte) (int, error) {
	n := min(len(p), l.left)
	l.left -= n
	l.w.Write(p[:n])
	return len(p), nil
}
