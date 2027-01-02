package svc

import (
	"cmp"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/svc"
	"github.com/nova-desktop/nova/internal/modules/svc/unitfile"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/redact"
)

// Part is one file of a definition.
type Part struct {
	Path string `json:"path"`
	Text string `json:"text"`
	// Kind: package, server (written on this server), addition, nova, passing.
	Kind string `json:"kind"`
}

// Told is the whole story of a service (SVC-04).
type Told struct {
	Unit     string             `json:"unit"`
	Files    []Part             `json:"files"` // in the order in which they take effect
	Settings []unitfile.Setting `json:"settings"`
	Hidden   []string           `json:"hidden"` // files that only root may read
	// Stale is SVC-04-E1.
	Stale *fault.Fault `json:"stale,omitempty"`
	// Updated: the program on the disk is newer than the running one.
	Updated  string   `json:"updated,omitempty"`
	Programs []string `json:"programs"`
	Mode     string   `json:"mode"`
	Starters []string `json:"starters"`
	Past     []Past   `json:"past"`
}

func kindOf(p, main string) string {
	switch {
	case path.Base(p) == helper.AdditionName && strings.HasPrefix(p, "/etc/"):
		return "nova"
	case p != main:
		return "addition"
	case strings.HasPrefix(p, "/run/"):
		return "passing"
	case strings.HasPrefix(p, "/etc/") || strings.HasPrefix(p, "/usr/local/"):
		return "server"
	}
	return "package"
}

const hiddenValue = "[hidden]"

// cover hides values of variables that look like a secret. Everybody with an
// account can read these files, but not everybody who uses NOVA has one.
func cover(r *redact.Redactor, text string) string {
	rows := strings.Split(text, "\n")
	for i, row := range rows {
		k, v, ok := strings.Cut(row, "=")
		if ok && strings.TrimSpace(k) == "Environment" {
			words, _ := unitfile.Words(v)
			hide := false
			for j, w := range words {
				if n, x, ok := strings.Cut(w, "="); ok && x != "" && redact.SecretName(n) {
					words[j], hide = n+"="+hiddenValue, true
				}
			}
			if hide {
				rows[i] = k + "=" + strings.Join(words, " ")
				continue
			}
		}
		rows[i] = r.Text(row)
	}
	return strings.Join(rows, "\n")
}

func (m *Module) hide() *redact.Redactor {
	if l, ok := core.Use[interface{ Hide() *redact.Redactor }](m.k, "log"); ok {
		if r := l.Hide(); r != nil {
			return r
		}
	}
	return redact.New(nil)
}

// files reads the definition of a unit with its additions.
func (m *Module) files(u *units.Unit) (out []Part, hidden []string) {
	out, hidden = []Part{}, []string{}
	r := m.hide()
	for _, p := range append([]string{u.File}, u.DropIns...) {
		if p == "" {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			if !os.IsNotExist(err) {
				hidden = append(hidden, p)
			}
			continue
		}
		if len(b) > 64<<10 {
			b = b[:64<<10]
		}
		out = append(out, Part{p, cover(r, strings.ToValidUTF8(string(b), "�")), kindOf(p, u.File)})
	}
	return out, hidden
}

func merged(l []Part) []unitfile.Setting {
	f := make([]unitfile.File, len(l))
	for i, x := range l {
		f[i] = unitfile.File{Path: x.Path, Text: x.Text}
	}
	return slices.DeleteFunc(unitfile.Merge(f), func(s unitfile.Setting) bool { return strings.HasPrefix(s.Section, "X-") })
}

func (m *Module) explain(c *core.Ctx, in unitIn) (Told, error) {
	out := Told{Unit: in.Unit, Files: []Part{}, Settings: []unitfile.Setting{}, Hidden: []string{}, Programs: []string{}, Starters: []string{}, Past: []Past{}}
	u, _, err := m.find(c, in.Unit)
	if err != nil {
		return out, err
	}
	out.Unit, out.Mode, out.Starters = u.Name, helper.ModeOf(u), append(out.Starters, helper.Starters(u)...)
	out.Files, out.Hidden = m.files(u)
	out.Settings = merged(out.Files)
	out.Programs = append(out.Programs, u.Programs...)
	if u.Stale {
		f := fault.Spec("SVC-04-E1")
		f.Next = "Have the system read them. Nothing is restarted by that."
		out.Stale = f
	}
	if u.Main != 0 && !u.Began.IsZero() {
		for _, p := range u.Programs {
			if t, ok := changed(p); ok && t.After(u.Began) {
				out.Updated = core.FormatTime(t)
			}
		}
	}
	out.Past, err = m.past(c, u.Name)
	return out, err
}

func (m *Module) registerExplain() {
	core.Handle(m.k, core.Action{Name: "services.explain", Feature: "SVC-04"}, m.explain)
}

// Setting is one line of the form, with its value in effect and its origin.
type Setting struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	From  string `json:"from,omitempty"` // file; empty: the usual value of the system
	Ours  bool   `json:"ours"`           // it stands in the addition of NOVA
}

