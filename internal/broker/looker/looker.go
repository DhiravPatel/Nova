// Package looker is the small program that NOVA's engine broker starts in a
// container of its own, to look into volumes (CTR-18, CTR-19) and to try a way
// between two containers (CTR-20). Nothing else is in that container: no
// shell, no network, no foreign program. The broker mounts NOVA's own program
// into an empty image, so nothing has to be fetched.
//
// It runs as root inside, because the files of a volume belong to accounts
// that the server does not know. It sees only what is mounted:
//
//	/v       the volume, read-only unless the person chose writing
//	/from    the source of a copy, read-only
//	/many/N  several volumes side by side, read-only
//
// Every path is opened with os.Root, so no link leads out of the volume.
package looker

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/modules/net/chain"
)

// Role is the word after "nova".
const Role = "volume-look"

const (
	Idle     = 15 * time.Minute // CTR-19-T04
	used     = "/tmp/used"
	Bin      = ".nova-removed" // what was removed or replaced, until the volume is closed
	MaxList  = 2000
	MaxWrite = 1 << 30
	tries    = 200_000 // entries that are counted while a volume is recognised
)

// Entry is one file or folder.
type Entry struct {
	Name   string    `json:"name"`
	Kind   string    `json:"kind"` // file, folder, link, other
	Size   int64     `json:"size"`
	Mode   string    `json:"mode"` // 0644
	UID    uint32    `json:"uid"`
	GID    uint32    `json:"gid"`
	At     time.Time `json:"at"`
	Target string    `json:"target,omitempty"`
}

type In struct {
	Path string `json:"path"`
	// To is the new name of rename, and the address of reach.
	To   string `json:"to,omitempty"`
	From int    `json:"from,omitempty"` // list: entries to leave out
	Size int64  `json:"size,omitempty"`
	// Version is what the person saw; empty for a new file.
	Version string `json:"version,omitempty"`
	Most    int64  `json:"most,omitempty"`
	Port    int    `json:"port,omitempty"`
	Count   int    `json:"count,omitempty"`
	// Test is the question of way (NET-02).
	Test *chain.In `json:"test,omitempty"`
}

type Out struct {
	// Error is a short word: absent, exists, folder, not-folder, changed,
	// read-only, full, large, denied, path, failed.
	Error  string `json:"error,omitempty"`
	Detail string `json:"detail,omitempty"`

	Entry   *Entry     `json:"entry,omitempty"`
	Entries []Entry    `json:"entries,omitempty"`
	Total   int        `json:"total,omitempty"`
	Version string     `json:"version,omitempty"`
	Undo    string     `json:"undo,omitempty"`
	Seen    []Seen     `json:"seen,omitempty"`
	Steps   []Step     `json:"steps,omitempty"`
	Way     *chain.Out `json:"way,omitempty"`
	Files   int64      `json:"files,omitempty"`
	Bytes   int64      `json:"bytes,omitempty"`
}

// Seen is what a volume holds, as far as its files tell.
type Seen struct {
	Kind  string    `json:"kind,omitempty"` // postgresql, mysql, mariadb, mongodb, redis, sqlite, …
	Major string    `json:"major,omitempty"`
	Empty bool      `json:"empty,omitempty"`
	Files int       `json:"files"`
	Sure  bool      `json:"sure"` // everything was counted
	At    time.Time `json:"at"`   // the newest change
	Names []string  `json:"names"`
}

// Step is one part of a way: name, address, door, answer.
type Step struct {
	Step   string `json:"step"`
	Good   bool   `json:"good"`
	Detail string `json:"detail,omitempty"`
	Why    string `json:"why,omitempty"`
	TookMs int64  `json:"tookMs"`
}

type failure struct {
	code   string
	detail string
}

func (f *failure) Error() string { return f.code }

