package dep

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// dockerfile is what a build file says about the finished image.
type dockerfile struct {
	broken  string
	ports   []int
	env     int // PORT that the file sets
	volumes []string
	start   bool // it says what runs
}

var instructions = []string{"ADD", "ARG", "CMD", "COPY", "ENTRYPOINT", "ENV", "EXPOSE", "FROM", "HEALTHCHECK", "LABEL", "MAINTAINER", "ONBUILD", "RUN", "SHELL", "STOPSIGNAL", "USER", "VOLUME", "WORKDIR"}

var (
	heredoc  = regexp.MustCompile(`<<-?\s*(["']?)([A-Za-z_][A-Za-z0-9_]*)(["']?)`)
	varUse   = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::?-([^}]*))?\}|\$([A-Za-z_][A-Za-z0-9_]*)`)
	pair     = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)=("[^"]*"|'[^']*'|\S*)`)
	directed = regexp.MustCompile(`^#\s*([a-z]+)\s*=\s*(\S+)\s*$`)
)

// readDockerfile reads a build file without running anything. It finds what
// the engine would refuse at once; whether the steps work is another question.
func readDockerfile(text string) dockerfile {
	f := dockerfile{}
	bad := func(line int, format string, a ...any) dockerfile {
		f.broken = "Line " + strconv.Itoa(line) + ": " + fmt.Sprintf(format, a...)
		return f
	}
	if strings.ContainsRune(text, 0) {
		return bad(1, "this is not a text file.")
	}
	escape, head := `\`, true
	lines := strings.Split(strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n"), "\n")
	vars, stages := map[string]string{}, 0
	fill := func(s string) string {
		return varUse.ReplaceAllStringFunc(s, func(x string) string {
			m := varUse.FindStringSubmatch(x)
			if v := vars[m[1]+m[3]]; v != "" {
				return v
			}
			return m[2]
		})
	}
	for i := 0; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		if head {
			if m := directed.FindStringSubmatch(strings.ToLower(l)); m != nil {
				if m[1] == "escape" {
					escape = m[2]
				}
				continue
			}
			head = false
		}
		if l == "" || l[0] == '#' {
			continue
		}
		at := i + 1
		for strings.HasSuffix(l, escape) {
			l = strings.TrimSpace(strings.TrimSuffix(l, escape))
			next := ""
			for i+1 < len(lines) {
				i++
				if next = strings.TrimSpace(lines[i]); next != "" && next[0] != '#' {
					break
				}
				next = ""
			}
			if next == "" {
				break
			}
			l += " " + next
		}
		word, rest, _ := strings.Cut(strings.ReplaceAll(l, "\t", " "), " ")
		word, rest = strings.ToUpper(word), strings.TrimSpace(rest)
		if !slices.Contains(instructions, word) {
			return bad(at, "“%s” is not an instruction.", safefs.Name(word[:min(len(word), 40)]).Display())
		}
		if rest == "" {
			return bad(at, "%s says nothing.", word)
		}
		if word == "RUN" || word == "COPY" || word == "ADD" {
			for _, m := range heredoc.FindAllStringSubmatch(rest, 5) {
				done := false
				for i+1 < len(lines) && !done {
					i++
					done = strings.TrimSpace(lines[i]) == m[2]
				}
				if !done {
					return bad(at, "the text up to “%s” does not end.", m[2])
				}
			}
		}
		if stages == 0 && word != "FROM" && word != "ARG" {
			return bad(at, "%s comes before the first FROM.", word)
		}
		switch word {
		case "FROM":
			stages++
			f.ports, f.volumes, f.env, f.start = nil, nil, 0, f.start && false
		case "ARG":
			if n, v, ok := strings.Cut(rest, "="); ok {
				vars[n] = strings.Trim(fill(v), `"'`)
			}
		case "ENV":
			set := pair.FindAllStringSubmatch(rest, 50)
			if n, v, ok := strings.Cut(rest, " "); ok && !strings.Contains(n, "=") {
				set = [][]string{{"", n, strings.TrimSpace(v)}} // the old form
			}
			for _, m := range set {
				vars[m[1]] = strings.Trim(fill(m[2]), `"'`)
				if m[1] == "PORT" {
					f.env, _ = strconv.Atoi(vars["PORT"])
				}
			}
		case "EXPOSE":
			for _, p := range strings.Fields(fill(rest)) {
				p, proto, _ := strings.Cut(p, "/")
				p, _, _ = strings.Cut(p, "-")
				if n, err := strconv.Atoi(p); err == nil && n > 0 && n < 65536 && !strings.EqualFold(proto, "udp") && !slices.Contains(f.ports, n) {
					f.ports = append(f.ports, n)
				}
			}
		case "VOLUME":
			for _, v := range strings.Fields(strings.NewReplacer("[", " ", "]", " ", `"`, " ", ",", " ").Replace(fill(rest))) {
				if strings.HasPrefix(v, "/") && len(v) > 1 && safefs.Name(v).CheckPath() == nil {
					f.volumes = append(f.volumes, v)
				}
			}
		case "CMD", "ENTRYPOINT":
			f.start = true
		}
	}
	if stages == 0 {
		return bad(1, "there is no FROM, so nothing says what the image begins with.")
	}
	return f
}
