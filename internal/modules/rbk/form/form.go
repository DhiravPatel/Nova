// Package form fills the blanks of a snippet so that a value is always one
// piece of text for the shell and can never become a command (RBK-R2).
//
// Two things make that true. A value is written in a form that sh, bash, zsh
// and fish all read as the same text. And a blank may only stand where a text
// is read once as a text: not inside quotes, not as the name of a program, not
// where a program reads it a second time as a command. The places are checked
// when a snippet is saved and again when it is filled in.
package form

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
)

// Kinds of blanks.
const (
	Text      = "text"
	Number    = "number"
	Choice    = "choice"
	File      = "file"
	Folder    = "folder"
	Project   = "project"
	Container = "container"
	Service   = "service"
	Secret    = "secret"
)

var Kinds = []string{Text, Number, Choice, File, Folder, Project, Container, Service, Secret}

const (
	most     = 4000 // of a command and of a value
	blanks   = 30
	optional = 50 // choices of one blank
)

// Blank is a place that is filled in later.
type Blank struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Label   string   `json:"label,omitempty"`
	Default string   `json:"default,omitempty"`
	Options []string `json:"options,omitempty"`
}

var (
	place    = regexp.MustCompile(`^\{\{([a-z][a-z0-9_]{0,29})\}\}`)
	Places   = regexp.MustCompile(`\{\{([a-z][a-z0-9_]{0,29})\}\}`)
	nameRule = regexp.MustCompile(`^[a-z][a-z0-9_]{0,29}$`)
	number   = regexp.MustCompile(`^-?[0-9]{1,18}(\.[0-9]{1,9})?$`)
	contRule = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	servRule = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9:_.@-]{0,254}$`)
	plain    = regexp.MustCompile(`^[A-Za-z0-9_./-][A-Za-z0-9_./:@%+,-]*$`)
	amount   = regexp.MustCompile(`^[0-9.]+[smhd]?$`)
	assign   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)
)

// spot is one blank in a command and what its surroundings allow.
type spot struct {
	name       string
	start, end int
	// begins: the value is the begin of a word, so a dash would make it an
	// option.
	begins bool
	// exact: a program reads the text once more as a command, so only kinds
	// without any special character fit.
	exact bool
	// files: besides them only names of files fit.
	files  bool
	target bool // of a redirection
	single bool // touches a single quote
	key    bool // the place for a password in an option
}

type word struct {
	text  string
	spots []int
}

// command collects the words of one simple command.
type command struct {
	words  []word
	cur    *word
	target bool // the next word is the target of a redirection
}

type frame struct {
	kind byte // 'c' command, '"', '`', '{' of ${, '(' of $((
	cmd  command
	deep int
}

func bad(msg string) error { return fault.Invalid("command", msg) }

var (
	keywords = set("if then else elif do while until ! { } time case in for select function coproc")
	// wrappers start another program that they are told.
	wrappers = set("sudo doas env nohup nice ionice timeout exec command builtin stdbuf setsid chroot flock unshare nsenter runuser busybox systemd-run chrt taskset strace script unbuffer caffeinate noglob nocorrect")
	// placed are those with a place of their own before the program.
	placed = set("flock chroot taskset chrt")
	flags  = set("-- -n -E -H -i -k -S -b -s -v -f")
	// carriers can contain the call of another program among their words.
	carriers = set("docker podman kubectl find lxc machinectl nerdctl docker-compose")
	// twice read an argument as a command or an expression.
	twice = set("eval sh bash zsh dash ksh ash fish csh tcsh rbash ssh mosh su watch trap let xargs parallel perl ruby python python2 python3 node deno bun php lua tclsh expect osascript make gmake [[ declare typeset local export readonly unset read mapfile readarray alias abbr bind complete compgen source . at batch crontab gdb vim vi nvim emacs ex ed screen tmux script [ test printf print exit return shift break continue integer float math m4 gnuplot Rscript")
	// half read one argument as a program and the others as files.
	half = set("sed gsed awk gawk mawk nawk bc dc jq mysql mariadb psql sqlite3")
	// asksKey take a password right behind an option.
	asksKey = set("mysql mariadb")
	// copiers hand what stands behind a colon to a shell of another machine.
	copiers = set("scp rsync sftp")
)

func set(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// scan reads a command as a shell would and finds its blanks.
func scan(s string) ([]spot, error) {
	if s == "" || len(s) > most {
		return nil, bad("Write one command of up to 4,000 characters.")
	}
	if !Visible(s) {
		return nil, bad("Write one line without hidden characters. Join several commands with && or ;.")
	}
	var spots []spot
	stack := []*frame{{kind: 'c'}}
	top := func() *frame { return stack[len(stack)-1] }
	push := func(k byte) { stack = append(stack, &frame{kind: k}) }
	add := func(text string) { // to the word that is being read
		for i := len(stack) - 1; i >= 0; i-- {
			if f := stack[i]; f.kind == 'c' {
				if f.cmd.cur == nil {
					f.cmd.cur = &word{}
				}
				f.cmd.cur.text += text
				return
			}
		}
	}
	endWord := func(c *command) {
		if c.cur == nil {
			return
		}
		if c.target {
			for _, i := range c.cur.spots {
				spots[i].target = true
			}
			c.target = false
		} else {
			c.words = append(c.words, *c.cur)
		}
		c.cur = nil
	}
	var fail error
	endCommand := func(c *command) {
		endWord(c)
		if err := judge(c.words, spots); err != nil && fail == nil {
			fail = err
		}
		*c = command{}
	}
	pop := func() {
		f := top()
		if f.kind == 'c' {
			endCommand(&f.cmd)
		}
		stack = stack[:len(stack)-1]
	}
	comment := false
	for i := 0; i < len(s) && fail == nil; {
		f, rest := top(), s[i:]
		if m := place.FindStringSubmatch(rest); m != nil {
			for _, o := range stack {
				switch o.kind {
				case '"':
					if top() == o {
						return nil, bad("Take the quotes around {{" + m[1] + "}} away. NOVA puts the right ones.")
					}
				case '`':
					return nil, bad("A blank cannot stand between ` and `. Use $( ) instead.")
				case '{', '(':
					return nil, bad("A blank cannot stand inside ${ } or (( )).")
				}
			}
			if comment {
				return nil, bad("A blank cannot stand in a comment.")
			}
			end := i + len(m[0])
			if i > 0 && strings.ContainsRune(`$\`, rune(s[i-1])) {
				return nil, bad("{{" + m[1] + "}} cannot stand behind " + string(s[i-1]) + ".")
			}
			if strings.HasPrefix(s[end:], "(") || place.MatchString(s[end:]) || strings.HasPrefix(s[end:], "{") {
				return nil, bad("Put something between {{" + m[1] + "}} and what follows.")
			}
			c := &f.cmd
			p := spot{name: m[1], start: i, end: end, begins: c.cur == nil,
				single: i > 0 && s[i-1] == '\'' || strings.HasPrefix(s[end:], "'")}
			spots = append(spots, p)
			if len(spots) > 4*blanks {
				return nil, bad("These are too many blanks.")
			}
			add(m[0])
			c.cur.spots = append(c.cur.spots, len(spots)-1)
			i = end
			continue
		}
		if comment {
			i++
			continue
		}
		b := s[i]
		// Everywhere but between single quotes, which are read in one go.
		if b == '\\' {
			if i+1 >= len(s) {
				return nil, bad("The command ends with \\.")
			}
			if place.MatchString(s[i+1:]) {
				i++
				continue // refused above
			}
			_, n := utf8.DecodeRuneInString(s[i+1:])
			add(s[i+1 : i+1+n])
			i += 1 + n
			continue
		}
		if b == '`' {
			if f.kind == '`' {
				pop()
			} else {
				push('`')
				add("`")
			}
			i++
			continue
		}
		if b == '$' && f.kind != '`' {
			switch {
			case strings.HasPrefix(rest, "$(("):
				add("$((")
				push('(')
				i += 3
				continue
			case strings.HasPrefix(rest, "$("):
				add("$(")
				push('c')
				i += 2
				continue
			case strings.HasPrefix(rest, "${"):
				if place.MatchString(rest[1:]) {
					i++
					continue // refused above
				}
				add("${")
				push('{')
				i += 2
				continue
			case strings.HasPrefix(rest, "$'") && f.kind == 'c':
				j := i + 2
				for j < len(s) && s[j] != '\'' {
					if s[j] == '\\' {
						j++
					}
					j++
				}
				if j >= len(s) {
					return nil, bad("A quote is not closed.")
				}
				if Places.MatchString(s[i:j]) {
					return nil, bad("Take the quotes around the blank away. NOVA puts the right ones.")
				}
				add(s[i+2 : j])
				i = j + 1
				continue
			}
		}
		switch f.kind {
		case '`':
			i++
			continue
		case '"':
			if b == '"' {
				pop()
			} else {
				add(string(b))
			}
			i++
			continue
		case '{':
			switch b {
			case '{':
				f.deep++
			case '}':
				if f.deep--; f.deep < 0 {
					pop()
				}
			case '\'':
				j := strings.IndexByte(s[i+1:], '\'')
				if j < 0 {
					return nil, bad("A quote is not closed.")
				}
				if Places.MatchString(s[i+1 : i+1+j]) {
					return nil, bad("A blank cannot stand inside ${ }.")
				}
				i += j + 1
			}
			i++
			continue
		case '(':
			switch b {
			case '(':
				f.deep++
			case ')':
				if f.deep > 0 {
					f.deep--
				} else if strings.HasPrefix(rest, "))") {
					pop()
					i++
				} else {
					return nil, bad("The brackets do not fit together.")
				}
			}
			i++
			continue
		}
		c := &f.cmd
		switch b {
		case ' ', '\t':
			endWord(c)
		case '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, bad("A quote is not closed.")
			}
			if in := s[i+1 : i+1+j]; Places.MatchString(in) {
				return nil, bad("Take the quotes around the blank away. NOVA puts the right ones.")
			} else {
				add(in)
			}
			i += j + 1
		case '"':
			add("")
			push('"')
		case '#':
			if c.cur == nil {
				comment = true
			} else {
				add("#")
			}
		case ';', '|', '&':
			endCommand(c)
		case '(':
			if c.cur == nil && len(c.words) == 0 && strings.HasPrefix(rest, "((") {
				push('(')
				i++
			} else {
				endCommand(c)
				push('c')
			}
		case ')':
			if len(stack) == 1 {
				return nil, bad("The brackets do not fit together.")
			}
			pop()
		case '<', '>':
			if c.cur != nil && strings.Trim(c.cur.text, "0123456789") == "" {
				c.cur = nil
			}
			endWord(c)
			switch {
			case strings.HasPrefix(rest, "<<<"):
				i += 2
			case strings.HasPrefix(rest, "<<"):
				return nil, bad("A snippet is one line. Text with << does not fit.")
			case strings.HasPrefix(rest, "<("), strings.HasPrefix(rest, ">("):
				add(rest[:2])
				push('c')
				i += 2
				continue
			case strings.HasPrefix(rest, ">>"), strings.HasPrefix(rest, ">|"), strings.HasPrefix(rest, "<>"):
				i++
			}
			if i+1 < len(s) && s[i+1] == '&' {
				i++
			}
			c.target = true
		default:
			_, n := utf8.DecodeRuneInString(rest)
			add(rest[:n])
			i += n
			continue
		}
		i++
	}
	if fail != nil {
		return nil, fail
	}
	if len(stack) != 1 {
		return nil, bad("A quote or bracket is not closed.")
	}
	endCommand(&stack[0].cmd)
	return spots, fail
}

// judge decides what the blanks of one simple command may hold.
func judge(words []word, spots []spot) error {
	n := 0
	for n < len(words) && (assign.MatchString(words[n].text) || keywords[words[n].text]) {
		n++
	}
	words = words[n:]
	if len(words) == 0 {
		return nil
	}
	first := path.Base(words[0].text)
	noName := func(w word) error {
		return bad("{{" + spots[w.spots[0]].name + "}} stands where the name of a program is expected. Write the program itself there.")
	}
	if len(words[0].spots) > 0 {
		return noName(words[0])
	}
	exact, files := twice[first], half[first] || copiers[first]
	if wrappers[first] {
		// How many words have to come before a blank can be an argument. What
		// stands behind an option may belong to it, as in sudo -u name.
		need, before := 1, words[0].text
		if placed[first] {
			need = 2
		}
		for _, w := range words[1:] {
			if len(w.spots) > 0 && need > 0 {
				return noName(w)
			}
			switch {
			case w.text == "" || w.text[0] == '-' || assign.MatchString(w.text) || amount.MatchString(w.text):
			case before != "" && before[0] == '-' && !flags[before]:
			case placed[path.Base(w.text)]:
				need = 2
			case wrappers[path.Base(w.text)]:
				need = 1
			default:
				need--
			}
			before = w.text
		}
	}
	if wrappers[first] || carriers[first] {
		for i, w := range words[1:] {
			b := path.Base(w.text)
			exact = exact || twice[b] && (wrappers[first] || w.text != "." && b != "." && i > 0 && !strings.HasPrefix(w.text, "."))
			files = files || half[b] || copiers[b]
		}
	}
	ended := false
	copies := slices.ContainsFunc(words, func(w word) bool { return copiers[path.Base(w.text)] })
	for _, w := range words[1:] {
		far := copies && strings.Contains(w.text, ":")
		key := asksKey[first] && (strings.HasPrefix(w.text, "-p{{") || strings.HasPrefix(w.text, "--password={{"))
		for _, i := range w.spots {
			spots[i].key = key
			spots[i].exact = spots[i].exact || far
			spots[i].exact, spots[i].files = spots[i].exact || exact, spots[i].files || files
			if ended {
				spots[i].begins = false
			}
		}
		ended = ended || w.text == "--"
	}
	return nil
}

// Visible: valid text without control and invisible characters.
func Visible(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Co, unicode.Cs)
	})
}

