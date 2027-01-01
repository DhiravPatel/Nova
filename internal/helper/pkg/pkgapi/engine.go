package pkgapi

import (
	"net/netip"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// Operations for the container engine (CTR-02). Each is one named action that
// installs or removes exactly the packages that are written down in the helper.
const (
	OpEngineLook    = "pkg.engine.look"
	OpEngineInstall = "pkg.engine.install" // stream of EngineStep
	OpEngineRemove  = "pkg.engine.remove"  // stream of EngineStep
)

// Engines.
const (
	Docker = "docker"
	Podman = "podman"
)

// EngineAvoid asks what an installation would do. Nothing is changed.
type EngineAvoid struct {
	// Avoid are more address ranges that have to stay free, such as those of a
	// private network that is not connected at this moment.
	Avoid []string `json:"avoid,omitempty"`
}

// EngineChoice is one engine as far as this system offers it.
type EngineChoice struct {
	Kind string `json:"kind"`
	// Why it is not possible: system (the publisher does not support it), old
	// (this system only has a version that NOVA cannot work with), there.
	Why string `json:"why,omitempty"`
	// Version that would come, if it is known.
	Version string `json:"version,omitempty"`
	// Source is the address of the publisher; empty: the system's own.
	Source string `json:"source,omitempty"`
}

// EngineNote is what NOVA installed, and so what it can remove.
type EngineNote struct {
	Kind     string    `json:"kind"`
	At       time.Time `json:"at"`
	Ready    bool      `json:"ready"` // false: it did not come to its end
	Packages []string  `json:"packages"`
	Source   string    `json:"source,omitempty"` // identity
	Range    string    `json:"range"`
	// Replaced are the packages that went for it.
	Replaced []string `json:"replaced"`
	// Settings is NOVA's file, Before what stood there, Sum of what NOVA wrote.
	Settings string  `json:"settings"`
	Before   *string `json:"before,omitempty"`
	Sum      string  `json:"sum"`
}

type EngineLook struct {
	System  string         `json:"system"`
	Choices []EngineChoice `json:"choices"`
	// Older are packages that stand in the way of Docker's own ones.
	Older []Exact `json:"older"`
	// Memory of the server and free space on its disk, in bytes.
	Memory int64 `json:"memory"`
	Free   int64 `json:"free"`
	Need   int64 `json:"need"`
	// Usual is the range that engines take by themselves. Used are the ranges
	// of this server that lie within it.
	Usual string   `json:"usual"`
	Used  []string `json:"used"`
	Range string   `json:"range"` // the one that NOVA would choose
	// Firewall that is active: ufw, firewalld, nftables or empty.
	Firewall string      `json:"firewall,omitempty"`
	Made     *EngineNote `json:"made,omitempty"`
}

type EngineIn struct {
	Kind string `json:"kind"`
	EngineAvoid
	// Replace repeats exactly the older packages that were shown.
	Replace []string `json:"replace,omitempty"`
}

type EngineRef struct {
	Kind string `json:"kind"`
}

// Steps.
const (
	StepSource   = "source"
	StepFetch    = "fetch"
	StepOlder    = "older"
	StepPackages = "packages"
	StepSettings = "settings"
	StepStart    = "start"
	StepTest     = "test"
	StepStop     = "stop"
	StepBack     = "back"
	StepDone     = "done"
)

type EngineStep struct {
	Step string      `json:"step"`
	Done *EngineDone `json:"done,omitempty"`
}

type EngineDone struct {
	Kind     string   `json:"kind"`
	Version  string   `json:"version,omitempty"`
	Range    string   `json:"range,omitempty"`
	Packages []string `json:"packages"`
	// Untested: the small test image could not be fetched, so that it is not
	// proved that containers run.
	Untested bool     `json:"untested,omitempty"`
	Left     []Folder `json:"left"` // data that stay after a removal
}

// UsualRange is what Docker takes first.
var UsualRange = netip.MustParsePrefix("172.17.0.0/16")

// Ranges checks the ranges that somebody wants to keep free.
func Ranges(l []string) ([]netip.Prefix, error) {
	bad := fault.Invalid("avoid", "Enter private address ranges such as 172.17.0.0/16.")
	if len(l) > 20 {
		return nil, fault.Invalid("avoid", "Enter at most 20 address ranges.")
	}
	out := []netip.Prefix{}
	for _, s := range l {
		p, err := netip.ParsePrefix(s)
		if err != nil || !p.Addr().Is4() || p.Bits() < 8 || p != p.Masked() || !p.Addr().IsPrivate() {
			return nil, bad.With("value", s)
		}
		out = append(out, p)
	}
	return out, nil
}

// FreeRange chooses 65,536 addresses that overlap with nothing that is used.
func FreeRange(used []netip.Prefix) (netip.Prefix, bool) {
	try := []netip.Prefix{}
	for i := 17; i < 32; i++ {
		try = append(try, netip.PrefixFrom(netip.AddrFrom4([4]byte{172, byte(i), 0, 0}), 16))
	}
	for i := 200; i < 256; i++ { // far from what people and providers choose
		try = append(try, netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(i), 0, 0}), 16))
	}
	for _, p := range try {
		if !slices.ContainsFunc(used, p.Overlaps) {
			return p, true
		}
	}
	return netip.Prefix{}, false
}
