package broker

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
)

// Cleaning up (CTR-24). look names every single thing that could go and why.
// clean removes only what was named to it, and looks at each thing once more
// before: what began to be used in between, stays. The engine's own "remove
// everything" is never called.

const cleanLimit = 30 * time.Minute

// keepMark is a label with which a person says that something stays.
const keepMark = "org.nova.keep"

// cleanScene is everything that is needed to judge.
type cleanScene struct {
	crew     []crewman
	images   []imageRow
	networks []networkRow
	volumes  []volumeRow
	sizes    map[string]int64
}

func (e *engine) cleanScene(ctx context.Context, sizes bool) (s cleanScene, err error) {
	if s.crew, err = e.crew(ctx, sizes); err != nil {
		return
	}
	if s.images, err = e.imageRows(ctx); err != nil {
		return
	}
	if s.networks, err = e.networkRows(ctx); err != nil {
		return
	}
	if s.volumes, err = e.volumeRows(ctx); err != nil {
		return
	}
	if sizes {
		u, err := e.usage(ctx, "volume")
		if err != nil {
			return s, err
		}
		s.sizes = u.Volumes
	}
	return s, nil
}

func (s *cleanScene) spare(e *engine, ctx context.Context, days int) []api.Spare {
	out := []api.Spare{}
	old := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	for _, m := range s.crew {
		if m.State != "exited" && m.State != "created" && m.State != "dead" {
			continue
		}
		x := api.Spare{Kind: api.CleanContainers, ID: m.ID, Name: m.name(), Size: m.SizeRw, Why: "stopped", Project: cmp.Or(m.Labels[composeProject], m.Labels[api.LabelProject]), Labels: m.Labels}
		b, _, err := e.one(ctx, m.ID)
		if err != nil {
			continue // gone meanwhile
		}
		at, _ := time.Parse(time.RFC3339Nano, b.State.FinishedAt)
		if at.Year() < 1971 {
			at = time.Unix(m.Created, 0)
		}
		x.At, x.Code = at.UTC().Format(time.RFC3339), b.State.ExitCode
		_, database := known(b)
		switch {
		case m.release() != nil || m.Labels[api.LabelRelease] != "":
			x.Keep = "release"
		case strings.Contains(x.Name, api.KeptEnd):
			x.Keep = "replaced"
		case m.Labels[api.LabelDatabase] != "" || database:
			x.Keep = "database"
		case toolOf(m.Labels) != "":
			x.Keep = "tool"
		case m.Labels[keepMark] != "":
			x.Keep = "marked"
		case at.After(old):
			x.Keep = "young"
		}
		out = append(out, x)
	}
	for _, i := range s.images {
		if slices.ContainsFunc(s.crew, func(m crewman) bool { return m.ImageID == i.ID }) {
			continue
		}
		x := api.Spare{Kind: api.CleanImages, ID: i.ID, Name: i.ID[7:19], Size: i.Size, At: time.Unix(i.Created, 0).UTC().Format(time.RFC3339), Why: "no-container", Project: i.Labels[api.LabelProject], Labels: i.Labels}
		if i.SharedSize > 0 {
			x.Size -= i.SharedSize
		}
		if len(i.RepoTags) > 0 {
			x.Name = strings.Join(i.RepoTags, ", ")
		} else {
			x.Why = "nameless"
		}
		at := time.Unix(i.Created, 0)
		// Created is the day on which the publisher built it. When it came
		// here is only known from its last change, if the engine tells.
		var full struct {
			Metadata struct{ LastTagTime time.Time }
		}
		if e.read(ctx, "/images/"+i.ID+"/json", nil, &full) == nil && full.Metadata.LastTagTime.After(at) {
			at = full.Metadata.LastTagTime
			x.At = at.UTC().Format(time.RFC3339)
		}
		switch {
		case imageOwner(i.RepoTags) != nil || slices.ContainsFunc(i.RepoTags, func(t string) bool { return strings.HasPrefix(ownTag(t), ownImages) }):
			x.Keep = "release"
		case i.Labels[keepMark] != "":
			x.Keep = "marked"
		case at.After(old):
			x.Keep = "young"
		}
		out = append(out, x)
	}
	for _, v := range s.volumes {
		if len(usersOf(s.crew, v.Name, "")) > 0 {
			continue
		}
		x := api.Spare{Kind: api.CleanVolumes, ID: v.Name, Name: v.Name, Size: -1, At: moment(v.CreatedAt), Why: "no-container", Project: cmp.Or(v.Labels[composeProject], v.Labels[api.LabelProject]), Labels: v.Labels}
		if n, ok := s.sizes[v.Name]; ok {
			x.Size = n
		}
		if v.noName() {
			x.Why = "nameless"
		}
		switch {
		case v.release() != nil:
			x.Keep = "release"
		case v.Labels[api.LabelDatabase] != "":
			x.Keep = "database"
		case v.Labels[keepMark] != "":
			x.Keep = "marked"
		}
		out = append(out, x)
	}
	for _, n := range s.networks {
		if slices.Contains(builtIn, n.Name) || slices.ContainsFunc(s.crew, func(m crewman) bool {
			_, ok := m.NetworkSettings.Networks[n.Name]
			return ok || m.HostConfig.NetworkMode == n.Name || m.HostConfig.NetworkMode == n.ID
		}) {
			continue
		}
		x := api.Spare{Kind: api.CleanNetworks, ID: n.ID, Name: n.Name, At: moment(n.Created), Why: "no-member", Project: cmp.Or(n.Labels[composeProject], n.Labels[api.LabelProject]), Labels: n.Labels}
		at, _ := time.Parse(time.RFC3339Nano, n.Created)
		switch {
		case n.release() != nil:
			x.Keep = "release"
		case n.Labels[keepMark] != "":
			x.Keep = "marked"
		case at.After(old):
			x.Keep = "young"
		}
		out = append(out, x)
	}
	return out
}

