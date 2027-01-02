package broker

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Images for people (CTR-12 to 14, 16). Images of releases belong to
// release.go; here they are shown, and protected.

// crewman is a container in the short list of the engine.
type crewman struct {
	ID, ImageID, State, Image string
	Created                   int64
	Names                     []string
	Labels                    map[string]string
	HostConfig                struct{ NetworkMode string }
	Mounts                    []struct {
		Type, Name, Source, Destination string
		RW                              bool
	}
	NetworkSettings struct {
		Networks map[string]struct{ NetworkID, IPAddress, GlobalIPv6Address string }
	}
	SizeRw int64
}

func (x crewman) name() string {
	if len(x.Names) == 0 {
		return x.ID[:min(12, len(x.ID))]
	}
	return strings.TrimPrefix(x.Names[0], "/")
}

func (x crewman) user(kind string) api.User {
	return api.User{Ref: api.Ref{Engine: kind, ID: x.ID, Name: x.name()}, Running: x.State == "running" || x.State == "paused" || x.State == "restarting",
		Project: x.Labels[composeProject], Folder: x.Labels[composeFolder]}
}

// release is releaseOf for the short list.
func (x crewman) release() *api.Release {
	var b body
	b.Name, b.Config.Labels = x.name(), x.Labels
	return releaseOf(b)
}

// crew lists all containers, without those that NOVA itself uses as a tool.
func (e *engine) crew(ctx context.Context, sizes bool) ([]crewman, error) {
	q := url.Values{"all": {"1"}}
	if sizes {
		q.Set("size", "1")
	}
	var l []crewman
	if err := e.slowly(ctx, "/containers/json", q, &l); err != nil {
		return nil, e.plainly(err)
	}
	return slices.DeleteFunc(l, isTool), nil
}

func isTool(x crewman) bool { return strings.HasPrefix(x.name(), toolPrefix) }

// imageOwner tells which release an image belongs to, by NOVA's own tag.
func imageOwner(tags []string) *api.Release {
	for _, t := range tags {
		if n, ok := strings.CutPrefix(ownTag(t), ownImages); ok {
			if app, rel, _ := strings.Cut(n, ":"); checkIDs(app, rel) == nil {
				return &api.Release{App: app, Release: rel}
			}
		}
	}
	return nil
}

func ownOnly(l map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range l {
		if strings.HasPrefix(k, "app.nova.") || strings.HasPrefix(k, "org.nova.") {
			out[k] = v
		}
	}
	return out
}

type imageRow struct {
	ID                        string `json:"Id"`
	RepoTags, RepoDigests     []string
	Size, SharedSize, Created int64
	Labels                    map[string]string
}

func (e *engine) imageRows(ctx context.Context) ([]imageRow, error) {
	var l []imageRow
	if err := e.slowly(ctx, "/images/json", url.Values{"shared-size": {"1"}}, &l); err != nil {
		return nil, e.plainly(err)
	}
	for i := range l {
		none := func(s string) bool { return strings.Contains(s, "<none>") }
		l[i].RepoTags, l[i].RepoDigests = slices.DeleteFunc(l[i].RepoTags, none), slices.DeleteFunc(l[i].RepoDigests, none)
	}
	return slices.DeleteFunc(l, func(x imageRow) bool {
		return slices.Contains(x.RepoTags, toolImage) || slices.Contains(x.RepoTags, "docker.io/"+toolImage)
	}), nil
}

// usage is what the engine counts for the whole disk.
type usage struct {
	Layers, Store, StoreFree int64
	Volumes                  map[string]int64
}

