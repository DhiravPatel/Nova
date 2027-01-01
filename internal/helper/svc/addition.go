package svc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/modules/svc/unitfile"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// AdditionName is the only file that NOVA writes for a unit that it did not
// create.
const AdditionName = "90-nova.conf"

const head = "# Written by NOVA, beside the original. Without this file the original holds again.\n"

// Write changes the addition of one unit.
type Write struct {
	Unit string `json:"unit"`
	Text string `json:"text"` // empty removes the addition
	// Now restarts the unit if it runs. Otherwise the change holds from the
	// next start.
	Now bool `json:"now"`
	// Seen is the print of the addition that the person has changed.
	Seen    string `json:"seen"`
	Minutes int    `json:"minutes,omitempty"` // for vital services
}

type Written struct {
	Unit      string         `json:"unit"`
	Version   string         `json:"version"`
	Restarted bool           `json:"restarted"`
	Change    *safety.Change `json:"change,omitempty"` // waits for its confirmation
}

// Version is an earlier or the present text of an addition.
type Version struct {
	ID     string `json:"id"`
	At     string `json:"at"`
	Person string `json:"person"`
	Text   string `json:"text"`
}

type Addition struct {
	Text     string    `json:"text"`
	Print    string    `json:"print"`
	Versions []Version `json:"versions"` // the latest first
}

func additionOf(unit string) string { return filepath.Join(unitFolder, unit+".d", AdditionName) }

func read(p string) (string, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimPrefix(string(b), head), err
}

func printOf(text string) string {
	if text == "" {
		return ""
	}
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:8])
}

const keepVersions = 20

var versionForm = regexp.MustCompile(`^[0-9]{13}$`)

func (a *actor) versions(unit string) string {
	return filepath.Join(filepath.Dir(a.list), "additions", unit)
}

// keepVersion stores a text before it takes effect.
func (a *actor) keepVersion(unit, person, text string) (string, error) {
	d := a.versions(unit)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", err
	}
	l, err := os.ReadDir(d)
	if err != nil {
		return "", err
	}
	id := strconv.FormatInt(time.Now().UnixMilli(), 10)
	if n := len(l); n > 0 && l[n-1].Name() >= id+".json" {
		last, err := strconv.ParseInt(strings.TrimSuffix(l[n-1].Name(), ".json"), 10, 64)
		if err != nil {
			return "", err
		}
		id = strconv.FormatInt(last+1, 10)
	}
	b, err := json.Marshal(Version{id, time.Now().UTC().Format(time.RFC3339), person, text})
	if err != nil {
		return "", err
	}
	for i := 0; i <= len(l)-keepVersions; i++ {
		_ = os.Remove(filepath.Join(d, l[i].Name()))
	}
	return id, safety.Place(filepath.Join(d, id+".json"), b, 0o600, -1, -1)
}

func (a *actor) addition(ctx context.Context, name string) (Addition, error) {
	out := Addition{Versions: []Version{}}
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return out, err
	}
	defer b.Close()
	u, err := b.Resolve(ctx, name)
	if err != nil {
		return out, gone(err)
	}
	if out.Text, err = read(additionOf(u.Name)); err != nil {
		return out, err
	}
	out.Print = printOf(out.Text)
	l, err := os.ReadDir(a.versions(u.Name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return out, err
	}
	for _, e := range slices.Backward(l) {
		var v Version
		if !versionForm.MatchString(strings.TrimSuffix(e.Name(), ".json")) {
			continue
		}
		t, err := os.ReadFile(filepath.Join(a.versions(u.Name), e.Name()))
		if err == nil && json.Unmarshal(t, &v) == nil {
			out.Versions = append(out.Versions, v)
		}
	}
	return out, nil
}

// wrong is SVC-06-E1.
func wrong(p *unitfile.Problem) *fault.Fault {
	f := fault.Spec("SVC-06-E1").With("line", p.N).With("field", "text")
	f.Message, f.Next = p.Error(), p.Allowed
	return f
}

// rules tell what may be changed on a unit. A service without an account has
// full rights.
func rules(u *units.Unit) unitfile.Rules {
	r := unitfile.Rules{Section: "Service", Root: u.Account == "" || u.Account == "root" || u.Account == "0", Account: func(n string) bool {
		_, why, err := accounts.Here().Usable(n)
		return err == nil && why == accounts.Fine
	}}
	if strings.HasSuffix(u.Name, ".timer") {
		r.Section = "Timer"
	}
	return r
}

// put writes an addition, or removes it, and has systemd read it.
func put(ctx context.Context, unit, text string) error {
	p := additionOf(unit)
	if text == "" {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		_ = os.Remove(filepath.Dir(p)) // only if nobody else has something in it
	} else {
		if err := os.Mkdir(filepath.Dir(p), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := os.Chmod(filepath.Dir(p), 0o755); err != nil { // whatever the mask says
			return err
		}
		if err := safety.Place(p, []byte(head+text), 0o644, 0, 0); err != nil {
			return err
		}
	}
	return reload(ctx)
}

// reload uses a connection of its own, because systemd may close those that
// were open.
func reload(ctx context.Context) error {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return err
	}
	defer b.Close()
	return units.Silent(b.Reload(ctx))
}

