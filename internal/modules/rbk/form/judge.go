package form

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Risks, from harmless to grave. They are words of the risk classes.
var Risks = []string{"View", "Change", "Disrupt", "Destroy", "Critical"}

type rule struct {
	risk, why string
	match     *regexp.Regexp
}

func re(s string) *regexp.Regexp { return regexp.MustCompile(`(?i)(?:^|[\s;|&(])` + s) }

// rules are read from the gravest on. why is a key of the texts of the
// interface.
var rules = []rule{
	{"Critical", "power", re(`(?:reboot|shutdown|poweroff|halt)\b|\bsystemctl\s+(?:reboot|poweroff|halt|isolate|rescue|emergency)\b`)},
	{"Critical", "way-in", re(`(?:iptables|ip6tables|nft|ufw|firewall-cmd|visudo|passwd|chpasswd|usermod|userdel|deluser|netplan|ifdown|ip\s+(?:link|addr|route)\s+(?:set|del|flush|add|replace))\b|/etc/(?:ssh/|sudoers|shadow|passwd|pam\.d|fstab)`)},
	{"Critical", "foreign", re(`(?:curl|wget)\b[^;]*\|\s*(?:sudo\s+)?(?:ba|z|da)?sh\b`)},
	{"Critical", "whole-tree", re(`(?:rm|chmod|chown)\b.*\s(?:/|/\*|/etc|/usr|/var|/home|/boot|~)(?:\s|$)`)},
	{"Destroy", "disk", re(`(?:dd|mkfs(?:\.\w+)?|wipefs|shred|fdisk|sfdisk|parted|sgdisk|lvremove|vgremove|pvremove|blkdiscard)\b`)},
	{"Destroy", "delete", re(`(?:rm|rmdir|unlink|truncate)\b|\s-delete\b|\bgit\s+(?:clean|reset\s+--hard|push\s+.*(?:--force|-f\b))|\b(?:docker|podman)\s+(?:\w+\s+)?(?:prune|rm|rmi)\b|\b(?:docker|podman)\s+compose\s+.*down\s+.*-v|\bkubectl\s+delete\b|\brsync\b.*--delete|\b(?:apt|apt-get|dnf|yum)\s+.*(?:purge|remove|autoremove)\b`)},
	{"Destroy", "database", re(`(?:dropdb|dropuser)\b|\b(?:drop\s+(?:table|database|schema|index|user)|truncate\s+table|delete\s+from)\b|\bredis-cli\b.*\bflush(?:all|db)\b`)},
	{"Disrupt", "interrupts", re(`(?:kill|killall|pkill|skill)\b|\b(?:systemctl|service)\b.*\b(?:stop|restart|kill|disable|mask|try-restart)\b|\b(?:docker|podman)\s+(?:\w+\s+)?(?:stop|restart|kill|down|pause)\b|\bcrontab\s+-r`)},
	{"Change", "root", re(`(?:sudo|doas|su)\b`)},
}

// calm programs only read. Anything else may change something.
var calm = set("ls cat head tail less more grep egrep fgrep rg wc sort uniq cut tr df du free uptime ps top htop pgrep who w id whoami uname hostname date cal env printenv echo which whereis type file stat readlink realpath pwd tree diff cmp md5sum sha256sum journalctl dmesg ss netstat lsof dig host nslookup ping traceroute lsblk blkid findmnt lscpu lsusb lspci getent man history jq true false column nl od xxd strings last lastlog")

var calmWith = regexp.MustCompile(`^(?:git (?:status|log|diff|show|branch|remote -v)|(?:docker|podman) (?:ps|logs|images|inspect|stats|top|port|version|info)|systemctl (?:status|list-units|list-timers|is-active|is-enabled|cat|show)|kubectl (?:get|describe|logs|top)|ip (?:a|addr|route|link)|apt (?:list|show|search)|npm (?:ls|outdated|view)|find )`)

// Judgement is the risk of a command as far as its text tells it.
type Judgement struct {
	Risk string   `json:"risk"`
	Why  []string `json:"why"`
}

// Judge looks for what is known to be dangerous. It is a help and no wall: a
// person can always raise the risk, never lower it.
func Judge(command string) Judgement {
	out := Judgement{"", []string{}}
	flat := harm.ReplaceAllString(Places.ReplaceAllString(command, "x"), " ")
	for _, r := range rules {
		if r.match.MatchString(flat) {
			if out.Risk == "" {
				out.Risk = r.risk
			}
			out.Why = append(out.Why, r.why)
		}
	}
	if out.Risk != "" {
		return out
	}
	out.Risk = "View"
	for _, part := range split.Split(flat, -1) {
		part = strings.TrimSpace(part)
		f := strings.Fields(part)
		if len(f) == 0 {
			continue
		}
		if !calm[path.Base(f[0])] && !calmWith.MatchString(part+" ") || writes.MatchString(flat) || strings.Contains(part, " -exec") {
			return Judgement{"Change", []string{"changes"}}
		}
	}
	return out
}

