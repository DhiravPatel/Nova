package dom

import (
	"fmt"
	"testing"

	"github.com/nova-desktop/nova/internal/entrance"
)

// BenchmarkRouteBesideMany changes a route of an address with 50,000 redirects.
func BenchmarkRouteBesideMany(b *testing.B) {
	k := start(b)
	a := k.connected("shop.example")
	l := make([]Redirect, entrance.MaxRedirects)
	for i := range l {
		l[i] = Redirect{From: fmt.Sprintf("/old/%05d", i), To: fmt.Sprintf("/new/%05d", i)}
	}
	k.own.Do("domains.redirects.set", M{"id": a.ID, "name": a.Name, "add": []M{}, "remove": []string{}, "all": l}, a.Name, nil)
	k.w.do(func() { k.w.listen[4000] = true })
	n := 0
	for b.Loop() {
		n++
		k.setRoutes(a, route(a.Routes[0].ID, "/", 3000+n%2*1000))
	}
}
