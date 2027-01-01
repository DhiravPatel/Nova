package fil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/helper/svc"
)

// mistake is FIL-13-E1. line is 0 if the program did not name one.
func mistake(who string, line int, why string) *fault.Fault {
	f := fault.Spec("FIL-13-E1").WithStatus(422)
	f.Message = who + " would not work with this file."
	if strings.HasPrefix(who, "The web") || strings.HasSuffix(who, "server") {
		f.Message = who + " would not start with this file."
	}
	if line > 0 {
		f.Message += fmt.Sprintf(" The mistake is in line %d.", line)
		f = f.With("line", line)
	}
	if why != "" {
		f = f.With("said", why).WithDetail(why)
	}
	return f
}

func lockedOut(msg, next string, line int) *fault.Fault {
	f := fault.New(422, "FIL-LOCKOUT", msg, next)
	if line > 0 {
		f = f.With("line", line)
	}
	return f
}

// check has the fitting program test the new content at its own place, before
// it is saved. Files that decide who gets in are always tested.
func (h *helper) check(ctx context.Context, o *opened, old []byte, in protapi.WriteIn) (string, error) {
	c, tool, ok := h.checkerFor(o.path)
	if !ok || (in.Unchecked && c.special == "") {
		return "", nil
	}
	if tool == "" {
		return "", fault.New(409, "FIL-NO-CHECK", "The program that tests this file is not installed, so it is not changed here.", "A mistake in it could lock everybody out. Install "+path.Base(c.tools[0])+" first.")
	}
	if c.special == "start" {
		if err := startStays(old, in.Content); err != nil {
			return "", err
		}
	}
	dir, err := os.MkdirTemp("/run", "nova-file-")
	if err != nil {
		if dir, err = os.MkdirTemp("", "nova-file-"); err != nil {
			return "", err
		}
	}
	defer os.RemoveAll(dir)
	// sudo looks at owner and mode, too.
	tmp := filepath.Join(dir, "new")
	if err := os.WriteFile(tmp, in.Content, 0o600); err != nil {
		return "", err
	}
	if err := errors.Join(os.Chown(tmp, int(o.st.UID), int(o.st.GID)), os.Chmod(tmp, os.FileMode(o.st.Mode&0o777))); err != nil {
		return "", err
	}
	over := map[string]string{o.path: tmp}
	args := slices.Clone(c.args)
	for i, a := range args {
		if a == self {
			args[i] = o.path
		}
	}
	like := ""
	if a := h.about(o.path); c.like {
		like = a.Service
	}
	said, err := h.run(ctx, over, like, append([]string{tool}, args...)...)
	var exit *outside.ExitError
	switch {
	case errors.As(err, &exit):
		file, line, why := svc.Where(said)
		n, _ := strconv.Atoi(line)
		if file != "" && file != o.path {
			n = 0 // it speaks of another file
		}
		if len(why) > 400 {
			why = strings.ToValidUTF8(why[:400], "") + "…"
		}
		f := mistake(c.name, n, why)
		if file != "" && file != o.path {
			f = f.With("file", file)
			f.Message = c.name + " does not accept its settings. The mistake is in “" + path.Base(file) + "”."
		}
		return "", f
	case err != nil:
		return "", fault.New(503, "FIL-CHECK-FAILED", "The new content could not be tested, so nothing was saved.", "Try again, or save without the test where that is offered.").WithDetail(err.Error())
	}
	switch c.special {
	case "sudo":
		err = h.sudoStays(ctx, over)
	case "ssh":
		err = h.sshStays(ctx, tool, over, in.Content)
	}
	if err != nil {
		return "", err
	}
	return c.name, nil
}

// sudoStays proves that root and at least one person keep full rights.
func (h *helper) sudoStays(ctx context.Context, over map[string]string) error {
	rules := func(over map[string]string) (*sudoers, error) {
		raw, err := h.run(ctx, over, "", "/usr/bin/cvtsudoers", "-f", "json", "-e", "/etc/sudoers")
		if err != nil {
			return nil, err
		}
		return readSudoers(raw, h.accounts())
	}
	after, err := rules(over)
	if err != nil {
		return fault.New(503, "FIL-CHECK-FAILED", "It could not be proved that somebody keeps full rights, so nothing was saved.", "Change this file with visudo in a terminal.").WithDetail(err.Error())
	}
	before, err := rules(nil)
	if err != nil {
		before = &sudoers{} // the present rules may be broken; only the new ones count
	}
	return sudoKeeps(before, after)
}