var (
	split  = regexp.MustCompile(`&&|\|\||[;|&]|\$\(|[()]`)
	writes = regexp.MustCompile(`>\s*[^&\s>]`)
	// harm is taken out first: these redirections change nothing.
	harm = regexp.MustCompile(`[0-9]*>+\s*(?:/dev/null|&[0-9])`)
)

// Graver tells whether a is at least as grave as b.
func Graver(a, b string) bool { return slices.Index(Risks, a) >= slices.Index(Risks, b) }

// ---- secrets ---------------------------------------------------------------

const secretWord = `(?:passw(?:or)?d|passphrase|passwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|pwd)` //nolint:gosec // words that name a secret, none itself

// Each has the value as its only group.
var secretsIn = []*regexp.Regexp{
	regexp.MustCompile(`(?i)://[^\s/@:'"]*:([^\s/@'"{]+)@`),
	regexp.MustCompile(`(?i)authorization:\s*(?:bearer|basic|token)\s+([^\s'"{]+)`),
	regexp.MustCompile(`(?i)(?:^|\s)--?[\w-]*` + secretWord + `[\w-]*(?:=|\s+)("[^"]*"|'[^']*'|[^\s'"{$-][^\s'";|&]*)`),
	regexp.MustCompile(`(?i)[\w.-]*` + secretWord + `[\w.-]*=("[^"$]*"|'[^']*'|[^\s'"{$][^\s'";|&]*)`),
	regexp.MustCompile(`(?i)(?:^|[\s;|&(])(?:mysql|mysqldump|mysqladmin|mariadb|mariadb-dump)\b[^;|&]*\s-p([^\s'"{$;|&]+)`),
	regexp.MustCompile(`(?i)(?:^|[\s;|&(])(?:curl|wget|http|https)\b[^;|&]*\s(?:-u|--user|--proxy-user|-a|--auth)[= ]?[^\s:'"]+:([^\s'"{$;|&]+)`),
	regexp.MustCompile(`(?i)(?:^|[\s;|&(])(?:redis-cli|sshpass|docker\s+login|podman\s+login|mongosh?)\b[^;|&]*\s(?:-a|-p)\s*("[^"$]*"|'[^']*'|[^\s'"{$;|&-][^\s'";|&]*)`),
	regexp.MustCompile(`\b((?:ghp|gho|ghs|github_pat|glpat|xox[abps]|sk|pk_live|sk_live|AKIA)[-_A-Za-z0-9]{12,})\b`),
}

// Found is a secret that stood in a command.
type Found struct {
	Name  string
	Value string
}

// TakeOut replaces the secrets in a command by blanks of the kind secret.
func TakeOut(command string, list []Blank) (string, []Blank, []Found) {
	var found []Found
	for _, r := range secretsIn {
		for range 10 {
			m := r.FindStringSubmatchIndex(command)
			if m == nil {
				break
			}
			a, b := m[2], m[3]
			v := command[a:b]
			name := "secret"
			for n := 2; slices.ContainsFunc(list, func(x Blank) bool { return x.Name == name }); n++ {
				name = "secret" + strconv.Itoa(n)
			}
			list = append(list, Blank{Name: name, Kind: Secret})
			hole := "{{" + name + "}}"
			if len(v) > 1 && (v[0] == '"' || v[0] == '\'') {
				v = v[1 : len(v)-1]
			} else if q := openQuote(command[:a]); q != 0 {
				// It stood in the middle of a quoted text. That is closed
				// before and, if something follows, opened again behind.
				hole = string(q) + hole
				if command[b] == q {
					b++
				} else {
					hole += string(q)
				}
			}
			found = append(found, Found{name, v})
			command = command[:a] + hole + command[b:]
		}
	}
	return command, list, found
}

var header = regexp.MustCompile(`(?i)authorization:\s*(?:bearer|basic|token)?\s*["']?\{\{\w+`)

// around is a word with a blank, and the option before it.
var around = regexp.MustCompile(`(?:--?[\w-]+\s+)?\S*\{\{\w+\}\}\S*`)

// Left tells whether what stands beside the blanks still looks like a secret.
func Left(command string, secret func(string) bool) bool {
	return secret(around.ReplaceAllString(header.ReplaceAllString(command, ""), "x"))
}

func openQuote(s string) byte {
	var q byte
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && q != '\'':
			i++
		case q != 0 && s[i] == q:
			q = 0
		case q == 0 && (s[i] == '"' || s[i] == '\''):
			q = s[i]
		}
	}
	return q
}

// ---- suggestions -----------------------------------------------------------

