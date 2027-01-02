package plans

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// The data of applications from the store (APP) and single volumes of
// containers (CTR-18) do not lie in the folder of a project. They take the same
// way as databases: one file of one moment, made by the module that knows them.

// The beginnings of identities tell whose they are.
const (
	AppData    = "app-"
	VolumeData = "volume-"
)

// beginning is "" for the databases of DBS.
func beginning(id string) string {
	for _, b := range []string{AppData, VolumeData} {
		if strings.HasPrefix(id, b) {
			return b
		}
	}
	return ""
}

// several asks DBS, APP and CTR, each about its own. A module that is not there
// is missing.
type several map[string]Databases

func (m *Module) databases() (Databases, bool) {
	l := several{}
	for b, name := range map[string]string{"": "bkp.databases", AppData: "bkp.apps", VolumeData: "bkp.volumes"} {
		if d, ok := core.Use[Databases](m.k, name); ok {
			l[b] = d
		}
	}
	return l, len(l) > 0
}

func (l several) of(id string) (Databases, error) {
	if d, ok := l[beginning(id)]; ok {
		return d, nil
	}
	return nil, fault.Unavailable("The part for this data")
}

func (l several) All(ctx context.Context) (out []Database) {
	for _, b := range []string{"", AppData, VolumeData} {
		if d, ok := l[b]; ok {
			out = append(out, d.All(ctx)...)
		}
	}
	return out
}

func (l several) Sees(p *core.Person, id string) bool {
	d, err := l.of(id)
	return err == nil && d.Sees(p, id)
}

func (l several) Dump(c *core.Ctx, id string, to io.Writer) (DatabaseInfo, error) {
	d, err := l.of(id)
	if err != nil {
		return DatabaseInfo{}, err
	}
	return d.Dump(c, id, to)
}

func (l several) Try(c *core.Ctx, id string, info DatabaseInfo, size int64, write func(io.Writer) error) (int64, error) {
	d, err := l.of(id)
	if err != nil {
		return -1, err
	}
	return d.Try(c, id, info, size, write)
}

func (l several) Beside(c *core.Ctx, id string, info DatabaseInfo, size int64, write func(io.Writer) error, project string) (string, error) {
	d, err := l.of(id)
	if err != nil {
		return "", err
	}
	return d.Beside(c, id, info, size, write, project)
}

// gone are databases of a plan that do not exist any more. Where a side gives
// no answer at all, nothing is known, and the plan must not lose them.
func gone(l []Database, id string) bool {
	answered := false
	for _, x := range l {
		if x.ID == id {
			return false
		}
		answered = answered || beginning(x.ID) == beginning(id)
	}
	return answered
}

// RunOne copies one of them now, for the module that knows it, which has asked
// for the rights. The copy is kept for 30 days, as others that were made by hand.
func (m *Module) RunOne(c *core.Ctx, id string) (core.JobInfo, error) {
	none := core.JobInfo{}
	d, ok := m.databases()
	if !ok {
		return none, fault.NotFound()
	}
	l := d.All(c)
	i := slices.IndexFunc(l, func(x Database) bool { return x.ID == id })
	if i < 0 {
		return none, fault.NotFound()
	}
	x := l[i]
	ts, err := m.usual(c, x.Project)
	if err != nil {
		return none, err
	}
	w := wish{why: "person", targets: ts, until: core.FormatTime(m.now().AddDate(0, 0, 30)), sources: []source{{kind: kindDatabase, id: x.ID, name: x.Name, project: x.Project, bytes: x.Bytes}}}
	if c.Person != nil {
		w.person = c.Person.ID
	}
	return m.start(c, w)
}