func codeOf(err error) Out {
	var f *failure
	switch {
	case errors.As(err, &f):
		return Out{Error: f.code, Detail: f.detail}
	case errors.Is(err, fs.ErrNotExist):
		return Out{Error: "absent"}
	case errors.Is(err, fs.ErrExist), errors.Is(err, unix.ENOTEMPTY):
		return Out{Error: "exists"}
	case errors.Is(err, unix.EROFS):
		return Out{Error: "read-only"}
	case errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return Out{Error: "full"}
	case errors.Is(err, unix.ENOTDIR):
		return Out{Error: "not-folder"}
	case errors.Is(err, unix.EISDIR):
		return Out{Error: "folder"}
	case errors.Is(err, fs.ErrPermission):
		return Out{Error: "denied", Detail: err.Error()}
	}
	return Out{Error: "failed", Detail: err.Error()}
}

// Run carries out one operation. The first line of the input is In, the first
// line of the output is Out; contents follow.
func Run(ctx context.Context, op string, in io.Reader, out io.Writer) error {
	if op == "keep" {
		return keep(ctx)
	}
	if f, err := os.Create(used); err == nil { //nolint:gosec // the container lives on; its /tmp is its own
		f.Close()
	}
	r := bufio.NewReaderSize(in, 64<<10)
	line, err := r.ReadSlice('\n')
	var x In
	if err == nil {
		err = json.Unmarshal(line, &x)
	}
	var o Out
	if err == nil {
		switch op {
		case "list":
			o, err = list("/v", x)
		case "read":
			return read("/v", x, out)
		case "write":
			o, err = write("/v", x, r)
		case "folder":
			o, err = folder("/v", x)
		case "rename":
			o, err = rename("/v", x)
		case "remove":
			o, err = remove("/v", x)
		case "undo":
			o, err = undo("/v", x)
		case "see":
			for i := range x.Count {
				o.Seen = append(o.Seen, See("/many/"+strconv.Itoa(i)))
			}
		case "copy":
			o, err = copyAll(ctx, "/from", "/v")
		case "pack":
			return pack(ctx, "/v", out)
		case "unpack":
			o, err = unpack(ctx, "/v", r)
		case "reach":
			o.Steps = Reach(ctx, x.To, x.Port)
		case "way":
			o = way(ctx, x.Test)
		default:
			err = &failure{code: "path"}
		}
	}
	if err != nil {
		o = codeOf(err)
	}
	return json.NewEncoder(out).Encode(o)
}

// keep is the first program of the container. It ends after a while without
// use, and takes away what was kept for "undo".
func keep(ctx context.Context) error {
	empty := func() {
		if r, err := os.OpenRoot("/v"); err == nil {
			_ = r.RemoveAll(Bin)
			r.Close()
		}
	}
	empty()
	defer empty()
	begin := time.Now()
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		last := begin
		if st, err := os.Stat(used); err == nil && st.ModTime().After(last) {
			last = st.ModTime()
		}
		if time.Since(last) > Idle {
			return nil
		}
	}
}

// clean makes a path relative to the root. The bin is nobody's business.
func clean(p string) (string, error) {
	if len(p) > 4000 || strings.ContainsRune(p, 0) {
		return "", &failure{code: "path"}
	}
	p = strings.TrimPrefix(path.Clean("/"+p), "/")
	if p == "" {
		p = "."
	}
	if p == Bin || strings.HasPrefix(p, Bin+"/") {
		return "", &failure{code: "path"}
	}
	return p, nil
}

func open(root, p string) (*os.Root, string, error) {
	q, err := clean(p)
	if err != nil {
		return nil, "", err
	}
	r, err := os.OpenRoot(root)
	return r, q, err
}

func entry(name string, st fs.FileInfo, link func() string) Entry {
	e := Entry{Name: name, Kind: "other", Size: st.Size(), Mode: fmt.Sprintf("%04o", unixMode(st.Mode())), At: st.ModTime().UTC()}
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		e.UID, e.GID = s.Uid, s.Gid
	}
	switch m := st.Mode(); {
	case m.IsRegular():
		e.Kind = "file"
	case m.IsDir():
		e.Kind, e.Size = "folder", 0
	case m&fs.ModeSymlink != 0:
		e.Kind, e.Target = "link", link()
	}
	return e
}

