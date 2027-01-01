package dep

import (
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

var (
	pyName   = regexp.MustCompile(`(?m)^\s*["']?([A-Za-z0-9][A-Za-z0-9._-]*)`)
	pyApp    = regexp.MustCompile(`(?m)^([A-Za-z_][A-Za-z0-9_]*)\s*(?::[^=\n]+)?=\s*(FastAPI|Flask|Starlette)\(`)
	pyMake   = regexp.MustCompile(`(?m)^def (create_app|make_app)\(\s*(?:\)|[A-Za-z_]+\s*(?::[^,=)]+)?=)`)
	djSet    = regexp.MustCompile(`DJANGO_SETTINGS_MODULE["']\s*,\s*["']([A-Za-z0-9_.]+)["']`)
	djRoot   = regexp.MustCompile(`(?m)^\s*STATIC_ROOT\s*=`)
	djMedia  = regexp.MustCompile(`(?m)^\s*MEDIA_ROOT\s*=[^\n]*["']([A-Za-z0-9_-]+)/?["']`)
	getRoot  = regexp.MustCompile(`\.(?:get|route)\(\s*["']/["']`)
	pyModule = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

const venv = ".venv/bin/python -m "

func (s *site) python() []release.Choice {
	reqs, project := s.has("requirements.txt"), s.has("pyproject.toml")
	manage := s.read("manage.py")
	if !reqs && !project && manage == "" && s.app.Language != "python" {
		return nil
	}
	list := s.read("requirements.txt") + "\n"
	if project {
		list += strings.NewReplacer("[", "\n", ",", "\n").Replace(s.read("pyproject.toml"))
	}
	for _, m := range pyName.FindAllStringSubmatch(list, 5000) {
		s.py[strings.ReplaceAll(strings.ToLower(m[1]), "_", "-")] = true
	}
	versions, known := s.runtime("python")
	doubt := 0
	if !known {
		doubt = 20
	}
	steps := func(more ...string) []release.Step {
		l := []release.Step{step("environment", "Make an environment", "python3 -m venv .venv")}
		pip := venv + "pip install --disable-pip-version-check --no-input "
		switch {
		case s.has("uv.lock"):
			l = append(l, step("tool", "Fetch uv", pip+"uv"), step("install", "Fetch packages", venv+"uv sync --frozen --no-dev --inexact"))
		case s.has("poetry.lock"):
			l = append(l, step("tool", "Fetch Poetry", pip+"poetry"), step("install", "Fetch packages", venv+"poetry install --no-interaction --only main --no-root"))
		case reqs:
			l = append(l, step("install", "Fetch packages", strings.TrimSpace(pip+"-r requirements.txt "+strings.Join(more, " "))))
			more = nil
		case project:
			l = append(l, step("install", "Fetch packages", strings.TrimSpace(pip+". "+strings.Join(more, " "))))
			more = nil
		}
		if len(more) > 0 {
			l = append(l, step("server", "Fetch the server", pip+strings.Join(more, " ")))
		}
		return l
	}
	need := func(n string) []string {
		if s.py[n] {
			return nil
		}
		return []string{n}
	}
	var test *release.Step
	if s.py["pytest"] {
		x := step("test", "Own tests", venv+"pytest -q")
		test = &x
	}
	var database *release.Step
	if s.has("alembic.ini") {
		x := step("database", "Alembic migrations", venv+"alembic upgrade head")
		database = &x
	}
	mk := func(why, name string, weight int, l []release.Step, start, health string, kept []release.Kept) release.Choice {
		return release.Choice{Name: name, Why: why, Weight: max(weight-doubt, 1), Health: health, Test: test, Database: database,
			Plan: release.Plan{Style: release.Folder, Method: release.Automatic, Runtimes: versions, Steps: l, Start: start, Kept: kept}}
	}

	if manage != "" && (s.py["django"] || strings.Contains(manage, "django")) {
		mod := ""
		if m := djSet.FindStringSubmatch(manage); m != nil {
			mod = m[1]
		}
		pkg, _, _ := strings.Cut(mod, ".")
		settings := s.read(strings.ReplaceAll(mod, ".", "/") + ".py")
		if settings == "" {
			settings = s.read(pkg + "/settings/base.py")
		}
		x := step("database", "Django migrations", venv[:len(venv)-3]+"manage.py migrate --noinput")
		database = &x
		if test == nil && s.kind("tests") == safefs.Folder {
			t := step("test", "Own tests", venv[:len(venv)-3]+"manage.py test --noinput")
			test = &t
		}
		start, l := "", []release.Step(nil)
		if s.has(pkg+"/asgi.py") && s.py["uvicorn"] && !s.py["gunicorn"] {
			l, start = steps(), "exec "+venv+"uvicorn "+pkg+`.asgi:application --host 127.0.0.1 --port "$PORT" --proxy-headers`
		} else {
			l, start = steps(need("gunicorn")...), "exec "+venv+`gunicorn --bind "127.0.0.1:$PORT" `+pkg+".wsgi:application"
		}
		if djRoot.MatchString(settings) {
			l = append(l, step("collect", "Collect files", venv[:len(venv)-3]+"manage.py collectstatic --noinput"))
		}
		kept := s.kept(settings)
		if m := djMedia.FindStringSubmatch(settings); m != nil && !slices.Contains(kept, release.Kept{Path: m[1]}) {
			kept = append(kept, release.Kept{Path: m[1]})
		}
		w := 92
		if pkg == "" || !s.has(pkg+"/wsgi.py") && !s.has(pkg+"/asgi.py") {
			w = 40
		}
		return []release.Choice{mk("django", "Django", w, l, start, health(s.read(pkg+"/urls.py")), kept)}
	}

	for _, f := range []string{"main.py", "app.py", "server.py", "wsgi.py", "application.py", "app/main.py", "src/main.py", "app/__init__.py"} {
		t := s.read(f)
		if t == "" {
			continue
		}
		mod := strings.TrimSuffix(strings.ReplaceAll(strings.TrimSuffix(f, ".py"), "/", "."), ".__init__")
		name, kind := "", ""
		if m := pyApp.FindStringSubmatch(t); m != nil {
			name, kind = mod+":"+m[1], m[2]
		} else if m := pyMake.FindStringSubmatch(t); m != nil && s.py["flask"] {
			name, kind = "'"+mod+":"+m[1]+"()'", "Flask"
		}
		if kind == "" {
			continue
		}
		w := 70
		if s.py[strings.ToLower(kind)] {
			w = 92
		}
		kept := s.kept(t)
		if kind == "Flask" {
			if database == nil && s.py["flask-migrate"] && s.kind("migrations") == safefs.Folder {
				x := step("database", "Flask migrations", venv+"flask --app "+name+" db upgrade")
				database = &x
			}
			return []release.Choice{mk("flask", "Flask", w, steps(need("gunicorn")...), "exec "+venv+`gunicorn --bind "127.0.0.1:$PORT" `+name, health(t), kept)}
		}
		h := health(t)
		if h == "" && kind == "FastAPI" && !getRoot.MatchString(t) && !strings.Contains(t, "docs_url=None") {
			h = "/docs" // its start page would answer "not found"
		}
		return []release.Choice{mk(strings.ToLower(kind), kind, w, steps(need("uvicorn")...), "exec "+venv+"uvicorn "+name+` --host 127.0.0.1 --port "$PORT" --proxy-headers`, h, kept)}
	}
	for _, f := range []string{"main.py", "app.py", "server.py"} {
		if t := s.read(f); t != "" && pyModule.MatchString(strings.TrimSuffix(f, ".py")) {
			w := 30
			if strings.Contains(t, "PORT") {
				w = 50
			}
			return []release.Choice{mk("python", "Python", w, steps(), "exec .venv/bin/python "+f, health(t), s.kept(t))}
		}
	}
	return nil
}