func (e *engine) usage(ctx context.Context, kinds ...string) (u usage, err error) {
	type store struct {
		Size          int64
		InUse, Shared bool
	}
	type vol struct {
		Name      string
		UsageData *struct{ Size int64 }
	}
	var df struct {
		LayersSize      int64
		BuildCache      []store
		Volumes         []vol
		ImageUsage      struct{ TotalSize int64 } // since version 1.52
		BuildCacheUsage struct{ TotalSize, Reclaimable int64 }
		VolumeUsage     struct{ Items []vol }
	}
	if err := e.slowly(ctx, "/system/df", url.Values{"type": kinds, "verbose": {"1"}}, &df); err != nil {
		return u, e.plainly(err)
	}
	u.Layers = max(df.LayersSize, df.ImageUsage.TotalSize)
	u.Store, u.StoreFree, u.Volumes = df.BuildCacheUsage.TotalSize, df.BuildCacheUsage.Reclaimable, map[string]int64{}
	for _, s := range df.BuildCache {
		if s.Shared {
			continue // lies in an image as well
		}
		if u.Store += s.Size; !s.InUse {
			u.StoreFree += s.Size
		}
	}
	for _, v := range append(df.Volumes, df.VolumeUsage.Items...) {
		if v.UsageData != nil {
			u.Volumes[v.Name] = v.UsageData.Size
		}
	}
	return u, nil
}

// room is what the disk of the engine still has, 0 if it cannot be seen.
func (e *engine) room(ctx context.Context) int64 {
	var i struct{ DockerRootDir string }
	var st syscall.Statfs_t
	if e.read(ctx, "/info", nil, &i) == nil && i.DockerRootDir != "" && syscall.Statfs(i.DockerRootDir, &st) == nil {
		return int64(uint64(st.Bavail) * uint64(st.Bsize)) //nolint:unconvert // the types differ between systems
	}
	return 0
}

func (b *broker) images(c *ops.Call, in api.ImagesIn) (out api.ImagesOut, err error) {
	out.Images = []api.Image{}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	rows, err := e.imageRows(c)
	if err != nil {
		return out, err
	}
	crew, err := e.crew(c, false)
	if err != nil {
		return out, err
	}
	for _, x := range rows {
		i := api.Image{ID: x.ID, Names: list(x.RepoTags), Digests: list(x.RepoDigests), Size: x.Size, Shared: x.SharedSize, CreatedAt: time.Unix(x.Created, 0).UTC().Format(time.RFC3339), Users: []api.User{}, Release: imageOwner(x.RepoTags), Labels: ownOnly(x.Labels), Page: notesOf(x.Labels)}
		for _, m := range crew {
			if m.ImageID == x.ID {
				i.Users = append(i.Users, m.user(in.Engine))
			}
		}
		out.Images = append(out.Images, i)
	}
	u, err := e.usage(c, "image", "build-cache")
	if err != nil {
		return out, err
	}
	out.Total, out.Store, out.StoreFree, out.Free = u.Layers, u.Store, u.StoreFree, e.room(c)
	return out, nil
}

