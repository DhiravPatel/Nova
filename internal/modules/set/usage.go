package setmod

import (
	"context"
	"encoding/json"
	"math/bits"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/updater"
)

const (
	usageNothing = "nothing"
	usageFacts   = "anonymous-facts"
)

// facts is the complete report. There is no service that takes it yet, so no
// code sends it: UPD-09 only shows it and keeps the decision. A field added
// here makes the question appear once more, with the difference.
type facts struct {
	Version      string   `json:"version"`
	Distribution string   `json:"distribution,omitempty"`
	Architecture string   `json:"architecture"`
	Processors   int      `json:"processorsAbout"`
	MemoryGB     int      `json:"memoryGBAbout,omitempty"`
	Modules      []string `json:"modules"`
	LastUpdate   string   `json:"lastUpdate"` // none, succeeded or failed
}

// fields are the names of the report, also of those that are empty here.
var fields = []string{"version", "distribution", "architecture", "processors", "memory", "modules", "last-update"}

type answer struct {
	Fields []string `json:"fields"` // what the person had seen
	At     string   `json:"at"`
}

type UsageOut struct {
	Choice  string   `json:"choice"`
	Content string   `json:"content"` // the exact text
	Bytes   int      `json:"bytes"`
	Sending bool     `json:"sending"` // false: this version sends nothing, whatever was chosen
	Ask     bool     `json:"ask"`     // nobody has decided about this content
	Added   []string `json:"added"`   // new since the last decision
	At      string   `json:"at,omitempty"`
}

type UsageIn struct {
	Choice string `json:"choice"`
}

func (UsageIn) Object() core.Object { return SetIn{Key: keyUsage}.Object() }

func distribution() (id, version string) {
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return "", ""
	}
	for l := range strings.Lines(string(b)) {
		k, v, _ := strings.Cut(strings.TrimSpace(l), "=")
		switch v = strings.Trim(v, `"'`); k {
		case "ID":
			id = v
		case "VERSION_ID":
			version = v
		}
	}
	return id, version
}

// about rounds to the nearest power of two, so that an unusual size does not
// point at one server.
func about(n uint64) int {
	if n <= 1 {
		return int(n)
	}
	low := uint64(1) << (bits.Len64(n) - 1)
	if n-low > low/2 {
		low *= 2
	}
	return int(low)
}

func (m *module) report() string {
	id, v := m.system()
	f := facts{Version: m.k.Version, Distribution: strings.TrimSpace(id + " " + v), Architecture: runtime.GOARCH,
		Processors: about(uint64(runtime.NumCPU())), MemoryGB: about((m.total + 512*mib) / (1024 * mib)), LastUpdate: "none"}
	seen := map[string]bool{}
	for _, a := range m.k.Actions() {
		if n := catalog.Features[a.Feature].Module; n != "" && !seen[n] {
			seen[n] = true
			f.Modules = append(f.Modules, n)
		}
	}
	slices.Sort(f.Modules)
	if s, err := updater.LoadState(m.k.Dirs); err == nil && s.ID != "" && s.Over() {
		if f.LastUpdate = "succeeded"; s.Phase == updater.Failed || s.Phase == updater.Returned {
			f.LastUpdate = "failed"
		}
	}
	b, _ := json.MarshalIndent(f, "", "  ")
	return string(b)
}

func (m *module) usage(ctx context.Context) (UsageOut, error) {
	var a answer
	had, err := m.fact(ctx, "usage", &a)
	if err != nil {
		return UsageOut{}, err
	}
	o := UsageOut{Choice: m.k.Settings.String(keyUsage), Content: m.report(), Added: []string{}, Ask: !had, At: a.At}
	o.Bytes = len(o.Content)
	for _, f := range fields {
		if had && !slices.Contains(a.Fields, f) {
			o.Added, o.Ask = append(o.Added, f), true
		}
	}
	return o, nil
}

// asked remembers that somebody has decided, also with "nothing".
func (m *module) asked(ctx context.Context) {
	if err := m.keep(ctx, "usage", answer{fields, core.Now()}); err != nil {
		m.k.Log.Error("the decision about usage data was not kept", "err", err)
	}
}

func (m *module) registerUsage() {
	core.Handle(m.k, core.Action{Name: "settings.usage.get", Feature: "UPD-09", Risk: core.View}, func(c *core.Ctx, _ struct{}) (UsageOut, error) { return m.usage(c) })
	core.Handle(m.k, core.Action{Name: "settings.usage.set", Feature: "UPD-09"}, func(c *core.Ctx, in UsageIn) (UsageOut, error) {
		old, err := m.k.Settings.Change(c, core.SettingWish{By: c.Person.ID, Key: keyUsage, Value: in.Choice})
		if err != nil {
			return UsageOut{}, err
		}
		c.Note("old", old)
		c.Note("new", in.Choice)
		m.asked(c) // "nothing" again is a decision as well
		return m.usage(c)
	})
}
