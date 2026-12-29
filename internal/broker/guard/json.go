package guard

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
)

type field struct {
	key string
	raw json.RawMessage
}

var errShape = errors.New("not an object with different names")

// object reads one level of a JSON object. A name that appears twice is an
// error, because two readers could choose different ones.
func object(b []byte) ([]field, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, end(d)
	}
	if t != json.Delim('{') {
		return nil, errShape
	}
	var out []field
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return nil, err
		}
		f := field{key: k.(string)}
		if err := d.Decode(&f.raw); err != nil {
			return nil, err
		}
		if slices.ContainsFunc(out, func(o field) bool { return o.key == f.key }) {
			return nil, errShape
		}
		out = append(out, f)
	}
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	return out, end(d)
}

func end(d *json.Decoder) error {
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errShape
	}
	return nil
}

// empty reports a value that says nothing: null, "", 0, false, [] or {}.
func empty(raw json.RawMessage) bool {
	switch string(bytes.TrimSpace(raw)) {
	case "", "null", `""`, "0", "false", "[]", "{}":
		return true
	}
	return false
}

type check func(j *judge, setting string, raw json.RawMessage)

// table lists the settings of one level. A name that is missing, also one that
// differs only in capital letters, is unknown.
type table map[string]check

func (j *judge) walk(at string, raw []byte, t table) {
	fields, err := object(raw)
	if err != nil {
		j.unknown(at, raw)
		return
	}
	if at != "" {
		at += "."
	}
	for _, f := range fields {
		switch c, ok := t[f.key]; {
		case ok && c == nil: // known and harmless with any value
		case ok:
			c(j, at+f.key, f.raw)
		case j.Existing && empty(f.raw):
			// A newer engine lists settings that this container does not use.
		default:
			j.unknown(at+f.key, f.raw)
		}
	}
}

// as gives fn the value in its type. A value of another type is unknown.
func as[T any](fn func(j *judge, setting string, v T)) check {
	return func(j *judge, setting string, raw json.RawMessage) {
		var v T
		if err := json.Unmarshal(raw, &v); err != nil {
			j.unknown(setting, raw)
			return
		}
		fn(j, setting, v)
	}
}

// each calls fn for every text of a list.
func each(fn func(j *judge, setting, v string)) check {
	return as(func(j *judge, setting string, l []string) {
		for _, v := range l {
			fn(j, setting, v)
		}
	})
}