func (a *actor) change(ctx context.Context, person string, in Write) (Written, error) {
	var none Written
	in.Text = strings.ReplaceAll(strings.TrimPrefix(in.Text, head), "\r\n", "\n")
	if strings.TrimSpace(in.Text) == "" {
		in.Text = ""
	} else if !strings.HasSuffix(in.Text, "\n") {
		in.Text += "\n"
	}
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return none, err
	}
	defer b.Close()
	u, e, err := a.examine(ctx, b, in.Unit, "restart")
	if err != nil {
		return none, err
	}
	out := Written{Unit: u.Name}
	if x := filepath.Ext(u.Name); x != ".service" && x != ".timer" {
		return none, fault.Invalid("unit", "Choose a service or a timer.")
	}
	if units.Never(e.Class) {
		return none, Refused(e.Class, e.By)
	}
	if u.FileState == "transient" {
		return none, fault.New(409, "SVC-PASSING", "This service exists only until it ends, so its settings cannot be kept.", "Change them where it is started.")
	}
	if _, p := unitfile.Check(in.Text, rules(u)); p != nil {
		return none, wrong(p)
	}
	a.writing.Lock()
	defer a.writing.Unlock()
	file := additionOf(u.Name)
	if d, err := os.Lstat(filepath.Dir(file)); err == nil && !d.IsDir() {
		return none, fault.New(409, "SVC-ADDITION-LINK", "The folder for additions of this service is a link.", "Look at "+filepath.Dir(file)+" in a terminal.")
	}
	old, err := a.keep.Keep(file)
	if err != nil {
		return none, err
	}
	before := strings.TrimPrefix(string(old.Content), head)
	if in.Seen != printOf(before) {
		return none, fault.New(409, "SVC-CHANGED", "Somebody has changed these settings in the meantime.", "Look at them again, then make your change.")
	}
	if before == in.Text {
		return out, nil
	}
	if in.Text != "" {
		if err := verify(ctx, b, u, in.Text); err != nil {
			return none, err
		}
	}
	runs := u.Active == "active" || u.Active == "activating" || u.Active == "reloading"
	vital := e.Class != ""
	if vital && !in.Now {
		return none, fault.New(409, "SVC-VITAL-NOW", "This service is protected, so a change is only possible at once and with the safety timer.", "Choose “Now”.")
	}
	if vital && u.Active != "active" {
		return none, fault.New(409, "SVC-NOT-RUNNING", "This service does not run, so there is no state to return to.", "Start it.")
	}
	if before != "" {
		if l, _ := os.ReadDir(a.versions(u.Name)); len(l) == 0 { // written by hand, or by an older NOVA
			if _, err := a.keepVersion(u.Name, "", before); err != nil {
				return none, err
			}
		}
	}
	if out.Version, err = a.keepVersion(u.Name, person, in.Text); err != nil {
		return none, err
	}
	// From here on the work is finished, whoever goes away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.watch+100*time.Second)
	defer cancel()
	var c safety.Change
	if vital {
		steps := []safety.Step{old, safety.Again(u.Name)}
		for _, n := range e.Others {
			steps = append(steps, safety.Runs(n))
		}
		if c, err = a.keep.Begin(ctx, safety.Change{What: "service.settings", Object: u.Name, Person: person, After: time.Duration(in.Minutes) * time.Minute, Steps: steps}); err != nil {
			return none, err
		}
	}
	err = put(ctx, u.Name, in.Text)
	if err == nil && runs && in.Now {
		out.Restarted = true
		err = a.again(ctx, u, vital)
	}
	if err == nil {
		if vital {
			c, err = a.keep.Took(c.ID)
			c = c.Public()
			out.Change = &c
		}
		return out, err
	}
	// Back to what was there.
	why := err
	if vital {
		x, back := a.keep.Return(ctx, c.ID, "", "failed")
		if back != nil || x.State == safety.Broken {
			return none, broken(u.Name, out.Version, errors.Join(why, back))
		}
	} else {
		if err := put(ctx, u.Name, before); err != nil {
			return none, broken(u.Name, out.Version, errors.Join(why, err))
		}
		if out.Restarted {
			if err := a.again(ctx, u, true); err != nil {
				return none, broken(u.Name, out.Version, errors.Join(why, err))
			}
		}
	}
	f := fault.Spec("SVC-06-E2").With("unit", u.Name).With("version", out.Version).WithDetail(why.Error())
	if !out.Restarted {
		f.Message = "The change was reversed, because the system did not take it."
	}
	return none, f
}

