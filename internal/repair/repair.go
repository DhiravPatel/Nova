// Package repair compares an installation with its install record and puts
// back what is missing or changed (INS-15). It touches nothing that the
// record does not name, and every file it places must have the checksum from
// the record, wherever the package came from.
package repair

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/updater"
)

// Kinds of findings.
const (
	File     = "file"
	Rights   = "rights" // owner or mode of a file or folder
	Folder   = "folder"
	Account  = "account"
	Unit     = "unit"
	Key      = "key"
	Override = "override" // a person's own addition to a unit; only told
)

// Finding is one difference between the record and the server.
type Finding struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Problem string `json:"problem"` // missing, damaged, edited, rights, off, masked, added
	// Choice: a person decides whether this is put back (INS-15-E2).
	Choice bool `json:"choice,omitempty"`
}

// Report is the result of a check. It changes nothing.
type Report struct {
	Version  string    `json:"version"`
	At       time.Time `json:"at"`
	Files    int       `json:"files"` // that were compared
	Findings []Finding `json:"findings"`
	Disk     string    `json:"disk,omitempty"` // why nothing should be written now
	Kept     []string  `json:"kept"`           // folders with replaced files
}

// Wrong are the findings that a repair can put right.
func (r Report) Wrong() (out []Finding) {
	for _, f := range r.Findings {
		if f.Kind != Override {
			out = append(out, f)
		}
	}
	return out
}

// system is what the server's own tools do. Tests replace it.
type system interface {
	Account(name string) bool
	Enabled(ctx context.Context, unit string) string
	Disk(paths ...string) string // "" or what the disk reports
	Unpack(ctx context.Context, pkg string, want []string, dir string) (map[string]string, error)
	Fetch(ctx context.Context) error // stores the package of this version
	MakeAccounts(ctx context.Context) error
	MakeFolders() error
	GiveBack() error
	Units(ctx context.Context, unmask, enable []string) error
	Restart(ctx context.Context, units []string) error // nil: everything
	Healthy(ctx context.Context) error
}

// Server is the installation that is looked at.
type Server struct {
	Dirs    paths.Dirs
	Version string
	sys     system
	root    string // before every path; "" outside of tests
	uid     int    // owner of the files
	coreUID func() (int, bool)
	now     func() time.Time
	wait    time.Duration
}

// New looks at this server.
func New(d paths.Dirs, version string) *Server {
	return &Server{Dirs: d, Version: version, sys: newSystem(d, version), coreUID: coreUID, now: time.Now, wait: 2 * time.Second}
}

func (s *Server) path(p string) string { return s.root + p }

// Dir holds replaced files for seven days and the report of the last repair.
func Dir(d paths.Dirs) string { return filepath.Join(d.State, "repair") }

const (
	keepFor  = 7 * 24 * time.Hour
	stamp    = "20060102T150405Z"
	manifest = "manifest.json"
)

// expected are the files with their checksums, from the record alone.
func expected(rec *install.Record) []install.File {
	out := []install.File{}
	for _, it := range rec.Items {
		if it.Kind == "file" && !it.Gone && it.SHA256 != "" && filepath.IsAbs(it.Name) && filepath.Clean(it.Name) == it.Name {
			out = append(out, install.File{Path: it.Name, SHA256: it.SHA256})
		}
	}
	return out
}

func (s *Server) record() (*install.Record, error) {
	rec, err := install.LoadRecord(s.Dirs)
	if err == nil && rec == nil {
		err = errors.New("it is missing")
	}
	if err == nil && len(expected(rec)) == 0 {
		err = errors.New("it names no files")
	}
	if err != nil {
		return nil, fault.New(409, "INS-NO-RECORD", "The install record cannot be read.", "Install the same version of the package again; your settings stay.").WithDetail(err.Error())
	}
	return rec, nil
}

// mode of a file in the package: programs may be started, nothing else.
func mode(path string) os.FileMode {
	if strings.HasPrefix(path, "/usr/bin/") {
		return 0o755
	}
	return 0o644
}

func (s *Server) owned(i fs.FileInfo, uid int) bool {
	st, ok := i.Sys().(*syscall.Stat_t)
	return !ok || int(st.Uid) == uid
}

const all = os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky

