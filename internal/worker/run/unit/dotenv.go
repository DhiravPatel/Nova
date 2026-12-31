package unit

import (
	"io"
	"os"
	"strings"
)

// EnvMax is the largest file of variables that is read.
const EnvMax = 256 << 10

// EnvName reports whether a name of a variable is usable everywhere.
func EnvName(k string) bool {
	for i, r := range k {
		if fits := r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9'; !fits {
			return false
		}
	}
	return k != "" && len(k) <= 200
}

// EnvEntry is one variable of a file.
type EnvEntry struct {
	Name  string
	Value string
	Line  int
}

// EnvEntries reads the usual form of a .env file. Nothing is replaced or run
// inside of values. A value in quotes may have several lines. wrong are the
// lines that are neither empty, nor a remark, nor a complete variable.
func EnvEntries(text string) (list []EnvEntry, wrong []int) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		at, l := i+1, strings.TrimSpace(lines[i])
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		k, v, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(l, "export ")), "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || !EnvName(k) || strings.ContainsRune(v, 0) {
			wrong = append(wrong, at)
			continue
		}
		if v != "" && strings.ContainsRune("\"'`", rune(v[0])) {
			q := v[0]
			end := strings.LastIndexByte(v[1:], q)
			if end < 0 {
				// It goes on in the next lines, or a quotation mark is missing.
				long := v[1:]
				for n := i + 1; n < len(lines) && end < 0; n++ {
					long += "\n"
					if c := closing(lines[n], q); c >= 0 {
						long += lines[n][:c]
						v, end, i = string(q)+long, len(long), n
					} else {
						long += lines[n]
					}
				}
			}
			if end < 0 {
				wrong = append(wrong, at)
				list = append(list, EnvEntry{k, v, at})
				continue
			}
			v = v[1 : 1+end]
			if q == '"' {
				v = strings.NewReplacer(`\n`, "\n", `\"`, `"`, `\\`, `\`).Replace(v)
			}
		} else if n := strings.Index(v, " #"); n >= 0 {
			v = strings.TrimSpace(v[:n])
		}
		list = append(list, EnvEntry{k, v, at})
	}
	return list, wrong
}

// closing finds the mark that ends a value of several lines: only a remark may
// follow it.
func closing(l string, q byte) int {
	i := strings.LastIndexByte(l, q)
	if i < 0 || i > 0 && q == '"' && l[i-1] == '\\' {
		return -1
	}
	if rest := strings.TrimSpace(l[i+1:]); rest != "" && rest[0] != '#' {
		return -1
	}
	return i
}

// ParseEnv returns the variables of a file; the last value of a name counts.
func ParseEnv(r io.Reader) (names []string, values map[string]string) {
	values = map[string]string{}
	b, _ := io.ReadAll(io.LimitReader(r, EnvMax))
	list, _ := EnvEntries(string(b))
	for _, e := range list {
		if _, dup := values[e.Name]; !dup {
			names = append(names, e.Name)
		}
		values[e.Name] = e.Value
	}
	return names, values
}

func readEnv(path string) map[string]string {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return nil
	}
	_, v := ParseEnv(f)
	return v
}
