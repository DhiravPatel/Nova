package sec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/ops"
)

const (
	sshdProgram = "/usr/sbin/sshd"
	sshMain     = "/etc/ssh/sshd_config"
	sshFolder   = "/etc/ssh/sshd_config.d"
	// The SSH server takes the first value that it finds, so this name comes
	// before those of providers, such as 50-cloud-init.conf.
	sshOwn      = sshFolder + "/00-nova.conf"
	sshRefused  = "/etc/ssh/nova_refused_keys"
	mostPeople  = 300
	choiceMark  = "# nova: "
	includeLine = "Include " + sshOwn
)

// Modern methods. Only those that this SSH server offers by itself are
// written, so the list cannot contain one that it does not know.
var modern = map[string][]string{
	"kexalgorithms": {"mlkem768x25519-sha256", "sntrup761x25519-sha512", "sntrup761x25519-sha512@openssh.com", "curve25519-sha256", "curve25519-sha256@libssh.org", "diffie-hellman-group16-sha512", "diffie-hellman-group18-sha512", "diffie-hellman-group-exchange-sha256"},
	"ciphers":       {"chacha20-poly1305@openssh.com", "aes256-gcm@openssh.com", "aes128-gcm@openssh.com", "aes256-ctr", "aes192-ctr", "aes128-ctr"},
	"macs":          {"hmac-sha2-256-etm@openssh.com", "hmac-sha2-512-etm@openssh.com", "umac-128-etm@openssh.com"},
}

var modernNames = [][2]string{{"KexAlgorithms", "kexalgorithms"}, {"Ciphers", "ciphers"}, {"MACs", "macs"}}

// settings are what `sshd -T` says: names in small letters, several values for
// some of them.
type settings map[string][]string

func (s settings) one(k string) string {
	if v := s[k]; len(v) > 0 {
		return v[0]
	}
	return ""
}

func parseSettings(out string) settings {
	s := settings{}
	for l := range strings.Lines(out) {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		if k != "" {
			s[strings.ToLower(k)] = append(s[strings.ToLower(k)], strings.TrimSpace(v))
		}
	}
	return s
}

// effective asks the SSH server itself what it would do. file is empty for the
// settings in use, account for what counts in general.
func (h *helper) effective(ctx context.Context, file, account string, from netip.Addr) (settings, error) {
	args := []string{sshdProgram, "-T"}
	if file != "" {
		args = append(args, "-f", file)
	}
	if account != "" {
		if !from.IsValid() {
			from = netip.MustParseAddr("198.18.0.1")
		}
		args = append(args, "-C", "user="+account+",host="+from.String()+",addr="+from.String())
	}
	h.separation()
	out, err := h.run(ctx, "", args...)
	if err != nil {
		return nil, fault.Spec("SEC-04-E2").WithDetail(said(out, err))
	}
	return parseSettings(out), nil
}

// separation: a server that is only started for a connection removes this
// folder, without which it does not even test its settings.
func (h *helper) separation() {
	if p := h.path("/run/sshd"); func() bool { _, err := os.Lstat(p); return errors.Is(err, fs.ErrNotExist) }() {
		_ = os.Mkdir(p, 0o755) //nolint:gosec // the SSH server asks for exactly this
	}
}

func rootWord(v string) string {
	switch v {
	case "no":
		return "refuse"
	case "prohibit-password", "without-password", "forced-commands-only":
		return "key"
	}
	return "allow"
}

// takesPassword: a password goes in either as such or as an answer to a
// question of the system, which is the same for a robot that guesses.
func takesPassword(s settings) bool {
	return s.one("passwordauthentication") == "yes" || (s.one("kbdinteractiveauthentication") == "yes" || s.one("challengeresponseauthentication") == "yes") && s.one("usepam") == "yes"
}

func word(b bool, yes, no string) string {
	if b {
		return yes
	}
	return no
}

// choiceOf describes settings in the words of people.
func choiceOf(s settings) secapi.Choice {
	c := secapi.Choice{Passwords: word(takesPassword(s), "allow", "refuse"), Root: rootWord(s.one("permitrootlogin")), Methods: "modern", Except: []string{}, RootFrom: []netip.Prefix{}}
	for k, good := range modern {
		for m := range strings.SplitSeq(s.one(k), ",") {
			if !slices.Contains(good, m) {
				c.Methods = "compatible"
			}
		}
	}
	return c
}

