// Package svc holds what the Session Worker does for services: it tries a
// program for ten seconds as the person's own account before it becomes one,
// and reads how a program that already runs was started.
package svc

import (
	"context"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/svc/unitfile"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// Register adds the operations.
func Register(r *ops.Registry) {
	self, err := os.Executable()
	if err != nil {
		self = "/usr/bin/nova"
	}
	u := &unit.Units{Root: filepath.Join(filepath.Dir(unit.Root()), "service-trials")}
	if os.Getenv("NOVA_DEV_ROOT") != "" {
		u.Program = []string{strings.TrimSuffix(self, " (deleted)"), "part"}
	}
	(&Module{Units: u, Long: 10 * time.Second}).Register(r)
}

type Module struct {
	Units *unit.Units
	Long  time.Duration // of a trial
}

func (m *Module) Register(r *ops.Registry) {
	ops.Handle(r, "svc.words", func(_ *ops.Call, in Line) (Words, error) { return Split(in) })
	ops.Handle(r, "svc.try", func(c *ops.Call, in Trial) (Tried, error) { return m.try(c, in) })
	ops.Handle(r, "svc.programs", func(*ops.Call, struct{}) ([]Program, error) { return programs() })
	ops.Handle(r, "svc.program", func(_ *ops.Call, in Take) (Taken, error) { return take(in) })
}

// Path is where systemd looks for programs, also for those of a service.
const Path = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// Line is a command as somebody has written it.
type Line struct {
	Text string   `json:"text"`
	Dir  string   `json:"dir,omitempty"`
	Path []string `json:"path,omitempty"` // searched first, for example of a project
}

// Words is the same for systemd, which has no shell.
type Words struct {
	Command []string `json:"command"`
	// Shell: it needs one, because it joins commands or uses variables.
	Shell bool `json:"shell"`
}

var shellish = regexp.MustCompile("[|&;<>()$`*?~{}\\n]")

// unquoted is the text without what stands in single quotation marks, where
// nothing has a meaning.
func unquoted(s string) string {
	parts := strings.Split(s, "'")
	if len(parts)%2 == 0 {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(parts); i += 2 {
		b.WriteString(parts[i])
	}
	return b.String()
}

// Split makes words of a line and finds the program.
func Split(in Line) (Words, error) {
	out := Words{Command: []string{}}
	text := strings.TrimSpace(in.Text)
	if text == "" || len(text) > 8000 || strings.ContainsRune(text, 0) {
		return out, fault.Invalid("command", "Write the command that starts the program.")
	}
	if strings.Contains(text, "\n") {
		return out, fault.Invalid("command", "Write it in one line. Put longer work into a script.")
	}
	if in.Dir != "" {
		if st, err := os.Stat(in.Dir); err != nil || !st.IsDir() || !filepath.IsAbs(in.Dir) {
			return out, fault.Invalid("dir", "This folder does not exist, or your account cannot open it.")
		}
	}
	w, closed := unitfile.Words(text)
	first := ""
	if closed && len(w) > 0 {
		first, _, _ = strings.Cut(w[0], "=")
	}
	if shellish.MatchString(unquoted(text)) || !closed || first != "" && first != w[0] && !strings.Contains(first, "/") {
		// "exec" lets the signal to stop reach the program itself.
		if !regexp.MustCompile(`[|&;\n(){}]`).MatchString(unquoted(text)) && first == w[0] && !strings.HasPrefix(text, "exec ") {
			text = "exec " + text
		}
		return Words{[]string{"/bin/sh", "-c", text}, true}, nil
	}
	p, err := find(w[0], in)
	if err != nil {
		return out, err
	}
	w[0] = p
	out.Command = w
	return out, nil
}

func find(name string, in Line) (string, error) {
	missing := fault.Invalid("command", "The program "+name+" was not found.")
	missing.Next = "Write its complete path. A service does not know the folders that your shell searches."
	usable := func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0
	}
	if strings.Contains(name, "/") {
		p := name
		if !filepath.IsAbs(p) {
			if in.Dir == "" {
				return "", fault.Invalid("dir", "Choose the folder to which "+name+" belongs.")
			}
			p = filepath.Join(in.Dir, p)
		}
		p = filepath.Clean(p)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && !usable(p) {
			f := fault.Invalid("command", "The file "+p+" is not executable.")
			f.Next = "Allow it to run, or write the program that reads it first, such as: python3 " + name
			return "", f
		}
		if !usable(p) {
			return "", missing
		}
		return p, nil
	}
	dirs := slices.Concat(in.Path, strings.Split(Path, ":"), filepath.SplitList(os.Getenv("PATH")))
	for _, d := range dirs {
		if p := filepath.Join(d, name); filepath.IsAbs(d) && usable(p) {
			return p, nil
		}
	}
	return "", missing
}

// Trial runs a program as the service would, but as the account of the person.
type Trial struct {
	ID      string            `json:"id"`
	Title   string            `json:"title"`
	Command []string          `json:"command"`
	Dir     string            `json:"dir,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// Tried is what came of it.
type Tried struct {
	Alive bool     `json:"alive"` // it still ran at the end, as a service should
	Left  bool     `json:"left"`  // it put itself into the background
	Code  int      `json:"code"`
	Ms    int64    `json:"ms"`
	Ports []int    `json:"ports"`
	Lines []string `json:"lines"`
	Why   string   `json:"why,omitempty"` // it could not be started
}

var idForm = regexp.MustCompile(`^[a-z0-9]{24}$`)

// surroundings are the variables that systemd gives to a service with an
// account, and nothing of the shell.
func surroundings() (map[string]string, error) {
	u, err := user.Current()
	if err != nil {
		return nil, err
	}
	return map[string]string{"HOME": u.HomeDir, "USER": u.Username, "LOGNAME": u.Username, "SHELL": "/bin/sh", "PATH": Path, "LANG": "C.UTF-8"}, nil
}

func (m *Module) try(ctx context.Context, in Trial) (Tried, error) {
	out := Tried{Lines: []string{}, Ports: []int{}}
	if !idForm.MatchString(in.ID) {
		return out, fault.NotFound()
	}
	if len(in.Command) == 0 || !filepath.IsAbs(in.Command[0]) {
		return out, fault.Invalid("command", "Write the command that starts the program.")
	}
	env, err := surroundings()
	if err != nil {
		return out, err
	}
	h := &unit.Hand{Env: map[string]string{}}
	for n, v := range in.Env {
		delete(env, n)
		h.Env[n] = v
		if redact.SecretName(n) && len(v) > 3 {
			h.Hide = append(h.Hide, v)
		}
	}
	dir := in.Dir
	if dir == "" {
		dir = "/"
	}
	began := time.Now()
	defer func() { _ = m.Units.Forget(in.ID) }()
	if _, err := m.Units.Start(ctx, unit.Spec{ID: in.ID, Title: "trial of " + in.Title, Dir: dir, Command: in.Command, Env: env, Once: true, Limit: m.Long, Hand: h}); err != nil {
		return out, err
	}
	wait, cancel := context.WithTimeout(ctx, m.Long+12*time.Second)
	defer cancel()
	seen := map[int]bool{}
	s, err := m.Units.Wait(wait, in.ID, func(s unit.State) {
		for _, l := range s.Listen {
			seen[l.Port] = true
		}
	})
	if err != nil {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		_, serr := m.Units.Stop(stop, in.ID)
		return out, errors.Join(err, serr)
	}
	for p := range seen {
		out.Ports = append(out.Ports, p)
	}
	slices.Sort(out.Ports)
	out.Alive, out.Left, out.Code, out.Ms = s.Reason == unit.ByTime && s.Left == 0, s.Left > 0, s.Code, time.Since(began).Milliseconds()
	if s.Reason == unit.ByStart {
		out.Why = s.Detail
	}
	if d, err := m.Units.Dir(in.ID); err == nil {
		l, _ := unit.Tail(d, 100)
		for _, x := range l {
			if x.S != "n" {
				out.Lines = append(out.Lines, x.T)
			}
		}
	}
	return out, nil
}

// Program is one of the person's own that runs at the moment.
type Program struct {
	Pid     int      `json:"pid"`
	Began   string   `json:"began"` // with Pid it names exactly this one
	Command []string `json:"command"`
	Path    string   `json:"path"`
	Dir     string   `json:"dir"`
	Vars    []string `json:"vars"` // names only
	Ports   []int    `json:"ports"`
}

// Take reads the chosen variables of a program, for the service that follows
// it. Their values go to the helper and never to the browser.
type Take struct {
	Pid   int      `json:"pid"`
	Began string   `json:"began"`
	Vars  []string `json:"vars"`
}

type Taken struct {
	Env map[string]string `json:"env"`
}

var errOver = fault.New(409, "SVC-PROGRAM-OVER", "This program does not run any more.", "Write its variables into the form.")

// Common are variables of every shell. A service has its own or none.
var common = []string{"HOME", "USER", "LOGNAME", "SHELL", "PATH", "PWD", "OLDPWD", "SHLVL", "_", "TERM", "LANG", "LANGUAGE", "MAIL", "EDITOR", "VISUAL", "PAGER", "LESS", "LESSOPEN", "LESSCLOSE", "LS_COLORS", "TMUX", "TMUX_PANE", "STY", "DISPLAY", "HOSTNAME", "HISTSIZE", "HISTCONTROL", "COLORTERM",
	"DBUS_SESSION_BUS_ADDRESS", "MOTD_SHOWN", "INVOCATION_ID", "JOURNAL_STREAM", "SYSTEMD_EXEC_PID", "MEMORY_PRESSURE_WATCH", "MEMORY_PRESSURE_WRITE", "MANAGERPID", "NOTIFY_SOCKET", "PS1", "COLUMNS", "LINES"}

func usual(n string) bool {
	return slices.Contains(common, n) || strings.HasPrefix(n, "XDG_") || strings.HasPrefix(n, "SSH_") || strings.HasPrefix(n, "LC_") || strings.HasPrefix(n, "NOVA_") || strings.HasPrefix(n, "TERM_")
}

func pair(s string) (string, string, bool) {
	n, v, ok := strings.Cut(s, "=")
	return n, v, ok && n != ""
}

func number(s string) int { n, _ := strconv.Atoi(s); return n }
