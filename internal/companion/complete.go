package companion

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/api"
)

// The shell calls `nova __complete` with the words so far. Nothing here ever
// says an error, because it would land in the middle of the typed line.

var shells = map[string]string{
	// Names come from the server. They are never expanded, and they land in the
	// line with quotes, so that a name cannot become a command.
	"bash": `_nova() {
  local x
  COMPREPLY=()
  while IFS= read -r x; do
    COMPREPLY+=("$(printf '%q' "$x")")
  done < <(nova __complete "${COMP_WORDS[@]:1:COMP_CWORD}" 2>/dev/null)
}
complete -o default -F _nova nova`,
	"zsh": `#compdef nova
_nova() {
  local -a l
  l=("${(@f)$(nova __complete "${(@)words[2,CURRENT]}" 2>/dev/null)}")
  compadd -a l || _files
}
compdef _nova nova`,
	"fish": `complete -c nova -f -a '(nova __complete (commandline -opc)[2..-1] (commandline -ct) 2>/dev/null)'`,
}

func (r *run) completion(args []string) error {
	if len(args) != 1 || shells[args[0]] == "" {
		return misuse("For example: nova completion bash > ~/.local/share/bash-completion/completions/nova", "Write: nova %s", commands["completion"].use)
	}
	fmt.Fprintln(r.Out, shells[args[0]])
	return nil
}

// Words of the console are added by the caller through the help of `nova`.
func (r *run) complete(args []string) error {
	ctx, stop := context.WithTimeout(r.Context, 2*time.Second)
	defer stop()
	r.Context, r.People = ctx, false
	if len(args) == 0 {
		args = []string{""}
	}
	typed := args[len(args)-1]
	before := args[:len(args)-1]
	out := map[string]bool{}
	for i, a := range before {
		if a == "--server" && i+1 < len(before) {
			r.o.server = before[i+1]
		}
	}
	last := ""
	if len(before) > 0 {
		last = before[len(before)-1]
	}
	switch {
	case last == "--server" || len(before) == 2 && before[0] == "servers" && before[1] == "default":
		if all, err := r.load(); err == nil {
			for _, l := range all.Servers {
				out[l.Name] = true
			}
		}
	case last == "--output":
		out["people"], out["programs"] = true, true
	case last == "completion":
		out["bash"], out["zsh"], out["fish"] = true, true, true
	default:
		if len(before) == 0 {
			for n, c := range commands {
				out[n] = c.help != ""
			}
		}
		if c, err := r.known(false); err == nil {
			r.names(c, before, typed, out)
		}
	}
	for _, s := range slices.Sorted(maps.Keys(out)) {
		if out[s] && strings.HasPrefix(s, typed) {
			fmt.Fprintln(r.Out, safe(s))
		}
	}
	return nil
}

func (r *run) names(c *cache, before []string, typed string, out map[string]bool) {
	var l []api.Function
	rest := 2
	switch {
	case len(before) == 0:
		for _, f := range c.Functions {
			v, _, _ := strings.Cut(f.Words, " ")
			out[v] = true
		}
		return
	case before[0] == "call" || before[0] == "describe":
		if len(before) == 1 {
			for _, f := range c.Functions {
				out[f.Name] = true
			}
			return
		}
		for _, f := range c.Functions {
			if f.Name == before[1] {
				l = append(l, f)
			}
		}
	case len(before) == 1:
		for _, f := range c.Functions {
			if v, o, _ := strings.Cut(f.Words, " "); v == before[0] {
				out[o] = true
			}
		}
		return
	default:
		l = match(c.Functions, before[0], before[1])
	}
	if len(l) != 1 {
		return
	}
	d, err := r.detail(c, l[0].Name)
	if err != nil {
		return
	}
	props := resolve(d, d.Input).Properties
	field := ""
	if x := before[len(before)-1]; len(before) > rest && strings.HasPrefix(x, "--") {
		field = strings.TrimPrefix(x, "--")
	} else if len(before) == rest && !strings.HasPrefix(typed, "-") {
		field = mainField(d)
	}
	if k := d.Picks[field]; k != "" {
		var found []core.Object
		if r.api.wish(r, "api.objects.list", map[string]string{"kind": k, "search": typed}, nil, "", &found) == nil {
			for _, o := range found {
				out[o.Name] = true
			}
		}
		return
	}
	if p := props[field]; p != nil && kind(resolve(d, p)) == "boolean" {
		out["yes"], out["no"] = true, true
		return
	}
	for n := range props {
		out["--"+n] = true
	}
	for _, n := range []string{"--server", "--output", "--trial", "--confirm", "--help"} {
		out[n] = true
	}
}