// ownChoice reads what NOVA has written earlier.
func (h *helper) ownChoice() (c *secapi.Choice, listed bool, err error) {
	b, err := h.read(sshOwn)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	for l := range strings.Lines(string(b)) {
		l = strings.TrimSpace(l)
		if j, ok := strings.CutPrefix(l, choiceMark); ok {
			c = new(secapi.Choice)
			if json.Unmarshal([]byte(j), c) != nil || h.checkChoice(c) != nil {
				c = nil
			}
		}
		listed = listed || l == "RevokedKeys "+sshRefused
	}
	return c, listed, nil
}

// people are the accounts that could sign in: root, those of people, and
// others with a shell.
func (h *helper) people() ([]accounts.Account, error) {
	all, err := h.sys.All()
	if err != nil {
		return nil, err
	}
	out := []accounts.Account{}
	for _, a := range all {
		shell := filepath.Base(a.Shell)
		if !accounts.ValidName(a.Name) || a.Shell != "" && (shell == "nologin" || shell == "false" || shell == "true" || shell == "sync" || shell == "shutdown" || shell == "halt") || strings.HasPrefix(a.Name, "nova-") {
			continue
		}
		if len(out) < mostPeople {
			out = append(out, a)
		}
	}
	return out, nil
}

// secrets are the accounts with a password that works.
func (h *helper) secrets() (map[string]bool, error) {
	b, err := h.read("/etc/shadow")
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for l := range strings.Lines(string(b)) {
		f := strings.Split(l, ":")
		out[f[0]] = len(f) > 1 && f[1] != "" && !strings.HasPrefix(f[1], "!") && !strings.HasPrefix(f[1], "*")
	}
	return out, nil
}

// site is everything that a decision about the SSH server rests on.
type site struct {
	base    settings
	people  []accounts.Account
	full    map[string][]string
	secrets map[string]bool
	keys    map[string][]found // by account
	unread  []string
	uses    []secapi.Use
	since   time.Time
	refused []string // fingerprints
	listed  bool
	own     *secapi.Choice
	files   []string // of the folder, without NOVA's own
	main    []byte
	matches bool // some file has settings for single accounts
}

func (h *helper) site(ctx context.Context) (*site, error) {
	if h.program(sshdProgram) == "" {
		return nil, fault.New(404, "SEC-NO-SSH", "This server has no SSH server of the usual kind.", "There is nothing to protect here.")
	}
	s := &site{}
	var err error
	if s.base, err = h.effective(ctx, "", "", netip.Addr{}); err != nil {
		return nil, err
	}
	if s.main, err = h.read(sshMain); err != nil {
		return nil, err
	}
	if s.people, err = h.people(); err != nil {
		return nil, err
	}
	if s.full, err = h.full(ctx); err != nil {
		return nil, err
	}
	if s.secrets, err = h.secrets(); err != nil {
		return nil, err
	}
	if s.own, s.listed, err = h.ownChoice(); err != nil {
		return nil, err
	}
	s.listed = s.listed && s.base.one("revokedkeys") == sshRefused
	if s.uses, s.since, err = h.uses(ctx); err != nil {
		return nil, err
	}
	l, _ := filepath.Glob(h.path(sshFolder) + "/*.conf")
	s.matches = hasMatch(s.main)
	for _, p := range l {
		p = strings.TrimPrefix(p, strings.TrimSuffix(h.path("/"), "/"))
		if p == sshOwn {
			continue
		}
		s.files = append(s.files, p)
		b, err := h.read(p)
		if err != nil {
			return nil, err
		}
		s.matches = s.matches || hasMatch(b)
	}
	s.keys, s.unread = h.allKeys(s.people, s.base)
	if s.refused, err = h.refused(); err != nil {
		return nil, err
	}
	return s, nil
}

func directives(b []byte) (out [][]string) {
	for l := range strings.Lines(string(b)) {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == '#' {
			continue
		}
		l = strings.Replace(l, "=", " ", 1)
		out = append(out, strings.Fields(l))
	}
	return out
}

