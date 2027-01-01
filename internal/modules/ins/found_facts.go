package ins

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	scan "github.com/nova-desktop/nova/internal/worker/ins"
)

// The facts come from the modules that own them, through their own actions and
// with the rights of the person who searches. Only the fields that are needed
// here are read, so that no module depends on another one.

type portFact struct {
	Port    int    `json:"port"`
	Program string `json:"program"`
	Hidden  bool   `json:"hidden"`
	Certain bool   `json:"certain"`
	Unit    struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"unit"`
	Project *Ref `json:"project"`
}

type containerFact struct {
	Engine  string `json:"engine"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	Project string `json:"project"`
	Service string `json:"service"`
	Folder  string `json:"folder"`
	Status  string `json:"status"`
	Release *struct {
		App string `json:"app"`
	} `json:"release"`
	Ports []struct {
		Port     int    `json:"port"`
		Protocol string `json:"protocol"`
	} `json:"ports"`
}

type serviceFact struct {
	Unit     string `json:"unit"`
	Name     string `json:"name"`
	Title    string `json:"title"`
	Group    string `json:"group"`
	State    string `json:"state"`
	AtStart  string `json:"atStart"`
	Triggers []struct {
		Name  string `json:"name"`
		Armed bool   `json:"armed"`
	} `json:"triggers"`
}

type siteFact struct {
	File    string   `json:"file"`
	Line    int      `json:"line"`
	Names   []string `json:"names"`
	Ports   []int    `json:"ports"`
	Targets []string `json:"targets"`
}

type webFact struct {
	Kind    string `json:"kind"`
	Unit    string `json:"unit"`
	Running bool   `json:"running"`
	Broken  *struct {
		File string `json:"file"`
		Line int    `json:"line"`
	} `json:"broken"`
	Sites []siteFact `json:"sites"`
}

type databaseFact struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Version   string `json:"version"`
	Where     string `json:"where"`
	Name      string `json:"name"`
	Port      int    `json:"port"`
	Running   bool   `json:"running"`
	Path      string `json:"path"`
	Container string `json:"container"`
}

// Missing is a kind of things that could not be looked at.
type Missing struct {
	Kind string       `json:"kind"`
	Why  *fault.Fault `json:"why"`
}

type facts struct {
	projects   []scan.Project
	programs   []scan.Program
	units      []scan.Unit
	tasks      []scan.Task
	ports      []portFact
	containers []containerFact
	services   []serviceFact
	web        []webFact
	databases  []databaseFact
	missing    []Missing
	folders    int
	partial    bool
	kinds      []string
}

// copy is safe to read while more facts arrive: lists only grow.
func (f *facts) copy() facts { x := *f; x.missing = slices.Clone(f.missing); return x }

// gather asks all sources at the same time. What is slow or refused does not
// keep the others waiting.
func (m *Module) gather(c *core.Ctx, token string, s *search) {
	wants := func(k string) bool { return slices.Contains(s.in.Kinds, k) }
	s.change(func(f *facts) { f.kinds = s.in.Kinds })
	var wg sync.WaitGroup
	from := func(kind, permission string, fn func(*core.Ctx) error) {
		wg.Go(func() {
			if !c.Can(permission) {
				// Not asked at all, so that no refusal is recorded.
				s.change(func(f *facts) {
					f.missing = append(f.missing, Missing{kind, fault.New(403, "NO-PERMISSION", "Your role does not allow this.", "Ask an administrator.")})
				})
				return
			}
			ctx, stop := context.WithTimeout(c, time.Minute)
			defer stop()
			if err := fn(c.With(ctx)); err != nil && c.Err() == nil {
				s.change(func(f *facts) { f.missing = append(f.missing, Missing{kind, fault.From(err)}) })
			}
		})
	}
	wg.Go(func() {
		in := scan.In{Folders: s.in.Folders, Home: slices.Contains(s.in.Where, "home"), Web: slices.Contains(s.in.Where, "web"), Files: wants(projects), Tasks: wants(schedules)}
		err := receive(c, in, func(b scan.Batch) {
			s.change(func(f *facts) {
				f.projects, f.programs, f.units, f.tasks = append(f.projects, b.Projects...), append(f.programs, b.Programs...), append(f.units, b.Units...), append(f.tasks, b.Tasks...)
				f.folders, f.partial = b.Folders, b.Partial
			})
		})
		if err != nil && c.Err() == nil {
			s.change(func(f *facts) { f.missing = append(f.missing, Missing{projects, fault.From(err)}) })
		}
	})
	from("ports", "ports.read", func(c *core.Ctx) error {
		o, err := wish[struct {
			Ports []portFact `json:"ports"`
		}](c, token, "ports.list", map[string]string{"show": "all"})
		s.change(func(f *facts) { f.ports = o.Ports })
		return err
	})
	if wants(containers) {
		from(containers, "containers.read", func(c *core.Ctx) error {
			for range 8 {
				o, err := wish[struct {
					Engines []struct {
						Loaded bool         `json:"loaded"`
						Fault  *fault.Fault `json:"fault"`
					} `json:"engines"`
					Rows []containerFact `json:"rows"`
				}](c, token, "containers.list", struct{}{})
				if err != nil {
					return err
				}
				s.change(func(f *facts) { f.containers = o.Rows })
				waits := false
				for _, e := range o.Engines {
					if e.Fault != nil {
						return e.Fault
					}
					waits = waits || !e.Loaded
				}
				if !waits {
					return nil
				}
				select { // the engine has not answered for the first time
				case <-c.Done():
					return c.Err()
				case <-time.After(time.Second):
				}
			}
			return nil
		})
	}
	if wants(services) || wants(schedules) {
		kind := services
		if !wants(services) {
			kind = schedules
		}
		from(kind, "services.read", func(c *core.Ctx) error {
			o, err := wish[struct {
				Services []serviceFact `json:"services"`
			}](c, token, "services.list", map[string]string{"group": "all"})
			s.change(func(f *facts) { f.services = o.Services })
			return err
		})
	}
	if wants(websites) {
		from(websites, "domains.read", func(c *core.Ctx) error {
			o, err := wish[struct {
				Servers []webFact `json:"servers"`
			}](c, token, "domains.find", struct{}{})
			s.change(func(f *facts) { f.web = o.Servers })
			return err
		})
	}
	if wants(databases) {
		from(databases, "databases.read", func(c *core.Ctx) error {
			o, err := wish[struct {
				Found []databaseFact `json:"found"`
			}](c, token, "databases.find", struct{}{})
			s.change(func(f *facts) { f.databases = o.Found })
			return err
		})
	}
	wg.Wait()
	s.mu.Lock()
	s.over = true
	s.mu.Unlock()
	s.change(nil)
}

// ---- names of ports ----------------------------------------------------------------

func serviceName(unit string) string {
	if unit != "" && !strings.Contains(unit, ".") {
		return unit + ".service"
	}
	return unit
}

var engineUnits = map[string]bool{"docker.service": true, "containerd.service": true, "podman.service": true, "podman.socket": true}

func sorted[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
