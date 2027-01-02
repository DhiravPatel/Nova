package ctr

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/compose"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/edt"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func (project) Get(id string) (prj.ReleasePlace, bool) {
	p, err := project{}.Find(nil, id)
	return p, err == nil
}

func (project) Now(context.Context, string, string, []string) (prj.Settings, error) {
	return prj.Settings{}, nil
}

// disk is what the worker of the project finds.
type disk struct {
	files  map[string]string
	links  map[string]string
	commit string
}

func (d *disk) register(k *coretest.Kit) {
	ops.Handle(k.Worker, "fil.real", func(_ *ops.Call, in filapi.PathIn) (filapi.Real, error) {
		if to := d.links[string(in.Path)]; to != "" {
			in.Path = safefs.Name(to)
		}
		return filapi.Real{Path: in.Path}, nil
	})
	ops.Handle(k.Worker, "edit.open", func(_ *ops.Call, in edt.OpenIn) (out edt.File, _ error) {
		t, ok := d.files[string(in.Path)]
		if !ok {
			return out, fault.NotFound()
		}
		return edt.File{Path: in.Path, Text: &t, Version: "v" + t, Form: edt.Form{Encoding: edt.UTF8, LineEnds: "crlf"}}, nil
	})
	ops.Handle(k.Worker, "edit.files", func(_ *ops.Call, in edt.FilesIn) (out edt.FilesOut, _ error) {
		for n := range d.files {
			if rel, ok := strings.CutPrefix(n, string(in.Path)+"/"); ok {
				out.Files = append(out.Files, safefs.Name(rel))
			}
		}
		return out, nil
	})
	ops.Stream(k.Worker, "edit.save", func(_ *ops.Call, in edt.SaveIn, s *rpc.Stream) error {
		b, err := io.ReadAll(s.Reader())
		if old, ok := d.files[string(in.Path)]; err != nil || ok && in.Base != "v"+old || !ok && in.Base != "" {
			return fault.New(409, "EDT-CHANGED", "Changed.", "")
		}
		d.files[string(in.Path)] = string(b)
		return s.Send(edt.Saved{Path: in.Path})
	})
	ops.Handle(k.Worker, release.OpCommits, func(*ops.Call, release.CommitsIn) (release.Commits, error) {
		if d.commit == "" {
			return release.Commits{}, fault.New(409, "GIT-NONE", "No repository.", "")
		}
		return release.Commits{Commit: d.commit, Commits: []release.CommitInfo{}, Files: []string{}}, nil
	})
	ops.Stream(k.Worker, release.OpSource, func(_ *ops.Call, in release.SourceIn, s *rpc.Stream) error {
		_, err := io.WriteString(s, "files of "+in.Commit[:3])
		return err
	})
}

func atHome(t *testing.T) (*coretest.Kit, *yard, *disk) {
	t.Helper()
	k, _, y := yardOf(t, func(k *core.Kernel) error { k.Provide("prj.releases", project{}); return nil })
	d := &disk{files: map[string]string{}, links: map[string]string{}, commit: strings.Repeat("c", 40)}
	d.register(k)
	return k, y, d
}

func TestCTR21_T01_FilesBesideTheStack(t *testing.T) {
	k, y, d := atHome(t)
	secret := k.Plant("password in an env file")
	d.files["/srv/shop/deploy/web.env"] = "TOKEN=" + secret + "\n"
	d.files["/srv/shop/common.conf"] = "a=1"
	in := shop("services:\n  web:\n    image: nginx\n    env_file: web.env\n    configs: [common]\n    volumes: ['./data:/data']\nconfigs:\n  common:\n    file: ../common.conf\n", 0)
	in.Folder = "deploy"
	dev := of(k, "Developer", "p1")
	good(t, start(k, dev, "stacks.apply", in, "shop"))
	web := y.orders[len(y.orders)-1].Stack.Service("web")
	if web.Env["TOKEN"] != secret || fmt.Sprint(web.Hidden) != "[TOKEN]" || web.Files[0].Content != "a=1" || web.Mounts[0].Source != "/srv/shop/deploy/data" {
		t.Errorf("%+v", web)
	}
	var s StackDetail
	dev.Do("stacks.get", StackRef{Engine: api.Docker, Name: "shop"}, "", &s)
	if s.Folder != "deploy" {
		t.Errorf("%+v", s.StackView)
	}
	in.Base = 1
	// What is missing is said with its line.
	delete(d.files, "/srv/shop/deploy/web.env")
	if f := dev.Refused("stacks.apply", in, "shop", "CTR-21-E1"); !strings.Contains(f.Message, "Line 4") {
		t.Error(f.Message)
	}
	// Nothing outside of the project, also not through a link.
	d.links["/srv/shop/deploy/web.env"] = "/home/tester/.ssh/id_ed25519"
	d.files["/home/tester/.ssh/id_ed25519"] = "x=" + secret
	dev.Refused("stacks.apply", in, "shop", "CTR-OUTSIDE")
	d.links["/srv/shop/deploy/web.env"] = "/srv/shopping/web.env"
	dev.Refused("stacks.apply", in, "shop", "CTR-OUTSIDE")
	for _, f := range []string{"..", "../x", "/etc", "a/../..", "a//b", "x\x00"} {
		in.Folder = f
		dev.Refused("stacks.apply", in, "shop", "INVALID")
	}
	k.NoLeaks()
}

