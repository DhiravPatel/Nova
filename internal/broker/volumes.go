package broker

import (
	"archive/tar"
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Volumes (CTR-18, CTR-19).

const (
	composeFolder = "com.docker.compose.project.working_dir"
	composeVolume = "com.docker.compose.volume"
	noNameLabel   = "com.docker.volume.anonymous"

	sizeLimit       = 2 * time.Minute
	volumeCopyLimit = 2 * time.Hour
	seeAtOnce       = 40
)

var volumeRule = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)

func checkVolume(field, n string) error {
	if !volumeRule.MatchString(n) {
		return fault.Invalid(field, "Use letters, digits, dots, dashes and underscores, beginning with a letter or a digit.")
	}
	return nil
}

type volumeRow struct {
	Name, Driver, Mountpoint, CreatedAt string
	Labels, Options                     map[string]string
}

func (e *engine) volumeRows(ctx context.Context) ([]volumeRow, error) {
	var v struct{ Volumes []volumeRow }
	err := e.slowly(ctx, "/volumes", nil, &v)
	return v.Volumes, e.plainly(err)
}

func (v volumeRow) kind() (kind, place string) {
	switch t := strings.ToLower(v.Options["type"]); {
	case v.Driver != "local":
		return "other", v.Driver
	case strings.HasPrefix(t, "nfs") || t == "cifs" || t == "smb3":
		return "network", v.Options["device"] // options can hold a password
	case slices.Contains(strings.Split(v.Options["o"], ","), "bind"), t == "none":
		return "folder", v.Options["device"]
	case t != "":
		return "other", t
	}
	return "local", ""
}

func (v volumeRow) noName() bool {
	_, ok := v.Labels[noNameLabel]
	return ok || identity.MatchString(v.Name)
}

// release tells which application keeps its folder here. The name decides: a
// label alone could come from anybody.
func (v volumeRow) release() *api.Release {
	r := &api.Release{App: v.Labels[api.LabelApp], Env: v.Labels[api.LabelEnv]}
	if r.App == "" || !strings.HasPrefix(v.Name, ownThings+r.App+"-"+r.Env+"-") {
		return nil
	}
	return r
}

