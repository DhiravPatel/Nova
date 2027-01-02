package sto

import (
	"cmp"
	"context"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

// uses are what a new disk can be for, with the place that is suggested.
var uses = map[string]string{"": "/srv/disk", "projects": "/srv/projects", "databases": "/srv/databases", "containers": "/srv/containers", "copies": "/srv/copies"}

type devicesIn struct {
	// Again asks the disks for their size once more.
	Again bool `json:"again,omitempty"`
}

type devicesOut struct {
	*stoapi.Devices
	// Places are free places for a new disk, by use; "" is no special use.
	Places map[string]Name `json:"places"`
	// Advice is the suggested size of the swap space, in bytes.
	Advice int64 `json:"advice"`
	// Week is how the swap space was used in the last seven days.
	Week week `json:"week"`
}

type week struct {
	// Hours with measurements, and those with much in the swap space.
	Hours int   `json:"hours"`
	Busy  int   `json:"busy"`
	Most  int64 `json:"most"`
	// Constant: it is in use nearly all the time, a sign of too little memory.
	Constant bool `json:"constant,omitempty"`
}

// deviceIn names a device as it was shown.
type deviceIn struct {
	Device string `json:"device"`
	Size   int64  `json:"size"`
	Mark   string `json:"mark"`
}

func (i deviceIn) Object() core.Object {
	return core.Object{Kind: "disk", ID: i.Device, Name: i.Device}
}

type addIn struct {
	deviceIn
	Kind  string `json:"kind"`
	Place Name   `json:"place"`
	Use   string `json:"use,omitempty"` // projects, databases, containers, copies
}

type mountIn struct {
	deviceIn
	Place Name `json:"place"`
}

type unmountIn struct {
	Place Name `json:"place"`
}

func (i unmountIn) Object() core.Object {
	return core.Object{Kind: "disk", ID: i.Place.Wire(), Name: i.Place.Display()}
}

type growIn struct {
	Device string `json:"device"`
	Mark   string `json:"mark"`
	// Place is where the disk is mounted: the name that people know.
	Place Name `json:"place"`
	// More bytes than now. 0 uses everything.
	More int64 `json:"more,omitempty"`
}

func (i growIn) Object() core.Object {
	return core.Object{Kind: "disk", ID: i.Place.Wire(), Name: i.Place.Display()}
}

type swapIn struct{ stoapi.SwapIn }

func (swapIn) Object() core.Object { return core.Object{Kind: "disk", Name: "swap space"} }

type swapOut struct {
	stoapi.Swap
	// Before is the way back.
	Before stoapi.SwapIn `json:"before"`
}

// preparing registers STO-05, STO-06 and STO-08. The helper looks at the
// devices again before every change; nothing here decides what is safe.
func (m *module) preparing() {
	k := m.k
	core.Handle(k, core.Action{Name: "disks.devices", Feature: "STO-05", Permission: "storage.read", Risk: core.View, Fresh: core.No}, m.devices)
	core.Handle(k, core.Action{Name: "disks.add", Feature: "STO-05"}, m.add)
	core.Handle(k, core.Action{Name: "disks.mount", Feature: "STO-05"}, m.mount)
	core.Handle(k, core.Action{Name: "disks.unmount", Feature: "STO-05", Timeout: 3 * time.Minute}, m.unmount)
	core.Handle(k, core.Action{Name: "disks.grow", Feature: "STO-06"}, m.grow)
	core.Handle(k, core.Action{Name: "disks.swap", Feature: "STO-08"}, m.swap)
}

// job starts a job whose end is recorded as well, because what really came of
// the wish is only known then. Only one job changes disks at a time.
func (m *module) job(c *core.Ctx, spec core.JobSpec, fn func(j *core.Job, note core.Data) (any, error)) (core.JobInfo, error) {
	spec.Locks = append(spec.Locks, "disks")
	return m.k.Jobs.Start(c, spec, func(j *core.Job) (any, error) {
		note := core.Data{}
		out, err := fn(j, note)
		phase := "done"
		if err != nil {
			phase, note["error"] = "failed", fault.From(err).Code
		}
		m.stale()
		if lost := j.Ctx.With(context.WithoutCancel(j.Ctx)).Record(phase, note); err == nil {
			err = lost
		}
		return out, err
	})
}

func (m *module) devices(c *core.Ctx, in devicesIn) (*devicesOut, error) {
	d, err := core.Call[*stoapi.Devices](c, c.Helper(), stoapi.OpDevices, stoapi.DevicesIn{Again: in.Again})
	if err != nil {
		return nil, err
	}
	if d.Blocks == nil {
		d.Blocks = []stoapi.Block{}
	}
	for i := range d.Blocks {
		if d.Blocks[i].Mounts == nil {
			d.Blocks[i].Mounts = []Name{}
		}
	}
	if d.Kinds == nil {
		d.Kinds = []string{}
	}
	return &devicesOut{Devices: d, Places: places(d.Blocks), Advice: advice(d.Swap), Week: m.week(c, d.Swap.Total)}, nil
}

// places suggests a folder for each use that no disk has yet. Whether it is
// empty is looked at by the helper.
func places(bs []stoapi.Block) map[string]Name {
	taken := func(p string) bool {
		return slices.ContainsFunc(bs, func(b stoapi.Block) bool { return slices.Contains(b.Mounts, Name(p)) })
	}
	out := map[string]Name{}
	for use, p := range uses {
		at := p
		if use == "" {
			at += "1"
		}
		for n := 2; taken(at); n++ {
			at = p + strconv.Itoa(n)
		}
		out[use] = Name(at)
	}
	return out
}

// advice is as much as the memory, from one to four gigabytes: enough for a
// peak, and not so much that a server crawls for an hour before it fails.
func advice(s stoapi.Swap) int64 {
	const mib, step = 1 << 20, 256 << 20
	want := min(max(s.Memory, 1<<30), 4<<30)
	want = (want + step - 1) / step * step
	if s.Most < want {
		want = s.Most / step * step
	}
	return max(want, 256*mib)
}

func (i deviceIn) check() error {
	if i.Device == "" || len(i.Device) > 64 || strings.ContainsFunc(i.Device, func(r rune) bool { return r <= ' ' || r >= 0x7f || r == '/' }) || i.Device == "." || i.Device == ".." {
		return fault.Invalid("device", "Choose a disk from the list.")
	}
	if i.Mark == "" || i.Size <= 0 {
		return fault.Invalid("mark", "Look at the disk before you decide.")
	}
	return nil
}

// checkPlace is the first look; the helper knows which folders may be used.
func checkPlace(p Name) error {
	if err := p.CheckPath(); err != nil || p == "/" || path.Clean(string(p)) != string(p) {
		return fault.Invalid("place", "Choose a folder, for example /srv/disk1.")
	}
	return nil
}

func (m *module) add(c *core.Ctx, in addIn) (core.JobInfo, error) {
	if err := cmp.Or(in.check(), checkPlace(in.Place)); err != nil {
		return core.JobInfo{}, err
	}
	if _, ok := uses[in.Use]; !ok {
		return core.JobInfo{}, fault.Invalid("use", "Choose projects, databases, containers or copies.")
	}
	if !slices.Contains([]string{"ext4", "xfs", "btrfs"}, in.Kind) {
		return core.JobInfo{}, fault.Invalid("kind", "Choose one of the suggested file systems.")
	}
	owner := "" // root
	if in.Use == "projects" || in.Use == "copies" {
		owner = c.Person.Account
	}
	return m.job(c, core.JobSpec{Kind: "disks.add", Title: "Prepare the disk " + in.Device, Object: in.Object()}, func(j *core.Job, note core.Data) (any, error) {
		note["device"], note["size"], note["fileSystem"], note["place"] = in.Device, in.Size, in.Kind, in.Place
		j.Step("Creating the file system and testing the entry for the next start")
		out, err := core.Call[*stoapi.Mounted](j.Ctx, j.Helper(), stoapi.OpFormat, stoapi.FormatIn{Device: in.Device, Size: in.Size, Mark: in.Mark, Kind: in.Kind, Place: in.Place, Account: owner})
		if err != nil {
			return nil, err
		}
		j.EmitFor("disk.added", in.Object(), core.Data{"device": out.Device, "size": out.Size, "place": out.Place, "use": in.Use})
		return out, nil
	})
}

func (m *module) mount(c *core.Ctx, in mountIn) (core.JobInfo, error) {
	if err := cmp.Or(in.check(), checkPlace(in.Place)); err != nil {
		return core.JobInfo{}, err
	}
	return m.job(c, core.JobSpec{Kind: "disks.mount", Title: "Mount the disk " + in.Device, Object: in.Object()}, func(j *core.Job, note core.Data) (any, error) {
		note["device"], note["size"], note["place"] = in.Device, in.Size, in.Place
		out, err := core.Call[*stoapi.Mounted](j.Ctx, j.Helper(), stoapi.OpMount, stoapi.MountIn{Device: in.Device, Size: in.Size, Mark: in.Mark, Place: in.Place})
		if err != nil {
			return nil, err
		}
		note["fileSystem"] = out.Kind
		if out.Corrected {
			note["corrected"] = true
		}
		j.EmitFor("disk.added", in.Object(), core.Data{"device": out.Device, "size": out.Size, "place": out.Place})
		return out, nil
	})
}

func (m *module) unmount(c *core.Ctx, in unmountIn) (*stoapi.Mounted, error) {
	if err := checkPlace(in.Place); err != nil {
		return nil, err
	}
	out, err := core.Call[*stoapi.Mounted](c, c.Helper(), stoapi.OpUnmount, stoapi.UnmountIn{Place: in.Place})
	if err != nil {
		return nil, err
	}
	c.Note("device", out.Device)
	c.Note("place", in.Place)
	m.stale()
	return out, nil
}

func (m *module) grow(c *core.Ctx, in growIn) (core.JobInfo, error) {
	if err := (deviceIn{in.Device, 1, in.Mark}).check(); err != nil {
		return core.JobInfo{}, err
	}
	if err := in.Place.CheckPath(); err != nil {
		return core.JobInfo{}, err
	}
	if in.More < 0 {
		return core.JobInfo{}, fault.Invalid("more", "Choose all or a part of the new space.")
	}
	// The name that was typed has to be the one of this device.
	d, err := core.Call[*stoapi.Devices](c, c.Helper(), stoapi.OpDevices, stoapi.DevicesIn{})
	if err != nil {
		return core.JobInfo{}, err
	}
	i := slices.IndexFunc(d.Blocks, func(b stoapi.Block) bool { return b.Name == in.Device })
	if i < 0 || !slices.Contains(d.Blocks[i].Mounts, in.Place) {
		return core.JobInfo{}, fault.New(409, "STO-CHANGED", "This disk is not in the state that was shown.", "Look at it again before you decide.")
	}
	return m.job(c, core.JobSpec{Kind: "disks.grow", Title: "Enlarge " + in.Place.Display(), Object: in.Object()}, func(j *core.Job, note core.Data) (any, error) {
		note["device"] = in.Device
		out, err := core.Call[*stoapi.Grown](j.Ctx, j.Helper(), stoapi.OpGrow, stoapi.GrowIn{Device: in.Device, Mark: in.Mark, More: in.More})
		if err != nil {
			return nil, err
		}
		note["before"], note["after"] = out.Before, out.After
		j.EmitFor("disk.grown", in.Object(), core.Data{"disk": out.Device, "before": out.Before, "after": out.After})
		return out, nil
	})
}

func (m *module) swap(c *core.Ctx, in swapIn) (core.JobInfo, error) {
	if in.Size != 0 && (in.Size < 256<<20 || in.Size > 8<<30 || in.Size%(1<<20) != 0) {
		return core.JobInfo{}, fault.Invalid("size", "Choose 256 MB to 8 GB.")
	}
	return m.job(c, core.JobSpec{Kind: "disks.swap", Title: "Change the swap space", Object: in.Object()}, func(j *core.Job, note core.Data) (any, error) {
		note["size"], note["onlyInEmergency"] = in.Size, in.Rare
		was, err := core.Call[*stoapi.Devices](j.Ctx, j.Helper(), stoapi.OpDevices, stoapi.DevicesIn{})
		if err != nil {
			return nil, err
		}
		note["before"] = was.Swap.Own
		now, err := core.Call[stoapi.Swap](j.Ctx, j.Helper(), stoapi.OpSwap, in.SwapIn)
		if err != nil {
			return nil, err
		}
		return swapOut{now, stoapi.SwapIn{Size: was.Swap.Own, Rare: was.Swap.Rare}}, nil
	})
}

// ---- how much the swap space is used ---------------------------------------

// swapNow reads what everybody may read.
func swapNow() (used, total int64, ok bool) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	v := map[string]int64{}
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) >= 2 && strings.HasPrefix(f[0], "Swap") {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			v[f[0]] = n << 10
		}
	}
	return v["SwapTotal:"] - v["SwapFree:"], v["SwapTotal:"], true
}

