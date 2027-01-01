package fil

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/user"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

const (
	hitsMax      = 2000
	linesMax     = 5   // shown for one file
	countMax     = 999 // counted in one file
	skippedMax   = 200
	searchLine   = 1 << 20 // longer lines are looked at in pieces
	searchLarge  = 1 << 30 // larger files are not read
	binaryLarge  = 64 << 20
	shownBefore  = 60
	shownAround  = 240
	contextWidth = 200
)

// kinds of files, by their ending.
var endings = map[string][]string{
	"picture":  {".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".svg", ".ico", ".bmp", ".tif", ".tiff", ".heic"},
	"document": {".pdf", ".doc", ".docx", ".odt", ".xls", ".xlsx", ".ods", ".ppt", ".pptx", ".odp", ".md", ".txt", ".rtf", ".csv"},
	"code": {".go", ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx", ".py", ".rb", ".php", ".java", ".kt", ".rs", ".c", ".h", ".cc", ".cpp", ".hpp", ".cs", ".swift",
		".sh", ".bash", ".sql", ".html", ".css", ".scss", ".vue", ".svelte", ".json", ".yml", ".yaml", ".toml", ".xml", ".ini", ".conf", ".cfg", ".env", ".lua", ".pl", ".dart"},
	"archive": {".zip", ".tar", ".gz", ".tgz", ".tar.gz", ".zst", ".tar.zst", ".bz2", ".tar.bz2", ".xz", ".tar.xz", ".7z", ".rar", ".jar", ".deb", ".rpm"},
	"media":   {".mp4", ".mov", ".mkv", ".webm", ".avi", ".mp3", ".wav", ".ogg", ".flac", ".m4a"},
	"log":     {".log", ".out", ".err"},
}

// Places that belong to the system. A search that begins above them leaves
// them out, one that begins inside does not.
var systemPlaces = []Name{"/proc", "/sys", "/dev", "/run", "/boot", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/usr", "/snap", "/lost+found", "/tmp/systemd-private",
	"/var/lib/docker", "/var/lib/containerd", "/var/lib/containers", "/var/lib/dpkg", "/var/lib/apt", "/var/lib/rpm", "/var/lib/snapd", "/var/lib/systemd", "/var/cache", "/var/lib/nova",
	"/System", "/Library", "/private/var/db", "/private/var/folders"}

var versionData = []string{".git", ".hg", ".svn", ".bzr", ".jj"}

// hunt is one search.
type hunt struct {
	s    *Service
	in   filapi.SearchIn
	ctx  context.Context
	name func(Name) bool
	text *textFinder // nil: only names
	uid  int64       // -1: everybody

	files atomic.Int64
	jobs  chan job
	out   chan filapi.SearchHit

	mu      sync.Mutex
	skipped []filapi.Skipped
	counts  map[string]int
	disks   map[[2]uint64]bool // entered mounts
}

type job struct {
	f    *os.File
	hit  filapi.SearchHit
	info safefs.Info
}

func checkSearch(in *filapi.SearchIn) error {
	if err := in.Path.CheckPath(); err != nil {
		return err
	}
	switch {
	case len(in.Text) > 1000:
		return fault.Invalid("text", "Search for at most 1,000 characters.")
	case strings.ContainsAny(in.Text, "\n\r\x00"):
		return fault.Invalid("text", "Search for the words of one line.")
	case in.Inside && in.Text == "":
		return fault.Invalid("text", "Write what to look for inside the files.")
	case in.MinSize < 0 || in.MaxSize < 0 || (in.MaxSize > 0 && in.MinSize > in.MaxSize):
		return fault.Invalid("minSize", "The smallest size must be below the largest one.")
	case in.Since != nil && in.Until != nil && in.Since.After(*in.Until):
		return fault.Invalid("since", "The first day must be before the last one.")
	}
	for _, k := range in.Kinds {
		if _, ok := endings[k]; !ok && k != "folder" && k != "file" {
			return fault.Invalid("kinds", "Choose folders, files, pictures, documents, code, archives, media or logs.")
		}
	}
	for _, k := range in.Include {
		if k != "dependencies" && k != "builds" && k != "versions" {
			return fault.Invalid("include", "Choose dependency folders, build results or version data.")
		}
	}
	if in.Text == "" && len(in.Kinds) == 0 && in.MinSize == 0 && in.MaxSize == 0 && in.Since == nil && in.Until == nil && in.Owner == "" {
		return fault.Invalid("text", "Write a name or choose a filter.")
	}
	return nil
}

// uidOf finds an account by its name or number.
func uidOf(name string) (int64, error) {
	if name == "" {
		return -1, nil
	}
	u, err := user.Lookup(name)
	if err != nil {
		u, err = user.LookupId(name)
	}
	if err != nil {
		return 0, fault.Invalid("owner", "There is no account with this name on this server.")
	}
	n, err := strconv.ParseUint(u.Uid, 10, 32)
	return int64(n), err //nolint:gosec // 32 bits
}

func nameFinder(in filapi.SearchIn) func(Name) bool {
	switch {
	case in.Text == "":
		return func(Name) bool { return true }
	case in.Pattern && !in.Inside && strings.ContainsAny(in.Text, "*?"):
		if !in.MatchCase {
			return matcher(in.Text)
		}
		quoted := regexp.QuoteMeta(in.Text)
		re := regexp.MustCompile(`^(?s:` + strings.NewReplacer(`\*`, `.*`, `\?`, `.`).Replace(quoted) + `)$`)
		return func(n Name) bool { return re.MatchString(n.Display()) }
	case in.Pattern && in.Inside:
		return func(Name) bool { return false } // a pattern for lines says nothing about names
	case in.MatchCase:
		return func(n Name) bool { return strings.Contains(n.Display(), in.Text) }
	}
	low := strings.ToLower(in.Text)
	return func(n Name) bool { return strings.Contains(strings.ToLower(n.Display()), low) }
}

// fits looks at everything but the words.
func (h *hunt) fits(n Name, st safefs.Info) bool {
	in := h.in
	if len(in.Kinds) > 0 {
		_, ext := safefs.SplitExt(n)
		ext = strings.ToLower(ext)
		if ext == "" && strings.HasPrefix(string(n), ".env") {
			ext = ".env"
		}
		if !slices.ContainsFunc(in.Kinds, func(k string) bool {
			switch k {
			case "folder":
				return st.Kind == safefs.Folder
			case "file":
				return st.Kind != safefs.Folder
			}
			return st.Kind == safefs.File && slices.Contains(endings[k], ext)
		}) {
			return false
		}
	}
	if (in.MinSize > 0 || in.MaxSize > 0) && (st.Kind != safefs.File || st.Size < in.MinSize || (in.MaxSize > 0 && st.Size > in.MaxSize)) {
		return false
	}
	return (in.Since == nil || !st.Modified.Before(*in.Since)) && (in.Until == nil || !st.Modified.After(*in.Until)) && (h.uid < 0 || int64(st.UID) == h.uid)
}

func (h *hunt) skip(p Name, why string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.counts[why]++; len(h.skipped) < skippedMax {
		h.skipped = append(h.skipped, filapi.Skipped{Path: p, Why: why})
	}
}

// leaveOut says why a folder is not searched, or "".
func (h *hunt) leaveOut(d *safefs.Dir, n, at Name) string {
	if slices.Contains(systemPlaces, at) && !h.in.Path.Within(at) {
		return "system"
	}
	if slices.Contains(versionData, string(n)) {
		if slices.Contains(h.in.Include, "versions") {
			return ""
		}
		return "versions"
	}
	if k := heavy(d, n); k != "" && !slices.Contains(h.in.Include, k) {
		return k
	}
	return ""
}

func (h *hunt) send(x filapi.SearchHit) error {
	select {
	case h.out <- x:
		return nil
	case <-h.ctx.Done():
		return h.ctx.Err()
	}
}

// folder visits everything in d. at is its path.
func (h *hunt) folder(d *safefs.Dir, at Name, depth int) error {
	if depth > 1500 {
		return nil
	}
	type below struct {
		n    Name
		path Name
	}
	var later []below
	err := d.Each(func(e safefs.Entry) error {
		if err := h.ctx.Err(); err != nil {
			return err
		}
		if own(e.Name) {
			return nil
		}
		p := at.Join(e.Name)
		h.files.Add(1)
		inName := h.name(e.Name)
		if e.Kind == safefs.Folder {
			if why := h.leaveOut(d, e.Name, p); why != "" {
				h.skip(p, why)
				return nil
			}
			later = append(later, below{e.Name, p})
		}
		read := h.text != nil && e.Kind == safefs.File
		if !inName && !read {
			return nil
		}
		st, err := d.Lstat(e.Name)
		if err != nil || !h.fits(e.Name, st) {
			return nil //nolint:nilerr // gone in the meantime
		}
		hit := filapi.SearchHit{Path: p, Kind: st.Kind, Size: st.Size, Modified: st.Modified.UTC(), Name: inName}
		if !read || st.Size == 0 {
			if inName {
				return h.send(hit)
			}
			return nil
		}
		if st.Size > searchLarge {
			h.skip(p, "large")
			if inName {
				return h.send(hit)
			}
			return nil
		}
		f, st, err := d.OpenFile(e.Name)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				h.skip(p, "access")
			}
			if inName {
				return h.send(hit)
			}
			return nil
		}
		select {
		case h.jobs <- job{f, hit, st}:
			return nil
		case <-h.ctx.Done():
			f.Close()
			return h.ctx.Err()
		}
	})
	if errors.Is(err, fs.ErrPermission) {
		h.skip(at, "access")
		err = nil
	}
	if err != nil {
		if h.ctx.Err() != nil {
			return h.ctx.Err()
		}
		return nil // a folder that vanished or a broken disk does not end the search
	}
	for _, b := range later {
		if err := h.enter(d, b.n, b.path, depth); err != nil {
			return err
		}
	}
	return nil
}