func broken(unit, version string, err error) *fault.Fault {
	return fault.New(500, "SVC-NOT-BACK", "The change was reversed, but "+unit+" does not run.", "Look at its log. Its settings are the ones from before.").With("unit", unit).With("version", version).WithDetail(err.Error())
}

// again restarts a unit and looks whether it stays. short is for a unit that
// has shown before that it can run, and for vital ones, whose timer waits.
func (a *actor) again(ctx context.Context, u *units.Unit, short bool) error {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return err
	}
	defer b.Close()
	_ = b.ResetFailed(ctx, u.Name)
	res, err := b.Act(ctx, "RestartUnit", u.Name)
	if err != nil {
		return err
	}
	if res != "done" {
		return errors.New("the restart ended with: " + res)
	}
	limit := a.watch
	if short {
		limit = min(a.after*3, limit)
	}
	first, err := b.Get(ctx, u.Name, false)
	if err != nil {
		return err
	}
	for end := time.Now().Add(limit); ; {
		now, err := b.Get(ctx, u.Name, false)
		if err != nil {
			return err
		}
		done := now.Type == "oneshot" && now.Active == "inactive" && now.Result == "success"
		switch {
		case done:
			return nil
		case now.Active == "failed" || now.Sub == "auto-restart" || now.Active == "inactive", now.Restarts > first.Restarts:
			return errors.New("it ended again: " + now.Result)
		case time.Now().After(end):
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// Clock changes the times of a timer, as an addition like any other.
type Clock struct {
	Unit string `json:"unit"`
	// One of these: times of day in systemd's notation, minutes between two
	// runs, or minutes after the start of the server. None of them together
	// with Reset gives back the times of the original.
	Calendar  []string `json:"calendar,omitempty"`
	Every     int      `json:"every,omitempty"`
	AfterBoot int      `json:"afterBoot,omitempty"`
	CatchUp   *bool    `json:"catchUp,omitempty"`
	Reset     bool     `json:"reset,omitempty"`
}

const mostMinutes = 366 * 24 * 60

// Text is the addition that says the same.
func (c Clock) Text() (string, error) {
	ways := 0
	for _, on := range []bool{len(c.Calendar) > 0, c.Every != 0, c.AfterBoot != 0} {
		if on {
			ways++
		}
	}
	if c.Reset {
		if ways > 0 || c.CatchUp != nil {
			return "", fault.Invalid("reset", "Choose either new times or the original ones.")
		}
		return "", nil
	}
	if ways > 1 || ways == 0 && c.CatchUp == nil || len(c.Calendar) > 20 {
		return "", fault.Invalid("calendar", "Choose times, an interval, or a time after the start.")
	}
	if c.Every < 0 || c.Every > mostMinutes || c.AfterBoot < 0 || c.AfterBoot > mostMinutes {
		return "", fault.Invalid("every", "Choose from 1 minute to one year.")
	}
	s := "[Timer]\n"
	if ways > 0 {
		s += "OnCalendar=\n" // clears every time of the original
	}
	for _, x := range c.Calendar {
		k, err := unitfile.ParseCalendar(x)
		if err != nil || strings.ContainsAny(x, "\n\r") {
			f := fault.Spec("SVC-09-E1").With("field", "calendar")
			f.Message = "“" + short(x) + "” is not a time."
			return "", f
		}
		s += "OnCalendar=" + k.String() + "\n"
	}
	if c.Every > 0 {
		m := strconv.Itoa(c.Every) + "min\n"
		s += "OnActiveSec=" + m + "OnUnitActiveSec=" + m
	}
	if c.AfterBoot > 0 {
		s += "OnBootSec=" + strconv.Itoa(c.AfterBoot) + "min\n"
	}
	if c.CatchUp != nil {
		s += "Persistent=" + map[bool]string{true: "yes", false: "no"}[*c.CatchUp] + "\n"
	}
	return s, nil
}

func (a *actor) clock(ctx context.Context, person string, in Clock) (Written, error) {
	if !strings.HasSuffix(in.Unit, ".timer") {
		return Written{}, fault.Invalid("unit", "Choose a timer.")
	}
	text, err := in.Text()
	if err != nil {
		return Written{}, err
	}
	now, err := a.addition(ctx, in.Unit)
	if err != nil {
		return Written{}, err
	}
	// Other settings of an addition that a person has written stay.
	if l, p := unitfile.Parse(now.Text); p == nil && !in.Reset {
		for _, x := range l {
			if k := unitfile.Find(x.Section, x.Key); k != nil && x.Section == "Timer" && k.Kind != unitfile.Trigger && !(k.Key == "Persistent" && in.CatchUp != nil) {
				text += x.Key + "=" + x.Value + "\n"
			} else if k != nil && k.Kind == unitfile.Trigger && !strings.Contains(text, "OnCalendar=\n") {
				text += x.Key + "=" + x.Value + "\n"
			}
		}
	}
	return a.change(ctx, person, Write{Unit: in.Unit, Text: text, Now: true, Seen: now.Print, Minutes: 2})
}
