// Package guard judges the settings of a container (CTR-27, chapter 3.6).
//
// It has no connections and no memory. Its input is the body that the engine
// will receive (or has received), byte for byte, and a few facts that the
// Engine Broker looked up. Its output is a list of findings. Nothing is
// allowed because it was forgotten: a setting that is not in the tables of
// settings.go is refused.
package guard

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
)

type Verdict int

const (
	Allowed Verdict = iota
	Hint            // allowed, and people are told
	Asks            // allowed with a yes and a reason
	Refused
)

var verdictNames = []string{"allowed", "hint", "asks", "refused"}

func (v Verdict) String() string               { return verdictNames[v] }
func (v Verdict) MarshalText() ([]byte, error) { return []byte(verdictNames[v]), nil }
func (v *Verdict) UnmarshalText(b []byte) error {
	i := slices.Index(verdictNames, string(b))
	if i < 0 {
		i = int(Refused)
	}
	*v = Verdict(i)
	return nil
}

// Rule is one row of the table in chapter 3.6.
type Rule string

const (
	Privileged     Rule = "privileged"
	HostFolder     Rule = "host-folder"
	EngineSocket   Rule = "engine-socket"
	HostNetwork    Rule = "host-network"
	HostPrograms   Rule = "host-programs"
	HostAreas      Rule = "host-areas"
	KernelRights   Rule = "kernel-rights"
	Devices        Rule = "devices"
	FiltersOff     Rule = "filters-off"
	RootInside     Rule = "root-inside"
	GainRights     Rule = "gain-rights"
	KernelSettings Rule = "kernel-settings"
	NoMemoryLimit  Rule = "memory"
	RestartForever Rule = "restart"
	OpenPort       Rule = "ports"
	Origin         Rule = "origin"
	NoFingerprint  Rule = "fingerprint"
	ForeignNetwork Rule = "foreign-network"
	ForeignVolume  Rule = "foreign-volume"
	CloudService   Rule = "cloud-service"
	Unknown        Rule = "unknown"
)

// Row describes a rule for the page with the rules.
type Row struct {
	Rule   Rule    `json:"rule"`
	Others Verdict `json:"others"`
	Admins Verdict `json:"admins"`
	// Border marks rules that keep a container apart from the server and from
	// other projects. They also decide about starting a container that exists.
	Border bool `json:"border"`
	// Loose rules may be relaxed for people who are no administrators.
	Loose bool `json:"loose"`
}

// Rows is the table of chapter 3.6 in its order.
var Rows = []Row{
	{Privileged, Refused, Asks, true, false},
	{HostFolder, Refused, Asks, true, false},
	{EngineSocket, Refused, Asks, true, false},
	{HostNetwork, Refused, Asks, true, false},
	{HostPrograms, Refused, Asks, true, false},
	{HostAreas, Refused, Asks, true, false},
	{KernelRights, Refused, Asks, true, false},
	{Devices, Refused, Asks, true, false},
	{FiltersOff, Refused, Asks, true, false},
	{RootInside, Hint, Hint, false, false},
	{GainRights, Refused, Asks, false, false},
	{KernelSettings, Refused, Asks, true, false},
	{NoMemoryLimit, Hint, Hint, false, false},
	{RestartForever, Hint, Allowed, false, false},
	{OpenPort, Refused, Asks, false, true},
	{Origin, Refused, Refused, false, false},
	{NoFingerprint, Hint, Hint, false, false},
	{ForeignNetwork, Refused, Asks, true, true},
	{ForeignVolume, Refused, Asks, true, true},
	{CloudService, Refused, Asks, false, false},
	{Unknown, Refused, Refused, true, false},
}

func row(r Rule) Row {
	i := slices.IndexFunc(Rows, func(x Row) bool { return x.Rule == r })
	return Rows[i]
}

// Finding is one setting that is not simply allowed.
type Finding struct {
	Rule    Rule    `json:"rule"`
	Setting string  `json:"setting"` // as the engine calls it: HostConfig.Privileged
	Value   string  `json:"value"`
	Detail  string  `json:"detail,omitempty"` // a short code that the interface explains
	Others  Verdict `json:"others"`
	Admins  Verdict `json:"admins"`
	// Critical findings equal full rights over the server, so an administrator
	// needs an exception of the class Critical and not only a reason.
	Critical bool `json:"critical,omitempty"`

	full string // the value before it was shortened, for Mark
}

// Policy is what administrators may choose. It cannot switch the guard off.
type Policy struct {
	Others string `json:"others"` // strict, normal, own
	// Own names the Loose rules that become a hint with "own".
	Own    []string `json:"own"`
	Admins string   `json:"admins"` // ask, allow
	// Registries limits the origin of images; empty allows all.
	Registries []string `json:"registries"`
	// Fixed refuses images without a fingerprint to people without
	// administrator rights on a server with the label Production.
	Fixed bool `json:"fixed"`
}