func hasMatch(b []byte) bool {
	return slices.ContainsFunc(directives(b), func(w []string) bool { return strings.EqualFold(w[0], "match") })
}

// ways are the accounts with full control that have been proven to get in
// and still could under a choice. without is a key that would be gone.
func (s *site) ways(c secapi.Choice, without string) []string {
	out := []string{}
	for _, u := range s.uses {
		if len(s.full[u.Account]) == 0 || slices.Contains(out, u.Account) {
			continue
		}
		byKey := u.Method == "publickey"
		if byKey && !s.accepts(u.Account, u.Fingerprint, without) || !byKey && (c.Passwords != "allow" && !slices.Contains(c.Except, u.Account) || !s.secrets[u.Account]) {
			continue
		}
		if u.Account == "root" {
			switch c.Root {
			case "refuse":
				if !byKey || !slices.ContainsFunc(c.RootFrom, func(n netip.Prefix) bool { return n.Contains(u.From) }) {
					continue
				}
			case "key":
				if !byKey {
					continue
				}
			}
		}
		out = append(out, u.Account)
	}
	slices.Sort(out)
	return out
}

// accepts tells whether a key still opens an account.
func (s *site) accepts(account, fingerprint, without string) bool {
	if fingerprint == without || slices.Contains(s.refused, fingerprint) && s.listed {
		return false
	}
	return slices.ContainsFunc(s.keys[account], func(f found) bool { return f.fingerprint == fingerprint && !f.over && !f.authority })
}

func (s *site) live(account string) (n int) {
	for _, f := range s.keys[account] {
		if !f.over && !(slices.Contains(s.refused, f.fingerprint) && s.listed) {
			n++
		}
	}
	return n
}

func (h *helper) ssh(c *ops.Call, _ struct{}) (out secapi.SSH, err error) {
	out = secapi.SSH{Ports: []int{}, Accounts: []secapi.SSHAccount{}, Files: []secapi.SSHFile{}, Agents: []string{}, Uses: []secapi.Use{}}
	if h.program(sshdProgram) == "" {
		return out, nil
	}
	s, err := h.site(c)
	if err != nil {
		return out, err
	}
	out.Present, out.Own, out.Since, out.Uses = true, s.own, s.since, s.uses
	for _, p := range s.base["port"] {
		if n, err := strconv.Atoi(p); err == nil {
			out.Ports = append(out.Ports, n)
		}
	}
	now := choiceOf(s.base)
	out.Passwords, out.Root, out.Methods = now.Passwords, now.Root, now.Methods
	if v := s.base.one("authorizedkeyscommand"); v != "none" {
		out.KeysFrom = v
	}
	if v := s.base.one("authenticationmethods"); v != "any" {
		out.Steps = v
	}
	out.Agents = h.agents()
	for _, p := range append([]string{sshMain}, s.files...) {
		b, err := h.read(p)
		if err != nil {
			return out, err
		}
		f := secapi.SSHFile{Path: p, By: providerOf(p, b), Sets: []string{}}
		for _, w := range directives(b) {
			if k := strings.ToLower(w[0]); k != "include" && !slices.Contains(f.Sets, w[0]) && slices.Contains([]string{"passwordauthentication", "permitrootlogin", "kbdinteractiveauthentication", "challengeresponseauthentication", "match", "authorizedkeysfile", "authorizedkeyscommand", "ciphers", "macs", "kexalgorithms", "port", "allowusers", "denyusers", "allowgroups", "denygroups"}, k) {
				f.Sets = append(f.Sets, w[0])
			}
		}
		if p != sshMain || len(f.Sets) > 0 {
			out.Files = append(out.Files, f)
		}
	}
	for _, a := range s.people {
		e := s.base
		if s.matches || s.own != nil && len(s.own.Except) > 0 {
			if e, err = h.effective(c, "", a.Name, netip.Addr{}); err != nil {
				return out, err
			}
		}
		x := secapi.SSHAccount{Name: a.Name, Full: len(s.full[a.Name]) > 0, Secret: s.secrets[a.Name], Keys: s.live(a.Name), MayPassword: takesPassword(e), MayEnter: true}
		if a.UID == 0 {
			r := rootWord(e.one("permitrootlogin"))
			x.MayEnter, x.MayPassword = r != "refuse", x.MayPassword && r == "allow"
		}
		for _, u := range s.uses {
			if u.Account != a.Name {
				continue
			}
			if u.Method == "publickey" {
				if s.accepts(a.Name, u.Fingerprint, "") && (x.ByKey == nil || u.Last.After(*x.ByKey)) {
					x.ByKey = &u.Last
				}
			} else if x.ByWord == nil || u.Last.After(*x.ByWord) {
				x.ByWord = &u.Last
			}
		}
		if x.Keys == 0 && !x.Secret && x.ByKey == nil && x.ByWord == nil {
			continue // nobody can come in with it
		}
		out.Accounts = append(out.Accounts, x)
	}
	return out, nil
}

