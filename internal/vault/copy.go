package vault

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"hash/fnv"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Copy describes one state. It is written last.
type Copy struct {
	ID     string    `json:"id"` // sorts by time
	At     time.Time `json:"at"`
	Ended  time.Time `json:"ended"`
	Server string    `json:"server"` // identity and name of the machine
	Name   string    `json:"name"`
	Arch   string    `json:"arch"`
	NOVA   string    `json:"nova"`
	Plan   string    `json:"plan,omitempty"`
	Note   string    `json:"note,omitempty"`
	Why    string    `json:"why,omitempty"`
	Parts  []Part    `json:"parts"`
	Raw    int64     `json:"raw"` // bytes of all contents
	New    int64     `json:"new"` // bytes that no earlier copy had
}

// Part is one project, folder or database.
type Part struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
	// Dir is where the files lay, Account who they belong to.
	Dir     Path   `json:"dir,omitempty"`
	Account string `json:"account,omitempty"`
	Files   int    `json:"files"`
	Bytes   int64  `json:"bytes"`
	List    []Leaf `json:"list"`
	// Changed files kept changing while they were read; Failed could not be read.
	Changed []Path `json:"changed,omitempty"`
	Failed  []Path `json:"failed,omitempty"`
	// Tables of databases with their number of rows, by the path of the file.
	Tables map[string]map[string]int64 `json:"tables,omitempty"`
	// Detail belongs to the kind, for example the settings of a project.
	Detail json.RawMessage `json:"detail,omitempty"`
}

var copyID = regexp.MustCompile(`^\d{8}t\d{6}z-[0-9a-f]{8}$`)

// NewCopyID makes a name that sorts by time.
func NewCopyID(at time.Time) string {
	return strings.ToLower(at.UTC().Format("20060102T150405Z")) + "-" + random()[:8]
}

// Path of a file with "/" between its parts. Names of files are bytes; those
// that are no text are written as {"b":"<base64>"}.
type Path string

func (p Path) MarshalJSON() ([]byte, error) {
	if utf8.ValidString(string(p)) {
		return json.Marshal(string(p))
	}
	return json.Marshal(map[string]string{"b": base64.StdEncoding.EncodeToString([]byte(p))})
}

func (p *Path) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, (*string)(p))
	}
	var x struct {
		B []byte `json:"b"`
	}
	err := json.Unmarshal(b, &x)
	*p = Path(x.B)
	return err
}

// Before is the order of files in a list: by the parts of the path, so that
// everything below a folder directly follows it.
func (p Path) Before(q Path) bool {
	for i := range min(len(p), len(q)) {
		if p[i] != q[i] {
			return q[i] != '/' && (p[i] == '/' || p[i] < q[i])
		}
	}
	return len(p) < len(q)
}

// Below tells whether p lies in the folder q or is q.
func (p Path) Below(q Path) bool {
	return q == "" || p == q || len(p) > len(q) && p[len(q)] == '/' && p[:len(q)] == q
}

// File is one line of a list.
type File struct {
	Path  Path   `json:"p"`
	Kind  string `json:"k"` // file, folder, link
	Mode  uint32 `json:"m"`
	Size  int64  `json:"s,omitempty"`
	MTime int64  `json:"t"` // nanoseconds since 1970
	Link  Path   `json:"l,omitempty"`
	// Version recognises a file that was not changed since.
	Version string `json:"v,omitempty"`
	Method  string `json:"x,omitempty"` // sqlite: a copy that the database made
	Pieces  []ID   `json:"c,omitempty"` // the content is these pieces one after the other
	// Deep: a very large file. Its pieces hold the names of the real pieces, 16
	// bytes each, one after the other.
	Deep    bool   `json:"d,omitempty"`
	Changed bool   `json:"ch,omitempty"`
	Error   string `json:"e,omitempty"` // not in the copy, and why
}

// Leaf is a piece with some lines of a list: JSON, one file a line.
type Leaf struct {
	First Path `json:"first"`
	ID    ID   `json:"id"`
	N     int  `json:"n"`
}

const (
	leafMin = 64 << 10
	leafMax = 1 << 20
	deepMin = 10_000 // pieces, about 12 GB
)

// List writes the list of a part. Its borders depend on the names, so a list in
// which little has changed consists of mostly the same pieces.
type List struct {
	w     *Writer
	buf   bytes.Buffer
	first Path
	n     int
	out   []Leaf
}

func (w *Writer) List() *List { return &List{w: w} }

func (l *List) Add(f File) error {
	if len(f.Pieces) > deepMin && !f.Deep {
		var deep []ID
		for part := range slices.Chunk(f.Pieces, pieceMax/len(ID{})) {
			id, err := l.w.Piece(Lists, slices.Concat(raws(part)...))
			if err != nil {
				return err
			}
			deep = append(deep, id)
		}
		f.Pieces, f.Deep = deep, true
	}
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if l.buf.Len()+len(b) > pieceMax-1 {
		if err := l.flush(); err != nil {
			return err
		}
	}
	if l.n == 0 {
		l.first = f.Path
	}
	l.buf.Write(b)
	l.buf.WriteByte('\n')
	l.n++
	h := fnv.New32a()
	h.Write([]byte(f.Path))
	if n := l.buf.Len(); n >= leafMax || n >= leafMin && h.Sum32()%512 == 0 {
		return l.flush()
	}
	return nil
}

func raws(ids []ID) [][]byte {
	out := make([][]byte, len(ids))
	for i := range ids {
		out[i] = ids[i][:]
	}
	return out
}

func (l *List) flush() error {
	if l.n == 0 {
		return nil
	}
	id, err := l.w.Piece(Lists, l.buf.Bytes())
	if err != nil {
		return err
	}
	l.out = append(l.out, Leaf{l.first, id, l.n})
	l.buf.Reset()
	l.n = 0
	return nil
}

func (l *List) End() ([]Leaf, error) {
	err := l.flush()
	return l.out, err
}

// from is the first leaf in which path could stand.
func from(l []Leaf, path Path) int {
	return max(0, sort.Search(len(l), func(i int) bool { return path.Before(l[i].First) })-1)
}

func parseLeaf(raw []byte, fn func(File) (bool, error)) (bool, error) {
	for len(raw) > 0 {
		line, rest, _ := bytes.Cut(raw, []byte{'\n'})
		raw = rest
		var f File
		if err := json.Unmarshal(line, &f); err != nil {
			return false, ErrDamaged
		}
		if more, err := fn(f); !more || err != nil {
			return false, err
		}
	}
	return true, nil
}