func Strict() Policy {
	return Policy{Others: "strict", Own: []string{}, Admins: "ask", Registries: []string{}}
}

// Group is what the engine knows about a network, a volume or a container
// that the settings name.
type Group struct {
	Known   bool
	Project string
	Driver  string
	Options map[string]string // of a volume
}

// Facts are looked up by the caller, because the settings do not show them.
// Everything that is left out counts as unknown, which is never an advantage.
type Facts struct {
	Policy   Policy
	Existing bool   // the container exists; its settings come from inspect
	Podman   bool   //
	Project  string // the project the container belongs to, "" for none
	Folder   string // folder of that project, decided by NOVA, "" for none
	// Owner is the identity of NOVA's project that a stack was given to. A stack
	// has a name of its own, so Project does not tell it.
	Owner     string
	ImageUser string // user that the image names
	// Own: NOVA built the image or judged its origin when it fetched it. A bare
	// fingerprint does not tell where an image comes from.
	Own        bool
	Production bool
	Cloud      bool // the server is a rented machine with a description service
	// Resolve follows links in a path of the server. Somebody who may write in
	// a folder of the project can exchange a link between this look and the
	// moment when the engine opens the path. New containers of people without
	// administrator rights therefore get only folders that are Fixed.
	Resolve func(string) (string, error)
	// Fixed tells that nobody but root can exchange a part of the way to this
	// path. Only asked for folders of a project in a new container.
	Fixed func(string) bool
	// Same gives the one name of a project that has several.
	Same      func(project string) string
	Network   func(name string) Group
	Volume    func(name string) Group
	Container func(name string) Group
}

type judge struct {
	Facts
	out []Finding
}

func (j *judge) add(r Rule, setting, value, detail string) *Finding {
	w, full := row(r), value
	if len(value) > 200 {
		value = strings.ToValidUTF8(value[:200], "") + "…"
	}
	j.out = append(j.out, Finding{Rule: r, Setting: setting, Value: value, Detail: detail, Others: w.Others, Admins: w.Admins, full: full})
	return &j.out[len(j.out)-1]
}

func (j *judge) critical(r Rule, setting, value, detail string) {
	j.add(r, setting, value, detail).Critical = true
}

func (j *judge) unknown(setting string, raw json.RawMessage) {
	j.add(Unknown, setting, string(raw), "")
}

// Check judges the body of "create a container". For a container that exists
// the caller builds the same body from what the engine reports.
func Check(body []byte, f Facts) []Finding {
	j := &judge{Facts: f}
	j.create(body)
	return j.finish()
}

// CheckUpdate judges the body of "change a container".
func CheckUpdate(body []byte, f Facts) []Finding {
	j := &judge{Facts: f}
	j.update(body)
	return j.finish()
}

func (j *judge) finish() []Finding {
	loose := j.Policy.Own
	switch j.Policy.Others {
	case "normal":
		loose = []string{string(OpenPort)}
	case "own":
	default:
		loose = nil
	}
	for i := range j.out {
		x := &j.out[i]
		if row(x.Rule).Loose && slices.Contains(loose, string(x.Rule)) && x.Others > Hint {
			x.Others = Hint
		}
		if j.Policy.Admins == "allow" && x.Admins == Asks && !x.Critical {
			x.Admins = Hint
		}
	}
	slices.SortStableFunc(j.out, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(b.Others+b.Admins, a.Others+a.Admins), strings.Compare(a.Setting, b.Setting))
	})
	out := []Finding{}
	for _, x := range j.out { // the same network can be named in two places
		if !slices.ContainsFunc(out, func(y Finding) bool {
			return y.Rule == x.Rule && y.full == x.full && y.Detail == x.Detail
		}) {
			out = append(out, x)
		}
	}
	return out
}

// Border tells whether a rule keeps a container apart from the server.
func Border(r Rule) bool { return row(r).Border }

// Stops returns the findings that stand against a wish: those that are
// refused and those that need a reason. For a container that exists only the
// rules of the border count, because its other settings change nothing about
// who can do what, and refusing them would only prolong an outage.
func Stops(l []Finding, admin, existing bool) (refused, asks []Finding) {
	for _, x := range l {
		v := x.Others
		if admin {
			v = x.Admins
		}
		if existing && !row(x.Rule).Border {
			continue
		}
		switch v {
		case Refused:
			refused = append(refused, x)
		case Asks:
			asks = append(asks, x)
		}
	}
	return refused, asks
}

// Mark names a set of findings. An exception belongs to one container and one
// mark: with any other dangerous setting it no longer applies. It works only on
// findings that come straight from Check.
func Mark(l []Finding) string {
	var s []string
	for _, x := range l {
		if row(x.Rule).Border {
			b, _ := json.Marshal([]string{string(x.Rule), x.Setting, x.full, x.Detail})
			s = append(s, string(b))
		}
	}
	slices.Sort(s)
	h := sha256.Sum256([]byte(strings.Join(s, "\n")))
	return hex.EncodeToString(h[:16])
}
