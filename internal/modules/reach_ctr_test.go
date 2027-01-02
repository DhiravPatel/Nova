package modules

import (
	"path/filepath"
	"strings"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/ops"
)

// yard stands for what the engine has of both projects: a stack from a
// terminal, a volume, a network and an image of each.
func (x *land) yard() {
	both := func(f func(n string)) {
		for _, n := range []string{"shop", mark} {
			f(n)
		}
	}
	user := func(n string) api.User {
		return api.User{Ref: api.Ref{Engine: api.Docker, ID: strings.Repeat(n[:1], 64), Name: n + "-container"}, Folder: filepath.Join(x.home, n)}
	}
	owner := func(n string) string { return n + "-project" }
	ops.Handle(x.Broker, api.OpStacks, func(*ops.Call, api.StacksIn) (out []api.StackSeen, _ error) {
		both(func(n string) {
			out = append(out, api.StackSeen{Name: n + "-stack", Folder: filepath.Join(x.home, n), Files: []string{}, Services: []string{"web"}})
		})
		return out, nil
	})
	ops.Handle(x.Broker, api.OpVolumes, func(_ *ops.Call, in api.VolumesIn) (out api.VolumesOut, _ error) {
		both(func(n string) {
			if len(in.Names) == 0 || in.Names[0] == n+"-volume" {
				out.Volumes = append(out.Volumes, api.Volume{Name: n + "-volume", Driver: "local", Kind: "local", Users: []api.User{}, Project: owner(n)})
			}
		})
		return out, nil
	})
	ops.Handle(x.Broker, api.OpNetworks, func(*ops.Call, api.ImagesIn) (out []api.Net, _ error) {
		both(func(n string) {
			out = append(out, api.Net{ID: n + "-net", Name: n + "-net", Driver: "bridge", Ranges: []string{}, Owner: owner(n), Members: []api.Member{}})
		})
		return out, nil
	})
	ops.Handle(x.Broker, api.OpImages, func(*ops.Call, api.ImagesIn) (out api.ImagesOut, _ error) {
		both(func(n string) {
			out.Images = append(out.Images, api.Image{ID: n + "-image", Names: []string{n + ":1"}, Digests: []string{}, Users: []api.User{user(n)}})
		})
		return out, nil
	})
}

// How the actions of CTR for images, volumes, networks and stacks are tried
// (see rest in reach_test.go). The module has tests of its own for them.
func init() {
	const server = "images and accesses belong to the whole server: TestCTR12 and TestCTR17 in ctr"
	with := func(more M) M {
		out := M{"engine": "docker", "name": mark + "-volume"}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	net := func(more M) M {
		out := M{"engine": "docker", "id": mark + "-net", "name": mark + "-net"}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	stack := M{"engine": "docker", "name": "other", "project": "@project", "files": []M{{"name": "compose.yaml", "text": "services: {web: {image: x}}"}}, "base": 0}
	for name, l := range map[string][]try{
		"images.list":       {{in: M{"engine": "docker"}}},
		"images.look":       deny(M{"engine": "docker", "image": "x", "project": "@project"}),
		"images.newer":      same("no registry was asked in this test"),
		"containers.shell":  mine("the door is random, for one session and one minute"),
		"images.updates":    same("nothing was updated in this test"),
		"registries.list":   deny(M{}),
		"registries.found":  deny(M{}),
		"registries.remove": mine(server),

		"volumes.list":         {{in: M{"engine": "docker"}}},
		"volumes.label":        deny(with(M{"label": "x"})),
		"volumes.copy":         deny(with(M{"to": "x"})),
		"volumes.copies":       deny(with(nil)),
		"volumes.backup":       deny(with(nil)),
		"volumes.restore":      deny(with(M{"copy": "x", "to": "x"})),
		"volumes.remove":       deny(with(nil)),
		"volumes.files":        deny(with(M{"path": ""})),
		"volumes.files.change": deny(with(M{"path": "x", "do": "remove"})),
		"volumes.files.read":   deny(with(M{"path": "x"})),
		"volumes.files.text":   deny(with(M{"path": "x"})),
		"volumes.files.write":  deny(with(M{"path": "x", "size": 0})),
		"volumes.close":        deny(with(nil)),

		"networks.list":   {{in: M{"engine": "docker"}}},
		"networks.remove": deny(net(nil)),
		"networks.join":   deny(net(M{"container": M{"engine": "docker", "id": "s", "name": "shop-container"}})),
		"networks.leave":  deny(net(M{"container": M{"engine": "docker", "id": "s", "name": "shop-container"}})),

		"stacks.list":   look,
		"stacks.get":    deny(M{"engine": "docker", "name": mark + "-stack"}),
		"stacks.check":  deny(stack),
		"stacks.apply":  deny(stack),
		"stacks.remove": deny(M{"engine": "docker", "name": mark + "-stack"}),
	} {
		rest[name] = l
	}
	const engine = "the engine, not a thing in it"
	for key, why := range map[string]string{
		"images.build engine":       engine,
		"images.build dir":          relative,
		"images.build file":         relative,
		"images.build target":       "a stage inside of the build file",
		"images.build secrets":      "names of secrets of the project that At names",
		"images.follow engine":      ofIt,
		"images.follow follow":      "a choice",
		"images.update to":          "an image of a registry",
		"images.update.back engine": ofIt,
		"images.update.back update": ofIt,
		"networks.create engine":    engine,
		"networks.create range":     "addresses",
		"networks.test to":          "checked in the module: TestCTR20 in ctr",
		"volumes.create engine":     engine,
		"volumes.copies engine":     engine,
		"volumes.backup engine":     engine,
		"volumes.restore engine":    engine,
		"volumes.restore copy":      "only copies that hold this volume are accepted",
		"volumes.restore to":        "the name of a new volume",
		"volumes.create folder":     "the guard of the broker compares it with the project",
	} {
		inside[key] = why
	}
}
