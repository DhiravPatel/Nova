package coretest

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
)

// The automatic search of chapter 3.9: plant known secrets, use the module,
// and look for them in everything that NOVA writes or says.
//
//	k := coretest.New(t, fil.Register)
//	k.As("Owner").Do("my.action", In{Password: k.Plant("password")}, "", nil)
//	k.NoLeaks()
//
// NoLeaks searches every table of the records and of the events, jobs and
// their logs, all files below the data folder (also the free space of the
// databases and copies), the log of the program, and every fault that a
// Caller received. What a part outside of the kernel says is added with
// AlsoSearch.
type secrets struct {
	mu      sync.Mutex
	said    *output
	planted []plant
	places  []place
}

type plant struct{ kind, value string }
type place struct {
	name string
	text []byte
}

// output collects the log of the program.
type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) { o.mu.Lock(); defer o.mu.Unlock(); return o.b.Write(p) }
func (o *output) text() []byte                { o.mu.Lock(); defer o.mu.Unlock(); return bytes.Clone(o.b.Bytes()) }

// Plant returns a new value that nothing else contains. It has the length and
// the characters that every rule for passwords accepts.
func (k *Kit) Plant(kind string) string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		k.T.Fatal(err)
	}
	v := "Plant-" + hex.EncodeToString(b) + "+/é"
	k.PlantValue(kind, v)
	return v
}

// PlantValue is for secrets that need their own form, such as a code.
func (k *Kit) PlantValue(kind, value string) {
	if len(value) < 6 {
		k.T.Fatalf("the planted %s is too short to be found reliably", kind)
	}
	k.secrets.mu.Lock()
	defer k.secrets.mu.Unlock()
	k.planted = append(k.planted, plant{kind, value})
}

// AlsoSearch adds an output that the kernel does not know, for example what a
// program printed.
func (k *Kit) AlsoSearch(name string, text []byte) {
	k.secrets.mu.Lock()
	defer k.secrets.mu.Unlock()
	k.places = append(k.places, place{name, bytes.Clone(text)})
}

func (k *Kit) fault(action string, err error) {
	b, _ := json.Marshal(fault.From(err))
	k.AlsoSearch("fault of "+action, append(b, err.Error()...))
}

// forms are the ways in which a value may appear.
func forms(v string) map[string]string {
	out := map[string]string{v: "", hex.EncodeToString([]byte(v)): "hexadecimal", strings.ToUpper(hex.EncodeToString([]byte(v))): "hexadecimal",
		url.QueryEscape(v): "for an address", url.PathEscape(v): "for an address"}
	j, _ := json.Marshal(v)
	out[string(j[1:len(j)-1])] = "JSON"
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		for pad := range 3 {
			// Characters at the edges depend on the neighbours.
			s := enc.EncodeToString([]byte(strings.Repeat("x", pad) + v))
			from, to := []int{0, 2, 3}[pad], len(s)
			if (pad+len(v))%3 != 0 {
				to--
			}
			out[s[from:to]] = "base64"
		}
	}
	return out
}

// Leaks lists every place that contains a planted value.
func (k *Kit) Leaks() []string {
	k.T.Helper()
	k.secrets.mu.Lock()
	planted, places := k.planted, append([]place{{"log of the program", k.said.text()}}, k.places...)
	k.secrets.mu.Unlock()
	if len(planted) == 0 {
		k.T.Fatal("nothing was planted")
	}
	places = append(places, tables(k, "records", k.Records)...)
	places = append(places, tables(k, "events", k.Volatile)...)
	err := filepath.WalkDir(k.Dirs.State, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil //nolint:nilerr // a file may vanish meanwhile
		}
		b, err := os.ReadFile(p) //nolint:gosec // nobody without rights can change this tree
		if err != nil {
			return nil //nolint:nilerr // as above
		}
		rel, _ := filepath.Rel(k.Dirs.State, p)
		places = append(places, place{"file " + rel, b})
		return nil
	})
	if err != nil {
		k.T.Fatal(err)
	}
	var out []string
	for _, p := range planted {
		for form, how := range forms(p.value) {
			for _, x := range places {
				if bytes.Contains(x.text, []byte(form)) {
					if how != "" {
						how = " (" + how + ")"
					}
					out = append(out, fmt.Sprintf("%s%s in %s", p.kind, how, x.name))
				}
			}
		}
	}
	return out
}

