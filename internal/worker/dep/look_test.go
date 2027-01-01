package dep

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func look(t *testing.T, m *Module, f map[string]string) release.Look {
	t.Helper()
	dir := filepath.Join(m.Home, fmt.Sprintf("p%d", time.Now().UnixNano()))
	put(t, dir, f)
	l, err := m.Look(bg, release.LookIn{Dir: safefs.Name(dir)})
	ok(t, err)
	for _, a := range l.Apps {
		for _, c := range a.Choices {
			if err := c.Plan.Check(); err != nil {
				t.Errorf("%s: %v", c.Name, err)
			}
			for _, r := range c.Plan.Runtimes {
				if strings.Count(r.Version, ".") != 2 {
					t.Errorf("%s: not an exact version: %+v", c.Name, r)
				}
			}
		}
	}
	return l
}

func TestDEP02_T01_CompletePlans(t *testing.T) {
	t.Parallel()
	m := module(t)
	for name, c := range map[string]struct {
		files                      map[string]string
		why, style, start, output  string
		steps, health, kept, extra string
	}{
		"next": {files: map[string]string{"package.json": `{"scripts":{"build":"next build","test":"vitest"},"dependencies":{"next":"16","@prisma/client":"6"},"devDependencies":{"prisma":"6"}}`, "package-lock.json": "{}", "prisma/migrations/1/migration.sql": "", "app/api/health/route.ts": ""},
			why: "next", style: "folder", start: `exec node_modules/.bin/next start --hostname 127.0.0.1 --port "$PORT"`, steps: "npm ci|npm run build", health: "/api/health", kept: ".next/cache", extra: "prisma migrate deploy|npm run test"},
		"next as files": {files: map[string]string{"package.json": `{"scripts":{"build":"next build"},"dependencies":{"next":"16"}}`, "next.config.js": `module.exports={output:'export'}`, "package-lock.json": "{}"},
			why: "next-export", style: "static", output: "out", steps: "npm ci|npm run build", health: "/"},
		"vite": {files: map[string]string{"package.json": `{"scripts":{"build":"vite build"},"dependencies":{"react-router":"7"},"devDependencies":{"vite":"8"}}`, "vite.config.ts": `export default {build:{outDir:"web"}}`, "yarn.lock": "# yarn lockfile v1", "index.html": ""},
			why: "vite", style: "static", output: "web", steps: "npx --yes yarn@1.22.22 install --frozen-lockfile|npx --yes yarn@1.22.22 run build", health: "/"},
		"express": {files: map[string]string{"package.json": `{"scripts":{"start":"node server.js"},"dependencies":{"express":"5"}}`, "package-lock.json": "{}", "server.js": `app.get("/healthz");multer({dest:'uploads/'});app.listen(process.env.PORT)`},
			why: "express", style: "folder", start: "exec node server.js", steps: "npm ci", health: "/healthz", kept: "uploads"},
		"django": {files: map[string]string{"requirements.txt": "Django==5.2\n", "manage.py": `os.environ.setdefault("DJANGO_SETTINGS_MODULE", "shop.settings")`, "shop/settings.py": "STATIC_ROOT = 'x'\nMEDIA_ROOT = BASE_DIR / 'media'\n", "shop/wsgi.py": ""},
			why: "django", style: "folder", start: `exec .venv/bin/python -m gunicorn --bind "127.0.0.1:$PORT" shop.wsgi:application`, steps: "python3 -m venv .venv|.venv/bin/python -m pip install --disable-pip-version-check --no-input -r requirements.txt gunicorn|.venv/bin/python manage.py collectstatic --noinput", health: "/", kept: "media", extra: "manage.py migrate --noinput"},
		"fastapi": {files: map[string]string{"requirements.txt": "fastapi\nuvicorn\n", "main.py": "api = FastAPI()\n@api.get('/health')\n"},
			why: "fastapi", style: "folder", start: `exec .venv/bin/python -m uvicorn main:api --host 127.0.0.1 --port "$PORT" --proxy-headers`, steps: "python3 -m venv .venv|.venv/bin/python -m pip install --disable-pip-version-check --no-input -r requirements.txt", health: "/health"},
		"files": {files: map[string]string{"index.html": "x"}, why: "plain-files", style: "static", health: "/"}, // T04
	} {
		l := look(t, m, c.files)
		if len(l.Apps) != 1 || len(l.Apps[0].Choices) == 0 {
			t.Errorf("%s: %s", name, show(l))
			continue
		}
		g := l.Apps[0].Choices[0]
		cmds, kept, extra := []string{}, []string{}, []string{}
		for _, s := range g.Plan.Steps {
			cmds = append(cmds, s.Command)
		}
		for _, k := range g.Plan.Kept {
			kept = append(kept, k.Path)
		}
		for _, s := range []*release.Step{g.Database, g.Test} {
			if s != nil {
				extra = append(extra, strings.TrimPrefix(strings.TrimPrefix(s.Command, "node_modules/.bin/"), ".venv/bin/python "))
			}
		}
		if g.Why != c.why || g.Plan.Style != c.style || g.Plan.Start != c.start || g.Plan.Output != c.output || strings.Join(cmds, "|") != c.steps || g.Health != c.health || strings.Join(kept, "|") != c.kept || strings.Join(extra, "|") != c.extra {
			t.Errorf("%s: %s", name, show(g))
		}
	}
}