func list(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// ---- Asking a registry ---------------------------------------------------------

// registryFault turns the words of a registry, which the engine passes on,
// into one of the known situations.
func registryFault(name string, words string) *fault.Fault {
	w := strings.ToLower(words)
	has := func(l ...string) bool {
		return slices.ContainsFunc(l, func(s string) bool { return strings.Contains(w, s) })
	}
	reg, _ := guard.ImageName(name)
	var f *fault.Fault
	switch {
	case has("toomanyrequests", "rate limit", "too many requests"):
		f = fault.Spec("CTR-12-E1")
		f.Message = "The registry allows no more downloads for the moment."
		f.Next = "Signing in raises the limit. Otherwise wait for an hour."
	case has("no matching manifest", "does not match the specified platform", "does not provide the specified platform"):
		f = fault.Spec("CTR-12-E2")
		f.Message = "This image does not exist for the processor of this server."
		f.Next = "Choose another version or another image of the same publisher."
	case has("unauthorized", "authentication required", "denied", "forbidden", "no basic auth"):
		f = fault.New(403, "CTR-PULL-DENIED", "The registry does not hand out this image without signing in, or it does not exist.", "Check the name. Sign in to the registry if the image is private.")
	case has("manifest unknown", "not found", "does not exist", "name unknown", "no such image"):
		f = fault.New(404, "CTR-PULL-ABSENT", "The registry has no image of this name and version.", "Check the name and the version.")
	case has("no space left"):
		f = fault.New(507, "CTR-PULL-ROOM", "The disk is full, so the image could not be unpacked.", "Remove images that nobody needs, and try again.")
	case has("x509", "certificate"):
		f = fault.New(502, "CTR-PULL-CERT", "The engine does not trust the certificate of this registry.", "Give the certificate of the registry to the engine, below /etc/docker/certs.d.")
	case has("no such host", "connection refused", "i/o timeout", "network is unreachable", "deadline exceeded", "server misbehaving", "temporary failure"):
		f = fault.New(502, "CTR-PULL-UNREACHABLE", "The registry "+reg+" cannot be reached.", "Check the connection of this server, and try again.")
	default:
		f = fault.Spec("CTR-12-E3").WithStatus(502)
		f.Next = "Start it again. It continues from there."
	}
	return f.With("image", name).With("registry", reg).WithDetail(short(words))
}

func (e *engine) fromRegistry(name string, err error) error {
	var r *refusal
	if errors.As(err, &r) {
		return registryFault(name, r.message)
	}
	return e.plainly(err)
}

// bare takes the version away from a name in full.
func bare(name string) string {
	name, _, _ = strings.Cut(name, "@")
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i]
	}
	return name
}

// digestOf finds the name with a fingerprint that belongs to a name.
func digestOf(name string, digests []string) string {
	reg, repo := guard.ImageName(name)
	for _, d := range digests {
		if a, n := guard.ImageName(d); a == reg && n == repo {
			if _, sum, ok := strings.Cut(d, "@"); ok && fingerprint.MatchString(sum) {
				return bare(name) + "@" + sum
			}
		}
	}
	return ""
}

func (b *broker) imageLook(c *ops.Call, in api.ImageLookIn) (out api.ImageLookOut, err error) {
	name, err := fullName(in.Image)
	if err != nil {
		return out, err
	}
	if err := origin(name, in.Rules); err != nil {
		return out, err
	}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	ctx, err := withLogin(c, in.Login, name)
	if err != nil {
		return out, err
	}
	var d struct {
		Descriptor struct {
			Digest   string
			Platform *struct{ Architecture, OS string }
		}
		Platforms []struct{ Architecture, OS, Variant string }
	}
	if err := e.read(ctx, "/distribution/"+name+"/json", nil, &d); err != nil {
		return out, e.fromRegistry(name, err)
	}
	if !fingerprint.MatchString(d.Descriptor.Digest) {
		return out, registryFault(name, "the registry names no fingerprint")
	}
	var i struct{ Architecture, OSType string }
	if err := e.read(c, "/info", nil, &i); err != nil {
		return out, e.plainly(err)
	}
	arch := archOf(i.Architecture)
	out = api.ImageLookOut{Name: name, Digest: d.Descriptor.Digest, Platforms: []string{}, Server: i.OSType + "/" + arch}
	for _, p := range d.Platforms {
		if p.Architecture == "" || p.Architecture == "unknown" {
			continue
		}
		s := p.OS + "/" + p.Architecture
		if p.Variant != "" && p.Architecture == "arm" {
			s += "/" + p.Variant
		}
		if !slices.Contains(out.Platforms, s) {
			out.Platforms = append(out.Platforms, s)
		}
		out.Fits = out.Fits || p.OS == i.OSType && p.Architecture == arch
	}
	out.Fits = out.Fits || len(out.Platforms) == 0 // the registry does not say
	if x, err := e.imageAll(c, name); err == nil {
		out.Have, out.HaveDigest = x.ID, digestOf(name, x.RepoDigests)
		out.Same = strings.HasSuffix(out.HaveDigest, "@"+out.Digest) || x.ID == out.Digest
	} else if !absent(err) {
		return out, e.plainly(err)
	}
	return out, nil
}