// providerOf recognises files that a provider's tool writes again at a start.
func providerOf(p string, b []byte) string {
	name := filepath.Base(p)
	switch {
	case strings.Contains(name, "cloud-init") || strings.Contains(name, "cloudimg") || bytes.Contains(b, []byte("cloud-init")):
		return "cloud-init"
	case bytes.Contains(b, []byte("Google")):
		return "google-guest-agent"
	case bytes.Contains(b, []byte("WALinuxAgent")):
		return "waagent"
	case bytes.Contains(bytes.ToLower(b), []byte("managed by puppet")):
		return "Puppet"
	case bytes.Contains(bytes.ToLower(b), []byte("ansible managed")):
		return "Ansible"
	case bytes.Contains(b, []byte("Generated by Chef")):
		return "Chef"
	}
	return ""
}

// agents are installed tools of providers that add keys at every start.
func (h *helper) agents() []string {
	out := []string{}
	for _, a := range [][2]string{{"google-guest-agent", "/usr/bin/google_guest_agent"}, {"waagent", "/usr/sbin/waagent"}, {"ec2-instance-connect", "/usr/share/ec2-instance-connect/eic_run_authorized_keys"}, {"cloud-init", "/usr/bin/cloud-init"}, {"droplet-agent", "/opt/digitalocean/bin/droplet-agent"}} {
		if _, err := os.Stat(h.path(a[1])); err == nil {
			out = append(out, a[0])
		}
	}
	return out
}

func (h *helper) checkChoice(c *secapi.Choice) error {
	switch {
	case c.Passwords != "allow" && c.Passwords != "refuse":
		return fault.Invalid("passwords", "Choose allow or refuse.")
	case c.Root != "refuse" && c.Root != "key" && c.Root != "allow":
		return fault.Invalid("root", "Choose refuse, only with a key, or allow.")
	case c.Methods != "compatible" && c.Methods != "modern":
		return fault.Invalid("methods", "Choose compatible or modern.")
	case len(c.Except) > 50 || len(c.RootFrom) > 50:
		return fault.Invalid("except", "These are too many exceptions.")
	}
	for _, n := range c.RootFrom {
		if !n.IsValid() || n.Bits() == 0 || n != n.Masked() || n.Addr().Is4In6() {
			return fault.Invalid("rootFrom", "Write a network like 203.0.113.0/24.")
		}
	}
	if len(c.Except) == 0 {
		c.Except = []string{}
		return nil
	}
	l, err := h.people()
	if err != nil {
		return err
	}
	for _, n := range c.Except {
		if !slices.ContainsFunc(l, func(a accounts.Account) bool { return a.Name == n && a.UID != 0 }) {
			return fault.Invalid("except", "One of these accounts cannot be an exception.").With("account", fmt.Sprintf("%.40q", n))
		}
	}
	return nil
}