func unixMode(m fs.FileMode) uint32 {
	v := uint32(m.Perm())
	for bit, x := range map[fs.FileMode]uint32{fs.ModeSetuid: 0o4000, fs.ModeSetgid: 0o2000, fs.ModeSticky: 0o1000} {
		if m&bit != 0 {
			v |= x
		}
	}
	return v
}

func version(st fs.FileInfo) string {
	return strconv.FormatInt(st.ModTime().UnixNano(), 36) + "-" + strconv.FormatInt(st.Size(), 36)
}

func list(root string, in In) (out Out, err error) {
	r, p, err := open(root, in.Path)
	if err != nil {
		return out, err
	}
	defer r.Close()
	d, err := r.Open(p)
	if err != nil {
		return out, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil {
		return out, err
	}
	names = slices.DeleteFunc(names, func(n string) bool { return p == "." && n == Bin })
	slices.Sort(names)
	out.Total, out.Entries = len(names), []Entry{}
	for _, n := range names[min(max(in.From, 0), len(names)):] {
		if len(out.Entries) == MaxList {
			break
		}
		full := path.Join(p, n)
		st, err := r.Lstat(full)
		if err != nil {
			continue // it went away meanwhile
		}
		out.Entries = append(out.Entries, entry(n, st, func() string { t, _ := r.Readlink(full); return t }))
	}
	return out, nil
}

func read(root string, in In, out io.Writer) error {
	say := json.NewEncoder(out)
	r, p, err := open(root, in.Path)
	if err != nil {
		return say.Encode(codeOf(err))
	}
	defer r.Close()
	// Without O_NONBLOCK a pipe in the volume would hold this program for ever.
	f, err := r.OpenFile(p, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return say.Encode(codeOf(err))
	}
	defer f.Close()
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		err = &failure{code: "folder"}
	}
	if err == nil && in.Most > 0 && st.Size() > in.Most {
		err = &failure{code: "large"}
	}
	if err != nil {
		return say.Encode(codeOf(err))
	}
	e := entry(path.Base(p), st, nil)
	if err := say.Encode(Out{Entry: &e, Version: version(st)}); err != nil {
		return err
	}
	_, err = io.CopyN(out, f, st.Size())
	if errors.Is(err, io.EOF) {
		return errors.New("the file became shorter")
	}
	return err
}

// toBin moves something away so that it can come back.
func toBin(r *os.Root, p string) (string, error) {
	id := strings.ToLower(rand.Text())
	if err := r.MkdirAll(Bin+"/"+id, 0o700); err != nil {
		return "", err
	}
	return id, r.Rename(p, Bin+"/"+id+"/"+path.Base(p))
}

func write(root string, in In, from io.Reader) (out Out, err error) {
	if in.Size < 0 || in.Size > MaxWrite {
		return out, &failure{code: "large"}
	}
	r, p, err := open(root, in.Path)
	if err != nil {
		return out, err
	}
	defer r.Close()
	if p == "." {
		return out, &failure{code: "folder"}
	}
	old, err := r.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if in.Version != "" {
			return out, &failure{code: "changed"}
		}
	case err != nil:
		return out, err
	case !old.Mode().IsRegular():
		return out, &failure{code: "folder"}
	case in.Version == "":
		return out, &failure{code: "exists"}
	case version(old) != in.Version:
		return out, &failure{code: "changed"}
	}
	part := path.Join(path.Dir(p), ".nova-part-"+strings.ToLower(rand.Text()))
	f, err := r.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return out, err
	}
	defer func() {
		f.Close()
		if err != nil {
			_ = r.Remove(part)
		}
	}()
	n, err := io.Copy(f, io.LimitReader(from, in.Size))
	if err != nil {
		return out, err
	}
	if n != in.Size {
		return out, &failure{code: "failed", detail: "the content did not arrive completely"}
	}
	// A new file belongs to whoever has the folder, as the application expects.
	like, mode := old, fs.FileMode(0o644)
	if old != nil {
		mode = old.Mode()
	} else if like, err = r.Stat(path.Dir(p)); err != nil {
		return out, err
	}
	s := like.Sys().(*syscall.Stat_t)
	if err = f.Chown(int(s.Uid), int(s.Gid)); err != nil {
		return out, err
	}
	if err = f.Chmod(mode); err != nil {
		return out, err
	}
	if err = f.Sync(); err != nil {
		return out, err
	}
	if old != nil {
		if out.Undo, err = toBin(r, p); err != nil {
			return out, err
		}
	}
	if err = r.Rename(part, p); err != nil {
		return out, err
	}
	st, err := r.Lstat(p)
	if err != nil {
		return out, err
	}
	e := entry(path.Base(p), st, nil)
	out.Entry, out.Version = &e, version(st)
	return out, nil
}

