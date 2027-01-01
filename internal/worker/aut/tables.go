package aut

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/aut/cron"
)

// Table is one place with repeated jobs.
type Table struct {
	// Kind: own (the table of this account), system (/etc/crontab, files in
	// /etc/cron.d) or folder (scripts of /etc/cron.daily and so on).
	Kind    string       `json:"kind"`
	Path    string       `json:"path"`
	Account string       `json:"account,omitempty"`
	Print   string       `json:"print,omitempty"`
	Entries []cron.Entry `json:"entries"`
	// Trouble says why it could not be read: denied, missing, big.
	Trouble string `json:"trouble,omitempty"`
}

const maxTable = 1 << 20

func (m *Module) crontab(ctx context.Context, input string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, m.Crontab, args...)
	c.Dir, c.Env = "/", []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + m.Home}
	if slices.Contains(args, "-") {
		c.Stdin = strings.NewReader(input)
	}
	var out, bad bytes.Buffer
	c.Stdout, c.Stderr = &out, &bad
	err := c.Run()
	return out.String(), bad.String(), err
}

// own reads the table of the account itself through the program of the
// system, which also knows where it lies.
func (m *Module) own(ctx context.Context) (table string, trouble string, err error) {
	out, said, err := m.crontab(ctx, "", "-l")
	switch {
	case err == nil && len(out) > maxTable:
		return "", "big", nil
	case err == nil:
		return out, "", nil
	case errors.Is(err, fs.ErrNotExist):
		return "", "missing", nil
	case strings.Contains(said, "no crontab for"):
		return "", "", nil
	case strings.Contains(said, "not allowed"):
		return "", "denied", nil
	}
	return "", "", errors.Join(err, errors.New(strings.TrimSpace(said)))
}

var fileRule = regexp.MustCompile(`^[A-Za-z0-9_-]+$`) // cron skips all others, such as copies of editors

func readFile(p string) (string, string) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrPermission) {
		return "", "denied"
	}
	if err != nil {
		return "", "missing"
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return "", "missing"
	}
	b, err := io.ReadAll(io.LimitReader(f, maxTable+1))
	if err != nil {
		return "", "missing"
	}
	if len(b) > maxTable {
		return "", "big"
	}
	return string(b), ""
}

// usual times of the folders, if the table of the system does not say them.
var folders = []struct{ name, when string }{{"hourly", "17 * * * *"}, {"daily", "25 6 * * *"}, {"weekly", "47 6 * * 7"}, {"monthly", "52 6 1 * *"}}

// Tables reads all places that this account may read.
func (m *Module) Tables(ctx context.Context) ([]Table, error) {
	me := ""
	if u, err := user.Current(); err == nil {
		me = u.Username
	}
	out := []Table{}
	text, trouble, err := m.own(ctx)
	if err != nil {
		return nil, err
	}
	out = append(out, Table{Kind: "own", Path: "crontab", Account: me, Print: cron.Print(text), Entries: cron.Parse(text, false), Trouble: trouble})
	files := []string{filepath.Join(m.Etc, "crontab")}
	l, err := os.ReadDir(filepath.Join(m.Etc, "cron.d"))
	if errors.Is(err, fs.ErrPermission) {
		out = append(out, Table{Kind: "system", Path: filepath.Join(m.Etc, "cron.d"), Entries: []cron.Entry{}, Trouble: "denied"})
	}
	for _, e := range l {
		if fileRule.MatchString(e.Name()) && len(files) < 200 {
			files = append(files, filepath.Join(m.Etc, "cron.d", e.Name()))
		}
	}
	times := map[string]string{}
	for _, p := range files {
		text, trouble := readFile(p)
		if trouble == "missing" {
			continue
		}
		t := Table{Kind: "system", Path: p, Entries: cron.Parse(text, true), Trouble: trouble}
		for _, e := range t.Entries {
			for _, f := range folders {
				if strings.Contains(e.Command, "/etc/cron."+f.name) {
					times[f.name] = e.When
				}
			}
		}
		// The lines that start the folders stand for the scripts in them.
		t.Entries = slices.DeleteFunc(t.Entries, func(e cron.Entry) bool {
			return strings.Contains(e.Command, "/etc/cron.") && strings.Contains(e.Command, "run-parts")
		})
		out = append(out, t)
	}
	for _, f := range folders {
		p := filepath.Join(m.Etc, "cron."+f.name)
		t := Table{Kind: "folder", Path: p, Account: "root", Entries: []cron.Entry{}}
		l, err := os.ReadDir(p)
		if errors.Is(err, fs.ErrPermission) {
			t.Trouble = "denied"
		}
		when := times[f.name]
		if when == "" {
			when = f.when
		}
		for _, e := range l {
			i, err := os.Stat(filepath.Join(p, e.Name()))
			if err != nil || !fileRule.MatchString(e.Name()) || !i.Mode().IsRegular() || i.Mode()&0o111 == 0 {
				continue
			}
			t.Entries = append(t.Entries, cron.Entry{Text: filepath.Join(p, e.Name()), When: when, Account: "root", Command: filepath.Join(p, e.Name())})
		}
		if len(t.Entries) > 0 || t.Trouble != "" {
			out = append(out, t)
		}
	}
	return out, nil
}