// sshText is NOVA's file. Every value in it comes from a fixed list, from the
// accounts of this server or from networks that were read as such.
func sshText(c *secapi.Choice, s settings, listed bool) string {
	var b strings.Builder
	b.WriteString("# Written by NOVA. Change it in the Security app, not here.\n")
	if c != nil {
		j, _ := json.Marshal(c)
		b.WriteString(choiceMark + string(j) + "\n")
	}
	if listed {
		b.WriteString("RevokedKeys " + sshRefused + "\n")
	}
	if c == nil {
		return b.String()
	}
	if c.Passwords == "refuse" {
		b.WriteString("PasswordAuthentication no\nKbdInteractiveAuthentication no\n")
		if _, old := s["challengeresponseauthentication"]; old {
			b.WriteString("ChallengeResponseAuthentication no\n")
		}
	} else {
		b.WriteString("PasswordAuthentication yes\n")
	}
	b.WriteString("PermitRootLogin " + map[string]string{"refuse": "no", "key": "prohibit-password", "allow": "yes"}[c.Root] + "\n")
	if c.Methods == "modern" {
		for _, n := range modernNames {
			var l []string
			for m := range strings.SplitSeq(s.one(n[1]), ",") {
				if slices.Contains(modern[n[1]], m) {
					l = append(l, m)
				}
			}
			if len(l) > 0 {
				b.WriteString(n[0] + " " + strings.Join(l, ",") + "\n")
			}
		}
	}
	if c.Passwords == "refuse" && len(c.Except) > 0 {
		b.WriteString("Match User " + strings.Join(c.Except, ",") + "\n\tPasswordAuthentication yes\n")
	}
	if c.Root == "refuse" && len(c.RootFrom) > 0 {
		var l []string
		for _, n := range c.RootFrom {
			l = append(l, n.String())
		}
		b.WriteString("Match User root Address " + strings.Join(l, ",") + "\n\tPermitRootLogin prohibit-password\n")
	}
	b.WriteString("Match all\n")
	return b.String()
}

// candidate writes a copy of all settings with NOVA's new file, so that the
// SSH server can judge them before anything is changed. It returns the path
// of the copy and whether the main file needs a line for NOVA's.
func (h *helper) candidate(dir string, s *site, text string) (file string, needs bool, err error) {
	ownFile := filepath.Join(dir, "own.conf")
	if err := os.WriteFile(ownFile, []byte(text), 0o600); err != nil {
		return "", false, err
	}
	var b strings.Builder
	b.WriteString("Include " + ownFile + "\n")
	first := true
	needs = true
	for l := range strings.Lines(string(s.main)) {
		w := strings.Fields(strings.Replace(strings.TrimSpace(l), "=", " ", 1))
		if len(w) == 0 || w[0][0] == '#' {
			continue
		}
		if !strings.EqualFold(w[0], "include") {
			b.WriteString(strings.TrimRight(l, "\n") + "\n")
			first = false
			continue
		}
		for _, pattern := range w[1:] {
			pattern = strings.Trim(pattern, `"`)
			if !filepath.IsAbs(pattern) {
				pattern = "/etc/ssh/" + pattern
			}
			l, err := filepath.Glob(h.path(pattern))
			if err != nil {
				return "", false, fault.Spec("SEC-04-E2").WithDetail(pattern)
			}
			for _, p := range l {
				short := strings.TrimPrefix(p, strings.TrimSuffix(h.path("/"), "/"))
				if short == sshOwn {
					continue
				}
				if first && short < sshOwn && filepath.Dir(pattern) == sshFolder {
					first = false // a file before NOVA's would win
				}
				b.WriteString("Include " + p + "\n")
			}
			if ok, _ := filepath.Match(pattern, sshOwn); ok && first {
				needs = false
			}
			first = false
		}
	}
	file = filepath.Join(dir, "sshd_config")
	return file, needs, os.WriteFile(file, []byte(b.String()), 0o600)
}