func TestDEP02_BuildFileComesFirst(t *testing.T) {
	t.Parallel()
	m := module(t)
	next := map[string]string{"package.json": `{"scripts":{"build":"next build"},"dependencies":{"next":"16"}}`, "package-lock.json": "{}"}
	next["Dockerfile"] = "# syntax=docker/dockerfile:1\nARG V=22\nFROM node:$V AS b\nEXPOSE 9\nRUN <<EOF\nnot an instruction\nEOF\nFROM node:22\nENV A=1 PORT=4000\nEXPOSE 9229 $PORT 53/udp\nVOLUME [\"/data\"]\nCMD [\"node\", \\\n  # why\n  \"x.js\"]\n"
	c := look(t, m, next).Apps[0].Choices
	if len(c) != 2 || c[0].Why != "build-file" || c[0].Plan.Style != release.Container || c[0].Port != 4000 || c[0].Plan.File != "Dockerfile" || show(c[0].Plan.Kept) != `[{"path":"/data"}]` || c[0].Broken != "" || c[0].Weight-c[1].Weight < near {
		t.Errorf("%s", show(c))
	}
	// T03: a broken one, with the automatic way beside it.
	for text, says := range map[string]string{"FROM node:22\nRUM npm ci\n": "Line 2", "RUN x\n": "Line 1", "": "empty", "FROM a\nRUN <<EOF\nx\n": "Line 2", "\x00\x01": "Line 1"} {
		next["Dockerfile"] = text
		c := look(t, m, next).Apps[0].Choices
		if len(c) != 2 || c[0].Why != "next" || !strings.Contains(c[1].Broken, says) {
			t.Errorf("%q: %s", text, show(c))
		}
	}
	if l := look(t, m, map[string]string{"Dockerfile": "FROM scratch\nEXPOSE 81/tcp", "main.zig": ""}); len(l.Apps) != 1 || l.Apps[0].Choices[0].Port != 81 {
		t.Errorf("a language that is not known: %s", show(l))
	}
}

func TestDEP02_T02_TwoKinds(t *testing.T) {
	t.Parallel()
	c := look(t, module(t), map[string]string{"package.json": `{"scripts":{"build":"vite build","start":"node server.js"},"dependencies":{"express":"5"},"devDependencies":{"vite":"8"}}`, "package-lock.json": "{}", "server.js": "app.listen(1)", "index.html": ""}).Apps[0].Choices
	if len(c) != 2 || c[0].Plan.Style == c[1].Plan.Style || c[0].Weight-c[1].Weight > near {
		t.Errorf("%s", show(c))
	}
}

