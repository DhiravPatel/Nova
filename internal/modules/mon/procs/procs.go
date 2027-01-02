// Package procs reads the running programs from /proc and ends them. It is
// used by Core (which sees what everybody on the server may see), by the
// Session Worker for a person's own programs, and by the Privileged Helper.
package procs

import (
	"bytes"
	"math"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Program is one running program. ID and Start together never mean another
// one, even if the kernel gives the number again.
type Program struct {
	ID       int    `json:"id"`
	Start    uint64 `json:"start"` // in ticks since the start of the machine
	Parent   int    `json:"parent"`
	Name     string `json:"name"`
	Line     string `json:"line"` // start line without secrets
	UID      uint32 `json:"uid"`
	Account  string `json:"account"`
	File     string `json:"file,omitempty"` // the real file, if it may be seen
	FileGone bool   `json:"fileGone,omitempty"`
	// Connections that are open on the network; only known for own programs.
	Connections int     `json:"connections,omitempty"`
	State       string  `json:"state"` // running, sleeping, disk, stopped, ended, idle
	Threads     int     `json:"threads"`
	Nice        int     `json:"nice"`
	CPU         float64 `json:"cpu"` // percent of one core
	Memory      uint64  `json:"memory"`
	Read        float64 `json:"read"`  // bytes per second, -1 if not known
	Write       float64 `json:"write"` // bytes per second, -1 if not known
	Started     string  `json:"started"`
	Group       string  `json:"group"` // ID of the Unit
	Vital       bool    `json:"vital"`

	ticks uint64
}

type Key struct {
	ID    int    `json:"id"`
	Start uint64 `json:"start"`
}

func (p *Program) Key() Key { return Key{p.ID, p.Start} }

type stat struct {
	name    string
	state   byte
	parent  int
	ticks   uint64
	nice    int
	threads int
	start   uint64
	rss     uint64 // pages
	kernel  bool
}

// parseStat reads /proc/N/stat. The name stands in brackets and may itself
// contain brackets and spaces, so the last bracket counts.
func parseStat(b []byte) (s stat, ok bool) {
	i, j := bytes.IndexByte(b, '('), bytes.LastIndexByte(b, ')')
	if i < 0 || j < i {
		return s, false
	}
	s.name = string(b[i+1 : j])
	n := 3
	for w := range bytes.FieldsSeq(b[j+1:]) {
		num := func() uint64 { v, _ := strconv.ParseUint(string(w), 10, 64); return v }
		switch n {
		case 3:
			s.state = w[0]
		case 4:
			s.parent = int(num())
		case 9:
			s.kernel = num()&0x00200000 != 0 // PF_KTHREAD
		case 14, 15:
			s.ticks += num()
		case 19:
			v, _ := strconv.Atoi(string(w))
			s.nice = v
		case 20:
			s.threads = int(num())
		case 22:
			s.start = num()
		case 24:
			s.rss = num()
			return s, true
		}
		n++
	}
	return s, false
}

func stateName(b byte) string {
	switch b {
	case 'R':
		return "running"
	case 'D':
		return "disk"
	case 'T', 't':
		return "stopped"
	case 'Z', 'X', 'x':
		return "ended"
	case 'I':
		return "idle"
	}
	return "sleeping"
}

// Unit is what a program belongs to, taken from its control group. A program
// cannot change that by giving itself another name.
type Unit struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"` // service, personal, container, session, system, nova
	Name  string `json:"name"`
	UID   uint32 `json:"uid,omitempty"` // of a session or personal service
	Extra string `json:"-"`
}

var containerID = regexp.MustCompile(`(?:^|[-/])([0-9a-f]{64})(?:\.scope)?(?:$|/)`)

