package cld

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/cld/cloud"
	"github.com/nova-desktop/nova/internal/modules/mon"
)

// Machine is what is known about the machine without any access (CLD-01).
type Machine struct {
	// Provider is empty for an unknown one; Name is for people.
	Provider string `json:"provider"`
	Name     string `json:"name"`
	// Asked is false if the description is switched off in the settings or the
	// provider is unknown. Problem is CLD-01-E1.
	Asked   bool         `json:"asked"`
	On      bool         `json:"on"`
	Problem *fault.Fault `json:"problem,omitempty"`
	At      string       `json:"at,omitempty"`
	Self    *cloud.Self  `json:"self,omitempty"`
	Place   string       `json:"place"` // city of the region
	Size    *Kind        `json:"size,omitempty"`
	// Cores and Memory are measured on the server itself; 0 if not known yet.
	Cores  int    `json:"cores"`
	Memory uint64 `json:"memory"`
	Burst  bool   `json:"burst"` // full speed only for a while
	// Linked: NOVA may ask the provider. CanLink: NOVA knows its interface.
	Linked  bool `json:"linked"`
	CanLink bool `json:"canLink"`
}

var names = map[string]string{cloud.AWS: "Amazon Web Services", cloud.Google: "Google Cloud", cloud.Azure: "Microsoft Azure", cloud.Hetzner: "Hetzner Cloud", cloud.Ocean: "DigitalOcean"}

func (m *Module) machine() {
	core.Handle(m.k, core.Action{Name: "cloud.get", Feature: "CLD-01"}, func(c *core.Ctx, _ empty) (Machine, error) { return m.see(c), nil })
	core.Handle(m.k, core.Action{Name: "cloud.again", Feature: "CLD-01", Timeout: 10 * time.Second}, func(c *core.Ctx, _ empty) (Machine, error) {
		m.ask(c)
		return m.see(c), nil
	})
}

func (m *Module) known() *facts {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.facts
}

func (m *Module) see(ctx context.Context) Machine {
	p := providerOf(m.hard())
	out := Machine{Provider: p, Name: names[p], On: m.k.Settings.Bool(setAsk), CanLink: p == cloud.AWS || p == cloud.Hetzner || p == cloud.Ocean}
	if o, ok := core.Use[interface{ Now() (mon.Reading, bool) }](m.k, "mon"); ok {
		if r, ok := o.Now(); ok {
			out.Cores, out.Memory = r.Machine.Cores, r.Machine.Memory
		}
	}
	l, _ := m.link(ctx)
	out.Linked = l != nil
	if p == "" || !out.On {
		return out
	}
	out.Asked = true
	f := m.known()
	if f == nil || f.Self.Provider != p {
		out.Problem = fault.Spec("CLD-01-E1").WithStatus(200)
		return out
	}
	if t := m.state(ctx, "silent"); t != "" {
		out.Problem = fault.Spec("CLD-01-E1").WithStatus(200).With("since", t)
	}
	s := f.Self
	out.Self, out.At, out.Place, out.Size = &s, core.FormatTime(f.At), placeOf(p, s.Region), kindOf(p, s.Kind)
	out.Burst = out.Size != nil && out.Size.Burst
	return out
}

// ask has the sender ask the description service, if that is wanted.
func (m *Module) ask(ctx context.Context) {
	m.asking.Lock()
	defer m.asking.Unlock()
	p := providerOf(m.hard())
	if p == "" || !m.k.Settings.Bool(setAsk) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	s, err := call[cloud.Self](ctx, m, cloud.OpSelf, cloud.SelfIn{Provider: p})
	if err != nil {
		if m.state(ctx, "silent") == "" {
			_ = m.setState(context.WithoutCancel(ctx), "silent", core.FormatTime(m.now()))
		}
		m.k.Log.Info("the description of the machine is not available", "err", err)
		return
	}
	f := &facts{Self: s, At: m.now().UTC()}
	m.mu.Lock()
	m.facts = f
	m.mu.Unlock()
	b, _ := json.Marshal(f)
	if err := m.setState(ctx, "facts", string(b)); err != nil {
		m.k.Log.Warn("the description of the machine was not kept", "err", err)
	}
	_ = m.setState(ctx, "silent", "")
}

