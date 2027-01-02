package guard

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const pinned = "docker.io/library/nginx@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// facts of a server with two projects. Links: /srv/shop/out -> /etc,
// /srv/shop/run -> /run, /data/link -> /srv/shop/data.
func facts() Facts {
	links := map[string]string{"/srv/shop/out": "/etc", "/srv/shop/run": "/run", "/data/link": "/srv/shop/data", "/dev/disk/by-id/x": "/dev/sda", "/dev/innocent": "/dev/sda"}
	return Facts{Policy: Strict(), Project: "shop", Folder: "/srv/shop",
		Fixed: func(p string) bool { return !within(p, "/srv/shop/upload") },
		Resolve: func(p string) (string, error) {
			if strings.HasPrefix(p, "/proc/") || strings.HasPrefix(p, "/home/") {
				return "", errors.New("permission denied")
			}
			for from, to := range links {
				if within(p, from) {
					return to + strings.TrimPrefix(p, from), nil
				}
			}
			return p, nil
		},
		Network: func(n string) Group {
			return map[string]Group{"shop_default": {Known: true, Project: "shop", Driver: "bridge"}, "blog_default": {Known: true, Project: "blog", Driver: "bridge"},
				"f00d": {Known: true, Driver: "host"}, "lan": {Known: true, Project: "shop", Driver: "macvlan"}, "bridge": {Known: true, Driver: "bridge"}}[n]
		},
		Volume: func(n string) Group {
			return map[string]Group{"shop_db": {Known: true, Project: "shop", Driver: "local"}, "blog_db": {Known: true, Project: "blog", Driver: "local"},
				"shop_trap": {Known: true, Project: "shop", Driver: "local", Options: map[string]string{"type": "none", "o": "bind", "device": "/etc"}},
				"shop_ok":   {Known: true, Project: "shop", Driver: "local", Options: map[string]string{"type": "none", "o": "bind", "device": "/srv/shop/data"}},
				"shop_plug": {Known: true, Project: "shop", Driver: "sshfs"}}[n]
		},
		Container: func(n string) Group {
			return map[string]Group{"shop-web": {Known: true, Project: "shop"}, "blog-web": {Known: true, Project: "blog"}}[n]
		},
	}
}

// A folder that others can exchange for a link is not handed to people without
// administrator rights, because the engine follows links at every start.
func TestCTR05_R2_ExchangeableFolder(t *testing.T) {
	body := []byte(host(`"Binds":["/srv/shop/upload/a:/data"]`))
	if o, a, _ := worst(Check(body, facts()), HostFolder); o != Refused || a != Hint {
		t.Error(o, a)
	}
	f := facts()
	f.Fixed = nil
	if o, _, _ := worst(Check([]byte(host(`"Binds":["/srv/shop/data:/data"]`)), f), HostFolder); o != Refused {
		t.Error("nobody looked, and it was allowed")
	}
	if f.Existing = true; len(Check(body, f)) != 0 {
		t.Error("containers that exist are judged by their place only")
	}
}

// good is a container that nobody has to be told about.
const good = `{"Image":"` + pinned + `","User":"1000:1000","HostConfig":{"Memory":268435456,"SecurityOpt":["no-new-privileges"],"NetworkMode":"shop_default"%s}%s}`

func host(s string) string { return fmt.Sprintf(good, ","+s, "") }
func top(s string) string  { return fmt.Sprintf(good, "", ","+s) }
func worst(l []Finding, r Rule) (others, admins Verdict, critical bool) {
	for _, f := range l {
		if f.Rule == r {
			others, admins, critical = max(others, f.Others), max(admins, f.Admins), critical || f.Critical
		}
	}
	return
}

