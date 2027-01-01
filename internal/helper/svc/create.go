package svc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/modules/svc/unitfile"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// Mark begins the names of all services that NOVA has created.
const Mark = "nova-own-"

// Accounts of a new service.
const (
	OwnAccount    = "person" // an account that a person may use
	NewAccount    = "new"    // one that systemd makes while the service runs
	SystemAccount = "system" // one of an application, such as www-data
	RootAccount   = "root"   // only with a reason
)

// Create asks for a new service.
type Create struct {
	Name    string            `json:"name"` // without the mark
	Title   string            `json:"title"`
	Command []string          `json:"command"` // the complete path of a program, and its words
	Dir     string            `json:"dir,omitempty"`
	Kind    string            `json:"kind"`
	Account string            `json:"account,omitempty"`
	Reason  string            `json:"reason,omitempty"`
	Restart string            `json:"restart"` // on-failure, always, no
	Protect string            `json:"protect"` // basic or strict
	Env     map[string]string `json:"env,omitempty"`
	// Attempts within ten minutes, until it counts as failed.
	Attempts int `json:"attempts"`
	// By and Project are noted in the file, for people.
	By      string `json:"by,omitempty"`
	Project string `json:"project,omitempty"`
}

type Created struct {
	Unit   string `json:"unit"`
	File   string `json:"file"`
	Result string `json:"result"` // of the first start
}

var (
	nameForm     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)
	variableForm = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)
)

func oneLine(s string, most int) bool {
	return len(s) <= most && !strings.ContainsFunc(s, func(r rune) bool {
		return r < ' ' || r == 0x7f || r == 0x85 || r == 0x2028 || r == 0x2029 || r == 0xfffd
	})
}

// onlyRoots: nobody but root can change what lies there, or exchange it.
func onlyRoots(p string) bool {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	for _, start := range []string{p, real} {
		for x := start; ; x = filepath.Dir(x) {
			st, err := os.Lstat(x)
			if err != nil {
				return false
			}
			s, ok := st.Sys().(*syscall.Stat_t)
			if !ok || s.Uid != 0 || st.Mode()&fs.ModeSymlink == 0 && st.Mode().Perm()&0o022 != 0 {
				return false
			}
			if x == "/" {
				break
			}
		}
	}
	return true
}

func clean(p string) bool { return filepath.IsAbs(p) && filepath.Clean(p) == p && oneLine(p, 1024) }

// fits examines every value against what exists on this server.
func (in *Create) fits() error {
	switch {
	case !nameForm.MatchString(in.Name):
		return fault.Invalid("name", "Use small letters, digits and hyphens, at most 40.")
	case strings.TrimSpace(in.Title) == "" || !oneLine(in.Title, 120):
		return fault.Invalid("title", "Describe the service in one line.")
	case len(in.Command) == 0 || len(in.Command) > 100:
		return fault.Invalid("command", "Choose the program to start.")
	case !slices.Contains([]string{"on-failure", "always", "no"}, in.Restart):
		return fault.Invalid("restart", "Choose after errors, always, or never.")
	case in.Protect != "basic" && in.Protect != "strict":
		return fault.Invalid("protect", "Choose basic or strict.")
	case in.Attempts < 1 || in.Attempts > 20:
		return fault.Invalid("attempts", "Choose from 1 to 20 attempts.")
	case len(in.Env) > 200:
		return fault.Invalid("env", "There are too many variables.")
	case !oneLine(in.By, 200) || !oneLine(in.Project, 200) || !oneLine(in.Reason, 300):
		return fault.Invalid("reason", "Write it in one line.")
	}
	for _, x := range in.Command {
		if !oneLine(x, 8000) {
			return fault.Invalid("command", "A line break is not possible in a start line. Put longer work into a script.")
		}
	}
	p := in.Command[0]
	if !clean(p) {
		return fault.Invalid("command", "Write the complete path of the program.")
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return fault.Invalid("command", "The program "+p+" does not exist.")
	}
	if st.Mode().Perm()&0o111 == 0 {
		return fault.Invalid("command", "The file "+p+" is not executable.")
	}
	if in.Dir != "" {
		if !clean(in.Dir) {
			return fault.Invalid("dir", "Write a complete path.")
		}
		if st, err := os.Stat(in.Dir); err != nil || !st.IsDir() {
			return fault.Invalid("dir", "This folder does not exist.")
		}
	}
	for n, v := range in.Env {
		if !variableForm.MatchString(n) || strings.ContainsRune(v, 0) || len(v) > 64<<10 {
			return fault.Invalid("env", "The variable "+short(n)+" cannot be used.")
		}
	}
	return in.account()
}

