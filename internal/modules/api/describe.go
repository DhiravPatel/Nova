package api

import (
	"encoding"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
)

// The description follows OpenAPI 3.1. It is made from the registered actions
// and the Go types of their inputs and answers. Nobody writes it by hand, so it
// cannot say anything else than the program does (API-01, API-07).

// MainVersion is part of every address. Within it nothing is removed and
// nothing changes its meaning.
const MainVersion = "1"

// Schema is the part of JSON Schema that Go types need.
type Schema struct {
	Ref        string             `json:"$ref,omitempty"`
	Type       any                `json:"type,omitempty"` // a word, or a list with "null"
	Format     string             `json:"format,omitempty"`
	Items      *Schema            `json:"items,omitempty"`
	Properties map[string]*Schema `json:"properties,omitempty"`
	Required   []string           `json:"required,omitempty"`
	Additional *Schema            `json:"additionalProperties,omitempty"`
	AnyOf      []*Schema          `json:"anyOf,omitempty"`
}

type Document struct {
	OpenAPI    string                          `json:"openapi"`
	Info       Info                            `json:"info"`
	Servers    []Server                        `json:"servers"`
	Security   []map[string][]string           `json:"security"`
	Tags       []Tag                           `json:"tags"`
	Paths      map[string]map[string]Operation `json:"paths"`
	Components Components                      `json:"components"`
}

type Info struct {
	Title       string `json:"title"`
	Version     string `json:"version"`
	Description string `json:"description"`
}

type Server struct {
	URL string `json:"url"`
}

type Tag struct {
	Name string `json:"name"`
}

type Components struct {
	Schemas         map[string]*Schema        `json:"schemas"`
	SecuritySchemes map[string]map[string]any `json:"securitySchemes"`
}

type Operation struct {
	ID          string              `json:"operationId"`
	Summary     string              `json:"summary"`
	Tags        []string            `json:"tags"`
	Deprecated  bool                `json:"deprecated,omitempty"`
	RequestBody *Body               `json:"requestBody,omitempty"`
	Parameters  []Parameter         `json:"parameters,omitempty"`
	Responses   map[string]Response `json:"responses"`
	Nova        Facts               `json:"x-nova"`
}

type Parameter struct {
	Name     string           `json:"name"`
	In       string           `json:"in"`
	Required bool             `json:"required"`
	Content  map[string]Media `json:"content"`
}

type Media struct {
	Schema *Schema `json:"schema"`
}

type Body struct {
	Required bool             `json:"required"`
	Content  map[string]Media `json:"content"`
}

type Response struct {
	Description string           `json:"description"`
	Content     map[string]Media `json:"content,omitempty"`
}

// Facts are what OpenAPI has no word for.
type Facts struct {
	Feature    string `json:"feature"`
	Permission string `json:"permission"`
	Risk       string `json:"risk"`
	// Confirm is true if the name of the object has to be repeated.
	Confirm bool         `json:"confirm"`
	State   string       `json:"state"` // stable, trial, ending
	Ends    *core.Ending `json:"ends,omitempty"`
	Errors  []string     `json:"errors"`
}

// fileStreams are the streams that are ordinary downloads and uploads. All
// other streams need the live channel, which programs do not have.
var fileStreams = map[string]string{
	"backups.database.fetch": "down", "databases.export": "down", "databases.import.rejected": "down", "files.download": "down", "releases.log.save": "down",
	"editor.draft.store": "up", "files.upload.pack": "up", "files.upload.piece": "up",
}

func state(a core.Action) string {
	switch {
	case a.Ends != nil:
		return "ending"
	case a.Trial:
		return "trial"
	}
	return "stable"
}

// Public tells whether an action belongs to the interface for programs.
func Public(a core.Action) bool {
	return a.ForPrograms() && (!a.Streams() || fileStreams[a.Name] != "")
}

func confirms(a core.Action) bool { return !a.NoConfirm && a.Risk >= core.Disrupt }