// UnitOf explains a path such as /system.slice/nginx.service.
func UnitOf(group string) Unit {
	if m := containerID.FindStringSubmatch(group); m != nil {
		return Unit{ID: "container:" + m[1], Kind: "container", Name: m[1][:12], Extra: m[1]}
	}
	var uid uint32
	personal := false
	last := ""
	for p := range strings.SplitSeq(strings.Trim(group, "/"), "/") {
		if v, ok := strings.CutPrefix(p, "user-"); ok {
			n, _ := strconv.ParseUint(strings.TrimSuffix(v, ".slice"), 10, 32)
			uid = uint32(n)
		}
		if strings.HasPrefix(p, "user@") && strings.HasSuffix(p, ".service") {
			personal, last = true, p
			continue
		}
		if strings.HasSuffix(p, ".service") || strings.HasSuffix(p, ".scope") {
			last = p
			if !personal {
				break // inner groups of a service belong to it
			}
			if strings.HasSuffix(p, ".service") {
				break
			}
		}
	}
	name := unescape(last)
	switch {
	case last == "" || last == "init.scope" && !personal:
		return Unit{ID: "system", Kind: "system", Name: "system"}
	case strings.HasPrefix(name, "nova") && !personal && strings.HasSuffix(name, ".service"):
		u := Unit{ID: "nova", Kind: "nova", Name: "NOVA"}
		if strings.HasPrefix(name, "nova-worker@") {
			u.Extra = workerUnit
		}
		return u
	case personal && (strings.HasPrefix(last, "user@") || last == "init.scope"):
		return Session(uid)
	case personal && strings.HasSuffix(last, ".service"):
		return Unit{ID: "personal:" + strconv.Itoa(int(uid)) + ":" + name, Kind: "personal", Name: name, UID: uid}
	case uid != 0 || strings.HasPrefix(last, "session-"):
		return Session(uid)
	}
	return Unit{ID: "service:" + name, Kind: "service", Name: name}
}

