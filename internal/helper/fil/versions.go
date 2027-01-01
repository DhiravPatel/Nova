package fil

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/worker/fil"
)

// kept is an earlier version on the disk. Only root can read it.
type kept struct {
	Path string `json:"path"`
	protapi.Kept
	Content []byte `json:"content"`
}

var versionID = regexp.MustCompile(`^[0-9]{16,20}$`)

func (h *helper) folder(p string) string {
	s := sha256.Sum256([]byte(p))
	return filepath.Join(h.dir, hex.EncodeToString(s[:16]))
}

// keep stores the present content before it is replaced.
func (h *helper) keep(o *opened, old []byte, in protapi.WriteIn) (string, error) {
	dir := h.folder(o.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	now := h.now().UTC()
	id := strconv.FormatInt(now.UnixNano(), 10)
	b, err := json.Marshal(kept{Path: o.path, Content: old, Kept: protapi.Kept{ID: id, At: now, By: in.By, Reason: in.Reason, Size: int64(len(old)), Version: o.st.Version()}})
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(filepath.Join(dir, id), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	safety.SyncDir(dir)
	l := ids(dir)
	for _, old := range l[:max(0, len(l)-in.Keep)] {
		_ = os.Remove(filepath.Join(dir, old))
	}
	return id, nil
}

// ids lists the versions, the oldest first.
func ids(dir string) []string {
	l, _ := os.ReadDir(dir)
	out := []string{}
	for _, e := range l {
		if versionID.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	slices.Sort(out)
	return out
}

func (h *helper) load(p, id string) (*kept, error) {
	if !versionID.MatchString(id) {
		return nil, fault.Invalid("id", "This is not an earlier version.")
	}
	b, err := os.ReadFile(filepath.Join(h.folder(p), id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fault.New(404, "FIL-NO-VERSION", "This version is not kept any more.", "Choose another one.")
	}
	if err != nil {
		return nil, err
	}
	var k kept
	if err := json.Unmarshal(b, &k); err != nil {
		return nil, err
	}
	if k.Path != p {
		return nil, fault.NotFound()
	}
	return &k, nil
}

func (h *helper) versions(_ *ops.Call, in protapi.ReadIn) ([]protapi.Kept, error) {
	p, err := name(in.Path)
	if err != nil {
		return nil, err
	}
	if why := refused(string(p)); why != "" {
		return nil, refusal(why)
	}
	out := []protapi.Kept{}
	for _, id := range slices.Backward(ids(h.folder(string(p)))) {
		if k, err := h.load(string(p), id); err == nil {
			out = append(out, k.Kept)
		}
	}
	return out, nil
}

// restore writes an earlier version again, with the same tests. The present
// one is kept as well.
func (h *helper) restore(c *ops.Call, in protapi.RestoreIn) (*protapi.Written, error) {
	p, err := name(in.Path)
	if err != nil {
		return nil, err
	}
	k, err := h.load(string(p), in.ID)
	if err != nil {
		return nil, err
	}
	if in.Version == "" {
		return nil, fault.Invalid("version", "Name the version that is there now.")
	}
	return h.write(c, protapi.WriteIn{Path: in.Path, Version: in.Version, Content: k.Content, Reason: in.Reason, By: in.By, Keep: in.Keep})
}

const (
	mostDiff  = 16 << 10
	mostLines = 2000
)

// difference is for the record: changed lines with their numbers, and secrets
// hidden. Files that are made of secrets show only how much has changed.
func difference(p string, old, now []byte) string {
	a, b := lines(old), lines(now)
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	a, b = a[head:], b[head:]
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	if fil.LooksSecret(fil.Name(p).Base()) || len(a) > mostLines || len(b) > mostLines {
		return fmt.Sprintf("%d lines from line %d were replaced by %d", len(a), head+1, len(b))
	}
	hide := redact.New(nil)
	var out strings.Builder
	put := func(sign byte, n int, s string) {
		if out.Len() < mostDiff {
			if s = strings.ToValidUTF8(hide.Text(s), "\ufffd"); len(s) > 300 {
				s = strings.ToValidUTF8(s[:300], "") + "…"
			}
			fmt.Fprintf(&out, "%c%d %s\n", sign, n, s)
		}
	}
	// The longest common lines, from the end.
	t := make([][]int32, len(a)+1)
	for i := range t {
		t[i] = make([]int32, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				t[i][j] = t[i+1][j+1] + 1
			} else {
				t[i][j] = max(t[i+1][j], t[i][j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			i, j = i+1, j+1
		case j >= len(b) || (i < len(a) && t[i+1][j] >= t[i][j+1]):
			put('-', head+i+1, a[i])
			i++
		default:
			put('+', head+j+1, b[j])
			j++
		}
	}
	if out.Len() >= mostDiff {
		out.WriteString("…\n")
	}
	return out.String()
}

func lines(b []byte) []string {
	var out []string
	for l := range bytes.Lines(b) {
		out = append(out, strings.TrimRight(string(l), "\r\n"))
	}
	return out
}