func errorsOf(feature string) []string {
	out := []string{}
	for code := range catalog.Errors {
		if strings.HasPrefix(code, feature+"-") {
			out = append(out, code)
		}
	}
	slices.Sort(out)
	return out
}

// Describe builds the description of a kernel.
func Describe(k *core.Kernel) *Document {
	b := &builder{out: map[string]*Schema{}, names: map[reflect.Type]string{}}
	d := &Document{OpenAPI: "3.1.0", Servers: []Server{{"/"}}, Security: []map[string][]string{{"token": {}}}, Tags: []Tag{}, Paths: map[string]map[string]Operation{},
		Info: Info{Title: "NOVA", Version: k.Version, Description: "The interface for programs. Every function has the same rights, checks and records as on the screen. Fields that you do not know can appear at any time: ignore them."}}
	in, out := k.Inputs(), k.Outputs()
	fail := Response{Description: "An error with a fixed form: a number, a sentence and the next step.", Content: jsonOf(b.named("Error", reflect.TypeFor[errorForm]()))}
	tags := map[string]bool{}
	for _, a := range k.Actions() {
		if !Public(a) {
			continue
		}
		f := catalog.Features[a.Feature]
		tags[f.Module] = true
		op := Operation{ID: a.Name, Summary: f.Title, Tags: []string{f.Module}, Deprecated: a.Ends != nil, Responses: map[string]Response{"default": fail},
			Nova: Facts{Feature: a.Feature, Permission: a.Permission, Risk: a.Risk.String(), Confirm: confirms(a), State: state(a), Ends: a.Ends, Errors: errorsOf(a.Feature)}}
		input := b.of(in[a.Name])
		method, path := "post", "/api/v1/wish/"+a.Name
		if kind := fileStreams[a.Name]; a.Streams() {
			path = "/api/v1/" + kind + "/" + a.Name
			op.Parameters = []Parameter{{Name: "input", In: "query", Required: true, Content: jsonOf(input)}}
			bytes := map[string]Media{"application/octet-stream": {&Schema{Type: "string", Format: "binary"}}}
			if kind == "down" {
				method = "get"
				op.Responses["200"] = Response{Description: "The file.", Content: bytes}
			} else {
				op.RequestBody = &Body{Required: true, Content: bytes}
				op.Responses["200"] = Response{Description: "The answer.", Content: jsonOf(answer(&Schema{}))}
			}
		} else {
			body := &Schema{Type: "object", Properties: map[string]*Schema{"input": input, "idem": {Type: "string"}}}
			if op.Nova.Confirm {
				body.Properties["confirm"] = &Schema{Type: "object", Properties: map[string]*Schema{"object": {Type: "string"}}, Required: []string{"object"}}
				body.Required = []string{"confirm"}
			}
			op.RequestBody = &Body{Required: true, Content: jsonOf(body)}
			op.Responses["200"] = Response{Description: "The answer.", Content: jsonOf(answer(b.of(out[a.Name])))}
		}
		d.Paths[path] = map[string]Operation{method: op}
	}
	for t := range tags {
		d.Tags = append(d.Tags, Tag{t})
	}
	slices.SortFunc(d.Tags, func(a, b Tag) int { return strings.Compare(a.Name, b.Name) })
	d.Components = Components{Schemas: b.out, SecuritySchemes: map[string]map[string]any{"token": {"type": "http", "scheme": "bearer"}}}
	return d
}

type errorForm struct {
	Error struct {
		Code    string         `json:"code"`
		Status  int            `json:"status"`
		Message string         `json:"message"`
		Work    string         `json:"work,omitempty"`
		Next    string         `json:"next,omitempty"`
		Detail  string         `json:"detail,omitempty"`
		Data    map[string]any `json:"data,omitempty"`
	} `json:"error"`
}

func jsonOf(s *Schema) map[string]Media { return map[string]Media{"application/json": {s}} }

func answer(s *Schema) *Schema {
	return &Schema{Type: "object", Properties: map[string]*Schema{"data": s}, Required: []string{"data"}}
}