func unescape(s string) string {
	if !strings.Contains(s, `\x`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if i+3 < len(s) && s[i] == '\\' && s[i+1] == 'x' {
			if n, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// vitalUnits are services without which the machine stands still or nobody
// reaches it any more.
var vitalUnits = map[string]bool{
	"dbus.service": true, "dbus-broker.service": true, "systemd-journald.service": true, "systemd-logind.service": true, "systemd-udevd.service": true,
	"systemd-networkd.service": true, "systemd-resolved.service": true, "NetworkManager.service": true, "networking.service": true,
	"ssh.service": true, "sshd.service": true, "polkit.service": true, "systemd-oomd.service": true, "dhcpcd.service": true, "wpa_supplicant.service": true,
}

// workerUnit marks the service of an account in which its terminals run, too.
const workerUnit = "worker"

// InWorker tells whether this is the service of an account in which also the
// programs live that the person has started in a terminal of NOVA.
func (u Unit) InWorker() bool { return u.Kind == "nova" && u.Extra == workerUnit }

// Session is the unit of what an account has started by itself.
func Session(uid uint32) Unit {
	return Unit{ID: "session:" + strconv.Itoa(int(uid)), Kind: "session", UID: uid}
}

// Vital tells whether ending the program would harm the server. The answer
// follows from the kernel and the control group and not from the name. Only
// among the programs of one account does the name tell NOVA's two from what the
// person has started in a terminal: a false name there protects nothing but
// that program of theirs.
func Vital(id int, kernel bool, name string, u Unit) bool {
	if u.InWorker() && name != "nova" && name != "nova-keeper" {
		return false
	}
	return id <= 2 || kernel || u.Kind == "system" || u.Kind == "nova" || u.Kind == "service" && vitalUnits[u.Name]
}

const hidden = "•••"

var (
	secretFlag = regexp.MustCompile(`(?i)^(--?[a-z0-9_.-]*(?:pass(?:word|wd|phrase)?|secret|token|api-?key|access-?key|private-?key|credential|auth)[a-z0-9_.-]*)(?:([=:])(.*))?$`)
	secretVar  = regexp.MustCompile(`(?i)^([a-z0-9_.-]*(?:pass(?:word|wd|phrase)?|secret|token|api_?key|access_?key|private_?key|credential)[a-z0-9_.-]*)([=:])(.+)$`)
	secretURL  = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@]*):[^\s/@]+@`)
	secretForm = regexp.MustCompile(`(?i)(AKIA|ASIA)[0-9A-Z]{16}|gh[pousr]_[0-9A-Za-z]{20,}|github_pat_\w{20,}|glpat-[\w-]{16,}|xox[abprs]-[\w-]{10,}|sk-[\w-]{20,}|eyJ[\w-]{8,}\.[\w-]{8,}\.[\w-]*|(bearer|basic)\s+[\w.~+/=-]{8,}`)
	secretInQ  = regexp.MustCompile(`(?i)([?&;](?:[a-z0-9_.-]*(?:pass|secret|token|key|sig|auth)[a-z0-9_.-]*)=)[^&;\s'"]+`)
	secretIn   = regexp.MustCompile(`(?i)((?:pass(?:word|wd|phrase)?|secret|token|api[_-]?key)["']?\s*[=:]\s*["']?)[^\s"'&;,]+`)
)

// Line joins the arguments and covers everything that looks like a secret.
func Line(raw []byte) string {
	const most = 2000
	raw = bytes.TrimRight(raw, "\x00")
	if len(raw) == 0 {
		return ""
	}
	args := strings.Split(string(raw), "\x00")
	next := false
	for i, a := range args {
		switch {
		case next && !strings.HasPrefix(a, "-"):
			args[i], next = hidden, false
			continue
		case i > 0 && len(a) > 2 && strings.HasPrefix(a, "-p") && !strings.HasPrefix(a, "--") && strings.Contains(path.Base(args[0]), "mysql"),
			i > 0 && len(a) > 2 && strings.HasPrefix(a, "-p") && !strings.HasPrefix(a, "--") && strings.Contains(path.Base(args[0]), "mariadb"):
			args[i] = "-p" + hidden
			continue
		}
		next = false
		if m := secretFlag.FindStringSubmatch(a); m != nil && i > 0 {
			if m[2] == "" {
				next = true
			} else {
				args[i] = m[1] + m[2] + hidden
			}
			continue
		}
		if m := secretVar.FindStringSubmatch(a); m != nil && !strings.ContainsAny(m[1], "/ ") {
			args[i] = m[1] + m[2] + hidden
			continue
		}
		a = secretURL.ReplaceAllString(a, "$1:"+hidden+"@")
		a = secretInQ.ReplaceAllString(a, "${1}"+hidden)
		a = secretIn.ReplaceAllString(a, "${1}"+hidden)
		args[i] = secretForm.ReplaceAllString(a, hidden)
	}
	s := strings.ToValidUTF8(strings.Join(args, " "), "?")
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if r := []rune(s); len(r) > most {
		s = string(r[:most]) + "…"
	}
	return s
}

// Tree returns a program and everything that it started, parents first.
func Tree(all []Program, id int) []Program {
	kids := map[int][]int{}
	at := map[int]int{}
	for i, p := range all {
		kids[p.Parent] = append(kids[p.Parent], i)
		at[p.ID] = i
	}
	root, ok := at[id]
	if !ok {
		return nil
	}
	out := []Program{all[root]}
	seen := map[int]bool{id: true}
	for i := 0; i < len(out); i++ {
		for _, k := range kids[out[i].ID] {
			if !seen[all[k].ID] {
				seen[all[k].ID] = true
				out = append(out, all[k])
			}
		}
	}
	return out
}

func round(v float64, digits int) float64 {
	p := math.Pow10(digits)
	return math.Round(v*p) / p
}

// Ways of acting on a program.
const (
	Ask      = "ask"      // please end
	Force    = "force"    // end at once, unsaved work is lost
	Pause    = "pause"    // stands still until Continue
	Continue = "continue" //
	Lower    = "lower"    // waits for others
	Normal   = "normal"   // usual priority
)

// Act names one program and what to do with it.
type Act struct {
	Key
	UID      uint32 `json:"uid"` // expected owner
	How      string `json:"how"`
	Children bool   `json:"children"`
}

// Result says what really happened.
type Result struct {
	State string `json:"state"` // ended, asked, waiting-for-disk, paused, running, lowered, normal, gone
	Count int    `json:"count"` // programs that were reached
	Left  int    `json:"left"`  // still there after the wait
}

// Visible is the program without its inner counters, so that two looks can be
// compared.
func (p Program) Visible() Program { p.ticks = 0; return p }