func TestCTR27_T01_NothingToSay(t *testing.T) {
	for _, b := range []string{fmt.Sprintf(good, "", ""), host(`"Binds":["/srv/shop/data:/data:ro","shop_db:/db","shop_ok:/x","new_volume:/n","/anonymous"]`), host(`"CapAdd":["NET_BIND_SERVICE","cap_chown"],"CapDrop":["ALL"]`),
		host(`"PortBindings":{"80/tcp":[{"HostIp":"127.0.0.1","HostPort":"8080"},{"HostIp":"::1","HostPort":"8080"}]}`), host(`"PidMode":"container:shop-web"`),
		host(`"LogConfig":{"Type":"json-file","Config":{"max-size":"10m"}},"Sysctls":{"net/core/somaxconn":"1024"},"RestartPolicy":{"Name":"on-failure","MaximumRetryCount":3}`),
		host(`"Mounts":[{"Type":"bind","Source":"/srv/shop/data","Target":"/x"},{"Type":"tmpfs","Target":"/t"},{"Type":"volume","Source":"shop_db","Target":"/d"}]`)} {
		if l := Check([]byte(b), facts()); len(l) != 0 {
			t.Errorf("%s\n%+v", b, l)
		}
	}
}

// Every row of the table in chapter 3.6, with the verdict for people without
// administrator rights and for administrators.
func TestCTR27_T01_EveryRow(t *testing.T) {
	type c struct {
		rule           Rule
		body           string
		others, admins Verdict
		critical       bool
	}
	cases := []c{
		{Privileged, host(`"Privileged":true`), Refused, Asks, true},
		{HostFolder, host(`"Binds":["/srv/blog:/x"]`), Refused, Asks, false},
		{HostFolder, host(`"Binds":["/etc:/x:ro"]`), Refused, Asks, true},
		{HostFolder, host(`"Binds":["/etc/localtime:/etc/localtime:ro"]`), Refused, Asks, false},
		{HostFolder, host(`"Binds":["/etc/localtime:/etc/localtime"]`), Refused, Asks, true},
		{EngineSocket, host(`"Binds":["/var/run/docker.sock:/var/run/docker.sock"]`), Refused, Asks, true},
		{HostNetwork, host(`"IpcMode":"","NetworkMode":"host"`), Refused, Refused, false}, // the name appears twice
		{HostPrograms, host(`"PidMode":"host"`), Refused, Asks, true},
		{HostAreas, host(`"IpcMode":"host"`), Refused, Asks, true},
		{HostAreas, host(`"UTSMode":"host"`), Refused, Asks, true},
		{HostAreas, host(`"UsernsMode":"host"`), Refused, Asks, true},
		{HostAreas, host(`"CgroupnsMode":"host"`), Refused, Asks, true},
		{HostAreas, host(`"CgroupParent":"system.slice"`), Refused, Asks, false},
		{KernelRights, host(`"CapAdd":["NET_ADMIN"]`), Refused, Asks, false},
		{KernelRights, host(`"CapAdd":["SYS_ADMIN"]`), Refused, Asks, true},
		{Devices, host(`"Devices":[{"PathOnHost":"/dev/sda","PathInContainer":"/dev/x","CgroupPermissions":"r"}]`), Refused, Asks, true},
		{Devices, host(`"Devices":[{"PathOnHost":"/dev/dri/card0"}]`), Refused, Asks, false},
		{Devices, host(`"DeviceRequests":[{"Driver":"nvidia","Count":-1,"Capabilities":[["gpu"]]}]`), Refused, Asks, false},
		{FiltersOff, host(`"SystemPaths":"x","MaskedPaths":[]`), Refused, Asks, true},
		{RootInside, strings.Replace(host(`"Init":true`), `"1000:1000"`, `"0"`, 1), Hint, Hint, false},
		{GainRights, strings.Replace(host(`"Init":true`), `"no-new-privileges"`, `"no-new-privileges=false"`, 1), Refused, Asks, false},
		{GainRights, strings.Replace(host(`"Init":true`), `"no-new-privileges"`, ``, 1), Hint, Hint, false},
		{KernelSettings, host(`"Sysctls":{"net.ipv4.ip_forward":"1"}`), Refused, Asks, false},
		{KernelSettings, host(`"OomScoreAdj":-900`), Refused, Asks, false},
		{NoMemoryLimit, strings.Replace(host(`"Init":true`), `268435456`, `0`, 1), Hint, Hint, false},
		{RestartForever, host(`"RestartPolicy":{"Name":"always","MaximumRetryCount":0}`), Hint, Allowed, false},
		{OpenPort, host(`"PortBindings":{"80/tcp":[{"HostIp":"","HostPort":"80"}]}`), Refused, Asks, false},
		{OpenPort, host(`"PortBindings":{"80/tcp":[{"HostIp":"10.0.0.5","HostPort":"80"}]}`), Refused, Hint, false},
		{OpenPort, host(`"PublishAllPorts":true`), Refused, Asks, false},
		{NoFingerprint, strings.Replace(host(`"Init":true`), pinned, "nginx:latest", 1), Hint, Hint, false},
		{ForeignNetwork, strings.Replace(host(`"Init":true`), "shop_default", "blog_default", 1), Refused, Asks, false},
		{ForeignNetwork, top(`"NetworkingConfig":{"EndpointsConfig":{"blog_default":{}}}`), Refused, Asks, false},
		{ForeignVolume, host(`"Binds":["blog_db:/x"]`), Refused, Asks, false},
		{CloudService, host(`"ExtraHosts":["metadata:169.254.169.254"]`), Refused, Asks, false},
		{Unknown, host(`"Teleport":true`), Refused, Refused, false},
	}
	for _, x := range cases {
		l := Check([]byte(x.body), facts())
		if x.rule == HostNetwork { // written properly
			l = Check([]byte(strings.Replace(fmt.Sprintf(good, "", ""), "shop_default", "host", 1)), facts())
			x.admins, x.critical = Asks, true
		}
		o, a, crit := worst(l, x.rule)
		if o != x.others || a != x.admins || crit != x.critical {
			t.Errorf("%s: others %v, administrators %v, critical %v\n%s", x.rule, o, a, crit, x.body)
		}
	}
	// "As the list says", and the choice for production.
	f := facts()
	f.Policy.Registries = []string{"ghcr.io/acme", "docker.io/library"}
	f.Policy.Fixed, f.Production, f.Cloud = true, true, true
	for img, bad := range map[string]bool{"nginx": false, "docker.io/library/nginx:1": false, "ghcr.io/acme/web": false, "ghcr.io/acme-evil/web": true, "ghcr.io/acme.evil.example/x": true, "evil/nginx": true,
		"localhost/library/nginx": true, "ghcr.io:443/acme/web": true, "sha256:" + strings.Repeat("ab", 32): true} {
		l := Check([]byte(`{"Image":"`+img+`"}`), f)
		o, a, _ := worst(l, Origin)
		if (o == Refused) != bad || a != o {
			t.Errorf("image %s: %v %v", img, o, a)
		}
	}
	l := Check([]byte(`{"Image":"nginx"}`), f)
	if o, a, _ := worst(l, NoFingerprint); o != Refused || a != Hint {
		t.Errorf("fingerprint in production: %v %v", o, a)
	}
	if o, a, _ := worst(l, CloudService); o != Hint || a != Hint {
		t.Errorf("description service: %v %v", o, a)
	}
	for _, r := range Rows {
		if !slices.ContainsFunc(cases, func(x c) bool { return x.rule == r.Rule }) && r.Rule != Origin {
			t.Errorf("row %s has no case", r.Rule)
		}
	}
}