func (in *Create) account() error {
	known := accounts.Here()
	a, why, err := known.Usable(in.Account)
	switch in.Kind {
	case OwnAccount:
		if err != nil || why != accounts.Fine {
			return fault.Invalid("account", "Choose the account of a person on this server.")
		}
	case NewAccount:
		if in.Account != "" {
			return fault.Invalid("account", "A new account gets its name by itself.")
		}
	case SystemAccount:
		// A system account has its work and its files. One that leads to full
		// control is as strong as root.
		if err != nil || why != accounts.System && why != accounts.NoShell || a.UID == 0 || strings.HasPrefix(a.Name, "nova") || strings.HasPrefix(a.Name, "systemd-") {
			return fault.Invalid("account", "Choose the account of an application on this server, such as www-data.")
		}
		if l := known.FullControl(a); len(l) > 0 {
			return fault.Invalid("account", "This account has full control of the server through "+strings.Join(l, ", ")+".")
		}
	case RootAccount:
		if in.Account != "" && in.Account != "root" {
			return fault.Invalid("account", "Choose one kind of account.")
		}
		if len(strings.TrimSpace(in.Reason)) < 5 {
			return fault.Invalid("reason", "Say why this program needs full rights.")
		}
		// Otherwise whoever can change the program would get full rights.
		for i, x := range in.Command {
			if !strings.HasPrefix(x, "/") {
				continue
			}
			if _, err := os.Lstat(x); i > 0 && errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if !onlyRoots(x) {
				return fault.New(409, "SVC-ROOT-FILE", "Others than root could change "+x+", and would get full rights with it.", "Choose another account, or have the file and its folders belong to root.").With("field", "command")
			}
		}
		if in.Dir != "" && !onlyRoots(in.Dir) {
			return fault.New(409, "SVC-ROOT-FILE", "Others than root could change files in "+in.Dir+".", "Choose another account, or another folder.").With("field", "dir")
		}
		for n := range in.Env {
			if unitfile.Loaders(n) {
				return fault.Invalid("env", n+" is not possible for a service with full rights.")
			}
		}
	default:
		return fault.Invalid("kind", "Choose your own account, a new one, or one of the system.")
	}
	return nil
}

func envFile(unit string) string {
	return filepath.Join(unitFolder, strings.TrimSuffix(unit, ".service")+".env")
}

// Text is the definition, for people and for systemd.
func (in *Create) Text(version int) string {
	var b strings.Builder
	line := func(k, v string) { b.WriteString(k + "=" + v + "\n") }
	unit := Mark + in.Name
	b.WriteString("# Created with NOVA. It works without NOVA, and may be read and changed by hand.\n[Unit]\n")
	line("Description", unitfile.Text(in.Title))
	line("After", "network-online.target")
	line("Wants", "network-online.target")
	if in.Restart != "no" {
		b.WriteString("# It counts as failed after this many attempts within ten minutes.\n")
		line("StartLimitIntervalSec", "600")
		line("StartLimitBurst", fmt.Sprint(in.Attempts))
	}
	b.WriteString("\n[Service]\nType=exec\n")
	words := make([]string, len(in.Command))
	for i, x := range in.Command {
		words[i] = unitfile.Arg(x)
	}
	line("ExecStart", strings.Join(words, " "))
	switch in.Kind {
	case NewAccount:
		b.WriteString("# An account that exists only for this service. Its own folder is below /var/lib.\n")
		line("DynamicUser", "yes")
		line("StateDirectory", unit)
	case RootAccount:
		b.WriteString("# Runs with full rights: " + in.Reason + "\n")
	default:
		line("User", in.Account)
	}
	switch {
	case in.Dir != "":
		line("WorkingDirectory", unitfile.Text(in.Dir))
	case in.Kind == NewAccount:
		line("WorkingDirectory", "%S/"+unit)
	}
	if len(in.Env) > 0 {
		b.WriteString("# The values of its variables, readable only for root.\n")
		line("EnvironmentFile", envFile(unit+".service"))
	}
	line("Restart", in.Restart)
	if in.Restart != "no" {
		if version >= 254 {
			b.WriteString("# The pauses grow from two seconds to two minutes.\n")
			line("RestartSec", "2")
			line("RestartSteps", "6")
			line("RestartMaxDelaySec", "120")
		} else {
			line("RestartSec", "10")
		}
	}
	b.WriteString("# What it may not do. Nearly every program works with this.\n")
	for _, k := range []string{"NoNewPrivileges", "PrivateTmp", "ProtectControlGroups", "ProtectKernelModules", "ProtectKernelTunables", "RestrictRealtime", "RestrictSUIDSGID", "LockPersonality"} {
		line(k, "yes")
	}
	if in.Protect == "basic" {
		line("ProtectSystem", "full")
	} else {
		b.WriteString("# Strict: it sees only what it needs, and writes only into its own folder.\n")
		line("ProtectSystem", "strict")
		line("ProtectHome", "read-only")
		if in.Dir != "" {
			line("ReadWritePaths", unitfile.Plain(in.Dir))
		}
		for _, k := range []string{"PrivateDevices", "ProtectClock", "ProtectHostname", "ProtectKernelLogs", "RestrictNamespaces"} {
			line(k, "yes")
		}
		line("ProtectProc", "invisible")
		line("CapabilityBoundingSet", "")
	}
	b.WriteString("\n[Install]\nWantedBy=multi-user.target\n\n[X-NOVA]\nCreated=yes\n")
	if in.By != "" {
		line("By", unitfile.Text(in.By))
	}
	if in.Project != "" {
		line("Project", unitfile.Text(in.Project))
	}
	return b.String()
}

