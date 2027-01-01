package svc

import (
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
)

type notes struct{}

func (notes) Placed(kind, location string) (core.Object, bool) {
	return core.Object{Kind: "project", ID: "p1", Name: "Shop", Project: "p1"}, kind == "services" && location == "shop.service"
}

// The project of an adopted service is shown only to those who may see it.
func TestINS13_T14_AdoptedServicesShowTheirProject(t *testing.T) {
	k := coretest.New(t, func(k *core.Kernel) error {
		m := &Module{k: k}
		k.Provide("ins.found", notes{})
		core.Handle(k, core.Action{Name: "services.list", Feature: "SVC-01"}, func(c *core.Ctx, in unitIn) (Service, error) {
			s := Service{Unit: in.Unit, Can: []string{}, Triggers: []Trigger{}}
			m.placed(c, &s)
			return s, nil
		})
		return nil
	})
	k.Reaches(map[string]core.Reach{"services.list": {Mode: core.ReachItself}})
	show := func(who coretest.Caller, unit string) string {
		var s Service
		who.Do("services.list", unitIn{unit}, "", &s)
		if s.Project == nil {
			return ""
		}
		return s.Project.Name
	}
	if got := show(k.As("Viewer"), "shop.service"); got != "Shop" {
		t.Errorf("%q", got)
	}
	if got := show(k.As("Viewer"), "other.service"); got != "" {
		t.Errorf("%q", got)
	}
	other := k.Person(core.Person{ID: "x", Name: "x", Account: coretest.Account, Grants: []core.Grant{{Role: "Viewer", Scope: core.Scope{Kind: "project", ID: "p2"}}}})
	if got := show(other, "shop.service"); got != "" {
		t.Errorf("a hidden project is named: %q", got)
	}
}