func (b *broker) volumesList(c *ops.Call, in api.VolumesIn) (out api.VolumesOut, err error) {
	out.Volumes = []api.Volume{}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	rows, err := e.volumeRows(c)
	if err != nil {
		return out, err
	}
	crew, err := e.crew(c, false)
	if err != nil {
		return out, err
	}
	var sizes map[string]int64
	if in.Sizes {
		ctx, cancel := context.WithTimeout(c, sizeLimit)
		u, err := e.usage(ctx, "volume")
		cancel()
		if err != nil {
			return out, err
		}
		sizes = u.Volumes
	}
	for _, v := range rows {
		if len(in.Names) > 0 && !slices.Contains(in.Names, v.Name) {
			continue
		}
		x := api.Volume{Name: v.Name, Driver: v.Driver, Nameless: v.noName(), Size: -1, At: moment(v.CreatedAt), Project: v.Labels[composeProject], Owner: v.Labels[api.LabelProject],
			Release: v.release(), Database: v.Labels[api.LabelDatabase], Labels: ownOnly(v.Labels), Users: usersOf(crew, v.Name, in.Engine)}
		x.Kind, x.Place = v.kind()
		if n, ok := sizes[v.Name]; ok {
			x.Size = n
		}
		out.Volumes = append(out.Volumes, x)
	}
	slices.SortFunc(out.Volumes, func(a, b api.Volume) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func usersOf(crew []crewman, volume, kind string) []api.User {
	out := []api.User{}
	for _, m := range crew {
		if slices.ContainsFunc(m.Mounts, func(x struct {
			Type, Name, Source, Destination string
			RW                              bool
		}) bool {
			return x.Type == "volume" && x.Name == volume
		}) {
			out = append(out, m.user(kind))
		}
	}
	return out
}

func (e *engine) volumeRow(ctx context.Context, name string) (v volumeRow, err error) {
	if err := checkVolume("name", name); err != nil {
		return v, err
	}
	if err = e.read(ctx, "/volumes/"+name, nil, &v); absent(err) {
		return v, fault.New(404, "CTR-VOLUME-GONE", "This volume does not exist any more.", "Look at the list again.").With("name", name)
	}
	return v, e.plainly(err)
}

// newVolume makes an ordinary volume, and only if the name is free: for the
// engine it is no error to create one that exists.
func (e *engine) newVolume(ctx context.Context, name string, options, labels map[string]string) error {
	if err := checkVolume("name", name); err != nil {
		return err
	}
	if err := e.read(ctx, "/volumes/"+name, nil, &struct{}{}); err == nil {
		return fault.New(409, "CTR-VOLUME-TAKEN", "A volume of this name exists already.", "Choose another name.").With("name", name)
	} else if !absent(err) {
		return e.plainly(err)
	}
	made, all := rand.Text(), map[string]string{}
	for k, v := range labels {
		all[k] = v
	}
	all[api.LabelMade] = made
	body, _ := json.Marshal(obj{"Name": name, "Driver": "local", "DriverOpts": options, "Labels": all})
	if err := e.ask(ctx, http.MethodPost, "/volumes/create", nil, body, nil); err != nil {
		return e.plainly(err)
	}
	if v, err := e.volumeRow(ctx, name); err != nil {
		return err
	} else if v.Labels[api.LabelMade] != made {
		return fault.New(409, "CTR-VOLUME-TAKEN", "A volume of this name exists already.", "Choose another name.").With("name", name)
	}
	return nil
}

func (b *broker) volumeMake(c *ops.Call, in api.VolumeMakeIn) (out nothing, err error) {
	if strings.HasPrefix(in.Name, ownThings) {
		return out, fault.Invalid("name", "Names that begin with “nova-” belong to NOVA.")
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	var o map[string]string
	if in.Folder != "" {
		if !filepath.IsAbs(in.Folder) || filepath.Clean(in.Folder) != in.Folder || !printable(in.Folder) || strings.Contains(in.Folder, ":") {
			return out, fault.Invalid("folder", "Write the folder as a full path, such as /srv/data.")
		}
		// A volume that shows a folder is a folder of the server in other
		// words. The guard judges a container that would use it.
		raw, _ := json.Marshal(obj{"HostConfig": obj{"Mounts": []obj{{"Type": "bind", "Source": in.Folder, "Target": "/data"}}}})
		if err := decide(mountsOnly(e.scene(c, in.Rules).wanted(raw, nil, in.Project, nil)), in.Who); err != nil {
			return out, err
		}
		o = map[string]string{"type": "none", "o": "bind", "device": in.Folder}
	}
	l := map[string]string{}
	if in.Project != "" {
		l[api.LabelProject] = in.Project
	}
	return out, e.newVolume(c, in.Name, o, l)
}

// mountsOnly leaves the findings about folders. The rest of the small body
// that they came from is not meant.
func mountsOnly(l []guard.Finding) []guard.Finding {
	return slices.DeleteFunc(l, func(f guard.Finding) bool {
		return !strings.Contains(f.Setting, "Mounts") && !strings.Contains(f.Setting, "Binds")
	})
}

func (b *broker) volumeDrop(c *ops.Call, in api.VolumeIn) (out nothing, err error) {
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	return out, b.dropVolume(c, e, in.Engine, in.Name)
}

func (b *broker) dropVolume(c context.Context, e *engine, kind, name string) error {
	v, err := e.volumeRow(c, name)
	if err != nil {
		return err
	}
	if r := v.release(); r != nil {
		return fault.New(409, "CTR-VOLUME-RELEASE", "An application keeps its data in this volume.", "The Deployment Center removes it together with the application.").With("app", r.App)
	}
	crew, err := e.crew(c, false)
	if err != nil {
		return err
	}
	if l := usersOf(crew, name, kind); len(l) > 0 {
		return volumeUsed(l)
	}
	if err := b.leaveVolume(c, e, kind, name); err != nil {
		return err
	}
	// Never with force: the engine refuses if somebody uses it since a moment.
	err = e.drop(c, "/volumes/"+name, nil)
	var r *refusal
	if errors.As(err, &r) && r.status == http.StatusConflict {
		return volumeUsed(nil).WithDetail(short(r.message))
	}
	if absent(err) {
		return nil
	}
	return e.plainly(err)
}

func volumeUsed(l []api.User) *fault.Fault {
	f := fault.Spec("CTR-18-E1").With("users", l)
	if len(l) > 0 {
		f.Message = "The volume is used by “" + l[0].Name + "”."
		if len(l) > 1 {
			f.Message = "The volume is used by " + digits(len(l)) + " containers."
		}
	}
	f.Next = "Remove them first. A stopped container holds its volumes too."
	return f
}

// ---- The tool --------------------------------------------------------------------

// NOVA looks into a volume with its own program in a container of its own:
// without network, without rights over the server, with nothing but this
// volume. The image is empty, so nothing is fetched (internal/broker/looker).
const (
	toolPrefix = "nova-look-"
	toolImage  = "nova-tools/empty:1"
)

// toolProgram is NOVA's own program on the server.
var toolProgram = func() string {
	p, err := os.Executable()
	if err == nil {
		p, err = filepath.EvalSymlinks(p)
	}
	if err != nil {
		return "/usr/bin/nova"
	}
	return p
}()

// emptyImage makes the image if it is not here.
func (e *engine) emptyImage(ctx context.Context) (string, error) {
	x, err := e.image(ctx, toolImage)
	if err == nil || !absent(err) {
		return x.ID, err
	}
	var b bytes.Buffer
	t := tar.NewWriter(&b)
	err = errors.Join(t.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: "tmp/", Mode: 0o700}), t.Close())
	if err != nil {
		return "", err
	}
	name, tag, _ := strings.Cut(toolImage, ":")
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	res, err := e.carry(ctx, http.MethodPost, "/images/create", url.Values{"fromSrc": {"-"}, "repo": {name}, "tag": {tag}}, "application/x-tar", &b)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(io.Discard, io.LimitReader(res.Body, maxBody))
	if err = errors.Join(err, res.Body.Close()); err != nil {
		return "", err
	}
	x, err = e.image(ctx, toolImage)
	return x.ID, err
}

type toolMount struct {
	volume, at string
	write      bool
}

// tool starts the container. With a name it is found again by the next call.
func (e *engine) tool(ctx context.Context, name, network string, l []toolMount) (id string, err error) {
	var x body
	if name != "" {
		switch err := e.read(ctx, "/containers/"+name+"/json", nil, &x); {
		case err == nil && x.State.Status == "running" && valid(x.ID) == nil:
			return x.ID, nil
		case err == nil:
			if err := e.endTool(ctx, x.ID); err != nil {
				return "", err
			}
		case !absent(err):
			return "", err
		}
	}
	img, err := e.emptyImage(ctx)
	if err != nil {
		return "", err
	}
	mounts := []obj{{"Type": "bind", "Source": toolProgram, "Target": "/nova", "ReadOnly": true}}
	for _, m := range l {
		mounts = append(mounts, obj{"Type": "volume", "Source": m.volume, "Target": m.at, "ReadOnly": !m.write, "VolumeOptions": obj{"NoCopy": true}})
	}
	top := obj{"Image": img, "User": "0:0", "Entrypoint": []string{"/nova", looker.Role, "keep"}, "Cmd": []string{}, "Env": []string{}, "Healthcheck": obj{"Test": []string{"NONE"}},
		"Labels": map[string]string{api.LabelHelper: "look"},
		"HostConfig": obj{"NetworkMode": cmp.Or(network, "none"), "AutoRemove": true, "ReadonlyRootfs": true, "Mounts": mounts, "Tmpfs": map[string]string{"/tmp": "rw,noexec,nosuid,nodev,size=1m"},
			"CapDrop": []string{"ALL"}, "CapAdd": []string{"CHOWN", "DAC_OVERRIDE", "FOWNER"}, "SecurityOpt": []string{"no-new-privileges"},
			"Memory": int64(128 << 20), "PidsLimit": 64, "LogConfig": obj{"Type": "none"}}}
	raw, _ := json.Marshal(top)
	if id, err = e.create(ctx, cmp.Or(name, toolPrefix+strings.ToLower(rand.Text()[:12])), raw); err != nil {
		return "", err
	}
	if err = e.post(ctx, "/containers/"+id+"/start", nil); err != nil {
		return "", errors.Join(err, e.endTool(ctx, id))
	}
	return id, nil
}

// work runs one operation in the tool. then gets what follows the answer.
func (e *engine) work(ctx context.Context, id, op string, in looker.In, content io.Reader, then func(looker.Out, io.Reader) error) (out looker.Out, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	raw, _ := json.Marshal(obj{"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Cmd": []string{"/nova", looker.Role, op}})
	var made struct{ ID string }
	if err = e.ask(ctx, http.MethodPost, "/containers/"+id+"/exec", nil, raw, &made); err != nil {
		return out, err
	}
	if err = valid(made.ID); err != nil {
		return out, err
	}
	conn, r, err := e.line(ctx, made.ID, false)
	if err != nil {
		return out, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	line, _ := json.Marshal(in)
	sent := make(chan error, 1)
	src := &source{r: content}
	go func() {
		_, err := conn.Write(append(line, '\n'))
		if err == nil && content != nil {
			_, err = io.Copy(conn, src)
		}
		_ = conn.CloseWrite()
		sent <- err
	}()
	pr, pw := io.Pipe()
	bad := &tail{most: 2 << 10}
	go func() { _ = pw.CloseWithError(split(r, pw, bad)) }()
	defer pr.Close()
	from := bufio.NewReaderSize(pr, 64<<10)
	first, err := from.ReadBytes('\n') // below maxList entries
	if err == nil {
		err = json.Unmarshal(first, &out)
	}
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, fault.New(502, "CTR-LOOK", "NOVA's look into the volume ended unexpectedly.", "Try again.").WithDetail(short(string(bad.b)))
	}
	if out.Error == "" && then != nil {
		if err = then(out, from); err != nil {
			return out, err
		}
	}
	_, err = io.Copy(io.Discard, from)
	if src.err != nil {
		return out, src.err
	}
	return out, err
}

// fileFault turns a word of the tool into a fault for people.
func fileFault(o looker.Out) error {
	f := func(status int, code, message, next string) error {
		return fault.New(status, code, message, next).WithDetail(short(o.Detail))
	}
	switch o.Error {
	case "":
		return nil
	case "absent":
		return f(404, "CTR-FILE-GONE", "This file or folder does not exist any more.", "Look at the folder again.")
	case "exists":
		return f(409, "CTR-FILE-TAKEN", "Something of this name exists already.", "Choose another name.")
	case "changed":
		return f(409, "CTR-FILE-CHANGED", "The file was changed since you opened it.", "Open it again, so that the other change is not lost.")
	case "folder", "not-folder", "path":
		return f(422, "CTR-FILE-PATH", "This is not possible at this place.", "Look at the folder again.")
	case "read-only":
		return f(409, "CTR-FILE-READ", "The volume is open for reading only.", "Switch on changing first.")
	case "full":
		return f(507, "CTR-FILE-ROOM", "The disk is full.", "Free some space and try again.")
	case "large":
		return f(413, "CTR-FILE-LARGE", "The file is too large for this.", "Use a program inside the container for it.")
	}
	return f(422, "CTR-FILE-FAILED", "This did not work.", "Read the reason in the details.")
}

// ---- Looking into a volume ------------------------------------------------------------

func toolName(volume string, write bool) string {
	h := sha256.Sum256([]byte(volume + "\n" + strconv.FormatBool(write)))
	return toolPrefix + hex.EncodeToString(h[:12])
}

// leaveVolume ends the tools that hold a volume. What was kept for undoing
// goes with them, so a new one that may write empties the bin.
func (b *broker) leaveVolume(ctx context.Context, e *engine, kind, volume string) error {
	done, err := b.turns.take(ctx, "look:"+kind+volume)
	if err != nil {
		return err
	}
	defer done()
	for _, w := range []bool{false, true} {
		var x body
		switch err := e.read(ctx, "/containers/"+toolName(volume, w)+"/json", nil, &x); {
		case absent(err):
			continue
		case err != nil:
			return e.plainly(err)
		}
		if x.State.Status == "running" { // its first program empties the bin when it ends
			_ = e.post(ctx, "/containers/"+x.ID+"/stop", url.Values{"t": {"5"}})
		}
		if err := e.endTool(ctx, x.ID); err != nil {
			return e.plainly(err)
		}
	}
	return nil
}

// endTool removes a tool and waits until it is gone. The engine removes it by
// itself when it ends, and refuses a second wish while it is busy with that.
func (e *engine) endTool(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), patience)
	defer cancel()
	for {
		err := e.discard(ctx, id)
		var r *refusal
		if err != nil && (!errors.As(err, &r) || r.status != http.StatusConflict) {
			return err
		}
		if err = e.read(ctx, "/containers/"+id+"/json", nil, &struct{}{}); absent(err) {
			return nil
		} else if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// enter gives the tool for a volume, and looks who works with it.
func (b *broker) enter(ctx context.Context, in api.VolumeIn, write bool) (e *engine, id, database string, user *body, err error) {
	e, err = b.open(ctx, in.Engine)
	if err == nil && e.old {
		err = e.tooOld()
	}
	if err != nil {
		return
	}
	v, err := e.volumeRow(ctx, in.Name)
	if err != nil {
		return
	}
	if kind, _ := v.kind(); kind == "other" {
		err = fault.New(422, "CTR-VOLUME-KIND", "NOVA cannot look into a volume of this kind.", "Use a program inside the container that uses it.")
		return
	}
	crew, err := e.crew(ctx, false)
	if err != nil {
		return
	}
	for _, u := range usersOf(crew, in.Name, in.Engine) {
		x, _, err := e.one(ctx, u.ID)
		if err != nil {
			continue // gone meanwhile
		}
		if user == nil || u.Running {
			user = &x
		}
		if _, ok := known(x); ok && u.Running && database == "" {
			database = u.Name
		}
	}
	if write && database != "" {
		f := fault.Spec("CTR-19-E1").With("container", database)
		f.Next = "Stop “" + database + "” first. Reading is possible."
		err = f
		return
	}
	done, err := b.turns.take(ctx, "look:"+in.Engine+in.Name)
	if err != nil {
		return
	}
	defer done()
	id, err = e.tool(ctx, toolName(in.Name, write), "", []toolMount{{in.Name, "/v", write}})
	err = e.plainly(err)
	return
}

func (b *broker) volumeFiles(c *ops.Call, in api.FilesIn) (out api.FilesOut, err error) {
	if !slices.Contains([]string{"list", "folder", "rename", "remove", "undo"}, in.Op) {
		return out, fault.Invalid("op", "This cannot be done in a volume.")
	}
	e, id, database, user, err := b.enter(c, in.VolumeIn, in.Write || in.Op != "list")
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(c, time.Minute)
	defer cancel()
	if out.Out, err = e.work(ctx, id, in.Op, in.In, nil, nil); err != nil {
		return out, e.plainly(err)
	}
	if err := fileFault(out.Out); err != nil {
		return out, err
	}
	out.Database = database
	if out.Entries == nil {
		out.Entries = []looker.Entry{}
	}
	if in.Op == "list" && user != nil {
		out.Owners, out.Groups = e.accounts(c, user.ID, "/etc/passwd"), e.accounts(c, user.ID, "/etc/group")
	}
	return out, nil
}

// accounts reads the names of accounts inside a container.
func (e *engine) accounts(ctx context.Context, id, file string) map[uint32]string {
	out := map[uint32]string{}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	res, err := e.send(ctx, http.MethodGet, "/containers/"+id+"/archive", url.Values{"path": {file}})
	if err != nil {
		return out
	}
	defer res.Body.Close()
	t := tar.NewReader(io.LimitReader(res.Body, 1<<20))
	if h, err := t.Next(); err != nil || h.Typeflag != tar.TypeReg {
		return out
	}
	for s := bufio.NewScanner(t); s.Scan() && len(out) < 2000; {
		if l := strings.Split(s.Text(), ":"); len(l) > 2 && len(l[0]) < 64 && printable(l[0]) {
			if n, err := strconv.ParseUint(l[2], 10, 32); err == nil {
				if _, twice := out[uint32(n)]; !twice {
					out[uint32(n)] = l[0]
				}
			}
		}
	}
	return out
}

func (b *broker) volumeRead(c *ops.Call, in api.FilesIn, s *rpc.Stream) error {
	e, id, _, _, err := b.enter(c, in.VolumeIn, in.Write)
	if err != nil {
		return err
	}
	out, err := e.work(c, id, "read", in.In, nil, func(o looker.Out, r io.Reader) error {
		if err := s.Send(o); err != nil {
			return err
		}
		if o.Entry == nil {
			return errors.New("the tool names no file")
		}
		_, err := io.CopyN(s, r, o.Entry.Size)
		return err
	})
	if err != nil {
		return e.plainly(err)
	}
	return fileFault(out)
}

func (b *broker) volumeWrite(c *ops.Call, in api.FilesIn, s *rpc.Stream) error {
	if in.Size < 0 || in.Size > looker.MaxWrite {
		return fileFault(looker.Out{Error: "large"})
	}
	e, id, _, _, err := b.enter(c, in.VolumeIn, true)
	if err != nil {
		return err
	}
	out, err := e.work(c, id, "write", in.In, io.LimitReader(s.Reader(), in.Size), nil)
	if err != nil {
		return e.plainly(err)
	}
	if err := fileFault(out); err != nil {
		return err
	}
	return s.Send(out)
}

func (b *broker) volumeClose(c *ops.Call, in api.VolumeIn) (out nothing, err error) {
	if err := checkVolume("name", in.Name); err != nil {
		return out, err
	}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	return out, b.leaveVolume(c, e, in.Engine, in.Name)
}

// volumeSee recognises what volumes hold (CTR-18-E3).
func (b *broker) volumeSee(c *ops.Call, in api.VolumesIn) (map[string]looker.Seen, error) {
	out := map[string]looker.Seen{}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	if len(in.Names) > 1000 {
		return out, fault.Invalid("names", "These are too many at once.")
	}
	var names []string
	rows, err := e.volumeRows(c)
	if err != nil {
		return out, err
	}
	for _, v := range rows {
		// A network drive can hang, so nobody waits for it here.
		if k, _ := v.kind(); slices.Contains(in.Names, v.Name) && k == "local" && checkVolume("name", v.Name) == nil {
			names = append(names, v.Name)
		}
	}
	for l := range slices.Chunk(names, seeAtOnce) {
		if err := e.seeVolumes(c, l, out); err != nil {
			return out, e.plainly(err)
		}
	}
	return out, nil
}

func (e *engine) seeVolumes(ctx context.Context, names []string, out map[string]looker.Seen) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	var l []toolMount
	for i, n := range names {
		l = append(l, toolMount{n, "/many/" + strconv.Itoa(i), false})
	}
	id, err := e.tool(ctx, "", "", l)
	if err != nil {
		return err
	}
	defer func() { _ = e.endTool(ctx, id) }()
	o, err := e.work(ctx, id, "see", looker.In{Count: len(names)}, nil, nil)
	if err != nil {
		return err
	}
	if err := fileFault(o); err != nil {
		return err
	}
	for i, s := range o.Seen {
		if i < len(names) {
			out[names[i]] = s
		}
	}
	return nil
}