func (m *Module) load(ctx context.Context) {
	var f facts
	if t := m.state(ctx, "facts"); t != "" && json.Unmarshal([]byte(t), &f) == nil {
		m.mu.Lock()
		m.facts = &f
		m.mu.Unlock()
	}
}

// fresh asks at the start and when the facts are old.
func (m *Module) fresh(ctx context.Context) {
	if f := m.known(); f == nil || m.now().Sub(f.At) > factsFor || f.At.After(m.now()) {
		m.ask(ctx)
	}
}

// CloudFacts tells the monitor the kind of the machine (MON-09). Credit and
// prices need rights that are not part of this version.
func (m *Module) CloudFacts(context.Context) (mon.CloudFacts, bool) {
	return mon.CloudFacts{}, false
}

// Facts are what other modules may know. ok is false if nothing is known.
type Facts struct {
	Provider, Name, Region, Kind, ID string
	Self                             cloud.Self
}

// Facts gives the last description without asking again.
func (m *Module) Facts() (Facts, bool) {
	p := providerOf(m.hard())
	if p == "" || !m.k.Settings.Bool(setAsk) {
		return Facts{Provider: p, Name: names[p]}, false
	}
	f := m.known()
	if f == nil || f.Self.Provider != p {
		return Facts{Provider: p, Name: names[p]}, false
	}
	return Facts{Provider: p, Name: names[p], Region: f.Self.Region, Kind: f.Self.Kind, ID: f.Self.ID, Self: f.Self}, true
}

// Self is the description for the Security Center, which cannot know the forms
// of this module.
func (m *Module) Self() (cloud.Self, bool) {
	f, ok := m.Facts()
	return f.Self, ok
}

// Service tells whether this machine has a description service that could
// hand out keys: it runs at a provider of the list.
func (m *Module) Service() (provider string, ok bool) {
	p := providerOf(m.hard())
	return p, p != ""
}

// ---- Kinds of machines ------------------------------------------------------------

// Kind is what a provider says about a kind of machine.
type Kind struct {
	Name   string  `json:"name"`
	Cores  int     `json:"cores"`
	Memory float64 `json:"memory"` // GiB
	Burst  bool    `json:"burst"`
}

var fixed = map[string]Kind{
	// Hetzner does not name the kind in its description; these are for DigitalOcean and Google.
	"e2-micro": {Cores: 2, Memory: 1, Burst: true}, "e2-small": {Cores: 2, Memory: 2, Burst: true}, "e2-medium": {Cores: 2, Memory: 4, Burst: true},
	"f1-micro": {Cores: 1, Memory: 0.6, Burst: true}, "g1-small": {Cores: 1, Memory: 1.7, Burst: true},
	"Standard_B1s": {Cores: 1, Memory: 1, Burst: true}, "Standard_B1ms": {Cores: 1, Memory: 2, Burst: true}, "Standard_B2s": {Cores: 2, Memory: 4, Burst: true},
	"Standard_B2ms": {Cores: 2, Memory: 8, Burst: true}, "Standard_B4ms": {Cores: 4, Memory: 16, Burst: true},
	"t2.nano": {Cores: 1, Memory: 0.5, Burst: true}, "t2.micro": {Cores: 1, Memory: 1, Burst: true}, "t2.small": {Cores: 1, Memory: 2, Burst: true},
}

var (
	awsBurst  = regexp.MustCompile(`^t(?:2|3|3a|4g)\.(nano|micro|small|medium|large|xlarge|2xlarge)$`)
	awsUsual  = regexp.MustCompile(`^([cmr])[5-8][a-z-]*\.(large|xlarge|([0-9]{1,2})xlarge)$`)
	burstSize = map[string]Kind{"nano": {Cores: 2, Memory: 0.5}, "micro": {Cores: 2, Memory: 1}, "small": {Cores: 2, Memory: 2}, "medium": {Cores: 2, Memory: 4}, "large": {Cores: 2, Memory: 8}, "xlarge": {Cores: 4, Memory: 16}, "2xlarge": {Cores: 8, Memory: 32}}
)