// enter goes into a folder, and into another disk if that is allowed.
func (h *hunt) enter(d *safefs.Dir, n, at Name, depth int) error {
	sub, err := d.Sub(n, true)
	if errors.Is(err, safefs.ErrOtherDisk) {
		if !h.in.Mounts {
			h.skip(at, "disk")
			return nil
		}
		if sub, err = d.Sub(n, false); err == nil {
			st, err1 := sub.Stat()
			sp, err2 := disks.Of(sub.FD())
			why := ""
			switch {
			case err1 != nil || err2 != nil:
				why = "access"
			case sp.Network():
				why = "network"
			case sp.Total == 0:
				why = "system"
			case h.disks[[2]uint64{st.Dev, st.Ino}]:
				why = "disk" // the same place again
			}
			if why != "" {
				sub.Close()
				h.skip(at, why)
				return nil
			}
			h.disks[[2]uint64{st.Dev, st.Ino}] = true
		}
	}
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			h.skip(at, "access")
		}
		return h.ctx.Err()
	}
	defer sub.Close()
	return h.folder(sub, at, depth+1)
}

// read looks into one file.
func (h *hunt) read(j job, buf *bufio.Reader) error {
	defer j.f.Close()
	hit := j.hit
	head := make([]byte, 4096)
	n, err := io.ReadFull(j.f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		h.skip(hit.Path, "access")
		if hit.Name {
			return h.send(hit)
		}
		return nil
	}
	head = head[:n]
	if _, err := j.f.Seek(0, io.SeekStart); err != nil {
		return nil //nolint:nilerr // not a file that can be searched
	}
	enc, _ := detect(head)
	secret := LooksSecret(hit.Path.Base()) || bytes.Contains(head, []byte("PRIVATE KEY-----"))
	switch {
	case enc == "" && secret:
	case enc == "":
		if j.info.Size <= binaryLarge {
			hit.Binary = h.text.binary(h.ctx, j.f)
		} else {
			h.skip(hit.Path, "large")
		}
	case secret:
		b, _ := io.ReadAll(io.LimitReader(j.f, 1<<20))
		t, _ := decode(b, enc, true, true)
		buf.Reset(strings.NewReader(cover(t)))
		hit.Secret = true
		h.text.lines(h.ctx, buf, &hit)
	case strings.HasPrefix(enc, "utf-16"):
		b, _ := io.ReadAll(io.LimitReader(j.f, 32<<20))
		t, _ := decode(b, enc, true, true)
		buf.Reset(strings.NewReader(t))
		h.text.lines(h.ctx, buf, &hit)
	case enc == "windows-1252":
		buf.Reset(&latin{r: j.f})
		h.text.lines(h.ctx, buf, &hit)
	default:
		buf.Reset(j.f)
		h.text.lines(h.ctx, buf, &hit)
	}
	if hit.Name || hit.Count > 0 || hit.Binary {
		return h.send(hit)
	}
	return h.ctx.Err()
}

