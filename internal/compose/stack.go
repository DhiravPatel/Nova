// Package compose reads Compose files (CTR-21, CTR-22) and turns them into a
// Stack: the settings that will really take effect, after joining several
// files, filling in variables and choosing profiles. It is pure: no file, no
// network, no engine.
//
// Core reads the text, because reading foreign YAML belongs into the part that
// has nothing to lose. The Engine Broker gets only the Stack, checks it again
// in its own way and lets the guard judge the very bytes that go to the engine.
// Why NOVA does not call the official program: docs/decisions/stacks.md.
package compose

import "slices"

const (
	MaxText     = 1 << 20
	MaxFiles    = 10
	MaxServices = 100 // CTR-21, limits
)

// Stack is a complete wish. Lists and maps may be empty, and every name in it
// was checked for its form.
type Stack struct {
	Name     string    `json:"name"`
	Services []Service `json:"services"` // in the order in which they start
	Networks []Network `json:"networks"`
	Volumes  []Volume  `json:"volumes"`
}

type Service struct {
	Name      string `json:"name"`
	Image     string `json:"image,omitempty"`
	Build     *Build `json:"build,omitempty"`
	Pull      string `json:"pull,omitempty"` // missing (default), always, never
	Platform  string `json:"platform,omitempty"`
	Container string `json:"container,omitempty"` // a name of its own

	// nil leaves what the image says; an empty list removes it.
	Command    *[]string         `json:"command,omitempty"`
	Entrypoint *[]string         `json:"entrypoint,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	// Hidden names variables whose value comes from a secret.
	Hidden []string          `json:"hidden,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`

	Ports       []Port   `json:"ports,omitempty"`
	Expose      []string `json:"expose,omitempty"` // 80/tcp
	Mounts      []Mount  `json:"mounts,omitempty"`
	Networks    []Attach `json:"networks,omitempty"`
	NetworkMode string   `json:"networkMode,omitempty"` // none, host, bridge, service:x, container:x
	Needs       []Need   `json:"needs,omitempty"`
	Health      *Health  `json:"health,omitempty"`
	Restart     string   `json:"restart,omitempty"` // no, always, unless-stopped, on-failure
	Retries     int      `json:"retries,omitempty"`
	Files       []Given  `json:"files,omitempty"`

	User       string            `json:"user,omitempty"`
	WorkingDir string            `json:"workingDir,omitempty"`
	Hostname   string            `json:"hostname,omitempty"`
	Domainname string            `json:"domainname,omitempty"`
	ReadOnly   bool              `json:"readOnly,omitempty"`
	Init       *bool             `json:"init,omitempty"`
	TTY        bool              `json:"tty,omitempty"`
	Stdin      bool              `json:"stdin,omitempty"`
	StopSignal string            `json:"stopSignal,omitempty"`
	StopSec    *int              `json:"stopSec,omitempty"`
	ExtraHosts []string          `json:"extraHosts,omitempty"`
	DNS        []string          `json:"dns,omitempty"`
	DNSSearch  []string          `json:"dnsSearch,omitempty"`
	DNSOptions []string          `json:"dnsOptions,omitempty"`
	Logging    *Logging          `json:"logging,omitempty"`
	Sysctls    map[string]string `json:"sysctls,omitempty"`
	Ulimits    []Ulimit          `json:"ulimits,omitempty"`
	Groups     []string          `json:"groups,omitempty"`

	Memory      int64   `json:"memory,omitempty"`
	MemoryLeast int64   `json:"memoryLeast,omitempty"` // reservation
	MemorySwap  int64   `json:"memorySwap,omitempty"`
	ShmSize     int64   `json:"shmSize,omitempty"`
	CPUs        float64 `json:"cpus,omitempty"`
	CPUShares   int64   `json:"cpuShares,omitempty"`
	CPUSet      string  `json:"cpuSet,omitempty"`
	Pids        int64   `json:"pids,omitempty"`
	OOMScore    int     `json:"oomScore,omitempty"`
	GPUs        *int    `json:"gpus,omitempty"` // -1: all

	// What the guard is there for.
	Privileged bool     `json:"privileged,omitempty"`
	CapAdd     []string `json:"capAdd,omitempty"`
	CapDrop    []string `json:"capDrop,omitempty"`
	Security   []string `json:"security,omitempty"`
	Devices    []Device `json:"devices,omitempty"`
	PidMode    string   `json:"pidMode,omitempty"`
	IpcMode    string   `json:"ipcMode,omitempty"`
	UTSMode    string   `json:"utsMode,omitempty"`
	UsernsMode string   `json:"usernsMode,omitempty"`
	Cgroup     string   `json:"cgroupParent,omitempty"`
	Runtime    string   `json:"runtime,omitempty"`
}

type Build struct {
	Context string            `json:"context"` // below the folder of the project
	File    string            `json:"file"`    // below the context
	Target  string            `json:"target,omitempty"`
	Args    map[string]string `json:"args,omitempty"`
}

type Port struct {
	Address  string `json:"address,omitempty"` // "" is every address
	Port     string `json:"port,omitempty"`    // on the server; "" lets the engine choose
	Inside   int    `json:"inside"`
	Protocol string `json:"protocol"`
}