// archOf turns the kernel's word for a processor into that of images.
func archOf(s string) string {
	switch s {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	case "armv7l", "armv6l", "armhf":
		return "arm"
	case "i686", "i386":
		return "386"
	}
	return s
}

func (e *engine) imageAll(ctx context.Context, name string) (x imageSays, err error) {
	i, err := e.says(ctx, name)
	if err == nil {
		x = *i
	}
	return x, err
}

var platformRule = regexp.MustCompile(`^linux/[a-z0-9]{2,10}(/v[5-9])?$`)

func (b *broker) imagePull(c *ops.Call, in api.PullIn, s *rpc.Stream) error {
	name, err := fullName(in.Image)
	if err != nil {
		return err
	}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return err
	}
	if e.old {
		return e.tooOld()
	}
	done, err := b.turns.take(c, "fetch")
	if err != nil {
		return err
	}
	defer done()
	p, err := e.bring(c, name, in.Platform, in.Login, in.Rules, func(x api.PullStep) error { return s.Send(x) })
	if err != nil {
		return err
	}
	return s.Send(api.PullStep{Pulled: &p})
}

// unpacked is how much larger an image is on the disk than on the way.
const unpacked = 3

// bring fetches an image. What is here already is not fetched again; the
// engine keeps finished layers of a broken transfer.
func (e *engine) bring(c context.Context, name, platform string, login *api.Login, rules api.Rules, tell func(api.PullStep) error) (out api.Pulled, err error) {
	if err := origin(name, rules); err != nil {
		return out, err
	}
	if strings.HasPrefix(name, "docker.io/"+stackImages) || strings.HasPrefix(name, "docker.io/nova-tools/") {
		return out, fault.Invalid("image", "This name belongs to images that NOVA builds on this server.")
	}
	if platform != "" && !platformRule.MatchString(platform) {
		return out, fault.Invalid("platform", "Choose a processor type such as linux/arm64.")
	}
	before, err := e.imageAll(c, name)
	if err != nil && !absent(err) {
		return out, e.plainly(err)
	}
	ctx, err := withLogin(c, login, name)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, pullLimit)
	defer cancel()
	q := url.Values{"fromImage": {name}}
	if platform != "" {
		q.Set("platform", platform)
	}
	res, err := e.send(ctx, http.MethodPost, "/images/create", q)
	if err != nil {
		return out, e.fromRegistry(name, err)
	}
	defer res.Body.Close()
	room := e.room(c)
	if err := follow(ctx, res.Body, name, func(x api.PullStep) error {
		if room > 0 && (x.Total-x.Done)*unpacked > room {
			return fault.New(507, "CTR-PULL-ROOM", "This image needs about "+megabytes(x.Total*unpacked)+" MB, and the disk has only "+megabytes(room)+" MB left.", "Remove images that nobody needs, and try again.").With("needs", x.Total*unpacked).With("free", room)
		}
		return tell(x)
	}); err != nil {
		if c.Err() != nil {
			return out, c.Err()
		}
		return out, err
	}
	x, err := e.imageAll(c, name)
	if err != nil {
		return out, e.plainly(err)
	}
	out = api.Pulled{ID: x.ID, Name: name, Digest: digestOf(name, x.RepoDigests), Size: x.Size, Same: before.ID == x.ID}
	if before.ID != "" && !out.Same {
		out.Before, out.BeforeDigest = before.ID, digestOf(name, before.RepoDigests)
	}
	return out, nil
}