// Check examines a command together with its blanks, before it is saved.
func Check(command string, list []Blank) error {
	spots, err := scan(command)
	if err != nil {
		return err
	}
	if len(list) > blanks {
		return fault.Invalid("blanks", "A snippet has room for 30 blanks.")
	}
	by := map[string]Blank{}
	for i, b := range list {
		field := fmt.Sprintf("blanks.%d", i)
		switch {
		case !nameRule.MatchString(b.Name):
			return fault.Invalid(field, "Begin the name of a blank with a small letter and use small letters, digits and underscores.")
		case by[b.Name].Name != "":
			return fault.Invalid(field, "There are two blanks with the name “"+b.Name+"”.")
		case !slices.Contains(Kinds, b.Kind):
			return fault.Invalid(field, "Choose one of the known kinds.")
		case len(b.Label) > 200 || !Visible(b.Label):
			return fault.Invalid(field, "This explanation does not fit.")
		case (b.Kind == Choice) != (len(b.Options) > 0) || len(b.Options) > optional:
			return fault.Invalid(field, "Write up to 50 choices, one in each line.")
		case b.Kind == Secret && b.Default != "":
			return fault.Invalid(field, "A secret has no value from the start.")
		}
		for _, o := range b.Options {
			if o == "" || len(o) > 500 || !Visible(o) {
				return fault.Invalid(field, "This choice does not fit.")
			}
		}
		by[b.Name] = b
	}
	used := map[string]bool{}
	for _, p := range spots {
		b, ok := by[p.name]
		if !ok {
			return bad("{{" + p.name + "}} is not among the blanks.")
		}
		used[p.name] = true
		if err := p.takes(b); err != nil {
			return err
		}
	}
	for i, b := range list {
		if !used[b.Name] {
			return fault.Invalid(fmt.Sprintf("blanks.%d", i), "“"+b.Name+"” does not appear in the command.")
		}
		if b.Default != "" {
			for _, p := range spots {
				if p.name == b.Name {
					if _, err := p.write(b, b.Default); err != nil {
						return fault.Invalid(fmt.Sprintf("blanks.%d", i), fault.From(err).Message)
					}
				}
			}
		}
	}
	return nil
}