// NoLeaks fails the test for every planted value that is found.
func (k *Kit) NoLeaks() {
	k.T.Helper()
	for _, l := range k.Leaks() {
		k.T.Error("secret in clear text: " + l)
	}
}

func tables(k *Kit, file string, s *core.Store) (out []place) {
	k.T.Helper()
	names, err := column(s.Read(), `SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		k.T.Fatal(err)
	}
	for _, n := range names {
		rows, err := s.Read().Query(`SELECT * FROM "` + n + `"`)
		if err != nil {
			k.T.Fatal(err)
		}
		cols, _ := rows.Columns()
		var b bytes.Buffer
		vals, ptr := make([]any, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptr[i] = &vals[i]
		}
		for rows.Next() {
			if err := rows.Scan(ptr...); err != nil {
				k.T.Fatal(err)
			}
			for _, v := range vals {
				if x, ok := v.([]byte); ok {
					b.Write(x)
				} else {
					fmt.Fprint(&b, v)
				}
				b.WriteByte('\n')
			}
		}
		rows.Close()
		out = append(out, place{"table " + n + " of " + file, b.Bytes()})
	}
	return out
}

func column(db *sql.DB, q string) (out []string, err error) {
	rows, err := db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// secretFields are names of inputs that hold secrets although their name
// alone does not say so everywhere.
var secretFields = map[string]bool{"code": true, "appcode": true, "repeat": true, "ticket": true, "address": false}

// PlantInput builds an input for an action in which every field whose name
// says that it is secret holds a planted value. The other fields hold short
// harmless values. n is the number of planted fields; with 0 the action takes
// no secret.
func (k *Kit) PlantInput(action string) (in json.RawMessage, n int) {
	t, ok := k.Inputs()[action]
	if !ok {
		k.T.Fatal("no such action: " + action)
	}
	v := reflect.New(t).Elem()
	k.fill(v, action, "", 0, &n)
	b, err := json.Marshal(v.Interface())
	if err != nil {
		k.T.Fatal(action, err)
	}
	return b, n
}

func (k *Kit) fill(v reflect.Value, action, name string, depth int, n *int) {
	if depth > 6 {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() && v.CanSet() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		k.fill(v.Elem(), action, name, depth+1, n)
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Type().Field(i)
			if !f.IsExported() && !f.Anonymous { // JSON fills what an embedded struct brings
				continue
			}
			tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if tag == "" {
				tag = f.Name
			}
			k.fill(v.Field(i), action, tag, depth+1, n)
		}
	case reflect.Slice:
		if v.Type() == reflect.TypeFor[json.RawMessage]() {
			v.Set(reflect.ValueOf(json.RawMessage(`{}`)))
			return
		}
		if v.Type().Elem().Kind() == reflect.String || v.Type().Elem().Kind() == reflect.Struct {
			v.Set(reflect.MakeSlice(v.Type(), 1, 1))
			k.fill(v.Index(0), action, name, depth+1, n)
		}
	case reflect.Map:
		if v.Type().Key().Kind() == reflect.String && v.Type().Elem().Kind() == reflect.String {
			v.Set(reflect.MakeMap(v.Type()))
			*n++
			v.SetMapIndex(reflect.ValueOf("password").Convert(v.Type().Key()), reflect.ValueOf(k.Plant(action+" "+name)).Convert(v.Type().Elem()))
		}
	case reflect.String:
		if secretFields[strings.ToLower(name)] || redact.SecretName(name) {
			*n++
			v.SetString(k.Plant(action + " " + name))
			return
		}
		v.SetString("x")
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	}
}
