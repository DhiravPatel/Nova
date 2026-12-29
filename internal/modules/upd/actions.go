package upd

import (
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/upd"
	"github.com/nova-desktop/nova/internal/updater"
)

type Status struct {
	Version        string            `json:"version"`
	Channel        string            `json:"channel"`
	Repository     string            `json:"repository"`
	Updates        bool              `json:"updates"`             // this build can check versions
	CheckedAt      *time.Time        `json:"checkedAt,omitempty"` // last list that was accepted
	Problem        string            `json:"problem,omitempty"`   // UPD-01-E1 with the days filled in
	Detail         string            `json:"detail,omitempty"`
	SupportedUntil *time.Time        `json:"supportedUntil,omitempty"`
	Unsupported    bool              `json:"unsupported"`
	Offer          *updater.Version  `json:"offer,omitempty"`
	Notices        []Told            `json:"notices"`
	Update         *updater.State    `json:"update,omitempty"`
	Previous       *updater.Previous `json:"previous,omitempty"`
}

type versionIn struct {
	Version string `json:"version"`
}

func (v versionIn) Object() core.Object {
	return core.Object{Kind: "version", ID: v.Version, Name: v.Version}
}

type installIn struct {
	Version      string `json:"version"`
	WatchMinutes int    `json:"watchMinutes"` // 0: as in the settings
}

func (v installIn) Object() core.Object { return versionIn{v.Version}.Object() }

type noticeIn struct {
	ID string `json:"id"`
}

type healthOut struct {
	Version string `json:"version"`
	Files   int    `json:"files"`
}

func (m *module) actions() {
	k := m.k
	core.Handle(k, core.Action{Name: "upd.status", Feature: "UPD-01"}, func(c *core.Ctx, _ struct{}) (Status, error) { return m.status(c) })
	core.Handle(k, core.Action{Name: "upd.check", Feature: "UPD-01", Timeout: 100 * time.Second}, func(c *core.Ctx, _ struct{}) (Status, error) {
		if _, err := core.Call[struct{}](c, c.Helper(), helper.OpFetch, helper.FetchIn{What: "all"}); err != nil {
			return Status{}, err
		}
		m.look(c)
		return m.status(c)
	})
	core.Handle(k, core.Action{Name: "upd.upload-list", Feature: "UPD-01", Risk: core.Change}, func(c *core.Ctx, in helper.ListIn) (Status, error) {
		if _, err := core.Call[struct{}](c, c.Helper(), helper.OpList, in); err != nil {
			return Status{}, err
		}
		c.Note("list", in.What)
		m.look(c)
		return m.status(c)
	})
	core.Handle(k, core.Action{Name: "upd.install", Feature: "UPD-02"}, func(c *core.Ctx, in installIn) (core.JobInfo, error) {
		st, err := updater.LoadStatus(k.Dirs)
		if err != nil {
			return core.JobInfo{}, err
		}
		if in.WatchMinutes == 0 {
			in.WatchMinutes = k.Settings.Int(keyWatch)
		}
		if in.WatchMinutes < 2 || in.WatchMinutes > 60 {
			return core.JobInfo{}, fault.Invalid("watchMinutes", "Enter 2 to 60 minutes.")
		}
		if o := st.Offer(k.Version, m.release().Channel); o == nil || o.Version != in.Version {
			return core.JobInfo{}, fault.New(409, "UPD-NOT-OFFERED", "This version is not offered for this server.", "Check for new versions and choose the one that is shown.")
		}
		c.Note("from", k.Version)
		c.Note("to", in.Version)
		return m.start(c, updater.Task{Do: "install", Version: in.Version, WatchMin: in.WatchMinutes})
	})
	core.Handle(k, core.Action{Name: "upd.back", Feature: "UPD-02"}, func(c *core.Ctx, in versionIn) (core.JobInfo, error) {
		st, err := updater.LoadStatus(k.Dirs)
		if err != nil {
			return core.JobInfo{}, err
		}
		if p := st.Previous; p == nil || p.Version != in.Version || !m.now().Before(p.Until) {
			return core.JobInfo{}, fault.New(409, "UPD-NO-WAY-BACK", "This version is not stored any more.", "The version before an update is kept for 30 days.")
		}
		c.Note("from", k.Version)
		c.Note("to", in.Version)
		return m.start(c, updater.Task{Do: "back", Version: in.Version, WatchMin: k.Settings.Int(keyWatch)})
	})
	// Lifting a measure opens a function with a known hole.
	core.Handle(k, core.Action{Name: "upd.lift", Feature: "UPD-04", Risk: core.Change}, func(c *core.Ctx, in noticeIn) (Status, error) {
		st, err := updater.LoadStatus(k.Dirs)
		if err != nil {
			return Status{}, err
		}
		for _, n := range m.notices(st) {
			if n.ID == in.ID {
				c.Note("notice", n.ID)
				if err := m.setFact(c, "lifted:"+n.ID, core.Now()); err != nil {
					return Status{}, err
				}
				m.look(c)
				return m.status(c)
			}
		}
		return Status{}, fault.NotFound()
	})
	// The closing check of an installation and of an update: a real wish that
	// passes from the console through Core to the helper and back.
	core.Handle(k, core.Action{Name: "upd.health", Feature: "UPD-02", Permission: core.Local, Risk: core.View, Fresh: core.No}, func(c *core.Ctx, _ struct{}) (healthOut, error) {
		if err := k.Records.Read().PingContext(c); err != nil {
			return healthOut{}, err
		}
		v, err := core.Call[helper.VerifyOut](c, c.Helper(), helper.OpVerify, helper.VerifyIn{Quick: true})
		if err != nil {
			return healthOut{}, err
		}
		if len(v.Changed) > 0 {
			return healthOut{}, fault.New(500, "FILES-MISSING", "Files of NOVA are missing.", "Install the package again.").WithDetail(v.Changed[0])
		}
		return healthOut{Version: k.Version, Files: v.Files}, nil
	})
}

