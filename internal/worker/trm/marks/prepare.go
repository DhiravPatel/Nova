package marks

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Prepare writes the script for a login shell into dir and returns the changed
// arguments and variables. Nobody's start files are touched, and a shell that
// knows no marks stays as it is.
func Prepare(shell, word, dir string, args, env []string) ([]string, []string, bool) {
	name := filepath.Base(shell)
	script := Script(name, word)
	if script == "" || strings.ContainsAny(dir, "'\n") {
		return args, env, false
	}
	set := func(k, v string) {
		env = append(slices.DeleteFunc(slices.Clone(env), func(s string) bool { return strings.HasPrefix(s, k+"=") }), k+"="+v)
	}
	get := func(k string) (string, bool) {
		for _, e := range env {
			if v, ok := strings.CutPrefix(e, k+"="); ok {
				return v, true
			}
		}
		return "", false
	}
	d := filepath.Join(dir, "marks")
	file := filepath.Join(d, name)
	if name == "zsh" {
		file = filepath.Join(d, ".zshenv")
	}
	if os.MkdirAll(d, 0o700) != nil || os.WriteFile(file, []byte(script), 0o600) != nil {
		return args, env, false // a shell without marks is better than none
	}
	switch name {
	case "bash":
		// A login shell reads its start files first and this at the first
		// prompt.
		src := ". '" + file + "'"
		if old, ok := get("PROMPT_COMMAND"); ok && old != "" {
			set("PROMPT_COMMAND", old+"\n"+src)
		} else {
			set("PROMPT_COMMAND", src)
		}
		set("NOVA_MARKS", src)
	case "zsh":
		if old, ok := get("ZDOTDIR"); ok {
			set("NOVA_ZDOTDIR", old)
		}
		set("ZDOTDIR", d)
	case "fish":
		args = append(slices.Clone(args), "-C", "source '"+file+"'")
	}
	return args, env, true
}

// Loader is the value of PROMPT_COMMAND for the shell of root. Root must not
// read a script that the person's other programs could have changed, so it
// comes out of NOVA's own program.
func Loader(program []string) string {
	q := make([]string, len(program))
	for i, p := range program {
		q[i] = "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
	}
	return `eval "$(` + strings.Join(q, " ") + ` "$NOVA_WORD")"`
}

var wordRule = regexp.MustCompile(`^[a-z2-7]{16}$`)

// Print is the other side of Loader.
func Print(w io.Writer, word string) error {
	if !wordRule.MatchString(word) {
		return errors.New("this is not a word")
	}
	_, err := io.WriteString(w, Script("bash", word))
	return err
}