type TakeIn struct {
	Print    string `json:"print"`
	Line     int    `json:"line"`
	Text     string `json:"text"`
	Schedule string `json:"schedule"`
}

type GiveIn struct {
	Schedule string `json:"schedule"`
	Text     string `json:"text"`
}

type GiveOut struct {
	// Appended: the remark was gone, so the line stands at the end now.
	Appended bool `json:"appended"`
}

func changed() error {
	return fault.New(409, "AUT-TABLE-CHANGED", "The table was changed in the meantime.", "Look at the list again. Nothing was changed.")
}

// replace writes the whole table. The former one is kept as a file beside the
// state of NOVA, and it returns if the system did not take the new one.
func (m *Module) replace(ctx context.Context, old, now string) error {
	if old == now {
		return nil
	}
	dir := filepath.Join(m.Copies, "crontab")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, time.Now().UTC().Format("20060102-150405.000")), []byte(old), 0o600); err != nil {
		return err
	}
	if l, err := os.ReadDir(dir); err == nil { // names are times, so they are in order
		for _, e := range l[:max(0, len(l)-50)] {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	// From here on it is finished, whoever leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_, said, err := m.crontab(ctx, now, "-")
	got, trouble, readErr := m.own(ctx)
	if err == nil && readErr == nil && trouble == "" && got == now {
		return nil
	}
	if readErr == nil && trouble == "" && got == old {
		return fault.New(409, "AUT-TABLE-REFUSED", "The system did not accept the changed table.", "Nothing was changed.").WithDetail(strings.TrimSpace(said))
	}
	_, _, back := m.crontab(ctx, old, "-")
	if now, _, err := m.own(ctx); back == nil && err == nil && now == old {
		return fault.New(409, "AUT-TABLE-REFUSED", "The system did not store the changed table as it was written.", "The former table is back.").WithDetail(strings.TrimSpace(said))
	}
	return fault.New(500, "AUT-TABLE-BROKEN", "The table could not be written, and the former one could not be restored.", "The former table lies in the folder "+dir+".").WithDetail(strings.TrimSpace(said))
}

// lock lets only one change of the table happen at a time.
func (m *Module) lock() (func(), error) {
	if err := os.MkdirAll(m.Copies, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(m.Copies, "crontab.lock"), os.O_CREATE|os.O_RDWR|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func (m *Module) table(ctx context.Context) (string, error) {
	old, trouble, err := m.own(ctx)
	if err == nil && trouble != "" {
		err = fault.New(409, "AUT-TABLE-CLOSED", "Your account may not use the table of repeated jobs of this server.", "Ask an administrator.").With("trouble", trouble)
	}
	return old, err
}

// Take turns one line of the account's own table into a remark.
func (m *Module) Take(ctx context.Context, in TakeIn) error {
	unlock, err := m.lock()
	if err != nil {
		return err
	}
	defer unlock()
	old, err := m.table(ctx)
	if err != nil {
		return err
	}
	now, err := cron.Take(old, in.Print, in.Line, in.Text, in.Schedule, time.Now().UTC().Format("2006-01-02"))
	if errors.Is(err, cron.ErrChanged) {
		return changed()
	}
	if err != nil {
		return err
	}
	return m.replace(ctx, old, now)
}

// Give puts a line back.
func (m *Module) Give(ctx context.Context, in GiveIn) (GiveOut, error) {
	if !runRule.MatchString("aut-"+in.Schedule+"-x") || strings.ContainsAny(in.Text, "\n\x00") || strings.TrimSpace(in.Text) == "" {
		return GiveOut{}, fault.Invalid("text", "This line cannot be given back.")
	}
	unlock, err := m.lock()
	if err != nil {
		return GiveOut{}, err
	}
	defer unlock()
	old, err := m.table(ctx)
	if err != nil {
		return GiveOut{}, err
	}
	now, appended := cron.Give(old, in.Schedule, in.Text)
	return GiveOut{appended}, m.replace(ctx, old, now)
}