// latin reads text in the old western encoding as UTF-8.
type latin struct {
	r    io.Reader
	rest []byte
}

func (l *latin) Read(p []byte) (int, error) {
	if len(l.rest) == 0 {
		b := make([]byte, 32<<10)
		n, err := l.r.Read(b)
		if n == 0 {
			return 0, err
		}
		s, _ := decode(b[:n], "windows-1252", false, true)
		l.rest = []byte(s)
	}
	n := copy(p, l.rest)
	l.rest = l.rest[n:]
	return n, nil
}

// textFinder finds words or a pattern in lines.
type textFinder struct {
	re    *regexp.Regexp // for patterns and for words with letters beyond ASCII
	plain []byte         // in small letters if the case does not matter
	fold  bool
}

func newTextFinder(in filapi.SearchIn) (*textFinder, error) {
	ascii := strings.IndexFunc(in.Text, func(r rune) bool { return r >= utf8.RuneSelf }) < 0
	if !in.Pattern && (ascii || in.MatchCase) {
		t := &textFinder{plain: []byte(in.Text), fold: !in.MatchCase}
		if t.fold {
			t.plain = bytes.ToLower(t.plain)
		}
		return t, nil
	}
	p := in.Text
	if !in.Pattern {
		p = regexp.QuoteMeta(p)
	}
	if !in.MatchCase {
		p = "(?i)" + p
	}
	re, err := regexp.Compile(p)
	if err != nil {
		return nil, fault.Invalid("text", "This pattern is not complete. Check its brackets, or switch patterns off.")
	}
	if re.MatchString("") {
		return nil, fault.Invalid("text", "This pattern fits every line. Make it more exact.")
	}
	return &textFinder{re: re}, nil
}