type Settings struct {
	Unit     string           `json:"unit"`
	Text     string           `json:"text"`
	Print    string           `json:"print"`
	Versions []helper.Version `json:"versions"`
	Form     []Setting        `json:"form"`
	Known    []unitfile.Known `json:"known"` // for the completion of the text
	Files    []string         `json:"files"` // in the order of their effect
	Runs     bool             `json:"runs"`
	Vital    string           `json:"vital,omitempty"`
	Root     bool             `json:"root"` // has full rights, so its program stays
}

// form are the settings that people change most. Section and name.
var form = [][2]string{{"Service", "Restart"}, {"Service", "RestartSec"}, {"Unit", "StartLimitBurst"}, {"Service", "TimeoutStartSec"}, {"Service", "TimeoutStopSec"}, {"Service", "RuntimeMaxSec"},
	{"Service", "MemoryMax"}, {"Service", "CPUQuota"}, {"Service", "TasksMax"}, {"Service", "LimitNOFILE"}, {"Service", "Nice"}, {"Service", "WorkingDirectory"},
	{"Service", "NoNewPrivileges"}, {"Service", "PrivateTmp"}, {"Service", "ProtectSystem"}, {"Service", "ProtectHome"}}

func (m *Module) settings(c *core.Ctx, in unitIn) (Settings, error) {
	var out Settings
	u, e, err := m.find(c, in.Unit, "restart")
	if err != nil {
		return out, err
	}
	a, err := core.Call[helper.Addition](c, c.Helper(), "svc.addition", helper.Named{Unit: u.Name})
	if err != nil {
		return out, err
	}
	section := "Service"
	if strings.HasSuffix(u.Name, ".timer") {
		section = "Timer"
	}
	out = Settings{Unit: u.Name, Text: a.Text, Print: a.Print, Versions: a.Versions, Form: []Setting{}, Known: unitfile.Table(section), Files: []string{}, Runs: u.Active == "active", Vital: e["restart"].Class,
		Root: u.Account == "" || u.Account == "root"}
	parts, _ := m.files(u)
	all := merged(parts)
	for _, p := range parts {
		out.Files = append(out.Files, p.Path)
	}
	if section == "Service" {
		for _, f := range form {
			s, _ := unitfile.Value(all, f[0], f[1])
			out.Form = append(out.Form, Setting{f[1], s.Value, s.Path, s.Path != "" && kindOf(s.Path, u.File) == "nova"})
		}
	}
	return out, nil
}

// SetIn changes the settings of a service, by the form or by text.
type SetIn struct {
	Unit string `json:"unit"`
	// Text is the whole addition; Values are changes of the form, where an
	// empty value gives back the one of the original.
	Text    *string           `json:"text,omitempty"`
	Values  map[string]string `json:"values,omitempty"`
	Later   bool              `json:"later,omitempty"` // with the next restart
	Seen    string            `json:"seen"`
	Minutes int               `json:"minutes,omitempty"`
}

func (in SetIn) Object() core.Object {
	return core.Object{Kind: "service", ID: in.Unit, Name: short(in.Unit)}
}

// With puts the values of the form into an addition and leaves the rest of it
// as it is.
func With(text string, values map[string]string) (string, error) {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	rows := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if text == "" {
		rows = nil
	}
	for _, key := range keys {
		i := slices.IndexFunc(form, func(f [2]string) bool { return f[1] == key })
		if i < 0 {
			return "", fault.Invalid(key, "This setting is not in the form. Use the text.")
		}
		section, v := form[i][0], strings.TrimSpace(values[key])
		if w, allowed, ok := unitfile.Find(section, key).Fits(v); !ok || strings.ContainsAny(v, "\n\r") {
			return "", fault.Invalid(key, "“"+w+"” is not allowed here. "+allowed)
		}
		in, out, last := "", rows[:0:0], -1
		for _, r := range rows {
			t := strings.TrimSpace(r)
			if strings.HasPrefix(t, "[") {
				in = strings.Trim(t, "[]")
			}
			k, _, ok := strings.Cut(t, "=")
			if ok && in == section && strings.TrimSpace(k) == key {
				continue
			}
			out = append(out, r)
			if in == section && t != "" {
				last = len(out)
			}
		}
		if v != "" {
			if last < 0 {
				if len(out) > 0 {
					out = append(out, "")
				}
				out = append(out, "["+section+"]")
				last = len(out)
			}
			out = slices.Insert(out, last, key+"="+v)
		}
		rows = out
	}
	// A section without a setting says nothing.
	var out []string
	for i, r := range rows {
		if t := strings.TrimSpace(r); strings.HasPrefix(t, "[") {
			used := false
			for _, n := range rows[i+1:] {
				if n = strings.TrimSpace(n); strings.HasPrefix(n, "[") {
					break
				} else if n != "" {
					used = true
				}
			}
			if !used {
				continue
			}
		}
		out = append(out, r)
	}
	s := strings.TrimSpace(strings.Join(out, "\n"))
	if s != "" {
		s += "\n"
	}
	return s, nil
}

