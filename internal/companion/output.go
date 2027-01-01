package companion

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/modules/api"
)

func (r *run) say(format string, args ...any) {
	// Lines are made here, values are cleaned.
	for i, a := range args {
		if s, ok := a.(string); ok {
			args[i] = safe(s)
		}
	}
	fmt.Fprintf(r.Out, format+"\n", args...)
}

// json writes the fixed form for programs: the answer itself, in one line.
func (r *run) json(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(r.Out, hide(string(b)))
	return err
}

// fields keeps the order in which the server sends them.
type field struct {
	name  string
	value json.RawMessage
}

func fieldsOf(raw json.RawMessage) (out []field, ok bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	for d.More() {
		t, err := d.Token()
		name, isText := t.(string)
		if err != nil || !isText {
			return nil, false
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, false
		}
		out = append(out, field{name, v})
	}
	return out, true
}

// cell is a value in the words of people.
func cell(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	switch v := v.(type) {
	case nil:
		return "-"
	case string:
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return t.Local().Format("2006-01-02 15:04")
		}
		return safe(v)
	case bool:
		if v {
			return "yes"
		}
		return "no"
	case float64:
		return string(bytes.TrimSpace(raw))
	case map[string]any:
		if s, ok := v["name"].(string); ok && s != "" {
			return safe(s)
		}
	case []any:
		if len(v) == 0 {
			return "-"
		}
		var l []string
		for _, x := range v {
			s, ok := x.(string)
			if !ok {
				return fmt.Sprintf("%d entries", len(v))
			}
			l = append(l, safe(s))
		}
		return strings.Join(l, ", ")
	}
	return safe(string(raw))
}

// show prints an answer: for programs as it came, for people as a table.
func (r *run) show(v any) error {
	if r.programs() {
		return r.json(v)
	}
	if d, ok := v.(*api.Detail); ok {
		r.help(d)
		return nil
	}
	raw, ok := v.(json.RawMessage)
	if !ok {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		raw = b
	}
	raw = bytes.TrimSpace(raw)
	if l, ok := fieldsOf(raw); ok {
		if len(l) == 0 {
			r.say("Done.")
			return nil
		}
		// An answer that is only a list in a wrapping is shown as the list.
		if len(l) == 1 && bytes.HasPrefix(l[0].value, []byte("[")) {
			return r.show(l[0].value)
		}
		var rows [][2]string
		for _, f := range l {
			rows = append(rows, [2]string{f.name, cell(f.value)})
		}
		r.pairs(rows)
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil || raw[0] != '[' {
		if s := cell(raw); s != "-" {
			r.say("%s", s)
		} else {
			r.say("Done.")
		}
		return nil
	}
	if len(list) == 0 {
		r.say("Nothing here.")
		return nil
	}
	var head []string
	var rows [][]string
	for _, x := range list {
		l, ok := fieldsOf(x)
		if !ok {
			for _, y := range list {
				r.say("%s", cell(y))
			}
			return nil
		}
		row := make([]string, len(head))
		for _, f := range l {
			i := slices.Index(head, f.name)
			if i < 0 {
				if len(head) >= 7 || bytes.HasPrefix(f.value, []byte("[{")) {
					continue
				}
				i = len(head)
				head, row = append(head, f.name), append(row, "")
			}
			row[i] = cell(f.value)
		}
		rows = append(rows, row)
	}
	r.table(head, rows)
	return nil
}

func (r *run) pairs(l [][2]string) {
	w := 0
	for _, x := range l {
		w = max(w, utf8.RuneCountInString(x[0]))
	}
	for _, x := range l {
		fmt.Fprintf(r.Out, "%s  %s\n", r.bold(pad(safe(x[0]), w)), safe(x[1]))
	}
}

func pad(s string, n int) string {
	return s + strings.Repeat(" ", max(0, n-utf8.RuneCountInString(s)))
}

func (r *run) bold(s string) string {
	if !r.Colour {
		return s
	}
	return "\x1b[1m" + s + "\x1b[0m"
}

const widest = 48

func (r *run) table(head []string, rows [][]string) {
	w := make([]int, len(head))
	for i, h := range head {
		head[i] = strings.ToUpper(safe(h))
		w[i] = utf8.RuneCountInString(head[i])
	}
	for _, row := range rows {
		for i := range row {
			row[i] = safe(row[i])
			if x := []rune(row[i]); r.Table && len(x) > widest && i < len(head)-1 {
				row[i] = string(x[:widest-1]) + "…" // only on a screen
			}
			w[i] = max(w[i], utf8.RuneCountInString(row[i]))
		}
	}
	line := func(row []string, mark func(string) string) {
		var b strings.Builder
		for i := range head {
			s := ""
			if i < len(row) {
				s = row[i]
			}
			if i < len(head)-1 {
				s = pad(s, w[i]) + "  "
			}
			b.WriteString(mark(s))
		}
		fmt.Fprintln(r.Out, strings.TrimRight(b.String(), " "))
	}
	line(head, r.bold)
	for _, row := range rows {
		line(row, func(s string) string { return s })
	}
}
