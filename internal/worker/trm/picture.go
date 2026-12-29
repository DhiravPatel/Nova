package trm

import (
	"errors"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

const maxPicture = 25 << 20

var pictures = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp", "image/avif": "avif", "image/svg+xml": "svg"}

// picture stores a pasted picture in the present folder of a shell.
func (s *shells) picture(c *ops.Call, in PictureIn, st *rpc.Stream) error {
	i, err := s.ask(c, c.Claims.Person, in.ID, keep.Request{Op: "info"})
	if err != nil {
		return err
	}
	ext := pictures[in.Type]
	if ext == "" {
		return fault.Invalid("type", "This kind of picture cannot be pasted.")
	}
	d, err := safefs.Open(safefs.Name(i.Folder))
	if err != nil {
		return safefs.Fault(err, safefs.Name(i.Folder))
	}
	defer d.Close()
	name := safefs.Name("pasted-" + time.Now().Format("20060102-150405") + "." + ext)
	if name, err = d.FreeName(name); err != nil {
		return safefs.Fault(err, name)
	}
	r := &limited{r: st.Reader(), left: maxPicture}
	w, err := d.WriteFile(name, r, safefs.WriteOptions{New: true})
	if errors.Is(err, errTooLarge) {
		return fault.New(413, "TOO-LARGE", "This picture is larger than 25 MB.", "Upload it in Files.")
	}
	if err != nil {
		return safefs.Fault(err, name)
	}
	p := safefs.Name(i.Folder).Join(name)
	return st.Send(PictureOut{Path: p, Insert: quote(string(p)), Size: w.Size})
}

type limited struct {
	r    io.Reader
	left int64
}

func (l *limited) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	if l.left -= int64(n); l.left < 0 {
		return n, errTooLarge
	}
	return n, err
}

// quote writes a path so that every shell takes it as one word. A path with
// control characters is not typed at all, because the line would obey them.
func quote(s string) string {
	if strings.ContainsFunc(s, unicode.IsControl) {
		return ""
	}
	plain := strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+,:@%", r))
	}) < 0
	if plain && s != "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
