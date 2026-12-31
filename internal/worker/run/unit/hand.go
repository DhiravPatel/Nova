package unit

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

// Hand holds what a program receives and what must never be on a disk
// (SCR-02). It goes to the keeper through its input or through a file in the
// memory of the account, which the keeper removes before the program starts.
// The keeper keeps it for starting again after a crash.
type Hand struct {
	Env map[string]string `json:"env,omitempty"`
	// Files become files in memory that only this account can read. The
	// variable of the same name holds the path.
	Files map[string]string `json:"files,omitempty"`
	// Hide are values that never appear in the log, whatever they look like.
	Hide []string `json:"hide,omitempty"`
}

func (h *Hand) empty() bool { return h == nil || len(h.Env)+len(h.Files)+len(h.Hide) == 0 }

// HandMax is the largest amount for one program.
const HandMax = 4 << 20

// ErrNoMemory: this server has no place in memory for files of the account.
var ErrNoMemory = errors.New("unit: no storage in memory for this account")

const (
	fromInput = "input"
	handVar   = "NOVA_HAND"
)

// memory is a folder that never reaches a disk, or "".
func (u *Units) memory() string {
	if u.Memory != "" {
		return u.Memory
	}
	return memoryOf(os.Getuid())
}

func memoryOf(uid int) string {
	d := filepath.Join("/run/user", strconv.Itoa(uid))
	if st, err := os.Lstat(d); err != nil || !st.IsDir() || st.Mode().Perm()&0o077 != 0 {
		return ""
	}
	return d
}

func (h *Hand) check(memory string) error {
	if h == nil {
		return nil
	}
	size := 0
	for _, m := range []map[string]string{h.Env, h.Files} {
		for n, v := range m {
			if !EnvName(n) {
				return errors.New("unit: name of a variable")
			}
			size += len(n) + len(v)
		}
	}
	if size > HandMax {
		return errors.New("unit: too much for one program")
	}
	if len(h.Files) > 0 && memory == "" {
		return ErrNoMemory
	}
	return nil
}

// put lays the values into memory for a keeper that systemd starts.
func (h *Hand) put(memory, id string) (string, error) {
	if memory == "" {
		return "", ErrNoMemory
	}
	d := filepath.Join(memory, "nova", "hand")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(d, id)
	_ = os.Remove(p)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	err = json.NewEncoder(f).Encode(h)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(p)
		return "", err
	}
	return p, nil
}

func (h *Hand) reader() io.Reader {
	b, _ := json.Marshal(h)
	return bytes.NewReader(b)
}

// take receives the values. from is a path, or the input of the keeper.
func take(from string) (h Hand, err error) {
	var r io.ReadCloser = os.Stdin
	if from != fromInput {
		if r, err = os.Open(from); err != nil {
			return h, err
		}
		defer os.Remove(from)
	}
	defer r.Close()
	return h, json.NewDecoder(io.LimitReader(r, 4*HandMax)).Decode(&h)
}

// lay writes the files of a program into memory and returns the variables
// with their paths.
func (h *Hand) lay(memory, id string) (dir string, env map[string]string, err error) {
	if len(h.Files) == 0 {
		return "", nil, nil
	}
	dir = filepath.Join(memory, "nova", "secrets", id)
	if err = os.RemoveAll(dir); err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	env = map[string]string{}
	for n, v := range h.Files {
		if err != nil {
			break
		}
		p := filepath.Join(dir, n)
		env[n], err = p, os.WriteFile(p, []byte(v), 0o400)
	}
	if err != nil {
		_ = os.RemoveAll(dir)
	}
	return dir, env, err
}