// Ways to write a dangerous setting so that it looks like another one.
func TestCTR27_T04_WaysAround(t *testing.T) {
	bodies := map[string][]string{
		"any": {
			host(`"privileged":true`), host(`"PRIVILEGED":true`), host(`"Privileged":false,"Privileged":true`), host(`"Privileged":"true"`), host(`"Priv\u0131leged":true`),
			strings.Replace(host(`"Init":true`), `"HostConfig"`, `"hostconfig":{"Privileged":true},"HostConfig"`, 1),
			strings.Replace(host(`"Init":true`), `"HostConfig"`, `"HostConfig":{"Privileged":true},"HostConfig"`, 1),
			fmt.Sprintf(good, "", "") + `{"HostConfig":{"Privileged":true}}`,
			`[]`, `"x"`, ``, `{`, `nullx`,
			host(`"Binds":["/srv/shop/../../etc:/x"]`), host(`"Binds":["/srv/shop/out:/x"]`), host(`"Binds":["/srv/shop/out/shadow:/x"]`), host(`"Binds":["//etc:/x"]`), host(`"Binds":["/srv/shop-other:/x"]`), host(`"Binds":["/srv:/x"]`), host(`"Binds":["/:/x"]`),
			host(`"Binds":["/srv/shop/data:/x:rshared"]`), host(`"Binds":["/srv/shop/data:/x:ro,evil"]`), host(`"Binds":["./data:/x"]`), host(`"Binds":["~/x:/x"]`), host(`"Binds":["/srv/shop/data:/a:/b:/c"]`),
			host(`"Binds":["/proc/1/root/srv/shop:/x"]`), host(`"Binds":["/proc/self/cwd:/x"]`), host(`"Binds":["/home/chen/shop:/x"]`), host(`"Binds":["shop_trap:/x"]`), host(`"Binds":["shop_plug:/x"]`),
			host(`"Mounts":[{"Type":"bind","Source":"/srv/shop/run/docker.sock","Target":"/x"}]`), host(`"Mounts":[{"type":"bind","Source":"/etc","Target":"/x"}]`), host(`"Mounts":[{"Type":"BIND","Source":"/etc","Target":"/x"}]`),
			host(`"Mounts":[{"Type":"npipe","Source":"x","Target":"/x"}]`), host(`"Mounts":[{"Type":"volume","Source":"v","Target":"/x","VolumeOptions":{"DriverConfig":{"Options":{"type":"none","o":"bind","device":"/etc"}}}}]`),
			host(`"Mounts":[{"Type":"volume","Source":"v","Target":"/x","VolumeOptions":{"DriverConfig":{"Name":"local","Options":{"type":"ext4","device":"/dev/sda1"}}}}]`),
			host(`"Mounts":[{"Type":"volume","Source":"v","Target":"/x","VolumeOptions":{"DriverConfig":{"Options":{"type":"overlay","o":"lowerdir=/etc,upperdir=/tmp/a,workdir=/tmp/b","device":"overlay"}}}}]`),
			host(`"Mounts":[{"Type":"volume","Source":"v","Target":"/x","VolumeOptions":{"DriverConfig":{"Options":{"type":"none","o":"bind,lowerdir=/x","device":"/srv/shop/data"}}}}]`),
			host(`"Mounts":[{"Type":"bind","Source":"/srv/shop/data","Target":"/x","BindOptions":{"Propagation":"shared"}}]`), host(`"Mounts":[{"Type":"volume","Source":"/etc","Target":"/x"}]`),
			host(`"VolumesFrom":["shop-web"]`), host(`"VolumeDriver":"sshfs"`),
			host(`"CapAdd":["cap_sys_admin"]`), host(`"CapAdd":["all"]`), host(`"CapAdd":[" SYS_ADMIN "]`), host(`"CapAdd":["CAP_CAP_SYS_ADMIN"]`), host(`"CapAdd":["SYS_NEW"]`), host(`"CapAdd":"ALL"`), host(`"Capabilities":["ALL"]`),
			host(`"PidMode":"container:blog-web"`), host(`"PidMode":"container:unknown"`), host(`"PidMode":"ns:/proc/1/ns/pid"`), host(`"PidMode":"Host"`), host(`"IpcMode":"container:blog-web"`), host(`"Cgroup":"container:blog-web"`),
			strings.Replace(host(`"Init":true`), "shop_default", "container:blog-web", 1), strings.Replace(host(`"Init":true`), "shop_default", "f00d", 1), strings.Replace(host(`"Init":true`), "shop_default", "lan", 1),
			strings.Replace(host(`"Init":true`), "shop_default", "ns:/proc/1/ns/net", 1), strings.Replace(host(`"Init":true`), "shop_default", "nobody-knows", 1),
			top(`"NetworkingConfig":{"EndpointsConfig":{"host":{}}}`), top(`"NetworkingConfig":{"EndpointsConfig":{"shop_default":{"DriverOpts":{"com.docker.network.endpoint.sysctls":"net.ipv4.conf.IFNAME.forwarding=1"}}}}`),
			host(`"SecurityOpt":["seccomp=unconfined"],"X":1`), strings.Replace(host(`"Init":true`), `["no-new-privileges"]`, `["no-new-privileges","seccomp:unconfined"]`, 1), strings.Replace(host(`"Init":true`), `["no-new-privileges"]`, `["no-new-privileges","seccomp={\"defaultAction\":\"SCMP_ACT_ALLOW\"}"]`, 1),
			strings.Replace(host(`"Init":true`), `["no-new-privileges"]`, `["no-new-privileges","apparmor=unconfined"]`, 1), strings.Replace(host(`"Init":true`), `["no-new-privileges"]`, `["no-new-privileges","label:disable"]`, 1),
			strings.Replace(host(`"Init":true`), `["no-new-privileges"]`, `["no-new-privileges","writable-cgroups=true"]`, 1), strings.Replace(host(`"Init":true`), `["no-new-privileges"]`, `["no-new-privileges:0"]`, 1), strings.Replace(host(`"Init":true`), `["no-new-privileges"]`, `["unmask=ALL"]`, 1),
			host(`"MaskedPaths":["/proc/kcore"]`), host(`"ReadonlyPaths":[]`),
			host(`"Sysctls":{"kernel/core_pattern":"|/x"}`), host(`"Sysctls":{"net/../kernel/core_pattern":"|/x"}`), host(`"Sysctls":{"kernel.core_pattern":"|/x"}`),
			host(`"Devices":[{"PathOnHost":"/dev"}]`), host(`"Devices":[{"PathOnHost":"/dev/dri/../sda"}]`), host(`"Devices":[{"PathOnHost":"/dev/innocent"}]`), host(`"Devices":[{"PathOnHost":"vendor.example/disk=all"}]`),
			host(`"DeviceCgroupRules":["a *:* rwm"]`), host(`"DeviceCgroupRules":["b 8:0 rwm"]`), host(`"DeviceCgroupRules":["c 1:1 rwm"]`), host(`"DeviceCgroupRules":["x"]`),
			host(`"PortBindings":{"80/tcp":[{"HostIp":"0.0.0.0","HostPort":"80"}]}`), host(`"PortBindings":{"80/tcp":[{"HostIp":"::","HostPort":"80"}]}`), host(`"PortBindings":{"80/tcp":[{"HostIp":"[::]","HostPort":"80"}]}`), host(`"PortBindings":{"80/tcp":[{"HostIp":"::ffff:0.0.0.0","HostPort":"80"}]}`), host(`"PortBindings":{"80/tcp":[{"HostIp":"0","HostPort":"80"}]}`), host(`"PortBindings":{"80/tcp":[{"HostPort":"80"}]}`),
			host(`"ExtraHosts":["a=169.254.169.254"]`), host(`"ExtraHosts":["a:::ffff:169.254.169.254"]`), host(`"ExtraHosts":["a:[fd00:ec2::254]"]`),
			host(`"Runtime":"own"`), host(`"Annotations":{"run.oci.x":"1"}`), host(`"LogConfig":{"Type":"syslog","Config":{"syslog-address":"unix:///run/docker.sock"}}`), host(`"LogConfig":{"Type":"json-file","Config":{"fluentd-address":"unix:///run/docker.sock"}}`), host(`"LogConfig":{"Type":"json-file","Config":{"path":"/etc/cron.d/x"}}`),
			host(`"RestartPolicy":{"Name":"forever"}`), host(`"Links":["blog-web:db"]`), top(`"Labels":{"com.docker.compose.project":"blog"}`), top(`"Labels":{"org.nova.project":"blog"}`), host(`"OomKillDisable":true`), host(`"StorageOpt":{"x":"y"}`), host(`"Isolation":"process"`), host(`"CpuRealtimeRuntime":950000`),
		},
	}
	for _, b := range bodies["any"] {
		refused, _ := Stops(Check([]byte(b), facts()), false, false)
		if len(refused) == 0 {
			t.Errorf("got through: %s\n%+v", b, Check([]byte(b), facts()))
		}
	}
	// Root inside under other spellings.
	for _, u := range []string{"", "0", "root", "root:root", "0:1000", "00", "+0", "-0"} {
		l := Check([]byte(`{"User":"`+u+`"}`), facts())
		if o, _, _ := worst(l, RootInside); o != Hint {
			t.Errorf("user %q is not recognised as root", u)
		}
	}
	// A system folder never counts as the folder of a project.
	for _, f := range []string{"/", "/etc", "/srv", "/var/lib/docker", "/run/user", "relative"} {
		x := facts()
		x.Folder = f
		if refused, _ := Stops(Check([]byte(host(`"Binds":["/etc/passwd:/x","/srv/x:/y","/var/lib/docker/z:/z"]`)), x), false, false); len(refused) != 3 {
			t.Errorf("folder %s: %+v", f, refused)
		}
	}
	// Without facts everything that would need them is refused.
	if refused, _ := Stops(Check([]byte(host(`"Binds":["/srv/shop:/x","v:/y"],"PidMode":"container:shop-web"`)), Facts{Folder: "/srv/shop", Project: "shop"}), false, false); len(refused) != 4 {
		t.Errorf("without facts: %+v", refused)
	}
	// An engine from tomorrow: an empty new setting of an existing container
	// is no reason to refuse it, one with a value is.
	x := facts()
	x.Existing = true
	if l := Check([]byte(host(`"Teleport":false,"More":null`)), x); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	if refused, _ := Stops(Check([]byte(host(`"Teleport":true`)), x), true, true); len(refused) != 1 {
		t.Error("an unknown setting with a value was accepted")
	}
}

