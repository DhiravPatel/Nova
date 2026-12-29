package unit

import (
	"bufio"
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

// ParseEnv reads the usual form of a .env file. Nothing is replaced or run
// inside of values.
func ParseEnv(r io.Reader) (names []string, values map[string]string) {
	values = map[string]string{}
	s := bufio.NewScanner(io.LimitReader(r, EnvMax))
	s.Buffer(nil, EnvMax)
	for s.Scan() {
		l := strings.TrimSpace(s.Text())
		l = strings.TrimSpace(strings.TrimPrefix(l, "export "))
		k, v, ok := strings.Cut(l, "=")
		k = strings.TrimSpace(k)
		if !ok || strings.HasPrefix(l, "#") || !EnvName(k) {
			continue
		}
		v = strings.TrimSpace(v)
		switch {
		case len(v) > 1 && (v[0] == '"' || v[0] == '\'' || v[0] == '`') && strings.IndexByte(v[1:], v[0]) >= 0:
			q := v[0]
			v = v[1 : 1+strings.LastIndexByte(v[1:], q)]
			if q == '"' {
				v = strings.NewReplacer(`\n`, "\n", `\"`, `"`, `\\`, `\`).Replace(v)
			}
		default:
			if i := strings.Index(v, " #"); i >= 0 {
				v = strings.TrimSpace(v[:i])
			}
		}
		if strings.ContainsRune(v, 0) {
			continue
		}
		if _, dup := values[k]; !dup {
			names = append(names, k)
		}
		values[k] = v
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
