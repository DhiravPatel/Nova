package setmod

import (
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Language, region and time zone (SET-07). NOVA exists in English only, so
// there is no choice of a language yet; the others are personal settings.
const (
	keyRegion     = "set.region"
	keyZone       = "set.time-zone"
	keyClock      = "set.clock"
	keyDates      = "set.dates"
	keyNumbers    = "set.numbers"
	keyServerZone = "set.time-zone-of-the-server"
)

var country = regexp.MustCompile(`^[A-Z]{2}$`)

func zoneFits(v any) error {
	s, _ := v.(string)
	if s == "" {
		return nil
	}
	// The names of the files are the names of the zones, so nothing else may
	// be looked up with them.
	if s == "Local" || strings.ContainsAny(s, `.\ `) || strings.HasPrefix(s, "/") {
		return fault.Invalid("value", "Choose one of the time zones.")
	}
	if _, err := time.LoadLocation(s); err != nil {
		return fault.Invalid("value", "Choose one of the time zones.")
	}
	return nil
}

func (m *module) regionSettings() error {
	k := m.k
	return errors.Join(
		k.Setting(core.SettingDef{Key: keyRegion, Kind: core.Text, Default: "", Max: 2, Personal: true, Module: "SET", Name: "Region", Meaning: "Forms of numbers and dates", Check: func(v any) error {
			if s, _ := v.(string); s != "" && !country.MatchString(s) {
				return fault.Invalid("value", "Choose one of the regions.")
			}
			return nil
		}}),
		k.Setting(core.SettingDef{Key: keyZone, Kind: core.Text, Default: "", Max: 64, Personal: true, Module: "SET", Name: "Time zone", Meaning: "For all times on your screen", Check: zoneFits}),
		k.Setting(core.SettingDef{Key: keyClock, Kind: core.Choice, Default: "24", Options: []string{"24", "12", "region"}, Personal: true, Module: "SET", Name: "Clock", Meaning: "24 or 12 hours"}),
		k.Setting(core.SettingDef{Key: keyDates, Kind: core.Choice, Default: "region", Options: []string{"region", "day-month", "month-day", "year-first"}, Personal: true, Module: "SET", Name: "Dates", Meaning: "Order of day, month and year"}),
		k.Setting(core.SettingDef{Key: keyNumbers, Kind: core.Choice, Default: "region", Options: []string{"region", "point", "comma", "space"}, Personal: true, Module: "SET", Name: "Numbers", Meaning: "Signs in large and broken numbers"}),
		k.Setting(core.SettingDef{Key: keyServerZone, Kind: core.Text, Default: "", Max: 64, Check: zoneFits}))
}

// serverZone is the zone that stands beside personal times.
func (m *module) serverZone() string {
	if z := m.k.Settings.String(keyServerZone); z != "" {
		return z
	}
	return m.zone
}

func systemZone() string {
	if n := time.Local.String(); n != "Local" && n != "" { //nolint:gosmopolitan // the zone of the server is meant
		return n
	}
	if p, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
		if _, n, ok := strings.Cut(p, "zoneinfo/"); ok {
			return n
		}
	}
	return "UTC"
}

type RegionOut struct {
	Region  string `json:"region"`
	Zone    string `json:"zone"`
	Clock   string `json:"clock"`
	Dates   string `json:"dates"`
	Numbers string `json:"numbers"`
	Server  string `json:"serverZone"`
}

func (m *module) registerRegion() {
	core.Handle(m.k, core.Action{Name: "settings.region.get", Feature: "SET-07", Permission: core.SignedIn, Risk: core.View}, func(c *core.Ctx, _ struct{}) (RegionOut, error) {
		get := func(key string) string { v, _ := m.k.Settings.Get(c.Person.ID, key); s, _ := v.(string); return s }
		return RegionOut{get(keyRegion), get(keyZone), get(keyClock), get(keyDates), get(keyNumbers), m.serverZone()}, nil
	})
}