func (m *module) status(c *core.Ctx) (Status, error) {
	st, err := updater.LoadStatus(m.k.Dirs)
	if err != nil {
		return Status{}, err
	}
	rel := m.release()
	_, kerr := updater.ParseKey(rel.VersionsKey)
	out := Status{Version: m.k.Version, Channel: rel.Channel, Repository: rel.Repository, Updates: kerr == nil,
		Offer: st.Offer(m.k.Version, rel.Channel), Notices: m.notices(st), Previous: st.Previous, Detail: st.VersionsError}
	if out.Previous != nil && !m.now().Before(out.Previous.Until) {
		out.Previous = nil
	}
	if !st.VersionsAt.IsZero() {
		out.CheckedAt = &st.VersionsAt
	}
	if st.VersionsError != "" {
		out.Problem = "The list of versions was never seen."
		if days := int(m.now().Sub(st.VersionsAt).Hours() / 24); !st.VersionsAt.IsZero() {
			out.Problem = lastSeen(days)
		}
	}
	if own := st.List.Find(m.k.Version); own != nil && !own.SupportedUntil.IsZero() {
		out.SupportedUntil = &own.SupportedUntil
		out.Unsupported = m.now().After(own.SupportedUntil)
	}
	choice := m.k.Settings.String(keyCritical)
	for i := range out.Notices {
		m.measure(c, &out.Notices[i], choice, out.Offer)
	}
	s, err := updater.LoadState(m.k.Dirs)
	if err != nil {
		return out, err
	}
	if s.ID != "" {
		out.Update = &s
	}
	return out, nil
}

// lastSeen is UPD-01-E1, whose text in the specification names nine days.
func lastSeen(days int) string {
	t := fault.Spec("UPD-01-E1").Message
	switch days {
	case 0:
		return strings.Replace(t, "9 days ago", "today", 1)
	case 1:
		return strings.Replace(t, "9 days", "1 day", 1)
	}
	return strings.Replace(t, "9 days", strconv.Itoa(days)+" days", 1)
}