func checkDays(n int) error {
	if n < 0 || n > 3650 {
		return fault.Invalid("days", "Choose 0 to 3650 days.")
	}
	return nil
}

func (b *broker) cleanLook(c *ops.Call, in api.CleanLookIn) (out api.CleanLookOut, err error) {
	out.Items = []api.Spare{}
	if err := checkDays(in.Days); err != nil {
		return out, err
	}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	s, err := e.cleanScene(c, true)
	if err != nil {
		return out, err
	}
	out.Items = s.spare(e, c, in.Days)
	u, err := e.usage(c, "build-cache")
	out.Store = u.StoreFree
	return out, err
}

func (b *broker) clean(c *ops.Call, in api.CleanIn) (out api.CleanOut, err error) {
	out.Removed, out.Stayed = []api.Spare{}, []api.Stayed{}
	if err := checkDays(in.Days); err != nil {
		return out, err
	}
	if len(in.Items) > 5000 {
		return out, fault.Invalid("items", "These are too many at once.")
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	done, err := b.turns.take(c, "clean:"+in.Engine)
	if err != nil {
		return out, err
	}
	defer done()
	ctx, cancel := context.WithTimeout(c, cleanLimit)
	defer cancel()
	before := e.room(c)
	// Containers first: they hold images, volumes and networks.
	for _, kind := range []string{api.CleanContainers, api.CleanImages, api.CleanNetworks, api.CleanVolumes} {
		var l []api.Choice
		for _, x := range in.Items {
			if x.Kind == kind {
				l = append(l, x)
			}
		}
		if len(l) == 0 {
			continue
		}
		s, err := e.cleanScene(ctx, false)
		if err != nil {
			return out, err
		}
		now := s.spare(e, ctx, in.Days)
		for _, x := range l {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			stay := func(why string) { out.Stayed = append(out.Stayed, api.Stayed{Choice: x, Why: why}) }
			i := slices.IndexFunc(now, func(y api.Spare) bool { return y.Kind == kind && y.ID == x.ID })
			switch {
			case i < 0:
				stay("used") // or gone
				continue
			case now[i].Keep != "" && (kind != api.CleanVolumes || now[i].Keep != "database"):
				// A volume of a database without container was chosen and
				// typed by a person; everything else stays protected.
				stay(now[i].Keep)
				continue
			case now[i].Name != x.Name:
				stay("renamed")
				continue
			}
			if err := b.cleanOne(ctx, e, in.Engine, now[i], &s); err != nil {
				var f *fault.Fault
				var r *refusal
				switch {
				case errors.As(err, &r) && r.status == http.StatusConflict, errors.As(err, &f) && f.Status == http.StatusConflict:
					stay("used")
				case ctx.Err() != nil:
					return out, ctx.Err()
				default:
					stay("failed")
				}
				continue
			}
			out.Removed = append(out.Removed, now[i])
		}
	}
	if in.Store {
		var got struct{ SpaceReclaimed int64 }
		q := url.Values{}
		if in.Days > 0 {
			q.Set("filters", jsonText(map[string][]string{"until": {strconv.Itoa(in.Days*24) + "h"}}))
		}
		if e.podman {
			out.Stayed = append(out.Stayed, api.Stayed{Choice: api.Choice{Kind: api.CleanStore, ID: "store", Name: "store"}, Why: "not-supported"})
		} else if err := e.cleanStore(ctx, q, &got); err != nil {
			out.Stayed = append(out.Stayed, api.Stayed{Choice: api.Choice{Kind: api.CleanStore, ID: "store", Name: "store"}, Why: "failed"})
		}
		out.Store = got.SpaceReclaimed
	}
	// What the engine counts is not what the disk gets: layers are shared.
	if after := e.room(c); before > 0 && after > 0 {
		out.Freed = max(after-before, 0)
	} else {
		out.Freed = out.Store
		for _, x := range out.Removed {
			out.Freed += max(x.Size, 0)
		}
	}
	return out, nil
}

func (e *engine) cleanStore(ctx context.Context, q url.Values, out any) error {
	res, err := e.send(ctx, http.MethodPost, "/build/prune", q)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return readJSON(res.Body, out)
}

func (b *broker) cleanOne(ctx context.Context, e *engine, kind string, x api.Spare, s *cleanScene) error {
	switch x.Kind {
	case api.CleanContainers:
		// Without force, so one that began to run stays; without v, so its
		// volumes stay and can be chosen by themselves.
		err := e.drop(ctx, "/containers/"+x.ID, nil)
		if absent(err) {
			return nil
		}
		return err
	case api.CleanImages:
		full, err := e.imageAll(ctx, x.ID)
		if absent(err) {
			return nil
		} else if err != nil {
			return err
		}
		i := slices.IndexFunc(s.images, func(y imageRow) bool { return y.ID == x.ID })
		_, err = e.dropImage(ctx, kind, full, s.images[i].RepoTags)
		return err
	case api.CleanVolumes:
		return b.dropVolume(ctx, e, kind, x.ID)
	}
	n := slices.IndexFunc(s.networks, func(y networkRow) bool { return y.ID == x.ID })
	return e.dropNetwork(ctx, kind, s.networks[n])
}