func folder(root string, in In) (out Out, err error) {
	r, p, err := open(root, in.Path)
	if err != nil {
		return out, err
	}
	defer r.Close()
	if err := r.Mkdir(p, 0o755); err != nil {
		return out, err
	}
	st, err := r.Stat(path.Dir(p))
	if err != nil {
		return out, err
	}
	s := st.Sys().(*syscall.Stat_t)
	return out, r.Lchown(p, int(s.Uid), int(s.Gid))
}

func rename(root string, in In) (out Out, err error) {
	r, p, err := open(root, in.Path)
	if err != nil {
		return out, err
	}
	defer r.Close()
	to, err := clean(in.To)
	if err != nil || p == "." || to == "." || to == p || strings.HasPrefix(to, p+"/") {
		return out, &failure{code: "path"}
	}
	if _, err := r.Lstat(to); err == nil {
		return out, &failure{code: "exists"}
	}
	return out, r.Rename(p, to)
}

func remove(root string, in In) (out Out, err error) {
	r, p, err := open(root, in.Path)
	if err != nil {
		return out, err
	}
	defer r.Close()
	if p == "." {
		return out, &failure{code: "path"}
	}
	if _, err := r.Lstat(p); err != nil {
		return out, err
	}
	out.Undo, err = toBin(r, p)
	return out, err
}

// undo brings back what remove or write took away. Version holds the word that
// they gave.
func undo(root string, in In) (out Out, err error) {
	r, p, err := open(root, in.Path)
	if err != nil {
		return out, err
	}
	defer r.Close()
	if in.Version == "" || strings.Trim(in.Version, "abcdefghijklmnopqrstuvwxyz234567") != "" || p == "." {
		return out, &failure{code: "path"}
	}
	from := Bin + "/" + in.Version + "/" + path.Base(p)
	if _, err := r.Lstat(from); err != nil {
		return out, err
	}
	if st, err := r.Lstat(p); err == nil {
		if !st.Mode().IsRegular() {
			return out, &failure{code: "exists"}
		}
		if err := r.Remove(p); err != nil {
			return out, err
		}
	}
	return out, r.Rename(from, p)
}

// ---- Recognising -----------------------------------------------------------------

var signs = []struct {
	kind  string
	files []string // all of them
}{
	{"postgresql", []string{"PG_VERSION", "global"}},
	{"mariadb", []string{"ibdata1", "aria_log_control"}},
	{"mysql", []string{"ibdata1", "mysql.ibd"}},
	{"mysql", []string{"ibdata1", "mysql"}},
	{"mongodb", []string{"WiredTiger", "storage.bson"}},
	{"redis", []string{"appendonlydir"}},
	{"redis", []string{"dump.rdb"}},
	{"elasticsearch", []string{"_state", "indices"}},
	{"elasticsearch", []string{"nodes"}},
	{"rabbitmq", []string{"mnesia"}},
	{"influxdb", []string{"influxd.bolt"}},
	{"prometheus", []string{"wal", "chunks_head"}},
	{"grafana", []string{"grafana.db"}},
	{"certificates", []string{"caddy"}},
}

