// Package companion is the command-line companion (API-02): the same program
// file as NOVA, started by a person on the server or on their own computer. It
// has no functions of its own. It asks the server which functions there are,
// and calls them with an access token like every other program.
package companion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/nova-desktop/nova/internal/fault"
)

// What a script can rely on. These numbers keep their meaning.
const (
	Done        = 0
	Failed      = 1
	WrongUse    = 2
	NeedsWord   = 3 // the additional word is missing, nothing was done
	NotAllowed  = 4 // the token or the right is missing
	Unreachable = 5
)

// Interface is the main version of the interface that the companion speaks.
const Interface = "1"

// Env is everything that the companion takes from its surroundings.
type Env struct {
	Version string
	In      io.Reader
	Out     io.Writer
	ErrOut  io.Writer
	// People is true if somebody sits in front of it. Without that it never
	// asks a question.
	People bool
	// Table is true if the answer goes to a screen.
	Table  bool
	Colour bool
	// Hidden reads a line without showing it. It is nil in a script.
	Hidden func() (string, error)
	Dir    string // for the linked servers
	Getenv func(string) string
	// Browser opens an address, if it can.
	Browser func(string) error
}

// Real is the environment of a started program.
func Real(version string, out, errOut io.Writer) *Env {
	in, screen := term.IsTerminal(int(os.Stdin.Fd())), false
	if f, ok := out.(*os.File); ok {
		screen = term.IsTerminal(int(f.Fd()))
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "" // said when something has to be stored
	} else {
		dir = filepath.Join(dir, "nova")
	}
	e := &Env{Version: version, In: os.Stdin, Out: out, ErrOut: errOut, People: in && term.IsTerminal(int(os.Stderr.Fd())), Table: screen, Dir: dir, Getenv: os.Getenv, Browser: openBrowser}
	e.Colour = screen && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	if in {
		e.Hidden = func() (string, error) {
			b, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(errOut)
			return string(b), err
		}
	}
	return e
}

func openBrowser(address string) error {
	var c *exec.Cmd
	switch {
	case runtime.GOOS == "darwin":
		c = exec.Command("open", address)
	case runtime.GOOS == "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", address)
	case os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "":
		c = exec.Command("xdg-open", address)
	default:
		return errors.New("there is no screen here")
	}
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	return nil
}

// wrong is a mistake in the line that was typed.
type wrong struct{ text, next string }

func (w *wrong) Error() string { return w.text }

func misuse(next, format string, args ...any) error {
	return &wrong{fmt.Sprintf(format, args...), next}
}

type command struct {
	use, help string
	run       func(*run, []string) error
}

var commands map[string]command

func init() {
	commands = map[string]command{
		"sign-in":    {"sign-in [ADDRESS] [--name NAME] [--token-from -|FILE] [--ca FILE]", "link a server, through the browser or with an access token", (*run).signIn},
		"sign-out":   {"sign-out [--server NAME]", "forget a server and revoke the access token for it", (*run).signOut},
		"servers":    {"servers [default NAME]", "show the linked servers, or choose the one that is meant without --server", (*run).servers},
		"about":      {"about", "show the server, the person and the version", (*run).about},
		"functions":  {"functions [WORDS]", "search everything that can be done", (*run).functions},
		"describe":   {"describe FUNCTION", "show fields, right, risk and errors of a function", (*run).describe},
		"call":       {"call FUNCTION [NAME] [--field VALUE]", "call a function by its exact name, which never changes", (*run).call},
		"completion": {"completion bash|zsh|fish", "print what makes the shell complete names", (*run).completion},
		"__complete": {"", "", (*run).complete},
	}
}

// Own tells whether a word belongs to the companion itself.
func Own(word string) bool { _, ok := commands[word]; return ok }

// Usage lists the words for the help of `nova`.
func Usage(w io.Writer) {
	fmt.Fprintln(w, "Commands for a server on which you have an account, from here or from your own computer:")
	fmt.Fprintln(w)
	for _, n := range slices.Sorted(maps.Keys(commands)) {
		if c := commands[n]; c.help != "" {
			fmt.Fprintf(w, "  nova %-14s %s\n", n, c.help)
		}
	}
	fmt.Fprintf(w, "  nova %-14s %s\n", "VERB OBJECT", "do it in the words of the screen, for example: nova restart service nginx")
	fmt.Fprint(w, `
Options for every call:
  --server NAME      the linked server; needed when there are several
  --output WHICH     people (starts as), or programs: JSON in a fixed form
  --trial            show the effect without causing it
  --confirm NAME     the additional word for risky actions in scripts
  --input JSON       all fields at once; @FILE or @- reads them

Exit codes: 0 done, 1 failed, 2 wrong use, 3 needs --confirm, 4 not allowed, 5 no answer.
`)
}