// find returns the place of the first match. low is room for a copy.
func (t *textFinder) find(b []byte, low *[]byte) (from, to int) {
	if t.re != nil {
		if at := t.re.FindIndex(b); at != nil && at[1] > at[0] {
			return at[0], at[1]
		}
		return -1, -1
	}
	hay := b
	if t.fold {
		if cap(*low) < len(b) {
			*low = make([]byte, len(b)+len(b)/2)
		}
		hay = (*low)[:len(b)]
		for i, c := range b {
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			hay[i] = c
		}
	}
	i := bytes.Index(hay, t.plain)
	if i < 0 {
		return -1, -1
	}
	return i, i + len(t.plain)
}

func (t *textFinder) binary(ctx context.Context, r io.Reader) bool {
	const step = 256 << 10
	buf := make([]byte, step+4096)
	var low []byte
	keep := 0
	for ctx.Err() == nil {
		n, err := io.ReadFull(r, buf[keep:])
		if i, _ := t.find(buf[:keep+n], &low); i >= 0 {
			return true
		}
		if err != nil {
			return false
		}
		keep = copy(buf, buf[len(buf)-4096:]) // a match may lie across two pieces
	}
	return false
}

func (t *textFinder) lines(ctx context.Context, r *bufio.Reader, hit *filapi.SearchHit) {
	var low, long []byte
	var before string
	waiting := false // the last match still needs the line after it
	for no := 1; ; no++ {
		if no%4096 == 0 && ctx.Err() != nil {
			return
		}
		line, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			long = append(long[:0], line...)
			for errors.Is(err, bufio.ErrBufferFull) {
				line, err = r.ReadSlice('\n')
				if len(long) < searchLine {
					long = append(long, line...)
				}
				if ctx.Err() != nil {
					return
				}
			}
			line = long
		}
		if len(line) > 0 {
			if no == 1 {
				line = bytes.TrimPrefix(line, []byte{0xef, 0xbb, 0xbf})
			}
			line = bytes.TrimRight(line, "\r\n")
			if waiting {
				hit.Lines[len(hit.Lines)-1].After = short(line)
				waiting = false
			}
			if from, to := t.find(line, &low); from >= 0 {
				if hit.Count++; len(hit.Lines) < linesMax {
					l := around(line, from, to)
					l.Line, l.Before = no, before
					hit.Lines = append(hit.Lines, l)
					waiting = true
				} else if hit.Count >= countMax {
					return
				}
			}
			if len(hit.Lines) < linesMax {
				before = short(line)
			}
		}
		if err != nil {
			return
		}
	}
}

func units(b []byte) (n int) {
	for _, r := range string(b) {
		n += max(1, utf16.RuneLen(r))
	}
	return n
}

// clean makes a piece of a line fit for a message: whole letters, no control
// characters.
func clean(b []byte) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r < 0x20 || (r >= 0x7f && r < 0xa0) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return '\ufffd'
		}
		return r
	}, strings.ToValidUTF8(string(b), "\ufffd"))
}