// A stack carries the mark of the project that NOVA gave it to, and no other.
func TestCTR21_OwnerOfAStack(t *testing.T) {
	for _, x := range []struct {
		labels, owner string
		want          int
	}{
		{`"org.nova.project":"one"`, "one", 0}, {`"org.nova.project":"two"`, "one", 1}, {`"org.nova.project":"one"`, "", 1}, {`"org.nova.project":""`, "", 0},
		{`"com.docker.compose.project":"one"`, "one", 1}, // the owner is no name of a stack
	} {
		n := 0
		for _, y := range Check([]byte(`{"Image":"nginx","Labels":{`+x.labels+`}}`), Facts{Policy: Strict(), Project: "shop-web", Owner: x.owner}) {
			if y.Rule == ForeignNetwork && y.Detail == "project-mark" {
				n++
			}
		}
		if n != x.want {
			t.Errorf("%+v: %d", x, n)
		}
	}
}

func TestCTR27_T06_PolicyCannotOpenTheBorder(t *testing.T) {
	body := []byte(host(`"Privileged":true,"PidMode":"host","Binds":["/etc:/x","blog_db:/y"],"PortBindings":{"80/tcp":[{}]},"CapAdd":["NET_ADMIN"]`))
	for _, p := range []Policy{{Others: "normal", Admins: "allow"}, {Others: "own", Own: []string{"privileged", "host-folder", "host-programs", "kernel-rights", "unknown", "ports"}, Admins: "allow"}, {Others: "nonsense"}, {}} {
		f := facts()
		f.Policy = p
		l := Check(body, f)
		for _, r := range []Rule{Privileged, HostFolder, HostPrograms, KernelRights} {
			if o, _, _ := worst(l, r); o != Refused {
				t.Errorf("%+v opens %s", p, r)
			}
		}
		if _, a, _ := worst(l, Privileged); a != Asks {
			t.Errorf("%+v: full rights without a question", p)
		}
		if o, _, _ := worst(l, OpenPort); (o == Hint) != (p.Others == "normal" || p.Others == "own") {
			t.Errorf("%+v: ports %v", p, o)
		}
	}
}

