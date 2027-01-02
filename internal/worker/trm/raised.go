package trm

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
	"github.com/nova-desktop/nova/internal/worker/trm/marks"
)

// An elevated shell (TRM-09) is a unit of systemd that the account starts with
// its own sudo. NOVA adds no way to root that the account does not have: the
// closed list of the helper knows no action for a shell.

const (
	raisedMost = 120 * time.Minute
	// After the latest end a running program has ten minutes; then systemd
	// ends the whole group, also if NOVA is gone.
	raisedGrace = 10 * time.Minute
)

var (
	sudoExe = "/usr/bin/sudo"
	runExe  = "/usr/bin/systemd-run"
	// trusted says whether root may run a program. Tests replace it.
	trusted = onlyRoot
)

type RaisedIn struct {
	Minutes  int  `json:"minutes"`
	Recorded bool `json:"recorded,omitempty"`
}

func unitOf(id string) string { return "nova-raised-" + id + ".service" }

// maySudo refuses early what sudo surely refuses. If sudo wants a password, it
// asks for it in the shell. Without one, sudo does not tell an account that may
// do nothing from one that only has to type it: then sudo itself refuses there.
func maySudo(ctx context.Context) error {
	no := fault.New(403, "TRM-09-NO-SUDO", "Your Linux account may not become root on this server.", "Ask an owner to allow sudo for this account, or to link you to an account that has it.")
	if _, err := os.Stat(sudoExe); err != nil {
		return no.WithDetail("sudo is not installed")
	}
	if _, err := os.Stat(runExe); err != nil {
		return fault.New(409, "TRM-09-NO-SYSTEMD", "An elevated shell needs systemd.", "Use the command line of this server.")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, sudoExe, "-n", "-l", "--", runExe)
	c.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	b, err := c.CombinedOutput()
	var x *exec.ExitError
	if err == nil || errors.As(err, &x) && strings.Contains(string(b), "password is required") {
		return nil
	}
	return no
}

func raise(c *keep.Config, in RaisedIn) {
	now := time.Now().UTC()
	d := min(max(time.Duration(in.Minutes)*time.Minute, time.Minute), raisedMost)
	c.Raised = &keep.Raised{Until: now.Add(d), Last: now.Add(raisedMost + raisedGrace), Recorded: in.Recorded}
	c.Shell, c.Folder, c.Start = sudoExe, "/", ""
	c.Args = []string{"sudo", "-k", "--", runExe, "--quiet", "--pty", "--collect", "--unit=" + unitOf(c.ID),
		"--description=Elevated shell of NOVA for " + c.Account,
		"--working-directory=/root",
		"--property=RuntimeMaxSec=" + strconv.Itoa(int((raisedMost + raisedGrace).Seconds())),
		"--property=SendSIGHUP=yes", "--property=TimeoutStopSec=10", "--property=KillMode=control-group",
		"--setenv=TERM=xterm-256color", "--setenv=COLORTERM=truecolor", "--setenv=HOME=/root", "--setenv=USER=root", "--setenv=LOGNAME=root", "--setenv=SHELL=/bin/bash"}
	for _, e := range c.Env {
		if strings.HasPrefix(e, "LANG=") || strings.HasPrefix(e, "LC_") {
			c.Args = append(c.Args, "--setenv="+e)
		}
	}
	if p := paths.Small("marks"); trusted(p[0]) {
		c.Word = newID()
		load := marks.Loader(p)
		c.Args = append(c.Args, "--setenv=NOVA_WORD="+c.Word, "--setenv=NOVA_MARKS="+load, "--setenv=PROMPT_COMMAND="+load)
	}
	c.Args = append(c.Args, "--", "/bin/sh", "-c", guard)
}

// guard stands in front of the shell of the person and does nothing but wait.
// A lost line ends it, because nobody can tell it to ignore that, and with the
// first process of a unit systemd ends all others. Without it, a shell that
// ignored the hang-up kept root after the right had been withdrawn.
const guard = "/bin/bash -l; exit $?"

// onlyRoot: nobody else can have changed this program.
func onlyRoot(p string) bool {
	if !filepath.IsAbs(p) {
		return false
	}
	for ; ; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if err != nil {
			return false
		}
		s, ok := st.Sys().(*syscall.Stat_t)
		if !ok || s.Uid != 0 || st.Mode()&os.ModeSymlink != 0 || st.Mode().Perm()&0o022 != 0 {
			return false
		}
		if p == "/" {
			return true
		}
	}
}