// prepareSSH judges a choice. nil leaves the settings as they are and only
// connects the list of refused keys.
func (h *helper) prepareSSH(ctx context.Context, s *site, c *secapi.Choice, listed bool) (p secapi.SSHPlan, text string, needs bool, err error) {
	p = secapi.SSHPlan{Before: choiceOf(s.base), NoKey: []string{}, Silent: []string{}, Ways: []string{}, Overruled: []string{}}
	if s.own != nil {
		p.Before.Except, p.Before.RootFrom = s.own.Except, s.own.RootFrom
	}
	p.After = p.Before
	if c != nil {
		if err := h.checkChoice(c); err != nil {
			return p, "", false, err
		}
		if c.RootFrom == nil {
			c.RootFrom = []netip.Prefix{}
		}
		p.After = *c
		if m := s.base.one("authenticationmethods"); c.Passwords == "refuse" && m != "any" && (strings.Contains(m, "password") || strings.Contains(m, "keyboard-interactive")) {
			return p, "", false, fault.New(409, "SEC-SSH-STEPS", "This server asks for several proofs one after the other, and a password is one of them.", "Refusing passwords would close it for everybody. NOVA leaves this as it is.").With("methods", m)
		}
	}
	if v := s.base.one("revokedkeys"); listed && v != "none" && v != "" && v != sshRefused {
		return p, "", false, fault.New(409, "SEC-OTHER-LIST", "This SSH server already has a list of refused keys, which NOVA does not write.", "Add the key to that list.").With("file", v)
	}
	// The methods that the server offers by itself, not those of an earlier choice.
	offers := s.base
	dir, err := os.MkdirTemp("/run", "nova-ssh-")
	if err != nil {
		return p, "", false, err
	}
	defer os.RemoveAll(dir)
	if c != nil && s.own != nil && s.own.Methods == "modern" {
		file, _, err := h.candidate(dir, s, "")
		if err != nil {
			return p, "", false, err
		}
		if offers, err = h.effective(ctx, file, "", netip.Addr{}); err != nil {
			return p, "", false, err
		}
	}
	text = sshText(c, offers, listed)
	file, needs, err := h.candidate(dir, s, text)
	if err != nil {
		return p, text, needs, err
	}
	h.separation()
	if out, err := h.run(ctx, "", sshdProgram, "-t", "-f", file); err != nil {
		return p, text, needs, fault.Spec("SEC-04-E2").WithDetail(strings.ReplaceAll(said(out, err), dir, ""))
	}
	if c == nil {
		return p, text, needs, nil
	}
	for _, a := range s.people {
		e, err := h.effective(ctx, file, a.Name, netip.Addr{})
		if err != nil {
			return p, text, needs, err
		}
		if a.UID == 0 {
			if rootWord(e.one("permitrootlogin")) != c.Root && e.one("permitrootlogin") != "forced-commands-only" {
				p.Overruled = append(p.Overruled, a.Name)
			}
			continue
		}
		may := c.Passwords == "allow" || slices.Contains(c.Except, a.Name)
		if takesPassword(e) != may {
			p.Overruled = append(p.Overruled, a.Name)
		}
		if takesPassword(e) || s.live(a.Name) > 0 {
			continue
		}
		if slices.ContainsFunc(s.uses, func(u secapi.Use) bool { return u.Account == a.Name && u.Method != "publickey" }) {
			p.NoKey = append(p.NoKey, a.Name)
		} else if s.secrets[a.Name] {
			p.Silent = append(p.Silent, a.Name)
		}
	}
	p.Ways = s.ways(*c, "")
	p.RootUsed = c.Root == "refuse" && p.Before.Root != "refuse" && slices.ContainsFunc(s.uses, func(u secapi.Use) bool { return u.Account == "root" })
	return p, text, needs, nil
}

func (h *helper) sshPlan(c *ops.Call, in secapi.SSHSet) (secapi.SSHPlan, error) {
	s, err := h.site(c)
	if err != nil {
		return secapi.SSHPlan{}, err
	}
	p, _, _, err := h.prepareSSH(c, s, &in.Choice, s.listed)
	return p, err
}

func (h *helper) sshSet(c *ops.Call, in secapi.SSHSet) (out secapi.SSHWaiting, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, err := h.site(c)
	if err != nil {
		return out, err
	}
	return h.sshChange(c, s, &in.Choice, s.listed, in.Minutes)
}

