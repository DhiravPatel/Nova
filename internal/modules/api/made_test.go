package api

import (
	"reflect"

	"github.com/nova-desktop/nova/internal/core"
)

// made is the description of one function with these forms.
func made(in, out any, permission string, risk core.Risk) *Document {
	b := &builder{out: map[string]*Schema{}, names: map[reflect.Type]string{}}
	a := core.Action{Name: "tst.it", Permission: permission, Risk: risk}
	body := &Schema{Type: "object", Properties: map[string]*Schema{"input": b.of(reflect.TypeOf(in))}}
	op := Operation{ID: a.Name, RequestBody: &Body{Content: jsonOf(body)}, Responses: map[string]Response{"200": {Content: jsonOf(answer(b.of(reflect.TypeOf(out))))}},
		Nova: Facts{Permission: permission, Confirm: confirms(a), State: "stable"}}
	return &Document{Paths: map[string]map[string]Operation{"/api/v1/wish/tst.it": {"post": op}}, Components: Components{Schemas: b.out}}
}
