// Package prm holds the actions "Create, lock or unlock an ordinary account"
// and "Set groups of an account" of the closed list of the Privileged Helper
// (chapter 3.5 of the specification). Two people have to examine every change.
//
// It believes nothing that Core says: the account is looked up again and has to
// be one for a person. Never root, never an account of the system or of NOVA.
// Nothing here deletes an account or a file. Two programs are called, by
// their full path, with separate words, without a shell and with a fixed
// environment.
package prm

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/prm/prmapi"
	"github.com/nova-desktop/nova/internal/helper/session"
	"github.com/nova-desktop/nova/internal/ops"
)

const (
	useradd = "/usr/sbin/useradd"
	usermod = "/usr/sbin/usermod"

	// lockedDay is the end that locks an account: the second day of 1970. All
	// ways in ask for it, also SSH with a key, which a locked password alone
	// does not stop. The same day is NOVA's mark: only an account that carries
	// it is unlocked here.
	lockedDay = 1
	limit     = 30 * time.Second
)

// Register adds the operations.
func Register(r *ops.Registry) {
	h := &helper{sys: accounts.Here(), run: call, full: session.FullControl}
	ops.Handle(r, prmapi.OpCreate, h.create)
	ops.Handle(r, prmapi.OpLock, h.lock)
	ops.Handle(r, prmapi.OpUnlock, h.unlock)
	ops.Handle(r, prmapi.OpGroups, h.groups)
}

type helper struct {
	mu   sync.Mutex // one change at a time
	sys  accounts.Reader
	run  func(ctx context.Context, argv ...string) error
	full func(context.Context, accounts.Reader) (map[string][]string, error)
}

func call(ctx context.Context, argv ...string) error {
	// Half a change of the accounts would be worse than a late one.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin", "LC_ALL=C"}
	cmd.Dir = "/"
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fault.New(500, "PRM-ACCOUNT-FAILED", "Linux did not accept the change of the account.", "Open the details, then try again.").
			WithDetail(strings.ToValidUTF8(strings.TrimSpace(string(out[:min(len(out), 500)])), ""))
	}
	return nil
}

// newName is narrower than what may already exist: no capital letters, no
// dots, no digit in front, nothing that a program could read as an option.
var newName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)

func (h *helper) create(c *ops.Call, in prmapi.CreateIn) (out prmapi.Created, err error) {
	if !newName.MatchString(in.Name) || strings.HasPrefix(in.Name, "nova") || in.Name == "root" {
		return out, fault.Invalid("account", "Use 1 to 31 small letters, digits, dashes or underscores.")
	}
	full := strings.TrimSpace(in.Full)
	if utf8.RuneCountInString(full) > 60 || !utf8.ValidString(full) || strings.ContainsAny(full, ":,=") || strings.ContainsFunc(full, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return out, fault.Invalid("name", "This name cannot be written into the list of accounts.")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if taken, err := h.taken(in.Name); err != nil || taken {
		if err == nil {
			err = fault.Spec("PRM-01-E2").With("field", "account")
		}
		return out, err
	}
	if err := h.run(c, useradd, "--create-home", "--shell", "/bin/bash", "--comment", full, "--", in.Name); err != nil {
		return out, err
	}
	// The settings of the server decide about the number and the folder. If the
	// result is not an ordinary account, nobody gets it.
	a, why, err := h.sys.Usable(in.Name)
	if err != nil {
		return out, err
	}
	if why != accounts.Fine || len(h.sys.FullControl(a)) > 0 {
		_ = h.run(c, usermod, "--expiredate", strconv.Itoa(lockedDay), "--", in.Name)
		return out, fault.New(500, "PRM-ACCOUNT-ODD", "The new account is not an ordinary one, so it was locked at once.", "Look at the settings for new accounts of this server.").WithDetail(string(why))
	}
	c.Log.Info("account created", "account", in.Name, "person", c.Claims.Person)
	return prmapi.Created{Home: a.Home}, nil
}

// taken: an account, a group or a folder of this name is there. A folder that
// somebody left behind must not fall to a new person.
func (h *helper) taken(name string) (bool, error) {
	for _, f := range []string{"etc/passwd", "etc/group", "etc/shadow"} {
		l, err := h.lines(f)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(l, func(x []string) bool { return x[0] == name }) {
			return true, nil
		}
	}
	_, err := fs.Lstat(h.sys.FS, "home/"+name)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return false, err
}

func (h *helper) lines(name string) (out [][]string, err error) {
	f, err := h.sys.FS.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if l := s.Text(); l != "" && l[0] != '#' {
			out = append(out, strings.Split(l, ":"))
		}
	}
	return out, s.Err()
}

// account looks up an account that may be changed. An account without a shell
// can be changed as well: it is one for a person that was closed.
func (h *helper) account(name string) (accounts.Account, error) {
	a, why, err := h.sys.Usable(name)
	switch {
	case err != nil:
		return a, err
	case why == accounts.Root || why == accounts.System:
		return a, fault.Spec("PRM-02-E2").With("field", "account")
	case why != accounts.Fine && why != accounts.NoShell:
		return a, fault.Invalid("account", "This account does not exist on the server.")
	}
	return a, nil
}

// expires reads the end of an account; -1 is none.
func (h *helper) expires(name string) (int, error) {
	l, err := h.lines("etc/shadow")
	if err != nil {
		return 0, err
	}
	for _, x := range l {
		if x[0] != name {
			continue
		}
		if len(x) < 8 {
			break
		}
		if x[7] == "" {
			return -1, nil
		}
		return strconv.Atoi(x[7])
	}
	return 0, fault.New(409, "PRM-ACCOUNT-ELSEWHERE", "This account is not kept on this server, so NOVA cannot lock it.", "Lock it where it is managed.")
}