// file compares one file. bad is an error of the disk while reading.
func (s *Server) file(f install.File) (out *Finding, bad error) {
	p := s.path(f.Path)
	i, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return &Finding{Kind: File, Name: f.Path, Problem: "missing"}, nil
	}
	if err != nil {
		return nil, err
	}
	if !i.Mode().IsRegular() {
		return &Finding{Kind: File, Name: f.Path, Problem: "damaged"}, nil
	}
	h, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	sum := sha256.New()
	head := make([]byte, 64<<10)
	n, err := io.ReadFull(h, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	sum.Write(head[:n])
	if _, err := io.Copy(sum, h); err != nil {
		return nil, err
	}
	if hex.EncodeToString(sum.Sum(nil)) != f.SHA256 {
		// A text that still reads as one was changed by somebody. Zeros, half
		// a file and a changed program are damage.
		if mode(f.Path) == 0o644 && text(head[:n]) {
			return &Finding{Kind: File, Name: f.Path, Problem: "edited", Choice: true}, nil
		}
		return &Finding{Kind: File, Name: f.Path, Problem: "damaged"}, nil
	}
	if i.Mode()&all != mode(f.Path) || !s.owned(i, s.uid) {
		return &Finding{Kind: Rights, Name: f.Path, Problem: "rights"}, nil
	}
	return nil, nil
}

func text(b []byte) bool {
	return len(bytes.TrimSpace(b)) > 0 && utf8.Valid(b) && bytes.HasSuffix(b, []byte("\n")) && !bytes.ContainsFunc(b, func(r rune) bool { return r < ' ' && r != '\n' && r != '\t' && r != '\r' })
}

// Check compares everything and changes nothing.
func (s *Server) Check(ctx context.Context) (Report, error) {
	r := Report{Version: s.Version, At: s.now().UTC(), Findings: []Finding{}, Kept: s.kept()}
	rec, err := s.record()
	if err != nil {
		return r, err
	}
	add := func(kind, name, problem string, choice bool) {
		r.Findings = append(r.Findings, Finding{Kind: kind, Name: name, Problem: problem, Choice: choice})
	}
	if r.Version == "" {
		r.Version = rec.Version
	}
	for _, f := range expected(rec) {
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
		r.Files++
		x, err := s.file(f)
		if errors.Is(err, syscall.EIO) {
			r.Disk = f.Path + " cannot be read"
			add(File, f.Path, "damaged", false)
			continue
		}
		if err != nil {
			return r, err
		}
		if x != nil {
			r.Findings = append(r.Findings, *x)
		}
	}
	if m, err := install.LoadManifest(s.Dirs); err != nil || !fitsRecord(m, rec) {
		add(File, filepath.Join(s.Dirs.Lib, manifest), "damaged", false)
	}
	for _, it := range rec.Items {
		if it.Gone {
			continue
		}
		switch it.Kind {
		case "account":
			if !s.sys.Account(it.Name) {
				add(Account, it.Name, "missing", false)
			}
		case "unit":
			switch state := s.sys.Enabled(ctx, it.Name); state {
			case "disabled", "not-found":
				add(Unit, it.Name, "off", false)
			case "masked", "masked-runtime":
				add(Unit, it.Name, "masked", true)
			}
		}
	}
	s.folders(add)
	for _, f := range expected(rec) {
		if !strings.HasPrefix(f.Path, "/usr/lib/systemd/system/") {
			continue
		}
		n := filepath.Base(f.Path)
		if l, _ := filepath.Glob(s.path("/etc/systemd/system/" + n + ".d/*.conf")); len(l) > 0 {
			add(Override, "/etc/systemd/system/"+n+".d", "added", false)
		}
		if i, err := os.Lstat(s.path("/etc/systemd/system/" + n)); err == nil && i.Mode().IsRegular() {
			add(Override, "/etc/systemd/system/"+n, "added", false)
		}
	}
	if d := s.sys.Disk(s.path("/usr"), s.Dirs.State); d != "" {
		r.Disk = d
	}
	return r, nil
}

func fitsRecord(m install.Manifest, rec *install.Record) bool {
	want := expected(rec)
	if len(m.Files) != len(want) {
		return false
	}
	for _, f := range want {
		if !slices.Contains(m.Files, f) {
			return false
		}
	}
	return true
}

