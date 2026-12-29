// Package session holds the action "Start a Session Worker for an account" of
// the closed list of the Privileged Helper (chapter 3.5 of the specification).
package session

import (
	"context"
	"os"
	"os/exec"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
)

type started struct {
	FullControl []string `json:"fullControl"`
}

// Register adds the operations.
func Register(r *ops.Registry) {
	h := helper{sys: accounts.Here(), dev: paths.FromEnv().Dev, start: startUnit, rules: sudoRules}
	ops.Handle(r, core.OpStartWorker, h.startWorker)
}

type helper struct {
	sys   accounts.Reader
	dev   bool
	start func(ctx context.Context, unit string) error
	rules func(ctx context.Context) ([]byte, error)
}

// startWorker trusts nothing that Core says: it looks the account up again.
func (h helper) startWorker(c *ops.Call, in core.StartWorker) (out started, err error) {
	out.FullControl = []string{}
	if h.dev {
		return out, nil // one worker runs all the time
	}
	a, why, err := h.sys.Usable(in.Account)
	if err != nil {
		return out, err
	}
	switch why {
	case accounts.Fine:
	case accounts.Root, accounts.System:
		return out, fault.Spec("PRM-02-E2").With("field", "account")
	default:
		return out, fault.Invalid("account", "This account cannot be used by a person.").WithDetail(string(why))
	}
	ctx, cancel := context.WithTimeout(c.Context, 15*time.Second)
	defer cancel()
	out.FullControl = append(out.FullControl, h.sys.FullControl(a)...)
	groups, err := h.sys.Groups(a)
	if err != nil {
		return out, err
	}
	b, err := h.rules(ctx)
	if err != nil {
		// Not knowing is not the same as harmless.
		c.Log.Warn("the rules for raising rights could not be read", "err", err)
		out.FullControl = append(out.FullControl, "unknown")
	} else {
		out.FullControl = append(out.FullControl, sudoRights(b, a, groups)...)
	}
	if err := h.start(ctx, Unit(a.Name)); err != nil {
		return out, fault.Unavailable("Your session worker").WithDetail(err.Error())
	}
	return out, nil
}

// Unit is the socket unit of an account. systemd starts the worker behind it
// with the first connection.
func Unit(account string) string { return "nova-worker@" + escape(account) + ".socket" }

// escape writes a name as `systemd-escape` does.
func escape(s string) string {
	const hex = "0123456789abcdef"
	var b []byte
	for i := range len(s) {
		c := s[i]
		switch {
		case c == '/':
			b = append(b, '-')
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == ':', c == '_', c == '.' && i > 0:
			b = append(b, c)
		default:
			b = append(b, '\\', 'x', hex[c>>4], hex[c&15])
		}
	}
	return string(b)
}

// sudoRules asks sudo's own converter for its rules as JSON. nil means that
// the server has no sudo.
func sudoRules(ctx context.Context) ([]byte, error) {
	if _, err := os.Stat("/etc/sudoers"); os.IsNotExist(err) {
		return nil, nil
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/cvtsudoers", "-f", "json", "-e", "/etc/sudoers")
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin", "LC_ALL=C"}
	cmd.Dir = "/"
	cmd.WaitDelay = time.Second
	return cmd.Output()
}