// run is one start of the companion.
type run struct {
	*Env
	context.Context
	o    options
	link *link // after open
	api  *client
}

type options struct {
	server, output, confirm, input, to, from, secretTo, idem string
	trial, wait, help                                        bool
	set                                                      map[string]bool
}

func (r *run) programs() bool { return r.o.output == "programs" }

// Run carries out one line and returns the exit code.
func Run(ctx context.Context, e *Env, args []string) int {
	r := &run{Env: e, Context: ctx, o: options{output: "people", set: map[string]bool{}}}
	return r.end(r.start(args))
}

func (r *run) start(args []string) error {
	if len(args) == 0 {
		return misuse("Run `nova help` to see what there is.", "There is no command.")
	}
	if c, ok := commands[args[0]]; ok {
		if c.help != "" && slices.Contains(args[1:], "--help") {
			if args[0] != "call" || len(args) == 2 {
				fmt.Fprintf(r.Out, "nova %s\n  %s\n", c.use, c.help)
				return nil
			}
		}
		return c.run(r, args[1:])
	}
	return r.words(args)
}

var errNoWord = errors.New("no confirmation")

func (r *run) end(err error) int {
	var w *wrong
	var f *fault.Fault
	code := Failed
	switch {
	case err == nil:
		return Done
	case errors.As(err, &w):
		f, code = &fault.Fault{Code: "WRONG-USE", Status: 400, Message: w.text, Next: w.next}, WrongUse
	case errors.As(err, &f):
		switch {
		case f.Code == "CONFIRM" || errors.Is(err, errNoWord):
			code = NeedsWord
		case f.Status == 401 || f.Status == 403:
			code = NotAllowed
		case f.Code == "NO-ANSWER":
			code = Unreachable
		}
	case errors.Is(err, context.Canceled):
		f = &fault.Fault{Code: "STOPPED", Status: 499, Message: "Stopped."}
	default:
		f = &fault.Fault{Code: "COMPANION", Status: 500, Message: err.Error()}
	}
	if r.programs() {
		b, _ := json.Marshal(map[string]*fault.Fault{"error": f})
		fmt.Fprintln(r.ErrOut, hide(string(b)))
		return code
	}
	for _, s := range []string{f.Message, f.Work, f.Next} {
		if s != "" {
			fmt.Fprintln(r.ErrOut, safe(s))
		}
	}
	if field, ok := f.Data["field"].(string); ok && field != "" {
		fmt.Fprintln(r.ErrOut, "Field: "+safe(field))
	}
	if code != WrongUse {
		fmt.Fprintln(r.ErrOut, "("+safe(f.Code)+")")
	}
	return code
}

// tokens are never printed, whatever an answer contains.
var tokenForm = regexp.MustCompile(`nova_[A-Za-z0-9]{10,}_[A-Za-z0-9_-]{20,}`)

func hide(s string) string { return tokenForm.ReplaceAllString(s, "nova_(hidden)") }

// safe takes the control characters out of text of the server, which could
// otherwise write anything on the screen of the terminal.
func safe(s string) string {
	return strings.Map(func(c rune) rune {
		if c == '\n' || c == '\t' {
			return ' '
		}
		if c < 0x20 || c >= 0x7f && c < 0xa0 || c >= 0x202a && c <= 0x202e || c >= 0x2066 && c <= 0x2069 {
			return -1
		}
		return c
	}, hide(s))
}

// note tells people something that is not the answer.
func (r *run) note(format string, args ...any) {
	if !r.programs() {
		fmt.Fprintln(r.ErrOut, safe(fmt.Sprintf(format, args...)))
	}
}

// line asks one question. Nobody is asked in a script.
func (r *run) line(question string) (string, error) {
	fmt.Fprint(r.ErrOut, safe(question)+" ")
	return readLine(r.In)
}

func readLine(in io.Reader) (string, error) {
	var b []byte
	one := make([]byte, 1)
	for len(b) < 4096 {
		n, err := in.Read(one)
		if n == 1 {
			if one[0] == '\n' {
				break
			}
			b = append(b, one[0])
		}
		if err != nil {
			if len(b) == 0 {
				return "", err
			}
			break
		}
	}
	return strings.TrimSpace(string(b)), nil
}

func (r *run) pause(d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-r.Done():
		return r.Err()
	case <-t.C:
		return nil
	}
}