func (s *Server) folders(add func(kind, name, problem string, choice bool)) {
	core, known := s.coreUID()
	for _, f := range []struct {
		path string
		mode os.FileMode
		uid  int
	}{{s.Dirs.Config, 0o755, s.uid}, {s.Dirs.State, 0o755, s.uid}, {s.Dirs.Core(), 0o700, core}, {filepath.Dir(s.Dirs.TicketKey()), 0o700, core}} {
		i, err := os.Lstat(f.path)
		switch {
		case err != nil || !i.IsDir():
			add(Folder, f.path, "missing", false)
			continue
		case i.Mode()&all != f.mode || (known || f.uid == s.uid) && !s.owned(i, f.uid):
			add(Rights, f.path, "rights", false)
			continue
		}
		if f.uid != core || !known || core == s.uid {
			continue
		}
		wrong := ""
		_ = filepath.WalkDir(f.path, func(p string, e fs.DirEntry, err error) error {
			if err != nil || wrong != "" {
				return fs.SkipAll
			}
			if i, err := e.Info(); err == nil && !s.owned(i, core) {
				wrong = p
			}
			return nil
		})
		if wrong != "" {
			add(Rights, wrong, "rights", false)
		}
	}
	for _, k := range []string{s.Dirs.MasterKey(), s.Dirs.TicketKey(), s.Dirs.TicketPublic()} {
		if i, err := os.Lstat(k); err != nil || i.Size() == 0 {
			add(Key, k, "missing", false)
		}
	}
}

// Options of a repair.
type Options struct {
	Put  []string  // findings with a choice that are put back
	From string    // a package file, such as from an offline bundle
	Say  io.Writer // progress
}

