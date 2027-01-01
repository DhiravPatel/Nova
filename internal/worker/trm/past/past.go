// Package past is the command history of one person (TRM-08). It lies in the
// folder of their Linux account, one sealed entry after the other. The key
// comes from Core with every wish and is in no file, so that somebody who
// reads the folder, or a copy of it, learns only how much was done.
package past

import (
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/redact"
)

const (
	// Most entries are kept.
	Most    = 200_000
	piece   = 512 << 10 // of one file
	longest = 8 << 10   // command
	KeySize = 32
)

// Entry is one command. Times are in milliseconds.
type Entry struct {
	ID      string `json:"id,omitempty"`
	Command string `json:"c"`
	Folder  string `json:"f,omitempty"`
	Project string `json:"p,omitempty"`
	Shell   string `json:"s,omitempty"` // identity of the shell
	At      int64  `json:"t"`
	Ms      int64  `json:"d"`
	Code    int    `json:"x"`
	Root    bool   `json:"r,omitempty"` // in an elevated shell
}

type Book struct {
	dir  string
	aead cipher.AEAD
	who  string
}

// Open prepares a history. who binds every entry to the person.
func Open(root string, key []byte, who string) (*Book, error) {
	if len(key) != KeySize || who == "" {
		return nil, errors.New("past: key")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	h := sha256.Sum256([]byte(who))
	return &Book{filepath.Join(root, hex.EncodeToString(h[:8])), g, who}, nil
}

// More than the general net of redact: here a command that is wrongly left
// out does no harm.
var secrets = regexp.MustCompile(`(?i)(?:^|[\s;|&(])(?:sshpass|htpasswd|chpasswd|mkpasswd)\b` +
	`|(?:^|[\s;|&(])openssl\s+passwd\b` +
	`|(?:^|[\s;|&(])(?:mysql|mysqldump|mysqladmin|mariadb|mariadb-dump|mariadb-admin)\b.*\s-p[^\s]` +
	`|(?:^|[\s;|&(])(?:curl|wget|http|https)\b.*\s(?:-u|--user|-U|--proxy-user|-a|--auth)[= ]?[^\s-][^\s]*:[^\s]` +
	`|(?:^|[\s;|&(])(?:redis-cli|mongosh?|docker\s+login|podman\s+login|smbclient|ldap\w+|7z|zip|unzip)\b.*\s(?:-a|-p|-P|-w|--pass\w*)[= ]?[^\s-]` +
	`|[\w.-]*(?:passw|passphrase|secret|token|api[_-]?key|private[_-]?key|credential|pwd)[\w.-]*\s*[=:]\s*[^\s$]` +
	`|--?[\w-]*(?:passw|passphrase|secret|token|api-?key|credential)[\w-]*[= ]+[^\s$-]` +
	`|\bauthorization\s*:|\bbearer\s+\S|[a-z][a-z0-9+.-]*://[^\s/@:]*:[^\s/@]+@` +
	`|(?:echo|printf)\b.*\|\s*(?:sudo\s+-S|docker\s+login|podman\s+login|passwd|cryptsetup|gpg)`)

var net = redact.New(nil)

// Secret reports whether a command looks as if it contained one.
func Secret(command string) bool {
	return secrets.MatchString(command) || net.Text(command) != command
}

// Worth decides whether a command may be kept at all.
func Worth(command string) bool {
	return command != "" && command[0] != ' ' && command[0] != '\t' && len(command) <= longest && utf8.ValidString(command) && strings.TrimSpace(command) != "" && !Secret(command)
}

func (b *Book) lock() (func(), error) {
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(b.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		if err = unix.Flock(int(f.Fd()), unix.LOCK_EX); !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// files lists the pieces, the oldest first.
func (b *Book) files() ([]string, error) {
	l, err := os.ReadDir(b.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []string
	for _, e := range l {
		if strings.HasPrefix(e.Name(), "past-") && !strings.HasSuffix(e.Name(), ".new") {
			out = append(out, e.Name())
		}
	}
	slices.Sort(out)
	return out, err
}

func (b *Book) seal(e Entry) ([]byte, error) {
	e.ID = ""
	raw, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	n := make([]byte, 12, 12+len(raw)+16)
	if _, err := rand.Read(n); err != nil {
		return nil, err
	}
	s := b.aead.Seal(n, n, raw, []byte(b.who))
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(s))), s...), nil
}

// Add keeps a command if it is worth it.
func (b *Book) Add(e Entry) error {
	if !Worth(e.Command) {
		return nil
	}
	rec, err := b.seal(e)
	if err != nil {
		return err
	}
	free, err := b.lock()
	if err != nil {
		return err
	}
	defer free()
	l, err := b.files()
	if err != nil {
		return err
	}
	name := "past-00000001"
	if len(l) > 0 {
		name = l[len(l)-1]
		if st, err := os.Stat(filepath.Join(b.dir, name)); err == nil && st.Size() >= piece {
			var n int
			_, _ = fmt.Sscanf(name, "past-%d", &n)
			name = fmt.Sprintf("past-%08d", n+1)
		}
	}
	p := filepath.Join(b.dir, name)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if _, err = f.Write(rec); err != nil {
		_ = os.Truncate(p, st.Size()) // half an entry would hide those after it
	}
	return err
}

// records cuts a file into sealed entries. A torn end is left out.
func records(raw []byte) (out [][]byte) {
	for len(raw) >= 4 {
		n := int(binary.BigEndian.Uint32(raw))
		if n < 28 || n > 1<<20 || len(raw) < 4+n {
			break
		}
		out = append(out, raw[4:4+n])
		raw = raw[4+n:]
	}
	return out
}

func (b *Book) open(s []byte) (e Entry, ok bool) {
	raw, err := b.aead.Open(nil, s[:12], s[12:], []byte(b.who))
	if err != nil || json.Unmarshal(raw, &e) != nil {
		return e, false
	}
	e.ID = hex.EncodeToString(s[:12])
	return e, true
}

// Each gives the entries, the newest first, until fn says no.
func (b *Book) Each(fn func(Entry) bool) error {
	l, err := b.files()
	if err != nil {
		return err
	}
	for _, n := range slices.Backward(l) {
		raw, err := os.ReadFile(filepath.Join(b.dir, n))
		if errors.Is(err, fs.ErrNotExist) {
			continue // tidied away just now
		}
		if err != nil {
			return err
		}
		for _, s := range slices.Backward(records(raw)) {
			if e, ok := b.open(s); ok && !fn(e) {
				return nil
			}
		}
	}
	return nil
}

// Remove deletes single entries and returns how many there were.
func (b *Book) Remove(ids []string) (n int, err error) {
	gone := map[string]bool{}
	for _, id := range ids {
		gone[id] = true
	}
	free, err := b.lock()
	if err != nil {
		return 0, err
	}
	defer free()
	l, err := b.files()
	if err != nil {
		return 0, err
	}
	for _, name := range l {
		p := filepath.Join(b.dir, name)
		raw, err := os.ReadFile(p)
		if err != nil {
			return n, err
		}
		var left []byte
		before := n
		for _, s := range records(raw) {
			if gone[hex.EncodeToString(s[:12])] {
				n++
				continue
			}
			left = append(binary.BigEndian.AppendUint32(left, uint32(len(s))), s...)
		}
		if n == before {
			continue
		}
		if err := replace(p, left); err != nil {
			return before, err
		}
	}
	return n, nil
}

func replace(p string, b []byte) error {
	if len(b) == 0 {
		return os.Remove(p)
	}
	if err := os.WriteFile(p+".new", b, 0o600); err != nil {
		_ = os.Remove(p + ".new")
		return err
	}
	return os.Rename(p+".new", p)
}

// Clear deletes everything.
func (b *Book) Clear() error {
	free, err := b.lock()
	if err != nil {
		return err
	}
	defer free()
	l, err := b.files()
	for _, n := range l {
		err = cmp.Or(err, os.Remove(filepath.Join(b.dir, n)))
	}
	return err
}

// Trim leaves the newest entries and returns how many there are.
func (b *Book) Trim(most int) (int, error) {
	free, err := b.lock()
	if err != nil {
		return 0, err
	}
	defer free()
	l, err := b.files()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, name := range slices.Backward(l) {
		p := filepath.Join(b.dir, name)
		if n >= most {
			if err := os.Remove(p); err != nil {
				return n, err
			}
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return n, err
		}
		r := records(raw)
		if over := n + len(r) - most; over > 0 {
			var left []byte
			for _, s := range r[over:] {
				left = append(binary.BigEndian.AppendUint32(left, uint32(len(s))), s...)
			}
			if err := replace(p, left); err != nil {
				return n, err
			}
			r = r[over:]
		}
		n += len(r)
	}
	return n, nil
}