func short(b []byte) string {
	if len(b) > contextWidth {
		b = whole(b[:contextWidth])
	}
	return clean(b)
}

func around(line []byte, from, to int) filapi.SearchLine {
	a, z := max(0, from-shownBefore), min(len(line), max(from-shownBefore+shownAround, min(to, from+2*shownAround)))
	for a > 0 && a < from && !utf8.RuneStart(line[a]) {
		a++
	}
	if z < len(line) {
		z = a + len(whole(line[a:z]))
	}
	end := min(to, z)
	l := filapi.SearchLine{Col: units(line[:from]) + 1}
	head := clean(line[a:from])
	if a == 0 {
		head = strings.TrimLeft(head, " ")
	}
	mid := clean(line[from:end])
	l.Text = head + mid + clean(line[end:z])
	l.From = units([]byte(head))
	l.To = l.From + units([]byte(mid))
	return l
}

func readers() int { return min(4, max(1, runtime.GOMAXPROCS(0))) }

// search sends hits as they are found.
func (s *Service) search(c *ops.Call, in filapi.SearchIn, st *rpc.Stream) error {
	if err := checkSearch(&in); err != nil {
		return err
	}
	uid, err := uidOf(in.Owner)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(c)
	h := &hunt{s: s, in: in, ctx: ctx, name: nameFinder(in), uid: uid, out: make(chan filapi.SearchHit, 256), jobs: make(chan job, 16),
		counts: map[string]int{}, disks: map[[2]uint64]bool{}}
	if in.Inside {
		if h.text, err = newTextFinder(in); err != nil {
			cancel()
			return err
		}
	}
	d, err := s.openListed(in.Path)
	if err != nil {
		cancel()
		return err
	}
	if top, err := d.Stat(); err == nil {
		h.disks[[2]uint64{top.Dev, top.Ino}] = true
	}
	var work, walk sync.WaitGroup
	defer func() { cancel(); work.Wait(); d.Close() }()
	// A thread of low priority is not given back but ends with its work.
	low := func(wg *sync.WaitGroup, fn func()) {
		wg.Go(func() {
			done := make(chan struct{})
			go func() {
				defer close(done)
				runtime.LockOSThread()
				gentle()
				fn()
			}()
			<-done
		})
	}
	low(&walk, func() { _ = h.folder(d, in.Path, 0) })
	if h.text != nil {
		for range readers() {
			low(&work, func() {
				buf := bufio.NewReaderSize(nil, 64<<10)
				for j := range h.jobs {
					if ctx.Err() != nil {
						j.f.Close()
						continue
					}
					_ = h.read(j, buf)
				}
			})
		}
	}
	work.Go(func() { walk.Wait(); close(h.jobs) })
	go func() { work.Wait(); close(h.out) }()

	found, more := 0, false
	var batch []filapi.SearchHit
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := st.Send(filapi.SearchMessage{Hits: batch})
		batch = nil
		return err
	}
	// The first hits come at once, the later ones in groups.
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for i := 1; ; {
		select {
		case <-c.Done():
			return c.Err()
		case x, ok := <-h.out:
			if !ok {
				if err := flush(); err != nil {
					return err
				}
				h.mu.Lock()
				defer h.mu.Unlock()
				end := filapi.SearchEnd{SearchState: filapi.SearchState{Files: h.files.Load(), Found: found}, Skipped: h.skipped, Counts: h.counts, More: more}
				if end.Skipped == nil {
					end.Skipped = []filapi.Skipped{}
				}
				return st.Send(filapi.SearchMessage{End: &end})
			}
			if more {
				continue // the rest of what was under way
			}
			if found++; found > hitsMax {
				found, more = hitsMax, true
				cancel()
				continue
			}
			batch = append(batch, x)
			if len(batch) >= 100 {
				if err := flush(); err != nil {
					return err
				}
			}
		case <-tick.C:
			if err := flush(); err != nil {
				return err
			}
			if i++; i%5 == 0 {
				if err := st.Send(filapi.SearchMessage{State: &filapi.SearchState{Files: h.files.Load(), Found: found}}); err != nil {
					return err
				}
			}
		}
	}
}

// quietly does work on a thread of low priority, which ends with it. One
// thread is also the limit: the work uses at most one processor.
func quietly(fn func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		gentle()
		done <- fn()
	}()
	return <-done
}