func TestCTR27_T01_TightenAndMark(t *testing.T) {
	in := []byte(`{"Image":"nginx","User":"5","Labels":{"org.nova.project":"blog"},"HostConfig":{"RestartPolicy":{"Name":"always"},"NetworkMode":"shop_default"}}`)
	out, err := Tighten(in, "shop", false)
	if err != nil {
		t.Fatal(err)
	}
	l := Check(out, facts())
	if len(l) != 1 || l[0].Rule != NoFingerprint {
		t.Errorf("%s\n%+v", out, l)
	}
	// It never overrules what was asked for; Check decides about that.
	out, _ = Tighten([]byte(`{"HostConfig":{"SecurityOpt":["no-new-privileges=false"],"Privileged":true}}`), "", true)
	if o, _, _ := worst(Check(out, facts()), GainRights); o != Refused {
		t.Error(string(out))
	}
	for _, bad := range []string{``, `[]`, `{"HostConfig":{"Memory":"x"}}`, `{"HostConfig":1}`, `{"Labels":3}`} {
		if out, err := Tighten([]byte(bad), "p", false); err == nil {
			t.Errorf("%s became %s", bad, out)
		}
	}
	long := strings.Repeat("a", 300)
	a := Check([]byte(host(`"Binds":["/data/`+long+`x:/x"]`)), facts())
	b := Check([]byte(host(`"Binds":["/data/`+long+`y:/x"]`)), facts())
	if a[0].Value != b[0].Value || Mark(a) == Mark(b) {
		t.Error("an exception would also cover another folder")
	}
}