// follow reads the news of a transfer until its end.
func follow(ctx context.Context, r io.Reader, name string, tell func(api.PullStep) error) error {
	var l layers
	ready, all := map[string]bool{}, map[string]bool{}
	d := json.NewDecoder(bufio.NewReader(r))
	last := time.Time{}
	for {
		var m pulled
		err := d.Decode(&m)
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			return registryFault(name, err.Error())
		case m.Error != "":
			return registryFault(name, m.Error)
		}
		switch m.Status {
		case "Pushing": // the same picture in the other direction
			m.Status = "Downloading"
		case "Pushed", "Layer already exists", "Already exists":
			all[m.ID], ready[m.ID], m.Status = true, true, "Pull complete"
		case "Pull complete":
			all[m.ID], ready[m.ID] = true, true
		case "Pulling fs layer", "Waiting", "Preparing":
			all[m.ID] = true
		}
		if l.add(m); time.Since(last) > 300*time.Millisecond {
			last = time.Now()
			s := l.step()
			if err := tell(api.PullStep{Done: s.Done, Total: s.Total, Ready: len(ready), Layers: len(all)}); err != nil {
				return err
			}
		}
	}
}

func (b *broker) imagePush(c *ops.Call, in api.PushIn, s *rpc.Stream) error {
	name, err := fullName(in.Name)
	if err != nil {
		return err
	}
	if strings.Contains(name, "@") {
		return fault.Invalid("name", "Choose a name with a version, not with a fingerprint.")
	}
	e, x, err := b.chosen(c, api.ImageRef{Engine: in.Engine, ID: in.ID}, false)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(x.RepoTags, func(t string) bool { f, err := fullName(t); return err == nil && f == name }) {
		return fault.New(409, "CTR-IMAGE-NAME", "The image does not have this name.", "Give it the name first.")
	}
	ctx, err := withLogin(c, in.Login, name)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, pullLimit)
	defer cancel()
	i := strings.LastIndex(name, ":")
	res, err := e.send(ctx, http.MethodPost, "/images/"+name[:i]+"/push", url.Values{"tag": {name[i+1:]}})
	if err != nil {
		return e.fromRegistry(name, err)
	}
	defer res.Body.Close()
	if err := follow(ctx, res.Body, name, func(x api.PullStep) error { return s.Send(x) }); err != nil {
		return err
	}
	return s.Send(api.PullStep{Pulled: &api.Pulled{ID: x.ID, Name: name, Size: x.Size}})
}

// ---- One image --------------------------------------------------------------------

func (b *broker) chosen(c *ops.Call, in api.ImageRef, change bool) (*engine, imageSays, error) {
	var x imageSays
	if err := checkImage(in.ID); err != nil {
		return nil, x, err
	}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return nil, x, err
	}
	if change && e.old {
		return nil, x, e.tooOld()
	}
	if x, err = e.imageAll(c, in.ID); absent(err) {
		return nil, x, fault.New(404, "CTR-IMAGE-GONE", "This image is no longer on the server.", "Look at the list again.")
	} else if err != nil {
		return nil, x, e.plainly(err)
	}
	return e, x, nil
}

func (b *broker) imageLayers(c *ops.Call, in api.ImageRef) (out api.LayersOut, err error) {
	out.Layers = []api.Layer{}
	e, x, err := b.chosen(c, in, false)
	if err != nil {
		return out, err
	}
	out.Arch, out.User = x.Os+"/"+x.Architecture, x.Config.User
	var l []struct {
		CreatedBy     string
		Created, Size int64
	}
	if err := e.slowly(c, "/images/"+x.ID+"/history", nil, &l); err != nil {
		return out, e.plainly(err)
	}
	hide := hider(nil) // a build file can hold a password
	for _, y := range slices.Backward(l) {
		words := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(y.CreatedBy, "/bin/sh -c #(nop) "), "/bin/sh -c "))
		z := api.Layer{Command: short(hide.Text(words)), Size: y.Size}
		if y.Created > 0 {
			z.At = time.Unix(y.Created, 0).UTC().Format(time.RFC3339)
		}
		out.Layers = append(out.Layers, z)
	}
	return out, nil
}