// kindOf explains the name of a kind; nil if NOVA does not know it. Then only
// what was measured is shown.
func kindOf(provider, name string) *Kind {
	k, ok := fixed[name]
	if !ok && provider == cloud.AWS {
		if x := awsBurst.FindStringSubmatch(name); x != nil {
			k, ok = burstSize[x[1]], true
			k.Burst = true
		} else if x := awsUsual.FindStringSubmatch(name); x != nil {
			k.Cores = 2
			if x[2] == "xlarge" {
				k.Cores = 4
			} else if x[3] != "" {
				n := 0
				for _, d := range x[3] {
					n = n*10 + int(d-'0')
				}
				k.Cores = 4 * n
			}
			k.Memory, ok = float64(k.Cores)*map[string]float64{"c": 2, "m": 4, "r": 8}[x[1]], true
		}
	}
	if !ok {
		return nil
	}
	k.Name = name
	return &k
}

var places = map[string]map[string]string{
	cloud.AWS: {"us-east-1": "Northern Virginia", "us-east-2": "Ohio", "us-west-1": "Northern California", "us-west-2": "Oregon", "ca-central-1": "Montreal", "sa-east-1": "São Paulo",
		"eu-west-1": "Ireland", "eu-west-2": "London", "eu-west-3": "Paris", "eu-central-1": "Frankfurt", "eu-central-2": "Zurich", "eu-north-1": "Stockholm", "eu-south-1": "Milan", "eu-south-2": "Spain",
		"ap-south-1": "Mumbai", "ap-south-2": "Hyderabad", "ap-southeast-1": "Singapore", "ap-southeast-2": "Sydney", "ap-southeast-3": "Jakarta", "ap-southeast-4": "Melbourne",
		"ap-northeast-1": "Tokyo", "ap-northeast-2": "Seoul", "ap-northeast-3": "Osaka", "ap-east-1": "Hong Kong", "af-south-1": "Cape Town", "me-south-1": "Bahrain", "me-central-1": "the United Arab Emirates", "il-central-1": "Tel Aviv"},
	cloud.Google: {"us-central1": "Iowa", "us-east1": "South Carolina", "us-east4": "Northern Virginia", "us-west1": "Oregon", "us-west2": "Los Angeles", "europe-west1": "Belgium", "europe-west2": "London", "europe-west3": "Frankfurt",
		"europe-west4": "the Netherlands", "europe-west6": "Zurich", "europe-west9": "Paris", "europe-north1": "Finland", "asia-south1": "Mumbai", "asia-south2": "Delhi", "asia-southeast1": "Singapore", "asia-northeast1": "Tokyo", "australia-southeast1": "Sydney"},
	cloud.Azure: {"eastus": "Virginia", "eastus2": "Virginia", "westus2": "Washington", "centralus": "Iowa", "northeurope": "Ireland", "westeurope": "the Netherlands", "uksouth": "London", "germanywestcentral": "Frankfurt", "francecentral": "Paris",
		"swedencentral": "Gävle", "centralindia": "Pune", "southindia": "Chennai", "westindia": "Mumbai", "southeastasia": "Singapore", "japaneast": "Tokyo", "australiaeast": "New South Wales"},
	cloud.Hetzner: {"eu-central": "Germany or Finland", "us-east": "Ashburn", "us-west": "Hillsboro", "ap-southeast": "Singapore"},
	cloud.Ocean:   {"nyc": "New York", "sfo": "San Francisco", "ams": "Amsterdam", "sgp": "Singapore", "lon": "London", "fra": "Frankfurt", "tor": "Toronto", "blr": "Bangalore", "syd": "Sydney", "atl": "Atlanta"},
}

func placeOf(provider, region string) string {
	if provider == cloud.Ocean {
		region = strings.TrimRight(region, "0123456789")
	}
	return places[provider][region]
}