// noteSwap keeps the least of each hour: what stays there all the time is the
// sign of too little memory, and a short peak is not.
func (m *module) noteSwap(ctx context.Context) {
	used, total, ok := m.swapNow()
	if !ok {
		return
	}
	hour := m.now().UTC().Format("2006-01-02T15")
	_, _ = m.k.Volatile.Exec(ctx, `INSERT INTO sto_swap VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET least=min(least, excluded.least), most=max(most, excluded.most), total=excluded.total`, hour, used, used, total)
	_, _ = m.k.Volatile.Exec(ctx, `DELETE FROM sto_swap WHERE hour < ?`, m.now().UTC().AddDate(0, 0, -8).Format("2006-01-02T15"))
}

func (m *module) week(ctx context.Context, total int64) (w week) {
	// Much is a quarter of the swap space, and at least 128 MB.
	much := max(total/4, 128<<20)
	err := m.k.Volatile.Read().QueryRowContext(ctx, `SELECT count(*), coalesce(sum(least >= ?), 0), coalesce(max(most), 0) FROM sto_swap WHERE hour >= ? AND total > 0`,
		much, m.now().UTC().AddDate(0, 0, -7).Format("2006-01-02T15")).Scan(&w.Hours, &w.Busy, &w.Most)
	if err != nil {
		return week{}
	}
	w.Constant = total > 0 && w.Hours >= 24 && w.Busy*10 >= w.Hours*8
	return w
}