func releaseImage(r *api.Release) error {
	return fault.New(409, "CTR-IMAGE-RELEASE", "This image is needed for going back to an earlier release.", "The Deployment Center removes it together with the release.").With("app", r.App).With("release", r.Release)
}

func (b *broker) imageName(c *ops.Call, in api.NameIn) (out nothing, err error) {
	e, x, err := b.chosen(c, in.ImageRef, true)
	if err != nil {
		return out, err
	}
	switch {
	case in.Add != "" && in.Remove == "":
		name, err := fullName(in.Add)
		if err != nil || strings.Contains(name, "@") || strings.HasPrefix(name, "docker.io/nova-") {
			return out, fault.Invalid("add", "Write a name with a version, such as shop:2.")
		}
		if y, err := e.image(c, name); err == nil && y.ID != x.ID {
			return out, fault.New(409, "CTR-IMAGE-NAME-TAKEN", "Another image has this name.", "Choose another name, or take it from the other image first.").With("id", y.ID)
		}
		i := strings.LastIndex(name, ":")
		return out, e.plainly(e.post(c, "/images/"+x.ID+"/tag", url.Values{"repo": {name[:i]}, "tag": {name[i+1:]}}))
	case in.Remove != "" && in.Add == "":
		if !slices.Contains(x.RepoTags, in.Remove) {
			return out, fault.New(409, "CTR-IMAGE-NAME", "The image does not have this name any more.", "Look at the list again.")
		}
		if imageOwner([]string{in.Remove}) != nil {
			return out, releaseImage(imageOwner([]string{in.Remove}))
		}
		if len(x.RepoTags) < 2 {
			return out, fault.New(409, "CTR-IMAGE-LAST-NAME", "This is the only name of the image.", "Give it another name first, or remove the image.")
		}
		name, err := fullName(in.Remove)
		if err != nil {
			return out, err
		}
		return out, e.plainly(e.drop(c, "/images/"+name, url.Values{"noprune": {"1"}}))
	}
	return out, fault.Invalid("add", "Choose one name to add or to remove.")
}

// usersOf lists the containers of an image, as the fault for people.
func imageUsed(users []api.User) error {
	f := fault.Spec("CTR-14-E1").With("users", users)
	switch len(users) {
	case 1:
		f.Message = "The container “" + users[0].Name + "” uses this image."
	case 2:
		f.Message = "Two containers use this image."
	default:
		f.Message = digits(len(users)) + " containers use this image."
	}
	f.Next = "Remove them first, or let them use another image."
	return f
}

func (b *broker) imageDrop(c *ops.Call, in api.DropIn) (out api.DropOut, err error) {
	e, x, err := b.chosen(c, in.ImageRef, true)
	if err != nil {
		return out, err
	}
	out.Freed, err = e.dropImage(c, in.Engine, x, in.Names)
	return out, err
}