func (b *broker) volumeCopy(c *ops.Call, in api.VolumeCopyIn) (out looker.Out, err error) {
	if err := checkVolume("to", in.To); err != nil || in.To == in.Name || strings.HasPrefix(in.To, ownThings) {
		return out, fault.Invalid("to", "Choose another name for the copy. Names that begin with “nova-” belong to NOVA.")
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	from, err := e.volumeRow(c, in.Name)
	if err != nil {
		return out, err
	} else if k, _ := from.kind(); k == "other" {
		return out, fault.New(422, "CTR-VOLUME-KIND", "NOVA cannot copy a volume of this kind.", "Use a program inside the container that uses it.")
	}
	crew, err := e.crew(c, false)
	if err != nil {
		return out, err
	}
	for _, u := range usersOf(crew, in.Name, in.Engine) {
		if !u.Running {
			continue
		}
		x, _, err := e.one(c, u.ID)
		if err != nil {
			return out, e.plainly(err)
		}
		if _, ok := known(x); ok {
			return out, fault.New(409, "CTR-VOLUME-DATABASE", "The database “"+u.Name+"” works with these files. A copy of them would be damaged.", "Stop it first, or make a backup of the database.").With("container", u.Name)
		}
		if !in.Running {
			return out, fault.New(409, "CTR-VOLUME-RUNNING", "“"+u.Name+"” can change files while they are copied.", "Stop it first, or copy anyway.").With("container", u.Name)
		}
	}
	l := map[string]string{}
	if in.Project != "" {
		l[api.LabelProject] = in.Project
	}
	for _, k := range []string{composeProject, composeVolume} {
		if v := from.Labels[k]; in.Same && v != "" {
			l[k] = v
		}
	}
	if err := e.newVolume(c, in.To, nil, l); err != nil {
		return out, err
	}
	defer func() {
		if err != nil { // half a copy helps nobody; this name was free before
			_ = e.drop(context.WithoutCancel(c), "/volumes/"+in.To, nil)
		}
	}()
	ctx, cancel := context.WithTimeout(c, volumeCopyLimit)
	defer cancel()
	id, err := e.tool(ctx, "", "", []toolMount{{in.Name, "/from", false}, {in.To, "/v", true}})
	if err != nil {
		return out, e.plainly(err)
	}
	defer func() { _ = e.endTool(ctx, id) }()
	// The tool ends by itself after a time without work; a long copy is work.
	beat, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		for t := time.NewTicker(looker.Idle / 3); ; {
			select {
			case <-beat.Done():
				t.Stop()
				return
			case <-t.C:
				_, _ = e.work(beat, id, "list", looker.In{Path: "/", Size: 1}, nil, nil)
			}
		}
	}()
	out, err = e.work(ctx, id, "copy", looker.In{}, nil, nil)
	if err == nil {
		err = fileFault(out)
	}
	return out, e.plainly(err)
}
