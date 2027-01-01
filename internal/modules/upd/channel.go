package upd

import (
	"context"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/updater"
)

// Channels (UPD-03). The setting is the truth; the file of the release only
// gives the start value.
const keyChannel = "ins.installation-channel"

// notice is given this long before a channel or the support of a version ends.
const notice = 90 * 24 * time.Hour

var channels = []string{"stable", "long-term", "early", "nightly"}

func (m *module) firstChannel() string {
	if c := m.release().Channel; slices.Contains(channels, c) {
		return c
	}
	return channels[0]
}

func (m *module) channel() string { return m.k.Settings.String(keyChannel) }

// Brief is a version without its notes.
type Brief struct {
	Version        string    `json:"version"`
	Date           time.Time `json:"date"`
	SupportedUntil time.Time `json:"supportedUntil,omitzero"`
}

func brief(v *updater.Version) *Brief {
	if v == nil {
		return nil
	}
	return &Brief{v.Version, v.Date, v.SupportedUntil}
}

// Channel says what a channel has now, compared with this server.
type Channel struct {
	ID     string `json:"id"`
	Chosen bool   `json:"chosen"`
	Newest *Brief `json:"newest,omitempty"` // in the signed list
	Offer  *Brief `json:"offer,omitempty"`  // what choosing it would offer now
	// Behind: this server is newer than the channel (UPD-03-E1). The choice
	// takes effect when the channel has caught up.
	Behind  bool       `json:"behind"`
	Message string     `json:"message,omitempty"`
	Ends    *time.Time `json:"ends,omitempty"`
}

func (m *module) channelList(st updater.Status) []Channel {
	out := []Channel{}
	for _, id := range channels {
		c := Channel{ID: id, Chosen: id == m.channel(), Offer: brief(st.Offer(m.k.Version, id))}
		if st.List != nil {
			for i := range st.List.Versions {
				if v := &st.List.Versions[i]; v.Channel == id && (c.Newest == nil || updater.Compare(v.Version, c.Newest.Version) > 0) {
					c.Newest = brief(v)
				}
			}
			if t, ok := st.List.Ends[id]; ok {
				c.Ends = &t
			}
		}
		if c.Newest != nil && updater.Compare(m.k.Version, c.Newest.Version) > 0 {
			f := fault.Spec("UPD-03-E1")
			c.Behind, c.Message = true, f.Message+" "+f.Next
		}
		out = append(out, c)
	}
	return out
}

// channelEnds tells people 90 days before their channel ends, once.
func (m *module) channelEnds(ctx context.Context, st updater.Status) {
	if st.List == nil {
		return
	}
	id := m.channel()
	t, ok := st.List.Ends[id]
	if !ok || t.Sub(m.now()) > notice {
		return
	}
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok || !m.once(ctx, "ends:"+id+":"+t.Format(time.DateOnly)) {
		return
	}
	if err := d.TellAll(ctx, dsk.Note{Cause: "upd.channel:" + id, Kind: dsk.KindNews, Module: "UPD", Severity: dsk.Warning, Need: "server.update",
		Title: "The channel of NOVA's versions ends on " + t.Format("2 January 2006") + ".", Body: "Choose another channel in Updates before then. Until that day nothing changes."}); err != nil {
		m.k.Log.Warn("the end of a channel was not told", "err", err)
	}
}

type channelIn struct {
	Channel string `json:"channel"`
}

func (m *module) channelActions() {
	k := m.k
	k.Provide("upd.channel", m.channel)
	list := func() ([]Channel, error) {
		st, err := updater.LoadStatus(k.Dirs)
		return m.channelList(st), err
	}
	core.Handle(k, core.Action{Name: "upd.channels", Feature: "UPD-03", Risk: core.View}, func(*core.Ctx, struct{}) ([]Channel, error) { return list() })
	core.Handle(k, core.Action{Name: "upd.set-channel", Feature: "UPD-03"}, func(c *core.Ctx, in channelIn) ([]Channel, error) {
		if !slices.Contains(channels, in.Channel) {
			return nil, fault.Invalid("channel", "Choose stable, long-term, early or nightly.")
		}
		old, err := k.Settings.Set(c, c.Person.ID, "", keyChannel, in.Channel)
		if err != nil {
			return nil, err
		}
		c.Note("from", old)
		c.Note("to", in.Channel)
		return list()
	})
	// The console asks here, so that it offers the same as the browser.
	core.Handle(k, core.Action{Name: "upd.console-channel", Feature: "UPD-03", Permission: core.Local, Risk: core.View, Fresh: core.No}, func(*core.Ctx, struct{}) (string, error) { return m.channel(), nil })
}