func TestDEP01_T04_T05_SeveralAndDeployedAlready(t *testing.T) {
	t.Parallel()
	m := module(t)
	dir := filepath.Join(m.Home, "many")
	put(t, dir, map[string]string{"package.json": `{"workspaces":["apps/*"]}`, "package-lock.json": "{}", "apps/web/package.json": `{"scripts":{"build":"next build"},"dependencies":{"next":"16"}}`, "apps/api/package.json": `{"scripts":{"start":"node server.js"},"dependencies":{"express":"5"}}`, "apps/api/server.js": "app.listen(1)", "packages/ui/package.json": `{"scripts":{"build":"vite build"},"devDependencies":{"vite":"8"}}`, "ecosystem.config.js": "", "compose.yaml": ""})
	put(t, m.Services[0], map[string]string{"shop.service": "[Service]\nWorkingDirectory=" + dir + "/apps/api\n", "other.service": "[Service]\nWorkingDirectory=" + dir + "-2\n"})
	l, err := m.Look(bg, release.LookIn{Dir: safefs.Name(dir)})
	ok(t, err)
	if len(l.Apps) != 2 || l.Apps[0].Dir != "apps/api" || l.Apps[1].Dir != "apps/web" || l.Apps[1].Choices[0].Plan.Dir != "apps/web" {
		t.Errorf("%s", show(l.Apps))
	}
	if show(l.Deployed) != `["pm2","compose","service:shop.service"]` {
		t.Error(l.Deployed)
	}
	if l, err = m.Look(bg, release.LookIn{Dir: safefs.Name(dir), Sub: "apps/web"}); err != nil || len(l.Apps) != 1 || l.Apps[0].Dir != "apps/web" {
		t.Errorf("%v %s", err, show(l))
	}
	if _, err := m.Look(bg, release.LookIn{Dir: safefs.Name(dir), Sub: "../x"}); code(err) == "" {
		t.Error("outside")
	}
}

func TestDEP02_T07_HostileAndLargeProjects(t *testing.T) {
	m := module(t)
	dir := filepath.Join(m.Home, "evil")
	ran := filepath.Join(m.Home, "ran")
	touch := "touch '" + ran + "'"
	put(t, dir, map[string]string{"package.json": `{"packageManager":"yarn@1.2.3; ` + touch + `","main":"x'; ` + touch + `;'.js","scripts":{"build":"x"},"dependencies":{"express":"1"}}`, "x'; " + touch + ";'.js": "app.listen(1)", "vite.config.js": "require('fs').writeFileSync('" + ran + "','')", "setup.py": "open('" + ran + "','w')", "deep/pyproject.toml": strings.Repeat("[", 500_000)})
	_ = syscall.Mkfifo(dir+"/Dockerfile", 0o600)
	_ = syscall.Mkfifo(dir+"/requirements.txt", 0o600)
	_ = os.Symlink("/etc/passwd", dir+"/manage.py")
	_ = os.Symlink("..", dir+"/loop")
	for i := range 3000 {
		if i%100 == 0 {
			_ = os.MkdirAll(fmt.Sprintf("%s/many/%d", dir, i/100), 0o755)
		}
		_ = os.WriteFile(fmt.Sprintf("%s/many/%d/f%d", dir, i/100, i), nil, 0o600)
	}
	if m.Git.Git != "" {
		c := exec.Command(m.Git.Git, "init", "-q", dir)
		c.Env = []string{"HOME=" + m.Home, "GIT_CONFIG_NOSYSTEM=1"}
		_ = c.Run()
		f, _ := os.OpenFile(dir+"/.git/config", os.O_APPEND|os.O_WRONLY, 0)
		fmt.Fprintf(f, "[core]\n\tfsmonitor = \"%s\"\n", touch)
		f.Close()
	}
	began := time.Now()
	l, err := m.Look(bg, release.LookIn{Dir: safefs.Name(dir)})
	ok(t, err)
	if d := time.Since(began); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
	if there(m.Home, "ran") {
		t.Error("code of the project ran")
	}
	for _, a := range l.Apps {
		for _, c := range a.Choices {
			for _, s := range append(c.Plan.Steps, release.Step{Command: c.Plan.Start}) {
				if s.Command == "" {
					continue
				}
				// Only a shell that takes the name apart in the wrong way would run it.
				_ = exec.Command("/bin/sh", "-c", "npx() { :; }; npm() { :; }; node() { :; }; exec() { :; }; "+strings.TrimPrefix(s.Command, "exec ")).Run()
			}
		}
	}
	if there(m.Home, "ran") {
		t.Error("a name of the project became a command")
	}
}
