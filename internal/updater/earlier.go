package updater

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/paths"
)

// What a task does, and which records a way back uses (UPD-07).
const (
	DoInstall  = "install"
	DoBack     = "back"
	DoLook     = "look" // tries the way back with copies and changes nothing
	Translated = "translated"
	OfThen     = "of-then"

	// OwnPackage asks for the package of the running version (INS-15).
	OwnPackage = "package"

	keepVersions = 3
	maxWhy       = 300
)

// Check refuses everything that no task can be.
func (t Task) Check() error {
	switch {
	case t.Do != DoInstall && t.Do != DoBack && t.Do != DoLook:
		return fault.Invalid("do", "Choose install, back or look.")
	case !ValidVersion(t.Version):
		return fault.Invalid("version", "This is not a version of NOVA.")
	case t.Do != DoLook && (t.WatchMin < 2 || t.WatchMin > 60):
		return fault.Invalid("watchMinutes", "Enter 2 to 60 minutes.")
	case t.Records != "" && (t.Do != DoBack || t.Records != Translated && t.Records != OfThen):
		return fault.Invalid("records", "Choose translated or of-then.")
	case t.Tunnel && t.Do != DoBack:
		return fault.Invalid("tunnel", "Only a way back is limited to the tunnel.")
	case len([]rune(t.Why)) > maxWhy || t.Why != "" && t.Do != DoBack:
		return fault.Invalid("why", "Enter at most 300 characters.")
	}
	return nil
}

// All are the stored versions, newest first.
func (s Status) All() []Previous {
	out := []Previous{}
	if s.Previous != nil {
		out = append(out, *s.Previous)
	}
	return append(out, s.Earlier...)
}

// Stored finds a version that can still be gone back to, or nil.
func (s Status) Stored(now time.Time, version string) *Previous {
	for _, p := range s.All() {
		if p.Version == version && now.Before(p.Until) {
			return &p
		}
	}
	return nil
}

// remember puts a version in front and forgets what is too old or too many.
// The version that runs now is not one to go back to.
func (s *Status) remember(p Previous, running string, now time.Time) {
	l := slices.DeleteFunc(s.All(), func(x Previous) bool {
		return x.Version == p.Version || x.Version == running || !now.Before(x.Until)
	})
	s.Previous, s.Earlier = &p, l[:min(len(l), keepVersions-1)]
}

// Counts says what records hold, without any content.
type Counts struct {
	LastAt   string         `json:"lastAt,omitempty"` // the newest entry of the audit log
	People   int            `json:"people"`
	Projects int            `json:"projects"`
	Entries  int            `json:"entries"`
	Steps    map[string]int `json:"steps"` // form of the records, by module
}