// last refuses to take the last way to full control away from the server:
// after that, nobody could repair it.
func (h *helper) last(c *ops.Call, name string) error {
	all, err := h.full(c, h.sys)
	if err != nil {
		return err
	}
	if len(all[name]) == 0 {
		return nil
	}
	for n, why := range all {
		if n == name || len(why) == 0 {
			continue
		}
		if e, err := h.expires(n); err == nil && (e < 0 || int64(e) > time.Now().Unix()/86400) {
			return nil
		}
	}
	return fault.New(409, "PRM-LAST-ADMIN-ACCOUNT", "This is the last Linux account with full control of the server, so it stays as it is.", "Give another account full control first.")
}

func (h *helper) lock(c *ops.Call, in prmapi.LockIn) (out prmapi.Locked, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	a, err := h.account(in.Account)
	if err != nil {
		return out, err
	}
	e, err := h.expires(a.Name)
	if err != nil {
		return out, err
	}
	if e == lockedDay {
		return prmapi.Locked{Locked: true}, nil
	}
	if e >= 0 && int64(e) <= time.Now().Unix()/86400 {
		return out, nil // somebody else has ended it, and only they open it again
	}
	if err := h.last(c, a.Name); err != nil {
		return out, err
	}
	if err := h.run(c, usermod, "--expiredate", strconv.Itoa(lockedDay), "--", a.Name); err != nil {
		return out, err
	}
	c.Log.Info("account locked", "account", a.Name, "person", c.Claims.Person)
	return prmapi.Locked{Locked: true, Until: max(e, 0)}, nil
}

func (h *helper) unlock(c *ops.Call, in prmapi.UnlockIn) (out prmapi.Locked, err error) {
	if in.Until < 0 || in.Until == lockedDay || in.Until > 100000 {
		return out, fault.Invalid("until", "This is not a day.")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	a, err := h.account(in.Account)
	if err != nil {
		return out, err
	}
	e, err := h.expires(a.Name)
	if err != nil {
		return out, err
	}
	if e != lockedDay {
		return out, nil // not locked by NOVA
	}
	day := ""
	if in.Until > 0 {
		day = strconv.Itoa(in.Until)
	}
	if err := h.run(c, usermod, "--expiredate", day, "--", a.Name); err != nil {
		return out, err
	}
	c.Log.Info("account unlocked", "account", a.Name, "person", c.Claims.Person)
	return prmapi.Locked{Locked: false, Until: in.Until}, nil
}

// givable are the groups with full control that people give on purpose. Others,
// such as shadow or disk, are never given here.
var givable = []string{"sudo", "wheel", "admin", "docker", "lxd", "incus", "incus-admin", "libvirt"}

func (h *helper) groups(c *ops.Call, in prmapi.GroupsIn) (out prmapi.Groups, err error) {
	if len(in.Groups) > 100 {
		return out, fault.Invalid("groups", "These are too many groups.")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	a, err := h.account(in.Account)
	if err != nil {
		return out, err
	}
	l, err := h.lines("etc/group")
	if err != nil {
		return out, err
	}
	lo, hi := h.sys.Range()
	gid := map[string]int{}
	var had []string
	want := []string{}
	for _, x := range l {
		if len(x) < 4 {
			continue
		}
		n, err := strconv.Atoi(x[2])
		if err != nil {
			continue
		}
		gid[x[0]] = n
		if slices.Contains(strings.Split(x[3], ","), a.Name) {
			had = append(had, x[0])
			// Groups of NOVA itself are not for people to change.
			if strings.HasPrefix(x[0], "nova") {
				want = append(want, x[0])
			}
		}
	}
	for _, g := range in.Groups {
		n, ok := gid[g]
		if !ok || !accounts.ValidName(g) {
			return out, fault.Invalid("groups", "One of the groups does not exist on the server.").With("group", g)
		}
		if n == a.GID || slices.Contains(want, g) {
			continue
		}
		if !slices.Contains(had, g) {
			switch {
			case slices.Contains(givable, g):
				if !in.Strong {
					return out, fault.New(409, "PRM-GROUP-STRONG", "This group has full control of the server.", "Confirm that this is wanted.").With("group", g)
				}
			case n < lo || n > hi:
				return out, fault.Invalid("groups", "This group belongs to the system, so NOVA does not add people to it.").With("group", g)
			}
		}
		want = append(want, g)
	}
	slices.Sort(want)
	if slices.ContainsFunc(had, func(g string) bool { return !slices.Contains(want, g) && slices.Contains(givable, g) }) {
		if err := h.last(c, a.Name); err != nil {
			return out, err
		}
	}
	slices.Sort(had)
	before, err := h.full(c, h.sys)
	if err != nil {
		return out, err
	}
	if !slices.Equal(had, want) {
		if err := h.run(c, usermod, "--groups", strings.Join(want, ","), "--", a.Name); err != nil {
			return out, err
		}
		c.Log.Info("groups of an account set", "account", a.Name, "groups", want, "before", had, "person", c.Claims.Person)
	}
	full, err := h.full(c, h.sys)
	// A rule for raising rights can make any group a strong one. Only the rule
	// itself shows that, so the change is taken back at once.
	if err != nil || !in.Strong && len(full[a.Name]) > len(before[a.Name]) {
		if err := errors.Join(err, h.run(c, usermod, "--groups", strings.Join(had, ","), "--", a.Name)); err != nil {
			return out, err
		}
		return out, fault.New(409, "PRM-GROUP-STRONG", "One of these groups has full control of the server.", "Confirm that this is wanted.")
	}
	return prmapi.Groups{Groups: want, FullControl: append([]string{}, full[a.Name]...)}, nil
}
