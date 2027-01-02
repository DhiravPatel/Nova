package broker

import (
	"archive/tar"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Removing (CTR-11): first what would be lost, then the container, and only
// those of its volumes that were named.

func (b *broker) holds(c *ops.Call, in api.Ref) (out api.HoldsOut, err error) {
	out = api.HoldsOut{Inside: -1, Some: []string{}, Volumes: []api.Held{}, Sharing: []string{}}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	x, _, err := e.same(c, in)
	if err != nil {
		return out, err
	}
	out.Running = x.State.Status == "running" || x.State.Status == "paused" || x.State.Status == "restarting"
	if out.Sharing, err = e.sharing(c, x); err != nil {
		return out, e.plainly(err)
	}
	var s struct{ SizeRw int64 }
	if err := e.slowly(c, "/containers/"+in.ID+"/json", url.Values{"size": {"1"}}, &s); err == nil {
		out.Inside = s.SizeRw
	} else if c.Err() != nil {
		return out, c.Err()
	}
	l, err := e.altered(c, in.ID)
	if err != nil {
		return out, err
	}
	out.Files = len(l)
	for _, f := range l[:min(len(l), 20)] {
		out.Some = append(out.Some, f.Path)
	}
	out.Volumes, err = e.held(c, x)
	return out, err
}

type altered struct {
	Path string
	Kind int // 0 changed, 1 added, 2 deleted
}

// passing are places for files that nobody misses.
var passing = []string{"/run", "/var/run", "/tmp", "/var/tmp", "/var/cache", "/dev", "/proc", "/sys"}

// altered are the files that differ from the image, without the folders that
// the engine names only because something in them has changed.
func (e *engine) altered(ctx context.Context, id string) ([]altered, error) {
	var l []altered
	if err := e.slowly(ctx, "/containers/"+id+"/changes", nil, &l); err != nil {
		var r *refusal
		if errors.As(err, &r) && r.status != http.StatusNotFound {
			return nil, nil // this way of storing cannot tell
		}
		return nil, e.plainly(err)
	}
	above := map[string]bool{}
	for _, x := range l {
		for d := path.Dir(x.Path); d != "/" && d != "." && !above[d]; d = path.Dir(d) {
			above[d] = true
		}
	}
	return slices.DeleteFunc(l, func(x altered) bool {
		return above[x.Path] || x.Kind == 2 || x.Path == "/" || slices.ContainsFunc(passing, func(d string) bool { return x.Path == d || strings.HasPrefix(x.Path, d+"/") })
	}), nil
}

func (e *engine) held(ctx context.Context, x body) ([]api.Held, error) {
	out := []api.Held{}
	for _, m := range x.Mounts {
		if m.Type == "volume" && m.Name != "" && !slices.ContainsFunc(out, func(h api.Held) bool { return h.Name == m.Name }) {
			out = append(out, api.Held{Name: m.Name, Target: m.Destination, Nameless: numbered.MatchString(m.Name), Size: -1, Users: []string{}})
		}
	}
	if len(out) == 0 {
		return out, nil
	}
	var all []struct {
		ID     string `json:"Id"`
		Names  []string
		Mounts []struct{ Type, Name string }
	}
	if err := e.read(ctx, "/containers/json", url.Values{"all": {"1"}}, &all); err != nil {
		return out, e.plainly(err)
	}
	var use struct {
		Volumes []struct {
			Name      string
			UsageData *struct{ Size int64 }
		}
	}
	_ = e.slowly(ctx, "/system/df", url.Values{"type": {"volume"}}, &use) // without it the size is not known
	for i := range out {
		h := &out[i]
		for _, o := range all {
			if o.ID != x.ID && len(o.Names) > 0 && slices.ContainsFunc(o.Mounts, func(m struct{ Type, Name string }) bool { return m.Type == "volume" && m.Name == h.Name }) {
				h.Users = append(h.Users, strings.TrimPrefix(o.Names[0], "/"))
			}
		}
		slices.Sort(h.Users)
		for _, v := range use.Volumes {
			if v.Name == h.Name && v.UsageData != nil {
				h.Size = v.UsageData.Size
			}
		}
	}
	return out, ctx.Err()
}

func (b *broker) remove(c *ops.Call, in api.RemoveIn) (out api.RemoveOut, err error) {
	out = api.RemoveOut{Removed: []string{}, Kept: []string{}, Failed: map[string]string{}}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	done, err := b.turns.take(c, "name:"+in.Name)
	if err != nil {
		return out, err
	}
	defer done()
	x, _, err := e.changeable(c, in.Ref)
	if err != nil {
		return out, err
	}
	if n := x.Config.Labels[api.LabelDatabase]; n != "" && x.Name == api.DbPrefix+n {
		return out, fault.New(409, "CTR-OF-DATABASES", "This container runs the database "+n+".", "Remove it in Databases, where its last copy is looked at first.").With("database", n)
	}
	if l, err := e.sharing(c, x); err != nil {
		return out, e.plainly(err)
	} else if len(l) > 0 {
		return out, shared(l)
	}
	k, err := e.known(c, in.Ref)
	if err != nil {
		return out, err
	}
	out.Plan, out.Project, out.ImageID = withoutValues(k.plan), x.Config.Labels[api.LabelProject], x.Image
	var vols []string
	for _, m := range x.Mounts {
		if m.Type == "volume" && m.Name != "" && !slices.Contains(vols, m.Name) {
			vols = append(vols, m.Name)
		}
	}
	for _, v := range in.Volumes {
		if !slices.Contains(vols, v) {
			return out, fault.Invalid("volumes", "The volume "+v+" does not belong to this container.")
		}
	}
	if s := x.State.Status; s == "running" || s == "paused" || s == "restarting" {
		if !in.Stop {
			return out, fault.New(409, "CTR-RUNS", "This container is running.", "Confirm that it is stopped first.")
		}
		if err := e.halt(c, x); err != nil {
			return out, e.plainly(err)
		}
	}
	// From here on it goes on even if the caller leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c), makeLimit)
	defer cancel()
	if err := e.drop(ctx, "/containers/"+in.ID, nil); err != nil {
		return out, e.plainly(err)
	}
	for _, v := range vols {
		if !slices.Contains(in.Volumes, v) {
			out.Kept = append(out.Kept, v)
			continue
		}
		err := error(fault.Invalid("volumes", "The name of this volume cannot be used."))
		if nameRule.MatchString(v) || numbered.MatchString(v) {
			err = e.drop(ctx, "/volumes/"+v, nil)
		}
		if err == nil || absent(err) {
			out.Removed = append(out.Removed, v)
			continue
		}
		out.Kept = append(out.Kept, v)
		out.Failed[v] = "engine"
		var r *refusal
		if errors.As(err, &r) && r.status == http.StatusConflict {
			out.Failed[v] = "used"
		}
	}
	return out, nil
}

// ---- What exists only inside ------------------------------------------------------

// stat asks the engine about one path in a container.
func (e *engine) stat(ctx context.Context, id, p string) (mode os.FileMode, ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	res, err := e.send(ctx, http.MethodHead, "/containers/"+id+"/archive", url.Values{"path": {p}})
	if absent(err) {
		return 0, false, nil
	} else if err != nil {
		return 0, false, err
	}
	res.Body.Close()
	var s struct{ Mode os.FileMode }
	raw, err := base64.StdEncoding.DecodeString(res.Header.Get("X-Docker-Container-Path-Stat"))
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	return s.Mode, err == nil, err
}

// save writes an archive of every file that differs from the image
// (CTR-11-E1). Folders that only hold something changed are left out.
func (b *broker) save(c *ops.Call, in api.Ref, s *rpc.Stream) error {
	e, err := b.open(c, in.Engine)
	if err != nil {
		return err
	}
	if _, _, err := e.same(c, in); err != nil {
		return err
	}
	l, err := e.altered(c, in.ID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c, copyLimit)
	defer cancel()
	w := tar.NewWriter(s)
	for _, f := range l {
		if f.Kind == 0 {
			if m, ok, err := e.stat(ctx, in.ID, f.Path); err != nil {
				return e.plainly(err)
			} else if !ok || m.IsDir() { // only its rights or its time
				continue
			}
		}
		if err := e.copyOut(ctx, in.ID, f.Path, w); err != nil {
			return e.plainly(err)
		}
	}
	return w.Close()
}

func (e *engine) copyOut(ctx context.Context, id, p string, w *tar.Writer) error {
	res, err := e.send(ctx, http.MethodGet, "/containers/"+id+"/archive", url.Values{"path": {p}})
	if absent(err) {
		return nil // gone meanwhile
	} else if err != nil {
		return err
	}
	defer res.Body.Close()
	above := strings.TrimPrefix(path.Dir(p), "/")
	for r := tar.NewReader(res.Body); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		in := func(n string) string { return path.Join(above, n) }
		slash := strings.HasSuffix(h.Name, "/")
		if h.Name = in(h.Name); slash {
			h.Name += "/"
		}
		if h.Typeflag == tar.TypeLink {
			h.Linkname = in(h.Linkname)
		}
		if err := w.WriteHeader(h); err != nil {
			return err
		}
		if _, err := io.Copy(w, r); err != nil { //nolint:gosec // goes on to the person piece by piece, not compressed, and ends with copyLimit
			return err
		}
	}
}