// Kinds of a Mount.
const (
	Bind  = "bind"
	Named = "volume"
	Tmpfs = "tmpfs"
)

type Mount struct {
	Kind string `json:"kind"`
	// Source is an absolute path for a bind, the key of a Volume of the stack
	// for a named one, and empty for a volume without a name.
	Source      string `json:"source,omitempty"`
	Target      string `json:"target"`
	ReadOnly    bool   `json:"readOnly,omitempty"`
	NoCopy      bool   `json:"noCopy,omitempty"`
	Propagation string `json:"propagation,omitempty"`
	Size        int64  `json:"size,omitempty"`
	Mode        int    `json:"mode,omitempty"`
}

type Attach struct {
	Network string   `json:"network"` // key
	Aliases []string `json:"aliases,omitempty"`
	IPv4    string   `json:"ipv4,omitempty"`
	IPv6    string   `json:"ipv6,omitempty"`
}

// Conditions of a Need.
const (
	Started   = "started"
	Healthy   = "healthy"
	Completed = "completed"
)

type Need struct {
	Service  string `json:"service"`
	When     string `json:"when"`
	Optional bool   `json:"optional,omitempty"`
}

type Health struct {
	Off        bool     `json:"off,omitempty"`
	Test       []string `json:"test,omitempty"`
	IntervalMs int64    `json:"intervalMs,omitempty"`
	TimeoutMs  int64    `json:"timeoutMs,omitempty"`
	PeriodMs   int64    `json:"periodMs,omitempty"`
	FirstMs    int64    `json:"firstMs,omitempty"`
	Retries    int      `json:"retries,omitempty"`
}

// Given is a small file that NOVA puts into the container before it starts: a
// secret or a config.
type Given struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Mode    int    `json:"mode"`
	UID     int    `json:"uid,omitempty"`
	GID     int    `json:"gid,omitempty"`
	Secret  bool   `json:"secret,omitempty"`
}

type Logging struct {
	Driver  string            `json:"driver,omitempty"`
	Options map[string]string `json:"options,omitempty"`
}

type Ulimit struct {
	Name string `json:"name"`
	Soft int64  `json:"soft"`
	Hard int64  `json:"hard"`
}

type Device struct {
	Host   string `json:"host"`
	Inside string `json:"inside"`
	Rights string `json:"rights"`
}

type Network struct {
	Key      string            `json:"key"`
	Name     string            `json:"name"` // at the engine
	External bool              `json:"external,omitempty"`
	Driver   string            `json:"driver,omitempty"`
	Options  map[string]string `json:"options,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
	Internal bool              `json:"internal,omitempty"`
	IPv6     bool              `json:"ipv6,omitempty"`
	Ranges   []Range           `json:"ranges,omitempty"`
}

type Range struct {
	Subnet  string `json:"subnet,omitempty"`
	Gateway string `json:"gateway,omitempty"`
	Part    string `json:"part,omitempty"` // ip_range
}

type Volume struct {
	Key      string            `json:"key"`
	Name     string            `json:"name"`
	External bool              `json:"external,omitempty"`
	Driver   string            `json:"driver,omitempty"`
	Options  map[string]string `json:"options,omitempty"`
	Labels   map[string]string `json:"labels,omitempty"`
}

func (s *Stack) Service(name string) *Service {
	if i := slices.IndexFunc(s.Services, func(x Service) bool { return x.Name == name }); i >= 0 {
		return &s.Services[i]
	}
	return nil
}

func (s *Stack) Network(key string) *Network {
	if i := slices.IndexFunc(s.Networks, func(x Network) bool { return x.Key == key }); i >= 0 {
		return &s.Networks[i]
	}
	return nil
}

func (s *Stack) Volume(key string) *Volume {
	if i := slices.IndexFunc(s.Volumes, func(x Volume) bool { return x.Key == key }); i >= 0 {
		return &s.Volumes[i]
	}
	return nil
}

// ContainerName is the one that a service gets at the engine.
func (s *Stack) ContainerName(x *Service) string {
	if x.Container != "" {
		return x.Container
	}
	return s.Name + "-" + x.Name + "-1"
}

// order sorts services so that what others need comes first. It names the
// services of a circle.
func order(l []Service) (out []Service, circle []string) {
	at := map[string]int{}
	for i, x := range l {
		at[x.Name] = i
	}
	state := make([]int, len(l)) // 1: being looked at, 2: done
	var path []string
	var put func(i int) bool
	put = func(i int) bool {
		switch state[i] {
		case 2:
			return true
		case 1:
			circle = append(slices.Clone(path[slices.Index(path, l[i].Name):]), l[i].Name)
			return false
		}
		state[i], path = 1, append(path, l[i].Name)
		for _, n := range l[i].Needs {
			if j, ok := at[n.Service]; ok && !put(j) {
				return false
			}
		}
		state[i], path = 2, path[:len(path)-1]
		out = append(out, l[i])
		return true
	}
	for i := range l {
		if !put(i) {
			return l, circle
		}
	}
	return out, nil
}