// dropImage removes an image with all its names, if nothing needs it.
func (e *engine) dropImage(c context.Context, kind string, x imageSays, seen []string) (freed int64, err error) {
	if r := imageOwner(x.RepoTags); r != nil {
		return 0, releaseImage(r)
	}
	for _, t := range x.RepoTags {
		if !slices.Contains(seen, t) {
			return 0, fault.New(409, "CTR-IMAGE-NAMES", "This image has another name by now: "+t+".", "Look at the list again and repeat the action.")
		}
	}
	crew, err := e.crew(c, false)
	if err != nil {
		return 0, err
	}
	users := []api.User{}
	for _, m := range crew {
		if m.ImageID == x.ID {
			users = append(users, m.user(kind))
		}
	}
	if len(users) > 0 {
		return 0, imageUsed(users)
	}
	before, err := e.usage(c, "image")
	if err != nil {
		return 0, err
	}
	names := []string{x.ID}
	if len(x.RepoTags) > 0 { // one after the other: with the last one it goes
		names = nil
		for _, t := range x.RepoTags {
			n, err := fullName(t)
			if err != nil {
				return 0, err
			}
			names = append(names, n)
		}
	}
	for _, n := range names {
		// Never with force: the engine refuses what a container began to use
		// in this moment.
		err := e.drop(c, "/images/"+n, nil)
		var r *refusal
		if errors.As(err, &r) && r.status == http.StatusConflict {
			return 0, fault.Spec("CTR-14-E1").With("users", users).WithDetail(r.message)
		}
		if err != nil && !absent(err) {
			return 0, e.plainly(err)
		}
	}
	// Podman and the store of containerd can keep it under its fingerprint.
	if _, err := e.imageAll(c, x.ID); err == nil {
		if err := e.drop(c, "/images/"+x.ID, nil); err != nil && !absent(err) {
			return 0, e.plainly(err)
		}
	}
	after, err := e.usage(c, "image")
	if err != nil {
		return 0, err
	}
	return max(before.Layers-after.Layers, 0), nil
}

// ---- Building (CTR-13) ---------------------------------------------------------------

var secretFiles = regexp.MustCompile(`(?i)(?:^|/)(?:\.env(?:\..+)?|id_(?:rsa|dsa|ecdsa|ed25519)|[^/]+\.(?:pem|key|p12|pfx|jks)|\.netrc|\.pgpass|\.npmrc|\.pypirc|\.git-credentials|credentials(?:\.json)?|service-account[^/]*\.json)$`)
var exampleFiles = regexp.MustCompile(`(?i)\.(?:example|sample|template|dist|pub)$`)

func (b *broker) imageMake(c *ops.Call, in api.BuildIn, s *rpc.Stream) error {
	name, err := fullName(in.Name)
	if err != nil || strings.Contains(name, "@") {
		return fault.Invalid("name", "Write a name with a version, such as shop:2.")
	}
	// Folders that steps keep for later ones are separate for each project.
	space := sha256.Sum256([]byte(in.Labels[api.LabelProject]))
	plan := release.Plan{Style: release.Container, Method: release.File, Dir: in.Dir, File: in.File, Port: 8080}
	x := release.ImageIn{App: "p" + hex.EncodeToString(space[:8]), Release: "00000000", Plan: plan, Env: in.Args, Size: in.Size, MemoryMB: in.MemoryMB, Limit: time.Duration(in.LimitSec) * time.Second, Fresh: in.Fresh}
	if err := checkBuild(&x); err != nil {
		return err
	}
	if in.Target != "" && !targetRule.MatchString(in.Target) {
		return fault.Invalid("target", "This is not the name of a stage.")
	}
	for n := range in.Secrets {
		if !release.Variable(n) {
			return fault.Invalid("secrets", "This is not the name of a secret.")
		}
	}
	for k := range in.Labels {
		if !strings.HasPrefix(k, "org.nova.build.") && k != api.LabelProject && !strings.HasPrefix(k, "org.opencontainers.image.") {
			return fault.Invalid("labels", "This label is not one of a build.")
		}
	}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return err
	}
	if e.old {
		return e.tooOld()
	}
	p, err := receive(s.Reader(), in.Size, in.Dir, in.File)
	if err != nil {
		return err
	}
	defer p.Close()
	if !in.Anyway {
		if l, err := p.secrets(); err != nil {
			return err
		} else if len(l) > 0 {
			f := fault.Spec("CTR-13-E3").WithStatus(422).With("files", l)
			f.Message = "The file “" + l[0] + "” would be copied into the image."
			if len(l) > 1 {
				f.Message = digits(len(l)) + " files that look like secrets would be copied into the image, such as “" + l[0] + "”."
			}
			f.Next = "Add it to the file .dockerignore."
			return f
		}
	}
	hand := hider(nil)
	if len(in.Secrets) > 0 {
		hand = hiderOf(in.Secrets)
	}
	t := newTeller(s, hand)
	defer t.run(c)()
	t.begin(prepareStep)
	done, err := b.turns.take(c, "build")
	if err != nil {
		t.abandon("stopped")
		return err
	}
	defer done()
	kit, err := e.buildKit(c)
	if err != nil {
		t.abandon("start")
		return e.plainly(err)
	}
	if !kit && len(in.Secrets) > 0 {
		t.abandon("start")
		return fault.New(422, "CTR-BUILD-SECRETS", "This engine cannot hand over secrets to a build safely.", "Build without secrets, or use a newer Docker.")
	}
	t.end(prepareStep, 0, "")
	ctx, cancel := context.WithTimeoutCause(c, x.Limit, errTime)
	defer cancel()
	ctx = context.WithValue(ctx, buildWish{}, &buildMore{name: name, target: in.Target, labels: in.Labels, secrets: in.Secrets, logins: in.Logins})
	id, peak, failed, err := e.build(ctx, &x, p, kit, t)
	if err != nil {
		err = b.buildFault(c, ctx, e, &x, t, failed, err)
		if f := fault.From(err); f.Code == "DEP-05-E1" {
			f.Code = "CTR-13-E2"
			f.Next = "Give it more memory, or build with fewer steps at the same time."
			return f
		}
		return err
	}
	made, err := e.image(c, id)
	if err != nil {
		return e.plainly(err)
	}
	t.tell(release.News{Built: &release.Built{Image: made.ID, Bytes: made.Size, PeakMB: int(peak >> 20)}})
	return nil
}