type builder struct {
	out   map[string]*Schema
	names map[reflect.Type]string
}

var (
	textual = reflect.TypeFor[encoding.TextMarshaler]()
	special = reflect.TypeFor[json.Marshaler]()
	moment  = reflect.TypeFor[time.Time]()
	raw     = reflect.TypeFor[json.RawMessage]()
)

func is(t, form reflect.Type) bool {
	return t.Implements(form) || reflect.PointerTo(t).Implements(form)
}

func (b *builder) of(t reflect.Type) *Schema {
	if t == nil {
		return &Schema{}
	}
	switch {
	case t == moment:
		return &Schema{Type: "string", Format: "date-time"}
	case t == raw:
		return &Schema{}
	case t.Kind() == reflect.Pointer:
		return maybe(b.of(t.Elem()))
	case is(t, special):
		// Its own form of writing. Most of them are names that are written as a
		// text, but only the value itself knows.
		if t.Kind() == reflect.String {
			return &Schema{Type: "string"}
		}
		return &Schema{}
	case is(t, textual):
		return &Schema{Type: "string"}
	}
	switch t.Kind() {
	case reflect.Bool:
		return &Schema{Type: "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return &Schema{Type: "integer"}
	case reflect.Float32, reflect.Float64:
		return &Schema{Type: "number"}
	case reflect.String:
		return &Schema{Type: "string"}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return &Schema{Type: "string", Format: "byte"}
		}
		return &Schema{Type: "array", Items: b.of(t.Elem())}
	case reflect.Map:
		return &Schema{Type: "object", Additional: b.of(t.Elem())}
	case reflect.Struct:
		if t.Name() == "" || strings.Contains(t.Name(), "[") {
			s := &Schema{}
			b.fill(s, t)
			return s
		}
		return b.named("", t)
	}
	return &Schema{} // any
}

func maybe(s *Schema) *Schema {
	switch t := s.Type.(type) {
	case string:
		n := *s
		n.Type = []string{t, "null"}
		return &n
	case nil:
		if s.Ref != "" {
			return &Schema{AnyOf: []*Schema{s, {Type: "null"}}}
		}
	}
	return s
}

// named puts a type among the components, once.
func (b *builder) named(name string, t reflect.Type) *Schema {
	if name == "" {
		name = b.names[t]
	}
	if name == "" {
		_, pkg, _ := cutLast(t.PkgPath(), "/")
		base := pkg + "." + t.Name()
		name = base
		// Two packages can have the same last name.
		for i := 2; b.out[name] != nil; i++ {
			name = base + strings.Repeat("_", i-1)
		}
	}
	if b.names[t] == "" {
		b.names[t] = name
		s := &Schema{}
		b.out[name] = s // before its fields, which can name it again
		b.fill(s, t)
	}
	return &Schema{Ref: "#/components/schemas/" + name}
}

func cutLast(s, sep string) (before, after string, ok bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return "", s, false
	}
	return s[:i], s[i+len(sep):], true
}

func (b *builder) fill(s *Schema, t reflect.Type) {
	s.Type, s.Properties = "object", map[string]*Schema{}
	b.fields(s, t)
	slices.Sort(s.Required)
}

func (b *builder) fields(s *Schema, t reflect.Type) {
	for f := range t.Fields() {
		tag, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if tag == "-" && opts == "" {
			continue
		}
		if f.Anonymous && tag == "" {
			e := f.Type
			if e.Kind() == reflect.Pointer {
				e = e.Elem()
			}
			if e.Kind() == reflect.Struct && !is(e, special) {
				b.fields(s, e)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if tag == "" {
			tag = f.Name
		}
		s.Properties[tag] = b.of(f.Type)
		if !strings.Contains(opts, "omitempty") && !strings.Contains(opts, "omitzero") && !slices.Contains(s.Required, tag) {
			s.Required = append(s.Required, tag)
		}
	}
}
