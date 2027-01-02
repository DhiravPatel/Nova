package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/app/shelf"
	"github.com/nova-desktop/nova/internal/modules/ctr"
	"github.com/nova-desktop/nova/internal/modules/prj/prjtest"
)

// These tests run with Docker, root rights and the network, in the Linux
// machine (see docs/v1/app.md):
//
//	NOVA_APPS=gotify,beszel   tries entries and prints what goes into "checked"
//	NOVA_APPS_LIFE=1          the whole life of an application with a database

func docker(t *testing.T, args ...string) string {
	t.Helper()
	b, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Logf("docker %v: %v %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

type realBed struct {
	*prjtest.Bed
	m   *Module
	adm coretest.Caller
}

func realStart(t *testing.T) *realBed {
	b := &realBed{}
	b.Bed = prjtest.Start(t, prjtest.Options{Also: []func(*core.Kernel) error{ctr.Register, func(k *core.Kernel) (err error) { b.m, err = New(k); return err }}})
	broker.Register(b.Broker)
	b.adm = b.As("Owner").Confirmed()
	x, err := b.m.ctr()
	if err != nil {
		t.Fatal(err)
	}
	b.adm.Do("containers.connect", map[string]string{"engine": "docker", "use": "full"}, "Docker", nil)
	for range 100 {
		if len(x.AppEngines()) > 0 {
			return b
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatal("no engine")
	return nil
}

func (b *realBed) install(t *testing.T, id, name string) (*record, core.JobInfo) {
	t.Helper()
	e, _, err := b.m.entry(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	var out InstallOut
	b.As("Owner").Confirmed().Do("store.install", InstallIn{Entry: id, Version: e.Versions[0].Version, Name: name}, name, &out)
	j := b.End(out.Job.ID)
	r, err := b.m.get(t.Context(), out.App)
	if err != nil {
		t.Logf("the record is gone: %v", err)
	}
	return r, j
}

func (b *realBed) job(t *testing.T, action string, in any, confirm string) core.JobInfo {
	t.Helper()
	return b.Job(b.As("Owner").Confirmed(), action, in, confirm)
}

func (b *realBed) must(t *testing.T, action string, in any, confirm string) core.JobInfo {
	t.Helper()
	j := b.job(t, action, in, confirm)
	if j.State != "succeeded" {
		t.Fatalf("%s: %v %v", action, j.Error, j.Error.Data)
	}
	return j
}

func usage(t *testing.T, stack string) (mb int) {
	names := strings.Fields(docker(t, "ps", "-q", "--filter", "label=com.docker.compose.project="+stack))
	if len(names) == 0 {
		return 0
	}
	sum := 0.0
	for _, l := range strings.Split(docker(t, append([]string{"stats", "--no-stream", "--format", "{{.MemUsage}}"}, names...)...), "\n") {
		x := regexp.MustCompile(`^([0-9.]+)([KMG]i?B)`).FindStringSubmatch(l)
		if x == nil {
			continue
		}
		v, _ := strconv.ParseFloat(x[1], 64)
		sum += v * map[byte]float64{'K': 1.0 / 1024, 'M': 1, 'G': 1024}[x[2][0]]
	}
	return int(sum + 1)
}

func (b *realBed) clean(t *testing.T, stack string) {
	t.Helper()
	for _, x := range [][]string{{"ps", "-aq"}, {"volume", "ls", "-q"}, {"network", "ls", "-q"}} {
		if l := docker(t, append(x, "--filter", "label=com.docker.compose.project="+stack)...); l != "" {
			t.Errorf("%v left: %s", x, l)
		}
	}
	if l := docker(t, "volume", "ls", "-q", "--filter", "name="+stack+"_"); l != "" {
		t.Errorf("volumes left: %s", l)
	}
}

func TestAPP01_RealEntries(t *testing.T) {
	list := os.Getenv("NOVA_APPS")
	if list == "" {
		t.Skip("needs Docker and the network")
	}
	b := realStart(t)
	for _, id := range strings.Split(list, ",") {
		t.Run(id, func(t *testing.T) {
			name := "nvt-" + id
			e, _, err := b.m.entry(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			s, _ := e.Look(e.Versions[0].Compose)
			images := []string{}
			for _, x := range s.Services {
				if docker(t, "images", "-q", "--digests", "--filter", "reference="+x.Image) == "" {
					images = append(images, x.Image)
				}
				docker(t, "pull", "-q", x.Image) // so that the time below is the one of the application
			}
			defer func() {
				for _, x := range images {
					docker(t, "rmi", "-f", x)
				}
			}()
			from := time.Now()
			r, j := b.install(t, id, name)
			took := time.Since(from)
			if j.State != "succeeded" {
				t.Errorf("%v %v", j.Error, j.Error.Data)
				docker(t, "ps", "-a")
				if r != nil && r.State == unready {
					b.job(t, "store.discard", NamedIn{r.ID, name}, name)
				}
				b.clean(t, name)
				return
			}
			page := fmt.Sprintf("http://127.0.0.1:%d%s", r.Port, e.Account.Path)
			most, rest := 0, 0
			look := func() {
				res, err := http.Get(page) //nolint:gosec,noctx // this server
				if err != nil {
					t.Errorf("%v", err)
					return
				}
				body, _ := io.ReadAll(res.Body)
				res.Body.Close()
				if res.StatusCode >= 400 {
					t.Errorf("%s answers %d %.200s", page, res.StatusCode, body)
				}
			}
			for range 12 {
				look()
				time.Sleep(2 * time.Second)
				rest = usage(t, name)
				most = max(most, rest)
			}
			space := 0
			for _, x := range s.Services {
				var n float64
				var unit string
				// An image that was fetched by its digest has no tag.
				for _, l := range strings.Split(docker(t, "images", "--digests", "--format", "{{.Digest}} {{.Size}}"), "\n") {
					if d, text, ok := strings.Cut(l, " "); ok && strings.HasSuffix(x.Image, "@"+d) {
						_, _ = fmt.Sscanf(text, "%f%s", &n, &unit)
						break
					}
				}
				space += int(n * map[string]float64{"kB": 0.001, "MB": 1, "GB": 1000}[unit])
			}
			// Everything that it keeps has to be in volumes that NOVA knows.
			for _, c := range strings.Fields(docker(t, "ps", "-aq", "--filter", "label=com.docker.compose.project="+name)) {
				for _, v := range strings.Fields(docker(t, "inspect", "-f", `{{range .Mounts}}{{.Type}}={{.Name}}={{.Destination}} {{end}}`, c)) {
					if x := strings.Split(v, "="); x[0] != "tmpfs" && !slices.Contains(r.names(), x[1]) {
						t.Errorf("keeps data elsewhere: %s", v)
					}
				}
			}
			for _, p := range strings.Split(docker(t, "ps", "--format", "{{.Ports}}", "--filter", "label=com.docker.compose.project="+name), "\n") {
				if strings.Contains(p, "0.0.0.0:") || strings.Contains(p, "[::]:") {
					t.Errorf("open for everybody: %s", p)
				}
			}
			c := shelf.Checked{At: time.Now().UTC().Format(time.DateOnly), Version: r.Version, Arch: machine(), Rest: rest, Most: most, Seconds: int(took.Seconds()) + 1, Space: space}
			raw, _ := json.Marshal(c)
			t.Logf("CHECKED %s %s", id, raw)
			b.must(t, "store.remove", RemoveIn{App: r.ID, Name: name, Data: dataDelete}, name)
			b.clean(t, name)
		})
	}
}

// api asks Miniflux with the generated password.
func (b *realBed) api(t *testing.T, r *record, method, path string, in any) (int, string) {
	t.Helper()
	have, err := b.m.hoard(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(in)
	q, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", r.Port, path), bytes.NewReader(raw)) //nolint:noctx // this server
	q.Header.Set("Content-Type", "application/json")
	q.SetBasicAuth("admin", have["ADMIN_PASSWORD"])
	res, err := http.DefaultClient.Do(q)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

func TestAPP02_APP03_APP04_RealLife(t *testing.T) {
	if os.Getenv("NOVA_APPS_LIFE") == "" {
		t.Skip("needs Docker and the network")
	}
	b := realStart(t)
	own, err := shelf.Built()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(own.Entries, func(e shelf.Entry) bool { return e.ID == "miniflux" })
	whole := own.Entries[i]
	offer := func(v ...shelf.Version) {
		e := whole
		e.Versions = v
		b.m.mu.Lock()
		b.m.list = &shown{List: shelf.List{Serial: 1, Day: own.Day, Entries: []shelf.Entry{e}}, Origin: "nova"}
		b.m.mu.Unlock()
	}
	offer(whole.Versions[1])
	const name = "nvt-life"
	from := time.Now()
	r, j := b.install(t, "miniflux", name)
	if j.State != "succeeded" {
		t.Fatalf("%v %v", j.Error, j.Error.Data)
	}
	t.Logf("installed in %v", time.Since(from).Round(time.Second))
	made, err := b.m.hoard(t.Context(), r)
	if err != nil || len(made) == 0 {
		t.Fatal(err)
	}
	for _, v := range made {
		b.PlantValue("generated", v)
	}
	has := func(want string) {
		t.Helper()
		if r, err = b.m.get(t.Context(), r.ID); err != nil {
			t.Fatal(err)
		}
		code, body := 0, ""
		for range 60 { // it may just have been started again
			if code, body = b.api(t, r, "GET", "/v1/categories", nil); code == 200 {
				break
			}
			time.Sleep(time.Second)
		}
		if code != 200 || !strings.Contains(body, want) {
			t.Fatalf("%q is missing: %d %s", want, code, body)
		}
	}
	add := func(title string) {
		t.Helper()
		if code, body := b.api(t, r, "POST", "/v1/categories", map[string]string{"title": title}); code >= 300 {
			t.Fatalf("%d %s", code, body)
		}
	}
	add("before")
	has("before")

	// A version that never becomes healthy is taken back together with the data.
	broken := whole.Versions[0]
	broken.Version = "2.3.8"
	broken.Compose = strings.Replace(broken.Compose, `["CMD", "/usr/bin/miniflux", "-healthcheck", "auto"]`, `["CMD", "/usr/bin/miniflux", "-nonsense"]`, 1)
	if broken.Compose == whole.Versions[0].Compose {
		t.Fatal("the health check was not exchanged")
	}
	offer(broken, whole.Versions[1])
	from = time.Now()
	j = b.job(t, "store.update", UpdateIn{App: r.ID, Name: name, Version: "2.3.8"}, name)
	if j.State != "failed" || j.Error.Code != "APP-03-E1" {
		t.Fatalf("%s %v", j.State, j.Error)
	}
	t.Logf("reversed after %v: %s", time.Since(from).Round(time.Second), j.Error.Detail)
	has("before")
	if r.Version != "2.3.6" || !slices.Contains(r.Skipped, "2.3.8") || r.State != ready {
		t.Fatalf("%s %v %s", r.Version, r.Skipped, r.State)
	}

	offer(whole.Versions...)
	from = time.Now()
	b.must(t, "store.update", UpdateIn{App: r.ID, Name: name, Version: "2.3.7"}, name)
	t.Logf("updated in %v", time.Since(from).Round(time.Second))
	has("before")
	if r.Version != "2.3.7" || len(r.Copies) != 1 {
		t.Fatalf("%s %+v", r.Version, r.Copies)
	}
	add("after")
	from = time.Now()
	b.must(t, "store.update.back", BackIn{r.ID, name, r.Copies[0].ID}, name)
	t.Logf("back in %v", time.Since(from).Round(time.Second))
	if has("before"); r.Version != "2.3.6" {
		t.Fatal(r.Version)
	}
	if _, body := b.api(t, r, "GET", "/v1/categories", nil); strings.Contains(body, "after") {
		t.Error("the data of the newer version are there")
	}
	b.must(t, "store.update.back", BackIn{r.ID, name, r.Copies[0].ID}, name)
	has("after")

	// A backup, and its way back.
	var file bytes.Buffer
	c := b.System(t.Context(), "store.test", "APP-02")
	if _, err := (forBackups{b.m}).Dump(c, "app-"+r.ID, &file); err != nil {
		t.Fatal(err)
	}
	t.Logf("a backup of %d KB", file.Len()>>10)
	has("after")
	add("later")
	done := make(chan error, 1)
	if _, err := b.Jobs.Start(c, core.JobSpec{Kind: "test", Title: "x"}, func(j *core.Job) (any, error) {
		x, err := b.m.get(j, r.ID)
		if err == nil {
			_, err = b.m.restoreRun(j, x, func(w io.Writer) error { _, err := w.Write(file.Bytes()); return err })
		}
		done <- err
		return nil, err
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	has("after")
	if _, body := b.api(t, r, "GET", "/v1/categories", nil); strings.Contains(body, "later") {
		t.Error("the restore did not bring the former data back")
	}
	// Half a copy changes nothing.
	if _, err := b.Jobs.Start(c, core.JobSpec{Kind: "test", Title: "x"}, func(j *core.Job) (any, error) {
		x, err := b.m.get(j, r.ID)
		if err == nil {
			_, err = b.m.restoreRun(j, x, func(w io.Writer) error { _, err := w.Write(file.Bytes()[:file.Len()/2]); return err })
		}
		done <- err
		return nil, err
	}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("half a copy was accepted")
	} else {
		t.Logf("half a copy: %v", err)
	}
	has("after")

	// Somebody else uses its database.
	web := docker(t, "ps", "--format", "{{.Networks}}", "--filter", "label=com.docker.compose.project="+name)
	docker(t, "run", "-d", "--name", "nvt-stats", "--network", strings.Fields(web)[0], "alpine:3.20", "sleep", "300")
	defer docker(t, "rm", "-f", "nvt-stats")
	time.Sleep(2 * time.Second)
	f := b.As("Owner").Confirmed().Refused("store.remove", RemoveIn{App: r.ID, Name: name, Data: dataKeep}, name, "APP-04-E1")
	t.Log(f.Message)
	docker(t, "rm", "-f", "nvt-stats")

	j = b.must(t, "store.remove", RemoveIn{App: r.ID, Name: name, Data: dataKeep}, name)
	t.Logf("%s", j.Result)
	if l := docker(t, "ps", "-aq", "--filter", "label=com.docker.compose.project="+name); l != "" {
		t.Error("containers left")
	}
	b.must(t, "store.kept.back", NamedIn{r.ID, name}, "")
	has("after")
	j = b.must(t, "store.remove", RemoveIn{App: r.ID, Name: name, Data: dataDelete}, name)
	t.Logf("%s", j.Result)
	b.clean(t, name)
	if l, _ := b.m.all(t.Context()); len(l) != 0 {
		t.Errorf("%+v", l)
	}
	var left int
	if err := b.DB().QueryRow(`SELECT (SELECT count(*) FROM prj_projects) + (SELECT count(*) FROM scr_secrets) + (SELECT count(*) FROM ctr_stack) + (SELECT count(*) FROM app_snap)`).Scan(&left); err != nil || left != 0 {
		t.Errorf("records left: %d %v", left, err)
	}
	b.NoLeaks()
}