func (p spot) takes(b Blank) error {
	free := b.Kind == Text || b.Kind == Secret
	path := b.Kind == File || b.Kind == Folder || b.Kind == Project
	switch {
	case p.exact && (free || path):
		return bad("The program here reads {{" + b.Name + "}} once more as a command. Only a number, a choice, a container or a service fits there.")
	case p.files && free && !(p.key && b.Kind == Secret):
		return bad("The program here could read {{" + b.Name + "}} as instructions. Use a file, a number or a choice.")
	case p.target && !path && b.Kind != Choice:
		return bad("Behind < or > {{" + b.Name + "}} has to be a file.")
	case p.single && b.Kind != Secret:
		return bad("Put something between {{" + b.Name + "}} and the quote beside it.")
	}
	return nil
}

// Variable is the name under which a secret reaches the command.
func Variable(name string) string { return "NOVA_IN_" + strings.ToUpper(name) }

// Quote writes a text so that sh, bash, zsh and fish read exactly this text.
// fish knows \' and \\ between single quotes, so both stand in double quotes.
func Quote(s string) string {
	if plain.MatchString(s) {
		return s
	}
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'':
			b.WriteString(`'"'"'`)
		case '\\':
			b.WriteString(`'"\\"'`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

func (p spot) write(b Blank, v string) (string, error) {
	no := func(msg string) error { return fault.Invalid("values."+b.Name, msg) }
	switch {
	case v == "":
		return "", no("Fill in this blank.")
	case len(v) > most:
		return "", no("This is too long.")
	case !Visible(v):
		return "", no("This contains a line break or a hidden character. Write it in one visible line.")
	}
	switch b.Kind {
	case Number:
		if !number.MatchString(v) {
			return "", no("Write a number.")
		}
	case Choice:
		if !slices.Contains(b.Options, v) {
			return "", no("Choose one of the offered values.")
		}
	case Container:
		if !contRule.MatchString(v) {
			return "", no("Choose a container.")
		}
	case Service:
		if !servRule.MatchString(v) {
			return "", no("Choose a service.")
		}
	case File, Folder, Project:
		if strings.HasPrefix(v, "~") {
			return "", no("Write the complete path. It begins with /.")
		}
		if v[0] == '-' {
			v = "./" + v
		}
		if p.target && (strings.HasPrefix(path.Clean(v), "/dev/tcp/") || strings.HasPrefix(path.Clean(v), "/dev/udp/")) {
			return "", no("This is not a file but a connection.")
		}
	}
	if p.begins && v[0] == '-' && b.Kind != Choice {
		return "", no("This cannot begin with a dash, because the program would read it as an option.")
	}
	if b.Kind == Secret {
		return `"$` + Variable(b.Name) + `"`, nil
	}
	return Quote(v), nil
}

// Filled is a finished command.
type Filled struct {
	Line string `json:"line"`
	// Special names the blanks whose value contains a sign that means
	// something to a shell, and Quotes those with a quote.
	Special []string `json:"special"`
	Quotes  []string `json:"quotes"`
	// Env holds the secrets. It is never shown.
	Env map[string]string `json:"-"`
}

// Fill puts the values in. The command has to be one that Check accepts.
func Fill(command string, list []Blank, values map[string]string) (Filled, error) {
	out := Filled{Special: []string{}, Quotes: []string{}, Env: map[string]string{}}
	if err := Check(command, list); err != nil {
		return out, err
	}
	spots, err := scan(command)
	if err != nil {
		return out, err
	}
	for n := range values {
		if !slices.ContainsFunc(list, func(b Blank) bool { return b.Name == n }) {
			return out, fault.Invalid("values."+n, "There is no such blank.")
		}
	}
	at := 0
	for _, p := range spots {
		i := slices.IndexFunc(list, func(b Blank) bool { return b.Name == p.name })
		b, v := list[i], values[p.name]
		t, err := p.write(b, v)
		if err != nil {
			return out, err
		}
		out.Line += command[at:p.start] + t
		at = p.end
		if b.Kind == Secret {
			out.Env[Variable(b.Name)] = v
			continue
		}
		if strings.ContainsAny(v, `'"`) && !slices.Contains(out.Quotes, b.Name) {
			out.Quotes = append(out.Quotes, b.Name)
		} else if t[0] == '\'' && !slices.Contains(out.Special, b.Name) && !slices.Contains(out.Quotes, b.Name) {
			out.Special = append(out.Special, b.Name)
		}
	}
	out.Line += command[at:]
	return out, nil
}
