package setmod

import (
	"context"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
)

const (
	mib      = 1 << 20
	lowBelow = 1536 * mib // SET-08: automatic below 1.5 GB
	tooFull  = 40 * mib
)

// memory looks at the machine once, without a lasting meter.
func memory() (total, available uint64) {
	s, err := meter.New()
	if err != nil {
		return 0, 0
	}
	defer s.Close()
	total = s.Machine().Memory
	if x, err := s.Read(); err == nil {
		if used := x.Get(meter.MemUsed); used >= 0 && uint64(used) < total {
			available = total - uint64(used)
		}
	}
	return total, available
}

// wanted follows the choice; the size only decides in automatic mode. It is
// unknown where the machine cannot be measured.
func (m *module) wanted() (low, known bool) {
	switch m.k.Settings.String(keyLow) {
	case "on":
		return true, true
	case "off":
		return false, true
	}
	return m.total > 0 && m.total < lowBelow, m.total > 0
}

func (m *module) low() bool { m.lowMu.Lock(); defer m.lowMu.Unlock(); return m.isLow }

// apply makes the choice effective in this process. The monitor and others
// read the setting themselves.
func (m *module) apply(ctx context.Context) {
	m.lowMu.Lock()
	defer m.lowMu.Unlock()
	low, _ := m.wanted()
	if low == m.isLow {
		return
	}
	for _, s := range []*core.Store{m.k.Records, m.k.Volatile} {
		if err := s.Small(ctx, low); err != nil {
			m.k.Log.Warn("the store did not change its memory", "err", err)
			return
		}
	}
	if m.isLow = low; low {
		debug.SetGCPercent(40)
		debug.FreeOSMemory()
	} else {
		debug.SetGCPercent(100)
	}
}

// Decision is one part of the mode, with its value in both.
type Decision struct {
	ID     string `json:"id"`
	Normal int    `json:"normal"`
	Low    int    `json:"low"`
	Unit   string `json:"unit"`
}

// MemoryOut lists everything the mode does, so that a difference between two
// servers can be explained.
type MemoryOut struct {
	Mode      string       `json:"mode"`
	Low       bool         `json:"low"`
	Below     uint64       `json:"below"`
	Total     uint64       `json:"total,omitempty"`
	Available uint64       `json:"available,omitempty"`
	Own       uint64       `json:"own"` // what the core itself holds now
	Suggest   string       `json:"suggest,omitempty"`
	Short     *fault.Fault `json:"short,omitempty"`
	Decisions []Decision   `json:"decisions"`
}

type ModeIn struct {
	Mode string `json:"mode"`
}

func (ModeIn) Object() core.Object { return SetIn{Key: keyLow}.Object() }

func own() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64() - s[1].Value.Uint64()
}

func (m *module) memoryNow() MemoryOut {
	low, _ := m.wanted()
	o := MemoryOut{Mode: m.k.Settings.String(keyLow), Low: low, Below: lowBelow, Own: own()}
	o.Total, o.Available = m.memory()
	if o.Mode == "on" && o.Total >= lowBelow {
		o.Suggest = "automatic" // the machine is large enough for everything
	}
	if o.Available > 0 && o.Available <= tooFull {
		f := fault.Spec("SET-08-E1")
		f.Message = replaceSize(f.Message, o.Available/mib)
		o.Short = f.With("available", o.Available)
	}
	normal := 5
	if d, ok := m.k.Settings.Def("mon.measuring-interval"); ok {
		normal = m.k.Settings.Int(d.Key)
		slow := normal
		if _, chosen := m.k.Settings.Get("", d.Key); !chosen {
			slow = 15
		}
		o.Decisions = append(o.Decisions, Decision{"measuring", normal, slow, "s"})
	}
	o.Decisions = append(o.Decisions,
		Decision{"cache", 2000, 256, "KB"},
		Decision{"connections", 2, 1, ""},
		Decision{"garbage", 100, 40, "percent"})
	return o
}

func (m *module) registerMemory() {
	core.Handle(m.k, core.Action{Name: "settings.memory.get", Feature: "SET-08", Risk: core.View}, func(*core.Ctx, struct{}) (MemoryOut, error) { return m.memoryNow(), nil })
	core.Handle(m.k, core.Action{Name: "settings.memory.set", Feature: "SET-08"}, func(c *core.Ctx, in ModeIn) (MemoryOut, error) {
		old, err := m.k.Settings.Change(c, core.SettingWish{By: c.Person.ID, Key: keyLow, Value: in.Mode})
		if err != nil {
			return MemoryOut{}, err
		}
		c.Note("old", old)
		c.Note("new", in.Mode)
		return m.memoryNow(), nil
	})
}

// replaceSize puts the real number into the sentence of the catalogue.
func replaceSize(s string, mb uint64) string {
	return strings.Replace(s, "40", strconv.FormatUint(mb, 10), 1)
}