// CountRecords reads a copy. Tables that do not exist yet count as empty.
func CountRecords(ctx context.Context, db *sql.DB) (c Counts, err error) {
	c.Steps = map[string]int{}
	rows, err := db.QueryContext(ctx, `SELECT module, count(*) FROM migrations GROUP BY module`)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var m string
		var n int
		if err := rows.Scan(&m, &n); err != nil {
			return c, err
		}
		c.Steps[m] = n
	}
	if err := rows.Err(); err != nil {
		return c, err
	}
	var last sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT max(at), count(*) FROM audit`).Scan(&last, &c.Entries); err != nil {
		return c, err
	}
	c.LastAt = last.String
	for q, to := range map[string]*int{
		`SELECT count(*) FROM iam_identity WHERE state IN ('active','suspended')`: &c.People,
		`SELECT count(*) FROM prj_projects`:                                       &c.Projects,
	} {
		if db.QueryRowContext(ctx, q).Scan(to) != nil {
			*to = 0
		}
	}
	return c, nil
}

// Loss is what the records of that time do not have.
type Loss struct {
	Since    time.Time `json:"since"`
	Days     int       `json:"days"`
	People   int       `json:"people"`
	Projects int       `json:"projects"`
	Entries  int       `json:"entries"` // of the audit log
}

func loss(then, now Counts, at, today time.Time) *Loss {
	return &Loss{Since: at, Days: max(0, int(today.Sub(at).Hours()/24)), People: max(0, now.People-then.People),
		Projects: max(0, now.Projects-then.Projects), Entries: max(0, now.Entries-then.Entries)}
}

// unknown lists the modules whose records the version of that time does not
// know in their present form.
func unknown(then, now Counts) []string {
	out := []string{}
	for m, n := range now.Steps {
		if n > then.Steps[m] {
			out = append(out, m)
		}
	}
	slices.Sort(out)
	return out
}

// Look is the answer to the question what a way back would cost. Nothing is
// changed by it.
type Look struct {
	Version    string    `json:"version"`
	From       string    `json:"from"`
	At         time.Time `json:"at"`
	Error      string    `json:"error,omitempty"`
	Translated bool      `json:"translated"` // the earlier version reads the present records
	Reason     string    `json:"reason,omitempty"`
	Unknown    []string  `json:"unknown"` // modules that the earlier version knows less about
	Lost       *Loss     `json:"lost,omitempty"`
}

func LoadLook(d paths.Dirs) (Look, error) { return load[Look](file(d, "look.json")) }

func (x *exchange) look(ctx context.Context, version string) error {
	if s, err := LoadState(x.d); err != nil || !s.Over() {
		return errors.Join(err, errors.New("NOVA is being updated right now"))
	}
	l := Look{Version: version, From: x.own, Unknown: []string{}}
	err := func() error {
		defer x.tidy()
		x.st = State{From: x.own, To: version, Back: true}
		st, err := LoadStatus(x.d)
		if err != nil {
			return err
		}
		p := st.Stored(time.Now(), version)
		if p == nil {
			return errors.New("this version is not stored any more")
		}
		if n, err := x.m.Free(); err != nil || n < needSpace {
			return errors.Join(err, errors.New("200 MB of free disk space are needed"))
		}
		if err := genuine(x.d, st, version, x.m.Format(), p.File); err != nil {
			return err
		}
		x.tidy()
		if err := x.m.CopyLive(ctx, file(x.d, "trial")); err != nil {
			return fmt.Errorf("copying the records: %w", err)
		}
		now, err := x.m.Count(ctx, file(x.d, "trial/core"))
		if err != nil {
			return err
		}
		then, err := x.m.Count(ctx, p.Records)
		if err != nil {
			return fmt.Errorf("the records of that time: %w", err)
		}
		l.Lost, l.Unknown = loss(then, now, p.age(), time.Now()), unknown(then, now)
		if err := x.m.Extract(ctx, p.File, file(x.d, "next/nova")); err != nil {
			return err
		}
		if err := x.m.Trial(ctx, file(x.d, "next/nova"), file(x.d, "trial")); err != nil {
			l.Reason = err.Error()
		} else {
			l.Translated = true
		}
		return ctx.Err()
	}()
	if err != nil {
		l.Error = err.Error()
	}
	l.At = time.Now().UTC()
	return errors.Join(err, install.WriteJSON(file(x.d, "look.json"), l, 0o644))
}

// age of the stored records. Older entries do not name it.
func (p Previous) age() time.Time {
	if !p.At.IsZero() {
		return p.At
	}
	return p.Until.Add(-goBackFor)
}

// compare counts what the records of that time do not have.
func (x *exchange) compare(ctx context.Context, records string) (*Loss, error) {
	now, err := x.m.Count(ctx, file(x.d, "trial/core"))
	if err != nil {
		return nil, err
	}
	then, err := x.m.Count(ctx, records)
	if err != nil {
		return nil, err
	}
	at := x.st.Started
	if st, err := LoadStatus(x.d); err == nil {
		if p := st.Stored(time.Now(), x.st.To); p != nil {
			at = p.age()
		}
	}
	return loss(then, now, at, time.Now()), nil
}

// PackageFile is where the package of a version is stored.
func PackageFile(d paths.Dirs, version, format string) string {
	return filepath.Join(file(d, "packages"), version+"."+format)
}

// FetchOwn stores the package of the running version, checked against the
// signed list, so that files can be taken out of it.
func FetchOwn(ctx context.Context, d paths.Dirs, version string) error {
	rel, err := install.LoadRelease(d)
	if err != nil {
		return err
	}
	v, err := listed(ctx, d, rel, version)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(file(d, "packages"), 0o700); err != nil {
		return err
	}
	done := false
	var errs []error
	for _, format := range formats() {
		p, err := v.packageFor(format)
		if err == nil {
			err = download(ctx, rel, version, p, PackageFile(d, version, format))
		}
		done = done || err == nil
		errs = append(errs, err)
	}
	if done {
		return nil
	}
	return errors.Join(errs...)
}

// listed finds a version in the signed list. Right after the installation
// there is no list yet, and after an update by the package manager it may be
// too old, so it is fetched once.
func listed(ctx context.Context, d paths.Dirs, rel install.Release, version string) (*Version, error) {
	look := func() (*Version, error) {
		st, err := LoadStatus(d)
		if err != nil {
			return nil, err
		}
		l, err := trusted(d, rel, st)
		if err != nil {
			return nil, err
		}
		if v := l.Find(version); v != nil {
			return v, nil
		}
		return nil, fmt.Errorf("version %s is not in the signed list", version)
	}
	v, err := look()
	if err == nil {
		return v, nil
	}
	if e := Fetch(ctx, d, version, Versions); e != nil {
		return nil, errors.Join(err, e)
	}
	return look()
}

// formats that the tools of this server can open.
func formats() (out []string) {
	for f, tool := range map[string]string{"deb": "/usr/bin/dpkg-deb", "rpm": "/usr/bin/rpm2cpio"} {
		if _, err := os.Stat(tool); err == nil {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out
}

// PrintCounts answers the Updater, as the account of Core.
func PrintCounts(ctx context.Context, db *sql.DB) error {
	c, err := CountRecords(ctx, db)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(c)
}