// environment is the file with the values, in the form of EnvironmentFile=.
func (in *Create) environment() []byte {
	var b strings.Builder
	q := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", "$", `\$`)
	names := make([]string, 0, len(in.Env))
	for n := range in.Env {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		b.WriteString(n + `="` + q.Replace(in.Env[n]) + "\"\n")
	}
	return []byte(b.String())
}

// Marked tells whether a definition carries NOVA's mark, in its name and
// inside.
func Marked(unit, file string) bool {
	n, ok := strings.CutPrefix(unit, Mark)
	n, service := strings.CutSuffix(n, ".service")
	if !ok || !service || !nameForm.MatchString(n) || file != filepath.Join(unitFolder, unit) {
		return false
	}
	b, err := os.ReadFile(file)
	return err == nil && strings.Contains(string(b), "\n[X-NOVA]\nCreated=yes\n")
}

func (a *actor) create(ctx context.Context, in Create) (Created, error) {
	var none Created
	if err := in.fits(); err != nil {
		return none, err
	}
	a.writing.Lock()
	defer a.writing.Unlock()
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return none, err
	}
	defer b.Close()
	unit := Mark + in.Name + ".service"
	file := filepath.Join(unitFolder, unit)
	if _, err := b.Resolve(ctx, unit); err == nil || !errors.Is(err, units.ErrNoUnit) {
		if err != nil {
			return none, gone(err)
		}
		return none, fault.New(409, "SVC-EXISTS", "A service with this name exists already.", "Choose another name, or look at the existing one.").With("field", "name").With("unit", unit)
	}
	text := in.Text(b.Version(ctx))
	if err := examineFiles(ctx, b, unit, text, ""); err != nil {
		return none, fault.New(500, "SVC-DEFINITION", "The system does not accept the definition of this service.", "Choose basic protection, and report this.").WithDetail(fault.From(err).Message)
	}
	// Nothing is left behind if a part fails.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 100*time.Second)
	defer cancel()
	undo := func(err error) (Created, error) {
		return none, errors.Join(units.Silent(err), a.clear(ctx, unit))
	}
	if len(in.Env) > 0 {
		if err := safety.Place(envFile(unit), in.environment(), 0o600, 0, 0); err != nil {
			return undo(err)
		}
	}
	if err := safety.Place(file, []byte(text), 0o644, 0, 0); err != nil {
		return undo(err)
	}
	if err := reload(ctx); err != nil {
		return undo(err)
	}
	c, err := units.OpenRoot(ctx)
	if err != nil {
		return undo(err)
	}
	defer c.Close()
	if _, err := c.Enable(ctx, unit); err != nil {
		return undo(err)
	}
	res, err := c.Act(ctx, "StartUnit", unit)
	if err != nil {
		return undo(err)
	}
	return Created{unit, file, res}, nil
}

// clear removes every file of a service that NOVA has created.
func (a *actor) clear(ctx context.Context, unit string) error {
	var out error
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return err
	}
	defer b.Close()
	if err := b.Disable(ctx, unit); err != nil && !units.Missing(err) {
		out = errors.Join(out, err)
	}
	for _, p := range []string{additionOf(unit), filepath.Join(unitFolder, unit), envFile(unit)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			out = errors.Join(out, err)
		}
	}
	_ = os.Remove(filepath.Dir(additionOf(unit)))
	out = errors.Join(out, os.RemoveAll(a.versions(unit)), reload(ctx))
	c, err := units.OpenRoot(ctx)
	if err != nil {
		return errors.Join(out, err)
	}
	defer c.Close()
	_ = c.ResetFailed(ctx, unit)
	return out
}

func (a *actor) remove(ctx context.Context, unit string) error {
	if !units.Controllable(unit) || !Marked(unit, filepath.Join(unitFolder, unit)) {
		return fault.New(409, "SVC-NOT-OURS", "NOVA has not created this service, so NOVA does not remove it.", "Choose “Never” for its start instead.")
	}
	a.writing.Lock()
	defer a.writing.Unlock()
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return err
	}
	defer b.Close()
	u, e, err := a.examine(ctx, b, unit, "stop")
	if err != nil {
		return err
	}
	if e.Class != "" {
		return Refused(e.Class, e.By)
	}
	if u.Name != unit {
		return fault.New(409, "SVC-NOT-OURS", "This name belongs to another service.", "Look at the list again.")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if res, err := b.Act(ctx, "StopUnit", unit); err != nil && !units.Missing(err) {
		return units.Silent(err)
	} else if err == nil && res != "done" {
		return fault.New(409, "SVC-NOT-STOPPED", unit+" did not stop: "+res+".", "Look at its log.")
	}
	return units.Silent(a.clear(ctx, unit))
}
