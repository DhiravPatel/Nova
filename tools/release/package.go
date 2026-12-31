package main

import (
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/updater"
)

// nfpm makes the packages. It is fetched by its exact version and checked by
// Go's own register of checksums; nothing is installed.
const nfpm = "github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.46.3"

func nfpmVersion([]string) error { fmt.Println(nfpm); return nil }

const (
	module = "github.com/nova-desktop/nova"
	// placeholder until the project has a domain.
	noRepository = "https://repository.invalid/nova"
)

type content struct {
	Source   string   `json:"src,omitempty"`
	Path     string   `json:"dst"`
	Type     string   `json:"type,omitempty"`
	FileInfo fileInfo `json:"file_info"`
}

type fileInfo struct {
	Mode  int       `json:"mode"`
	MTime time.Time `json:"mtime"`
}

func pack(args []string) error {
	f := flag.NewFlagSet("package", flag.ExitOnError)
	version := f.String("version", "", "number of the version")
	arches := f.String("arch", "amd64,arm64", "processor types")
	formats := f.String("format", "deb,rpm", "kinds of packages")
	out := f.String("out", "dist", "folder for the packages")
	channel := f.String("channel", "stable", "stable, long-term, early or nightly")
	repo := f.String("repository", noRepository, "address of the package source")
	vkey := f.String("versions-key", "", "file with the public key for the list of versions")
	nkey := f.String("notices-key", "", "file with the public key for warnings")
	overlay := f.String("overlay", "", "Go overlay file (only for tests of the return)")
	_ = f.Parse(args)
	if !updater.ValidVersion(*version) {
		return fmt.Errorf("%q is not a version", *version)
	}
	epoch, err := strconv.ParseInt(os.Getenv("SOURCE_DATE_EPOCH"), 10, 64)
	if err != nil {
		return errors.New("set SOURCE_DATE_EPOCH to the time of the commit; without it two builds differ")
	}
	at := time.Unix(epoch, 0).UTC()
	rel := install.Release{Repository: *repo, Channel: *channel, Built: at}
	if rel.VersionsKey, err = publicKey(*vkey); err != nil {
		return err
	}
	if rel.NoticesKey, err = publicKey(*nkey); err != nil {
		return err
	}
	if rel.VersionsKey == "" {
		fmt.Fprintln(os.Stderr, "note: without -versions-key this build cannot check for updates")
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	for _, arch := range strings.Split(*arches, ",") {
		if arch != "amd64" && arch != "arm64" {
			return fmt.Errorf("unknown processor type %q", arch)
		}
		if err := packArch(*version, arch, strings.Split(*formats, ","), *out, *overlay, rel, at); err != nil {
			return err
		}
	}
	return nil
}

func command(env []string, name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Env = append(os.Environ(), env...)
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("%s %s: %w", name, args[0], err)
	}
	return nil
}