// sshChange is the only way in which settings of the SSH server are written.
func (h *helper) sshChange(c *ops.Call, s *site, choice *secapi.Choice, listed bool, minutes int) (out secapi.SSHWaiting, err error) {
	if minutes < 1 || minutes > 10 {
		return out, fault.Invalid("minutes", "Choose a time from 1 to 10 minutes.")
	}
	p, text, needs, err := h.prepareSSH(c, s, choice, listed)
	if err != nil {
		return out, err
	}
	if choice != nil {
		if len(p.NoKey) > 0 {
			f := fault.Spec("SEC-04-E1").With("accounts", p.NoKey)
			f.Message = fmt.Sprintf("“%s” signs in with a password and has no key.", p.NoKey[0])
			f.Next = "Give it a key, or make an exception for it."
			return out, f
		}
		if len(p.Ways) == 0 {
			f := fault.New(409, "SEC-NO-PROVEN-WAY", "No account with full control is proven to get in afterwards.", "Sign in once by SSH with a key, as an account that may become root. Then try again.")
			return out, f.With("since", s.since)
		}
	}
	if listed {
		// The server refuses every key if it cannot read this file.
		if err := h.refusedFile(); err != nil {
			return out, err
		}
	}
	unit, running, err := h.sshUnit(c)
	if err != nil {
		return out, err
	}
	ownStep, err := h.keep.Keep(h.path(sshOwn))
	if err != nil {
		return out, err
	}
	mainStep, err := h.keep.Keep(h.path(sshMain))
	if err != nil {
		return out, err
	}
	steps := []safety.Step{ownStep}
	if needs {
		steps = append(steps, mainStep)
	}
	if unit != "" {
		steps = append(steps, safety.Again(unit))
	}
	x, err := h.keep.Begin(c, safety.Change{What: secapi.WhatSSH, Object: "ssh", Person: c.Claims.Person, After: time.Duration(minutes) * time.Minute, Steps: steps})
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c), 90*time.Second)
	defer cancel()
	carry := func() error {
		if err := os.MkdirAll(h.path(sshFolder), 0o755); err != nil { //nolint:gosec // as the system has it
			return err
		}
		if err := safety.Place(h.path(sshOwn), []byte(text), 0o600, -1, -1); err != nil {
			return err
		}
		if needs {
			b := append([]byte("# The next line was added by NOVA.\n"+includeLine+"\n"), s.main...)
			if err := safety.Place(h.path(sshMain), b, mainStep.Mode, mainStep.UID, mainStep.GID); err != nil {
				return err
			}
		}
		// Now the real files, as the server will read them.
		e, err := h.effective(ctx, "", "", netip.Addr{})
		if err != nil {
			return err
		}
		if listed && e.one("revokedkeys") != sshRefused || choice != nil && choiceOf(e).Passwords != choice.Passwords || choice != nil && choiceOf(e).Root != choice.Root {
			return fault.New(500, "SEC-SSH-NO-EFFECT", "The SSH server does not take over the new settings.", "The earlier settings are back.")
		}
		if !running || unit == "" {
			return nil // it reads them when the next connection arrives
		}
		if err := h.reload(ctx, unit); err != nil {
			return err
		}
		time.Sleep(h.settle)
		l, err := h.active(ctx, unit)
		if err == nil && len(l) == 0 {
			err = fault.New(500, "SEC-SSH-GONE", "The SSH server did not come back with the new settings.", "The earlier settings are back.")
		}
		return err
	}
	if err := carry(); err != nil {
		if _, back := h.keep.Return(ctx, x.ID, "", "failed"); back != nil {
			return out, fault.New(500, "SEC-RETURN-BROKEN", "The new settings failed, and the earlier ones could not be restored completely.", "Do not close your present connections. Open the provider's console.").WithDetail(errors.Join(err, back).Error())
		}
		return out, fault.From(err)
	}
	if x, err = h.keep.Took(x.ID); err != nil {
		return out, err
	}
	c.Log.Info("settings of the SSH server changed", "person", c.Claims.Person, "change", x.ID)
	return secapi.SSHWaiting{ID: x.ID, Until: x.Until, Plan: p}, nil
}

// sshUnit is the service that reads the settings. It may be one that only
// starts with a connection.
func (h *helper) sshUnit(ctx context.Context) (unit string, running bool, err error) {
	l, err := h.active(ctx, "ssh.service", "sshd.service", "ssh.socket", "sshd.socket")
	if err != nil {
		return "", false, err
	}
	switch {
	case slices.Contains(l, "ssh.service"):
		return "ssh.service", true, nil
	case slices.Contains(l, "sshd.service"):
		return "sshd.service", true, nil
	case slices.Contains(l, "ssh.socket"):
		return "ssh.service", false, nil
	case slices.Contains(l, "sshd.socket"):
		return "", false, nil // a new server for each connection
	}
	return "", false, fault.New(409, "SEC-SSH-OFF", "The SSH server does not run, so nobody could prove that the new settings work.", "Start it first.")
}