// See looks at the typical files of a volume.
func See(root string) Seen {
	s := Seen{Names: []string{}, Sure: true}
	r, err := os.OpenRoot(root)
	if err != nil {
		return Seen{Names: []string{}}
	}
	defer r.Close()
	files := r.FS()
	s.count(files, func(p string) bool { return sqlite(r, p) })
	// PostgreSQL 18 keeps its files in a folder below.
	for _, at := range []string{".", "data", "pgdata", "18/docker", "19/docker", "20/docker"} {
		for _, x := range signs {
			if slices.ContainsFunc(x.files, func(f string) bool { _, err := r.Stat(path.Join(at, f)); return err != nil }) {
				continue
			}
			s.Kind = x.kind
			if b, err := fs.ReadFile(files, path.Join(at, "PG_VERSION")); err == nil && len(b) < 20 {
				s.Major = strings.TrimSpace(string(b))
			}
			return s
		}
	}
	return s
}

// count goes through the files. What cannot be read is never taken for empty:
// an empty volume may be removed without asking for its data.
func (s *Seen) count(files fs.FS, lite func(p string) bool) {
	begin := time.Now()
	_ = fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == "." || !errors.Is(err, fs.ErrNotExist) { // others may be gone meanwhile
				s.Sure = false
			}
			return nil //nolint:nilerr // the rest is still counted, and Sure tells it
		}
		if p == "." {
			return nil
		}
		if s.Files++; s.Files >= tries || time.Since(begin) > 20*time.Second {
			s.Sure = false
			return fs.SkipAll
		}
		depth := strings.Count(p, "/")
		if depth == 0 && len(s.Names) < 12 {
			s.Names = append(s.Names, d.Name())
		}
		if !d.IsDir() {
			if st, err := d.Info(); err == nil && st.ModTime().After(s.At) {
				s.At = st.ModTime().UTC()
			}
			if x := path.Ext(p); s.Kind == "" && depth < 4 && (x == ".sqlite" || x == ".sqlite3" || x == ".db") && lite(p) {
				s.Kind = "sqlite"
			}
		}
		return nil
	})
	s.Empty = s.Files == 0 && s.Sure
}

func sqlite(r *os.Root, p string) bool {
	f, err := r.OpenFile(p, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, 16)
	_, err = io.ReadFull(f, b)
	return err == nil && string(b) == "SQLite format 3\x00"
}

// ---- Copying ----------------------------------------------------------------------

type twin struct{ dev, ino uint64 }

// copyAll copies a volume with owners, modes, times, links and second names.
// Sockets and pipes belong to a program that runs, and are left out.
func copyAll(ctx context.Context, from, to string) (out Out, err error) {
	a, err := os.OpenRoot(from)
	if err != nil {
		return out, err
	}
	defer a.Close()
	b, err := os.OpenRoot(to)
	if err != nil {
		return out, err
	}
	defer b.Close()
	if d, err := b.Open("."); err != nil {
		return out, err
	} else {
		names, _ := d.Readdirnames(1)
		d.Close()
		if len(names) > 0 {
			return out, &failure{code: "exists"}
		}
	}
	twins, folders := map[twin]string{}, map[string]fs.FileInfo{}
	var order []string
	err = fs.WalkDir(a.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == Bin {
			return fs.SkipDir
		}
		st, err := a.Lstat(p)
		if err != nil {
			return err
		}
		s := st.Sys().(*syscall.Stat_t)
		switch m := st.Mode(); {
		case m.IsDir():
			if p != "." {
				if err := b.Mkdir(p, 0o700); err != nil {
					return err
				}
			}
			folders[p], order = st, append(order, p)
			return nil
		case m&fs.ModeSymlink != 0:
			t, err := a.Readlink(p)
			if err != nil {
				return err
			}
			if err := b.Symlink(t, p); err != nil {
				return err
			}
			return b.Lchown(p, int(s.Uid), int(s.Gid))
		case !m.IsRegular():
			return nil
		}
		id := twin{uint64(s.Dev), s.Ino} //nolint:unconvert // the types differ between systems
		if s.Nlink > 1 {
			if first, ok := twins[id]; ok {
				return b.Link(first, p)
			}
			twins[id] = p
		}
		if err := copyFile(a, b, p, st, s); err != nil {
			return err
		}
		out.Files++
		out.Bytes += st.Size()
		return nil
	})
	if err != nil {
		return Out{}, err
	}
	// Folders last: writing into them would change their times.
	for _, p := range slices.Backward(order) {
		st := folders[p]
		s := st.Sys().(*syscall.Stat_t)
		if err := errors.Join(b.Lchown(p, int(s.Uid), int(s.Gid)), b.Chmod(p, st.Mode()), b.Chtimes(p, st.ModTime(), st.ModTime())); err != nil {
			return Out{}, err
		}
	}
	return out, nil
}