// difference names the settings that change, for the audit log. Variables are
// named and their values are left out, but a new value still counts as a
// change.
func difference(before, after string) (out []string) {
	type line struct{ raw, shown string }
	read := func(text string) (x []line) {
		l, _ := unitfile.Parse(text)
		for _, s := range l {
			if s.Key != "Environment" {
				x = append(x, line{s.Key + "=" + s.Value, redact.New(nil).Text(s.Key + "=" + s.Value)})
				continue
			}
			words, _ := unitfile.Words(s.Value)
			for _, w := range words {
				n, _, _ := strings.Cut(w, "=")
				x = append(x, line{"Environment=" + w, "Environment=" + n + "=…"})
			}
			if len(words) == 0 {
				x = append(x, line{"Environment=", "Environment="})
			}
		}
		return x
	}
	a, b := read(before), read(after)
	out = []string{}
	add := func(sign string, l, other []line) {
		for _, x := range l {
			if !slices.ContainsFunc(other, func(y line) bool { return y.raw == x.raw }) {
				out = append(out, sign+x.shown)
			}
		}
	}
	add("- ", a, b)
	add("+ ", b, a)
	return out[:min(len(out), 50)]
}

func names(diff []string) []string {
	out := []string{}
	for _, d := range diff {
		k, _, _ := strings.Cut(d[2:], "=")
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// SetOut is the result of the job.
type SetOut struct {
	Unit      string   `json:"unit"`
	Restarted bool     `json:"restarted"`
	Version   string   `json:"version"`
	Settings  []string `json:"settings"`
	Waits     *Waiting `json:"waits,omitempty"` // for a confirmation from a new connection
}

func (m *Module) setSettings(c *core.Ctx, in SetIn) (core.JobInfo, error) {
	var none core.JobInfo
	if (in.Text == nil) == (in.Values == nil) {
		return none, fault.Invalid("text", "Send either the text or the values of the form.")
	}
	now, err := m.settings(c, unitIn{in.Unit})
	if err != nil {
		return none, err
	}
	var text string
	if in.Text != nil {
		text = *in.Text
	} else if text, err = With(now.Text, in.Values); err != nil {
		return none, err
	}
	if now.Print != in.Seen {
		return none, fault.New(409, "SVC-CHANGED", "Somebody has changed these settings in the meantime.", "Look at them again, then make your change.")
	}
	section := "Service"
	if strings.HasSuffix(now.Unit, ".timer") {
		section = "Timer"
	}
	// The helper decides. This lets the person know at once.
	if _, p := unitfile.Check(text, unitfile.Rules{Section: section, Root: now.Root}); p != nil {
		f := fault.Spec("SVC-06-E1").With("line", p.N).With("field", "text")
		f.Message, f.Next = p.Error(), p.Allowed
		return none, f
	}
	diff := difference(now.Text, text)
	c.Note("unit", now.Unit)
	c.Note("difference", diff)
	c.Note("later", in.Later)
	minutes := cmp.Or(in.Minutes, m.k.Settings.Int(setMinutes))
	if minutes < 1 || minutes > 10 {
		return none, fault.Invalid("minutes", "Choose a time from 1 to 10 minutes.")
	}
	o := m.named(c, now.Unit)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "services.settings", Title: "Changing the settings of " + short(now.Unit), Object: o, Locks: []string{"service:" + now.Unit}}, func(j *core.Job) (any, error) {
		defer m.hold()()
		m.first(j)
		if !in.Later {
			m.plan(now.Unit, nameOf(j.Person), "restart")
			j.Step("Testing the settings, restarting the service, and watching whether it stays")
		}
		w, err := core.Call[helper.Written](j.Ctx, j.Helper(), "svc.write", helper.Write{Unit: now.Unit, Text: text, Now: !in.Later, Seen: in.Seen, Minutes: minutes})
		m.askChanges(j)
		if err != nil {
			return nil, err
		}
		if w.Version != "" {
			m.note(now.Unit, "changed", strings.Join(names(diff), ", "), nameOf(j.Person))
			j.EmitFor("service.settings-changed", o, core.Data{"settings": names(diff)})
		}
		out := SetOut{Unit: w.Unit, Restarted: w.Restarted, Version: w.Version, Settings: names(diff)}
		if w.Change != nil {
			x := shown(*w.Change)
			x.Left = max(0, int(time.Until(w.Change.Until)/time.Second))
			out.Waits = &x
		}
		return out, nil
	})
}

func (m *Module) registerSettings() {
	core.Handle(m.k, core.Action{Name: "services.settings", Feature: "SVC-06", Risk: core.View, Fresh: core.No}, m.settings)
	core.Handle(m.k, core.Action{Name: "services.settings.set", Feature: "SVC-06", Timeout: time.Minute}, m.setSettings)
}