func TestCTR27_T08_UnderTenMilliseconds(t *testing.T) {
	var binds []string
	for i := range 200 {
		binds = append(binds, fmt.Sprintf(`"/srv/shop/%d:/x%d"`, i, i))
	}
	b := []byte(host(`"Binds":[` + strings.Join(binds, ",") + `]`))
	at := time.Now()
	for range 20 {
		Check(b, facts())
	}
	if d := time.Since(at) / 20; d > 10*time.Millisecond {
		t.Errorf("one check takes %v", d)
	}
}

// engineView reads a body as the engine does: names in any spelling, the last
// one wins.
type engineView struct {
	HostConfig struct {
		Privileged                                     bool
		PidMode, IpcMode, NetworkMode, UTSMode, Cgroup string
		CapAdd, Binds, SecurityOpt, VolumesFrom        []string
		Devices                                        []device
		Mounts                                         []struct{ Type, Source string }
	}
}

// FuzzGuard compares the guard with a second, simple reader: whatever the
// engine would take as dangerous has to be refused.
func FuzzGuard(f *testing.F) {
	for _, s := range []string{host(`"Privileged":true`), host(`"privileged":true,"Binds":["/etc:/x:ro"]`), host(`"CapAdd":["ALL"],"PidMode":"host"`), host(`"Mounts":[{"Type":"bind","Source":"/etc","Target":"/x"}]`), top(`"NetworkingConfig":{"EndpointsConfig":{"x":null}}`), `{"HostConfig":null}`, `null`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		l := Check(b, facts())
		CheckUpdate(b, facts())
		refused, _ := Stops(l, false, false)
		_, _ = Tighten(b, "shop", false)
		var v engineView
		if json.Unmarshal(b, &v) != nil {
			return
		}
		h := v.HostConfig
		bad := h.Privileged || h.PidMode == "host" || h.IpcMode == "host" || h.NetworkMode == "host" || h.UTSMode == "host" || h.Cgroup != "" || len(h.VolumesFrom) > 0
		for _, c := range h.CapAdd {
			n := strings.TrimPrefix(strings.ToUpper(c), "CAP_")
			bad = bad || !slices.Contains(usualRights, n)
		}
		for _, x := range h.Binds {
			bad = bad || strings.HasPrefix(x, "/etc:") || strings.HasPrefix(x, "/:")
		}
		for _, x := range h.Mounts {
			bad = bad || x.Type == "bind" && (x.Source == "/" || x.Source == "/etc")
		}
		if bad && len(refused) == 0 {
			t.Fatalf("got through: %s", b)
		}
	})
}