func packArch(version, arch string, formats []string, out, overlay string, rel install.Release, at time.Time) error {
	stage, err := os.MkdirTemp("", "nova-package-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	build := []string{"build", "-trimpath", "-buildvcs=false", "-ldflags", "-s -w -buildid= -X main.version=" + version}
	if overlay != "" {
		build = append(build, "-overlay", overlay)
	}
	// Fixed, so that the settings of a build machine change nothing.
	env := []string{"CGO_ENABLED=0", "GOOS=linux", "GOARCH=" + arch, "GOAMD64=v1", "GOARM64=v8.0", "GOFLAGS=-mod=readonly", "GOTOOLCHAIN=local"}
	var files []content
	// The keeper of a shell is a small program of its own, because one runs for
	// every shell. nova-copies reads backups without NOVA, also on a machine that
	// has none; here it is at hand when Core does not start. All are in one
	// package, so they are only exchanged together.
	for _, name := range []string{"nova", "nova-keeper", "nova-copies"} {
		bin := filepath.Join(stage, name)
		if err := command(env, "go", append(slices.Clone(build), "-o", bin, "./cmd/"+name)...); err != nil {
			return err
		}
		if err := noDevelopment(bin, "web/dist"); err != nil {
			return err
		}
		files = append(files, content{Source: bin, Path: filepath.Join(filepath.Dir(install.Program), name), FileInfo: fileInfo{Mode: 0o755}})
	}
	add := func(src, dst string) {
		files = append(files, content{Source: src, Path: dst, FileInfo: fileInfo{Mode: 0o644}})
	}
	units, err := filepath.Glob("packaging/systemd/*")
	if err != nil || len(units) == 0 {
		return errors.Join(err, errors.New("no units; run this in the root folder of the project"))
	}
	for _, u := range units {
		add(u, "/usr/lib/systemd/system/"+filepath.Base(u))
	}
	add("packaging/sysusers.conf", "/usr/lib/sysusers.d/nova.conf")
	add("packaging/tmpfiles.conf", "/usr/lib/tmpfiles.d/nova.conf")
	add("LICENSE", "/usr/share/doc/nova-desktop/copyright")
	relFile := filepath.Join(stage, "release.json")
	if err := writeJSON(relFile, rel); err != nil {
		return err
	}
	add(relFile, "/usr/lib/nova/release.json")

	// The manifest names every file with its checksum, for the install record.
	var m install.Manifest
	b, err := os.ReadFile("packaging/manifest.json")
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err != nil {
		return err
	}
	for i := range files {
		files[i].FileInfo.MTime = at
		sum, err := checksum(files[i].Source)
		if err != nil {
			return err
		}
		m.Files = append(m.Files, install.File{Path: files[i].Path, SHA256: sum})
	}
	manFile := filepath.Join(stage, "manifest.json")
	if err := writeJSON(manFile, m); err != nil {
		return err
	}
	files = append(files, content{Source: manFile, Path: "/usr/lib/nova/manifest.json", FileInfo: fileInfo{0o644, at}})
	// rpm removes only folders that the package names.
	for _, d := range []string{"/usr/lib/nova", "/usr/share/doc/nova-desktop"} {
		files = append(files, content{Path: d, Type: "dir", FileInfo: fileInfo{0o755, at}})
	}
	slices.SortFunc(files, func(a, b content) int { return strings.Compare(a.Path, b.Path) })

	scripts := map[string]string{}
	list, err := filepath.Glob("packaging/scripts/*-*.sh")
	if err != nil {
		return err
	}
	for _, s := range list {
		b, err := os.ReadFile(s)
		if err != nil {
			return err
		}
		stop, err := os.ReadFile("packaging/scripts/stop.sh")
		if err != nil {
			return err
		}
		name := filepath.Base(s)
		scripts[name] = filepath.Join(stage, name)
		if err := os.WriteFile(scripts[name], bytes.Replace(b, []byte("#include stop.sh\n"), stop, 1), 0o755); err != nil {
			return err
		}
	}
	for _, format := range formats {
		cfg := map[string]any{
			"name": m.Package, "arch": arch, "platform": "linux", "version": version, "version_schema": "semver", "release": "1",
			"section": "admin", "priority": "optional", "maintainer": "The NOVA project <packages@nova.invalid>",
			"description": "A desktop in the browser for a Linux server\nNOVA is reached through an SSH tunnel and opens no port to the network.\nThis is an alpha version and not meant for important servers.",
			"license":     "AGPL-3.0-only", "homepage": "https://nova.invalid", "mtime": at, "contents": files,
			"rpm": map[string]any{"group": "System Environment/Daemons", "summary": "A desktop in the browser for a Linux server", "compression": "zstd", "buildhost": "nova"},
			"deb": map[string]any{"compression": "xz"},
		}
		switch format {
		case "deb":
			cfg["depends"] = []string{"systemd (>= 249)", "passwd"}
			// OpenStack uses the same folders and the same name of a program.
			cfg["conflicts"] = []string{"nova-common", "python3-novaclient"}
			cfg["scripts"] = map[string]string{"postinstall": scripts["deb-postinst.sh"], "preremove": scripts["deb-prerm.sh"], "postremove": scripts["deb-postrm.sh"]}
		case "rpm":
			cfg["depends"] = []string{"systemd >= 249", "shadow-utils"}
			cfg["conflicts"] = []string{"openstack-nova-common", "python3-novaclient"}
			cfg["scripts"] = map[string]string{"postinstall": scripts["rpm-post.sh"], "preremove": scripts["rpm-preun.sh"], "postremove": scripts["rpm-postun.sh"]}
		default:
			return fmt.Errorf("unknown kind of package %q", format)
		}
		conf := filepath.Join(stage, format+".json") // JSON is YAML as well
		if err := writeJSON(conf, cfg); err != nil {
			return err
		}
		target := filepath.Join(out, fmt.Sprintf("%s_%s_%s.%s", m.Package, version, arch, format))
		if err := command([]string{"GOFLAGS="}, "go", "run", nfpm, "package", "--config", conf, "--packager", format, "--target", target); err != nil {
			return err
		}
		sum, err := checksum(target)
		if err != nil {
			return err
		}
		st, err := os.Stat(target)
		if err != nil {
			return err
		}
		if st.Size() > 60<<20 {
			return fmt.Errorf("%s is larger than 60 MB (INS-02)", target)
		}
		fmt.Printf("%s  %s\n", sum, filepath.Base(target))
	}
	return nil
}

// noDevelopment refuses a program that lets people in without a proof. The
// interface inside the program knows the names of these actions in every
// build (it shows the button only if the server says so), so only names beyond
// those of its files count.
func noDevelopment(program, interfaceFiles string) error {
	info, err := buildinfo.ReadFile(program)
	if err != nil {
		return err
	}
	for _, s := range info.Settings {
		if s.Key == "-tags" && s.Value != "" {
			return fmt.Errorf("%s was built with the tags %q; versions are built without any", filepath.Base(program), s.Value)
		}
	}
	b, err := os.ReadFile(program)
	if err != nil {
		return err
	}
	for _, name := range []string{"iam.dev-sign-in", "iam.dev-confirm"} {
		known := 0
		err := filepath.WalkDir(interfaceFiles, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			f, err := os.ReadFile(p) //nolint:gosec // files of this build
			known += bytes.Count(f, []byte(name))
			return err
		})
		if err != nil {
			return err
		}
		if bytes.Count(b, []byte(name)) > known {
			return fmt.Errorf("%s contains %s, which only development may have", filepath.Base(program), name)
		}
	}
	return nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func checksum(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

func publicKey(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if _, err := updater.ParseKey(s); err != nil {
		return "", fmt.Errorf("%s is no public key", path)
	}
	return s, nil
}

// planLines says in five lines what an installation does (INS-03).
func planLines() ([]string, error) {
	var m install.Manifest
	b, err := os.ReadFile("packaging/manifest.json")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	var acc, ports []string
	for _, a := range m.Accounts {
		acc = append(acc, a.Name)
	}
	for _, p := range m.Ports {
		ports = append(ports, strconv.Itoa(p.Port)+" for "+p.Purpose)
	}
	return []string{
		"Added:      a package source with its own key, the package " + m.Package + ", folders " + strings.Join(m.Folders, ", "),
		"Accounts:   " + strings.Join(acc, ", ") + " (none can sign in)",
		"Ports:      " + strings.Join(ports, ", ") + "; only on 127.0.0.1, not reachable from the network",
		"Untouched:  " + m.Untouched,
		"Removal:    " + m.Remove,
	}, nil
}

func printPlan([]string) error {
	l, err := planLines()
	for _, s := range l {
		fmt.Println(s)
	}
	return err
}
