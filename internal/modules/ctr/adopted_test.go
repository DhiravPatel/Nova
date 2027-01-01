package ctr

import (
	"testing"

	"github.com/nova-desktop/nova/internal/core"
)

// notes plays the module that keeps what was adopted.
type notes map[string]core.Object

func (n notes) Placed(kind, location string) (core.Object, bool) {
	o, ok := n[kind+" "+location]
	return o, ok
}
func (notes) OnChange(func()) {}

// An open window shows the mark without a reload.
func TestINS13_T11_AdoptedContainersAreMarked(t *testing.T) {
	k, m, s := setup(t)
	s.add("a", "shop-web-1", "shop", "web")
	s.add("b", "mailer", "", "")
	connect(k, "full")
	w := watch(t, k)
	w.state("mailer", Running)
	n := notes{"containers docker/stack/shop": {Kind: "project", ID: "p1", Name: "Shop", Project: "p1"}}
	k.Provide("ins.found", n)
	m.remark()
	w.until("the mark", func() bool {
		r := w.rows["shop-web-1"]
		return r.Adopted != nil && r.Adopted.Name == "Shop" && w.rows["mailer"].Adopted == nil
	})
}