var targetRule = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

// buildMore is what a build for people has beyond that of a release. It comes
// with the context, so that the way of a release stays as it is.
type buildMore struct {
	name, target string
	labels       map[string]string
	secrets      map[string]string
	logins       []api.Login
}

type buildWish struct{}

func moreOf(ctx context.Context) *buildMore {
	m, _ := ctx.Value(buildWish{}).(*buildMore)
	return m
}

func (m *buildMore) query(q url.Values) {
	if m == nil {
		return
	}
	q.Set("t", m.name)
	q.Set("labels", jsonText(m.labels))
	if m.target != "" {
		q.Set("target", m.target)
	}
}

// secrets lists files that would go into the image and look like secrets. Only
// what the build file can copy counts: the ignore list was applied.
func (p *parcel) secrets() (out []string, err error) {
	all := string(p.build)
	if !regexp.MustCompile(`(?im)^\s*(?:ONBUILD\s+)?(?:COPY|ADD)\s`).MatchString(all) {
		return nil, nil
	}
	err = p.each(func(h *tarHeader, _ io.Reader) error {
		n := strings.TrimSuffix(h.Name, "/")
		if h.Typeflag == tarFile && secretFiles.MatchString(n) && !exampleFiles.MatchString(n) && !isIgnored(p.ignore, n) && len(out) < 20 {
			out = append(out, n)
		}
		return nil
	})
	return out, err
}

func readJSON(r io.Reader, out any) error {
	return json.NewDecoder(io.LimitReader(r, maxBody)).Decode(out)
}

// notesOf is the page of the publisher, from the usual labels of an image. Only
// a plain address on the web is shown; NOVA does not open it.
func notesOf(labels map[string]string) string {
	for _, l := range []string{"org.opencontainers.image.source", "org.opencontainers.image.url"} {
		u, err := url.Parse(strings.TrimSuffix(labels[l], ".git"))
		if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || len(labels[l]) > 300 {
			continue
		}
		u.RawQuery, u.Fragment = "", ""
		if p := strings.Split(strings.Trim(u.Path, "/"), "/"); u.Host == "github.com" && len(p) >= 2 {
			u.Path = "/" + p[0] + "/" + p[1] + "/releases"
		}
		return u.String()
	}
	return ""
}