func copyFile(a, b *os.Root, p string, st fs.FileInfo, s *syscall.Stat_t) error {
	in, err := a.Open(p)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := b.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, in)
	err = errors.Join(err, f.Chown(int(s.Uid), int(s.Gid)), f.Chmod(st.Mode()), f.Close())
	if err != nil {
		return err
	}
	return b.Chtimes(p, st.ModTime(), st.ModTime())
}

// ---- A way between two containers ---------------------------------------------------

// Reach goes the way of a connection and tells each step: the name is found,
// the address is reached, the door is open, a service answers.
func Reach(ctx context.Context, host string, port int) []Step {
	out := []Step{}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	begin := time.Now()
	add := func(s Step) { s.TookMs = time.Since(begin).Milliseconds(); begin = time.Now(); out = append(out, s) }
	a := host
	if net.ParseIP(host) == nil {
		rc, stop := context.WithTimeout(ctx, 6*time.Second)
		l, err := (&net.Resolver{PreferGo: true}).LookupHost(rc, host)
		stop()
		if err != nil || len(l) == 0 {
			add(Step{Step: "name", Why: "not-found"})
			return out
		}
		a = l[0]
		add(Step{Step: "name", Good: true, Detail: strings.Join(l[:min(len(l), 4)], ", ")})
	}
	d := net.Dialer{Timeout: 4 * time.Second}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(a, strconv.Itoa(port)))
	switch {
	case errors.Is(err, unix.ECONNREFUSED): // somebody is there and said no
		add(Step{Step: "address", Good: true, Detail: a})
		add(Step{Step: "door", Why: "refused"})
		return out
	case errors.Is(err, unix.EHOSTUNREACH), errors.Is(err, unix.ENETUNREACH):
		add(Step{Step: "address", Detail: a, Why: "no-way"})
		return out
	case err != nil:
		add(Step{Step: "address", Detail: a, Why: "no-answer"})
		return out
	}
	add(Step{Step: "address", Good: true, Detail: a})
	add(Step{Step: "door", Good: true, Detail: strconv.Itoa(port)})
	// A database waits or speaks first, a web server waits for a question.
	_ = c.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
	b := make([]byte, 64)
	n, err := c.Read(b)
	c.Close()
	if n > 0 {
		add(Step{Step: "answer", Good: true, Detail: "speaks-first"})
		return out
	}
	if errors.Is(err, io.EOF) {
		add(Step{Step: "answer", Why: "closed"})
		return out
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, strconv.Itoa(port))+"/", nil)
	if err == nil {
		t := &http.Transport{DisableKeepAlives: true}
		var res *http.Response
		rc := &http.Client{Transport: t, Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		if res, err = rc.Do(req); err == nil {
			res.Body.Close()
			add(Step{Step: "answer", Good: true, Detail: "web " + strconv.Itoa(min(res.StatusCode, math.MaxInt16))})
			return out
		}
	}
	// The door is open; a service that speaks another language is no fault.
	add(Step{Step: "answer", Good: true, Detail: "silent"})
	return out
}