// Done is what a repair did. Core reads it once for the audit log and the
// event install.repaired.
type Done struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`
	Version  string    `json:"version"`
	Found    []Finding `json:"found"`
	PutBack  []Finding `json:"putBack"`
	Left     []Finding `json:"left"` // for a person to decide, or beyond a repair
	Kept     string    `json:"kept,omitempty"`
	Restart  []string  `json:"restarted"`
	Records  string    `json:"records,omitempty"` // the copy that replaced damaged records
	Problems string    `json:"problem,omitempty"`
}

// Last is the report of the last repair.
func Last(d paths.Dirs) (Done, error) {
	var x Done
	b, err := os.ReadFile(filepath.Join(Dir(d), "last.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return x, nil
	}
	if err != nil {
		return x, err
	}
	return x, json.Unmarshal(b, &x)
}

// Note stores a report.
func Note(d paths.Dirs, x Done) error {
	if err := os.MkdirAll(Dir(d), 0o755); err != nil {
		return err
	}
	return install.WriteJSON(filepath.Join(Dir(d), "last.json"), x, 0o644)
}

// Settle waits until no update is running (decided in advance by INS-15).
func (s *Server) Settle(ctx context.Context, say io.Writer) error {
	for told := false; ; told = true {
		st, err := updater.LoadState(s.Dirs)
		if err != nil || st.Over() {
			return nil //nolint:nilerr // a damaged note of the Updater must not prevent a repair
		}
		if !told {
			fmt.Fprintln(say, "NOVA is being updated right now. The repair begins when that is finished.")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.wait):
		}
	}
}

// Files puts back what differs. Without a difference it changes nothing and
// restarts nothing.
func (s *Server) Files(ctx context.Context, o Options) (Done, error) {
	if o.Say == nil {
		o.Say = io.Discard
	}
	if err := s.Settle(ctx, o.Say); err != nil {
		return Done{}, err
	}
	r, err := s.Check(ctx)
	if err != nil {
		return Done{}, err
	}
	d := Done{ID: r.At.Format(stamp), At: r.At, Version: s.Version, Found: r.Findings, PutBack: []Finding{}, Left: []Finding{}, Restart: []string{}}
	if r.Disk != "" {
		return d, fault.Spec("INS-15-E3").WithDetail(r.Disk)
	}
	for _, p := range o.Put {
		if !slices.ContainsFunc(r.Findings, func(f Finding) bool { return f.Choice && f.Name == p }) {
			return d, fault.Invalid("put", p+" is not a file that was edited.")
		}
	}
	todo := []Finding{}
	for _, f := range r.Wrong() {
		if f.Choice && !slices.Contains(o.Put, f.Name) || f.Kind == Key {
			d.Left = append(d.Left, f)
			continue
		}
		todo = append(todo, f)
	}
	if len(todo) == 0 {
		return d, nil
	}
	rec, err := s.record()
	if err != nil {
		return d, err
	}
	// Everything that can fail happens before the first change.
	dir := filepath.Join(Dir(s.Dirs), d.ID)
	fresh, err := s.sources(ctx, rec, todo, dir, o.From)
	if err != nil {
		return d, err
	}
	defer os.RemoveAll(filepath.Join(dir, "new"))
	d.Kept = filepath.Join(dir, "replaced")
	s.forget()
	err = s.put(ctx, todo, fresh, rec, &d, o.Say)
	if err != nil {
		d.Problems = err.Error()
	}
	if _, e := os.Stat(d.Kept); e != nil {
		d.Kept = ""
		_ = os.RemoveAll(dir)
	}
	return d, errors.Join(err, Note(s.Dirs, d))
}

func (s *Server) put(ctx context.Context, todo []Finding, fresh map[string]string, rec *install.Record, d *Done, say io.Writer) error {
	ctx = context.WithoutCancel(ctx) // a closed SSH session must not end it halfway
	done := func(l ...Finding) {
		for _, f := range l {
			d.PutBack = append(d.PutBack, f)
			fmt.Fprintln(say, "  put back: "+f.Name)
		}
	}
	files := expected(rec)
	var accounts, folders, off []Finding
	var unmask, enable []string
	for _, f := range todo {
		own := slices.ContainsFunc(files, func(x install.File) bool { return x.Path == f.Name })
		switch {
		case f.Kind == File:
			if err := s.replace(f.Name, fresh[f.Name], d.Kept); err != nil {
				return fmt.Errorf("%s: %w", f.Name, err)
			}
			done(f)
		case f.Kind == Rights && own:
			if err := s.rights(f.Name); err != nil {
				return err
			}
			done(f)
		case f.Kind == Account:
			accounts = append(accounts, f)
		case f.Kind == Unit:
			if f.Problem == "masked" {
				unmask = append(unmask, f.Name)
			}
			off, enable = append(off, f), append(enable, f.Name)
		default:
			folders = append(folders, f)
		}
	}
	// Accounts first, because folders belong to them.
	if len(accounts) > 0 {
		if err := s.sys.MakeAccounts(ctx); err != nil {
			return err
		}
		done(accounts...)
	}
	if len(accounts)+len(folders) > 0 {
		if _, err := os.Lstat(s.Dirs.MasterKey()); err == nil { // a new key would make stored secrets unreadable
			if err := s.sys.MakeFolders(); err != nil {
				return err
			}
		}
		if err := s.sys.GiveBack(); err != nil {
			return err
		}
		done(folders...)
	}
	units, every := concerned(todo)
	if len(units)+len(enable) > 0 {
		if err := s.sys.Units(ctx, unmask, enable); err != nil {
			return err
		}
		done(off...)
	}
	units = append(units, enable...)
	slices.Sort(units)
	units = slices.Compact(units)
	switch {
	case every || len(accounts)+len(folders) > 0:
		units, d.Restart = nil, []string{"all"}
	case len(units) == 0:
		return nil // nothing that runs was changed
	default:
		d.Restart = units
	}
	if err := s.sys.Restart(ctx, units); err != nil {
		return err
	}
	if err := s.sys.Healthy(ctx); err != nil {
		return fmt.Errorf("the files are in place, but NOVA does not work: %w", err)
	}
	return nil
}

// concerned tells which units use the changed files.
func concerned(todo []Finding) (units []string, every bool) {
	for _, f := range todo {
		if f.Kind != File && f.Kind != Rights {
			continue
		}
		switch {
		case strings.HasPrefix(f.Name, "/usr/bin/nova"):
			every = every || f.Name == install.Program
		case strings.HasPrefix(f.Name, "/usr/lib/systemd/system/") && !strings.Contains(f.Name, "@") && f.Problem != "rights":
			units = append(units, filepath.Base(f.Name))
		}
	}
	return units, every
}

// sources takes the missing files out of a package and compares each with the
// record.
func (s *Server) sources(ctx context.Context, rec *install.Record, todo []Finding, dir, from string) (map[string]string, error) {
	sums := map[string]string{}
	for _, f := range expected(rec) {
		sums[f.Path] = f.SHA256
	}
	want := []string{}
	for _, f := range todo {
		if f.Kind == File {
			want = append(want, f.Name)
		}
	}
	if len(want) == 0 {
		return nil, nil
	}
	if err := errors.Join(os.MkdirAll(Dir(s.Dirs), 0o755), os.MkdirAll(dir, 0o700)); err != nil {
		return nil, err
	}
	var errs []error
	try := func(pkg string) map[string]string {
		tmp := filepath.Join(dir, "new")
		if err := errors.Join(os.RemoveAll(tmp), os.Mkdir(tmp, 0o700)); err != nil {
			errs = append(errs, err)
			return nil
		}
		got, err := s.sys.Unpack(ctx, pkg, want, tmp)
		for _, w := range want {
			if err != nil {
				break
			}
			if got[w] == "" {
				err = fmt.Errorf("%s is not in it", w)
			} else if sums[w] == "" { // the manifest itself
				var m install.Manifest
				b, e := os.ReadFile(got[w])
				if e != nil || json.Unmarshal(b, &m) != nil || !fitsRecord(m, rec) {
					err = fmt.Errorf("%s in it does not fit the install record", w)
				}
			} else if sum, e := checksum(got[w]); e != nil || sum != sums[w] {
				err = errors.Join(e, fmt.Errorf("%s in it differs from the install record", w))
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", filepath.Base(pkg), err))
			return nil
		}
		return got
	}
	if from != "" {
		if got := try(from); got != nil {
			return got, nil
		}
	} else {
		stored := func() map[string]string {
			for _, f := range []string{"deb", "rpm"} {
				p := updater.PackageFile(s.Dirs, s.Version, f)
				if _, err := os.Stat(p); err == nil {
					if got := try(p); got != nil {
						return got
					}
				}
			}
			return nil
		}
		if got := stored(); got != nil {
			return got, nil
		}
		if err := s.sys.Fetch(ctx); err != nil {
			errs = append(errs, err)
		} else if got := stored(); got != nil {
			return got, nil
		}
	}
	_ = os.RemoveAll(dir)
	return nil, fault.New(409, "INS-NO-PACKAGE", "No genuine package of version "+s.Version+" is at hand, so nothing was changed.",
		"Copy the package of this version to the server and run: sudo nova repair --files --from FILE").WithDetail(errors.Join(errs...).Error())
}

func checksum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), err
}

// replace keeps the present file and puts the genuine one in its place in one
// step, so that a power cut leaves one or the other.
func (s *Server) replace(name, fresh, kept string) error {
	p := s.path(name)
	if i, err := os.Lstat(p); err == nil {
		to := filepath.Join(kept, name)
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if i.Mode().IsRegular() {
			// What cannot be read completely is lost anyway.
			if err := install.CopyFile(p, to, 0o600); err != nil && !errors.Is(err, syscall.EIO) {
				return err
			}
		} else if err := os.Rename(p, to); err != nil {
			return fmt.Errorf("something that is no file is in the way: %w", err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // folders of programs are readable by all
		return err
	}
	tmp := filepath.Join(filepath.Dir(p), ".nova-repair-"+filepath.Base(p))
	_ = os.Remove(tmp)
	defer os.Remove(tmp)
	if err := install.CopyFile(fresh, tmp, mode(name)); err != nil {
		return err
	}
	if err := os.Lchown(tmp, s.uid, -1); err != nil {
		return err
	}
	return errors.Join(os.Rename(tmp, p), install.SyncDir(filepath.Dir(p)))
}

func (s *Server) rights(name string) error {
	f, err := os.OpenFile(s.path(name), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	group := -1
	if s.uid == 0 {
		group = 0
	}
	// The owner first: changing it takes away special rights.
	return errors.Join(f.Chown(s.uid, group), f.Chmod(mode(name)), f.Close())
}

func (s *Server) kept() []string {
	out := []string{}
	l, _ := os.ReadDir(Dir(s.Dirs))
	for _, e := range l {
		if _, err := time.Parse(stamp, e.Name()); err == nil && e.IsDir() {
			out = append(out, filepath.Join(Dir(s.Dirs), e.Name(), "replaced"))
		}
	}
	return out
}

// forget removes replaced files after seven days. The clean-up of the system
// does the same (tmpfiles.conf).
func (s *Server) forget() {
	l, _ := os.ReadDir(Dir(s.Dirs))
	for _, e := range l {
		if t, err := time.Parse(stamp, e.Name()); err == nil && s.now().Sub(t) > keepFor {
			_ = os.RemoveAll(filepath.Join(Dir(s.Dirs), e.Name()))
		}
	}
}