func TestCTR21_T01_BuildWithTheStack(t *testing.T) {
	k, y, d := atHome(t)
	in := shop("services:\n  web:\n    build:\n      context: web\n      args: {MODE: fast}\n  db:\n    image: redis\n", 0)
	dev := of(k, "Developer", "p1")
	var seen StackChecked
	dev.Do("stacks.check", in, "", &seen)
	if len(y.builds) != 0 || seen.Plan == nil {
		t.Errorf("%+v", seen)
	}
	good(t, start(k, dev, "stacks.apply", in, "shop"))
	o := y.orders[len(y.orders)-1]
	if len(y.builds) != 1 || y.builds[0].Dir != "web" || y.builds[0].Args["MODE"] != "fast" || !strings.HasPrefix(y.builds[0].Name, "nova-stack/shop-web:") || fmt.Sprint(o.Images) != "map[web:"+sum(9)+"]" {
		t.Fatalf("%+v %+v", y.builds, o.Images)
	}
	// The same commit is not built again, another one is.
	y.images = append(y.images, api.Image{ID: sum(9), Names: []string{"docker.io/" + y.builds[0].Name}, Digests: []string{}, Users: []api.User{}})
	in.Base = 1
	good(t, start(k, dev, "stacks.apply", in, "shop"))
	if len(y.builds) != 1 {
		t.Error("the same state was built twice")
	}
	d.commit, in.Base = strings.Repeat("d", 40), 2
	y.built = fault.Spec("CTR-13-E1")
	n := len(y.orders)
	f := bad(t, start(k, dev, "stacks.apply", in, "shop"), "CTR-13-E1")
	if f.Data["service"] != "web" || f.Data["steps"] == nil {
		t.Errorf("%+v", f)
	}
	for _, o := range y.orders[n:] {
		if o.Images["web"] != "" {
			t.Error("carried out although the image is missing")
		}
	}
	d.commit = ""
	dev.Refused("stacks.apply", in, "shop", "CTR-NO-COMMIT")
	in.Project, in.Name, in.Base = "", "other", 0
	k.As("Owner").Confirmed().Refused("stacks.apply", in, "other", "CTR-21-E1") // no folder to build from
}

func TestCTR22_T04_FilesOfTheProject(t *testing.T) {
	k, _, d := atHome(t)
	d.files["/srv/shop/compose.yaml"] = shopFile
	d.files["/srv/shop/compose.prod.yaml"] = "x"
	d.files["/srv/shop/ops/docker-compose.yml"] = "services: {}\n"
	d.files["/srv/shop/ops/docker-compose.override.yml"] = "# more\n"
	d.files["/srv/shop/composer.json"] = "{}"
	dev := of(k, "Developer", "p1")
	var l stackFilesOut
	dev.Do("stacks.files", StackFilesIn{"p1"}, "", &l)
	if len(l.Folders) != 2 || l.Folders[0].Folder != "" || l.Folders[0].Files[0].Text != shopFile || fmt.Sprint(l.Folders[0].More) != "[compose.prod.yaml]" || len(l.Folders[1].Files) != 2 || !l.Repository || !l.Writable {
		t.Errorf("%+v", l)
	}
	of(k, "Developer", "p2").Refused("stacks.files", StackFilesIn{"p1"}, "", "NOT-FOUND")
	of(k, "Viewer", "p1").Refused("stacks.files", StackFilesIn{"p1"}, "", "NO-PERMISSION")

	in := shop(strings.ReplaceAll(shopFile, "${TOKEN}", "x"), 0)
	in.Write = true
	in.Files = append(in.Files, compose.File{Name: "compose.override.yaml", Text: "services:\n  web:\n    read_only: true\n"})
	j := start(k, dev, "stacks.apply", in, "shop")
	good(t, j)
	r := decode[StackResult](t, j.Result)
	if fmt.Sprint(r.Written) != "[compose.yaml compose.override.yaml]" || !r.Repository || d.files["/srv/shop/compose.yaml"] != in.Files[0].Text {
		t.Errorf("%+v %q", r, d.files)
	}
	in.Base = 1 // nothing new, so nothing is written
	j = start(k, dev, "stacks.apply", in, "shop")
	good(t, j)
	if r := decode[StackResult](t, j.Result); len(r.Written) != 0 || r.Repository {
		t.Errorf("%+v", r)
	}
	// Names of files are no paths.
	in.Base, in.Files[1].Name = 2, "../../etc/cron.d/x"
	dev.Refused("stacks.apply", in, "shop", "INVALID")
}