func (h *helper) accounts() accounts.Reader { return accounts.Reader{FS: os.DirFS(h.at("/"))} }

// sshStays looks at the settings as the server would use them.
func (h *helper) sshStays(ctx context.Context, tool string, over map[string]string, content []byte) error {
	raw, err := h.run(ctx, over, "", tool, "-T")
	if err != nil {
		return fault.New(503, "FIL-CHECK-FAILED", "It could not be proved that somebody can still sign in, so nothing was saved.", "Try again.").WithDetail(err.Error())
	}
	set := map[string][]string{}
	for l := range strings.Lines(raw) {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		set[strings.ToLower(k)] = append(set[strings.ToLower(k)], strings.Fields(v)...)
	}
	yes := func(k string) bool { return slices.Contains(set[k], "yes") }
	if !yes("pubkeyauthentication") && !yes("passwordauthentication") && !yes("kbdinteractiveauthentication") && !yes("challengeresponseauthentication") {
		return lockedOut("With this content SSH would accept neither keys nor passwords.", "Keep PubkeyAuthentication or PasswordAuthentication switched on.", lineOf(content, "authentication"))
	}
	sys := h.accounts()
	people, err := sys.People()
	if err != nil {
		return err
	}
	people = append(people, accounts.Account{Name: "root"})
	in := slices.ContainsFunc(people, func(a accounts.Account) bool {
		if a.Name == "root" && slices.Contains(set["permitrootlogin"], "no") {
			return false
		}
		g, _ := sys.Groups(a)
		if a.Name == "root" {
			g = []string{"root"}
		}
		return !anyFits(set["denyusers"], a.Name) && !anyFits(set["denygroups"], g...) &&
			(len(set["allowusers"]) == 0 || anyFits(set["allowusers"], a.Name)) && (len(set["allowgroups"]) == 0 || anyFits(set["allowgroups"], g...))
	})
	if !in {
		return lockedOut("With this content no account could sign in by SSH any more.", "Name at least one existing account in AllowUsers, or take the line out.", lineOf(content, "allowusers", "allowgroups", "denyusers", "denygroups"))
	}
	return nil
}

func anyFits(patterns []string, names ...string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool {
		p, _, _ = strings.Cut(p, "@") // limited to an address: still a way in
		return slices.ContainsFunc(names, func(n string) bool { ok, err := path.Match(p, n); return ok && err == nil })
	})
}

func lineOf(content []byte, words ...string) int {
	n := 0
	for l := range bytes.Lines(content) {
		n++
		t := strings.ToLower(strings.TrimSpace(string(l)))
		if !strings.HasPrefix(t, "#") && slices.ContainsFunc(words, func(w string) bool { return strings.Contains(t, w) }) {
			return n
		}
	}
	return 0
}

// startStays refuses a new entry for mounting that would keep the server from
// starting if its disk is missing (STO-R4).
func startStays(old, content []byte) error {
	before := map[string]bool{}
	for l := range bytes.Lines(old) {
		before[strings.Join(strings.Fields(string(l)), " ")] = true
	}
	n := 0
	root := false
	for l := range bytes.Lines(content) {
		n++
		t := strings.TrimSpace(string(l))
		f := strings.Fields(t)
		if t == "" || t[0] == '#' {
			continue
		}
		if len(f) < 3 {
			return mistake("The start of the server", n, "This line is not complete.")
		}
		root = root || f[1] == "/"
		if before[strings.Join(f, " ")] || f[1] == "/" || f[2] == "swap" || f[1] == "none" || f[1] == "swap" {
			continue
		}
		o := []string{}
		if len(f) > 3 {
			o = strings.Split(f[3], ",")
		}
		if !slices.Contains(o, "nofail") && !slices.Contains(o, "noauto") {
			return lockedOut(fmt.Sprintf("With line %d the server would wait at its start if this disk is missing.", n), "Add the option nofail to this line.", n)
		}
	}
	for l := range bytes.Lines(old) {
		if f := strings.Fields(string(l)); len(f) > 2 && f[0][0] != '#' && f[1] == "/" && !root {
			return lockedOut("The line for the main disk is missing.", "Put it back; the server may not start without it.", 0)
		}
	}
	return nil
}