var (
	isPath    = regexp.MustCompile(`^(?:/|\./|\.\./)[\w./@+:-]+$`)
	isNumber  = regexp.MustCompile(`^[0-9]{2,}$`)
	container = regexp.MustCompile(`^(?:docker|podman) (?:logs|exec|restart|stop|start|inspect|top|stats|port)$`)
	service   = regexp.MustCompile(`^(?:systemctl) (?:status|restart|stop|start|reload|enable|disable|show|cat)$`)
)

// tokens splits at blanks and keeps quoted parts together.
func tokens(s string) []string {
	var out []string
	cur, q := "", byte(0)
	for i := 0; i < len(s); i++ {
		switch b := s[i]; {
		case q == 0 && (b == ' ' || b == '\t'):
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		case q == 0 && (b == '"' || b == '\''):
			q = b
		case q == b:
			q = 0
		}
		cur += s[i : i+1]
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// Suggest proposes blanks: what differs between similar commands of the past,
// and what usually changes. The proposal is always a command that Check
// accepts.
func Suggest(command string, past []string) (string, []Blank) {
	t := tokens(command)
	differs := map[int]bool{}
	for _, p := range past {
		o := tokens(p)
		if p == command || len(o) != len(t) || o[0] != t[0] {
			continue
		}
		var at []int
		for i := range t {
			if o[i] != t[i] {
				at = append(at, i)
			}
		}
		if len(at) <= 2 && len(at)*3 <= len(t)+2 {
			for _, i := range at {
				differs[i] = true
			}
		}
	}
	list := []Blank{}
	plainWords := func(i int) string { // the two words before, without options and sudo
		var w []string
		for j := i - 1; j >= 0 && len(w) < 2; j-- {
			if t[j][0] != '-' && t[j] != "sudo" && !strings.Contains(t[j], "{{number") {
				w = append([]string{path.Base(t[j])}, w...)
			}
		}
		return strings.Join(w, " ")
	}
	for i := 1; i < len(t); i++ {
		w := t[i]
		prefix := ""
		if k := strings.Index(w, "="); k > 0 && w[0] == '-' {
			prefix, w = w[:k+1], w[k+1:]
		}
		if w == "" || Places.MatchString(w) || strings.ContainsAny(w, "\"'`$|;&<>(){}*?[]\\") {
			continue
		}
		b := Blank{Default: w}
		switch before := plainWords(i); {
		case w[0] == '-':
			continue
		case isNumber.MatchString(w) && t[i-1][0] == '-':
			b.Name, b.Kind = "number", Number
		case container.MatchString(before):
			b.Name, b.Kind = "container", Container
		case service.MatchString(before):
			b.Name, b.Kind = "service", Service
		case isPath.MatchString(w) && (differs[i] || strings.Count(w, "/") > 1):
			b.Name, b.Kind = "file", File
			if strings.HasSuffix(w, "/") || !strings.Contains(path.Base(w), ".") {
				b.Name, b.Kind = "folder", Folder
			}
		case isNumber.MatchString(w) && (differs[i] || prefix != ""):
			b.Name, b.Kind = "number", Number
		case differs[i]:
			b.Name, b.Kind = "text", Text
		default:
			continue
		}
		base := b.Name
		for n := 2; slices.ContainsFunc(list, func(x Blank) bool { return x.Name == b.Name }) || strings.Contains(command, "{{"+b.Name+"}}"); n++ {
			b.Name = base + strconv.Itoa(n)
		}
		was := t[i]
		t[i] = prefix + "{{" + b.Name + "}}"
		if Check(strings.Join(t, " "), append(slices.Clone(list), b)) != nil {
			t[i] = was
			continue
		}
		list = append(list, b)
	}
	return strings.Join(t, " "), list
}

// Name proposes a name: the first words that are no options.
func Name(command string) string {
	var out []string
	for _, w := range tokens(Places.ReplaceAllString(command, "")) {
		if w == "sudo" || strings.ContainsAny(w[:1], "-/'\"$|;&<>(=.{") || strings.ContainsAny(w, "=") {
			if len(out) > 1 {
				break
			}
			continue
		}
		if out = append(out, w); len(out) == 4 {
			break
		}
	}
	return strings.Join(out, " ")
}

// Shape is a command without what changes, to find similar ones.
func Shape(command string) string {
	var out []string
	for _, w := range tokens(Places.ReplaceAllString(command, "x")) {
		if w == "sudo" || isNumber.MatchString(w) || strings.ContainsAny(w, "/'\"$") || w == "x" {
			continue
		}
		if i := strings.Index(w, "="); i > 0 {
			w = w[:i]
		}
		out = append(out, w)
	}
	return strings.Join(out, " ")
}

// Similar tells whether two shapes share most of their words.
func Similar(a, b string) bool {
	x, y := strings.Fields(a), strings.Fields(b)
	if len(x) == 0 || len(y) == 0 || x[0] != y[0] {
		return false
	}
	n := 0
	for _, w := range x {
		if slices.Contains(y, w) {
			n++
		}
	}
	return 4*n >= 3*max(len(x), len(y))
}
