package dom

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
)

func (b *bed) upload(who coretest.Caller, id, text string) (out tableRead, err error) {
	b.T.Helper()
	s := who.Stream("domains.redirects.read", M{"id": id})
	for len(text) > 0 { // in pieces, as a browser does
		n := min(len(text), 64<<10)
		if _, err := s.Write([]byte(text[:n])); err != nil {
			break // refused already
		}
		text = text[n:]
	}
	_ = s.CloseSend()
	f, err := s.Recv()
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(f.Message, &out)
}

func (b *bed) redirect(a Address, from, to string) redirectsOut {
	b.T.Helper()
	var out redirectsOut
	b.own.Do("domains.redirects.set", M{"id": a.ID, "name": a.Name, "add": []M{{"from": from, "to": to, "permanent": true}}, "remove": []string{}}, a.Name, &out)
	return out
}

func TestDOM06_T01_T02_T04_LoopsAndChains(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	b.redirect(a, "/b", "/c")
	if out := b.redirect(a, "/a", "/b"); out.Count != 2 || out.Chains != 1 {
		t.Fatalf("%+v", out)
	}
	for _, x := range b.site(a.ID).Redirects {
		if x.To != "/c" {
			t.Errorf("%+v goes over a second step", x)
		}
	}
	f := b.own.Refused("domains.redirects.set", M{"id": a.ID, "name": a.Name, "add": []M{{"from": "/c", "to": "/a", "permanent": false}}, "remove": []string{}}, a.Name, "DOM-06-E1")
	if f.Message != "This rule would send visitors in a circle." || f.Data["from"] == nil {
		t.Fatalf("%+v", f)
	}
	var l looked
	b.own.Do("domains.routes.look", M{"id": a.ID, "routes": a.Routes, "url": "https://shop.example/a?x=1&y=2"}, "", &l)
	if l.Answer == nil || l.Answer.Target != "https://shop.example/c?x=1&y=2" && l.Answer.Target != "/c?x=1&y=2" {
		t.Fatalf("%+v", l.Answer)
	}
}

func TestDOM06_T03_T05_T06_Import(t *testing.T) {
	b := start(t)
	a := b.connected("shop.example")
	u16 := []byte{0xff, 0xfe}
	for _, c := range utf16.Encode([]rune("/old\t/new\r\n")) {
		u16 = binary.LittleEndian.AppendUint16(u16, c)
	}
	for what, x := range map[string]struct {
		text     string
		n, wrong int
	}{
		"csv with titles":   {"Old URL,New URL,Status\nhttps://shop.example/a,https://shop.example/b,301\n/c,/d,302\n", 2, 0},
		"other order":       {"Target;Source\n/new;/old\n", 1, 0},
		"tabs":              {"/a\t/b\n/c\t/d", 2, 0},
		"two columns":       {"# list\n\n/a   /b\n", 1, 0},
		"quotes":            {"from,to\n\"/a,b\",\"/x\"\"y\"\n", 0, -1},
		"mark and returns":  {"\ufeff/a,/b\r/c,/d\r", 2, 0},
		"utf-16":            {string(u16), 1, 0},
		"foreign and twice": {"/a,/b\n/a,/c\nhttps://other.example/x,/y\n/only\n/z,/z\n", 1, 4},
		"broken letters":    {"/a,/b\n/\xff,/c\n", 1, 1},
	} {
		out, err := b.upload(b.own, a.ID, x.text)
		if x.wrong >= 0 && (err != nil || out.Redirects != x.n || len(out.Problems) != x.wrong) {
			t.Errorf("%s: %+v %v", what, out, err)
		}
	}
	for what, text := range map[string]string{"DOM-TABLE-EMPTY": "a word\n", "DOM-TABLE-TOO-LARGE": strings.Repeat("/a,/b\n", tableBytes/6+2)} {
		if _, err := b.upload(b.own, a.ID, text); fault.From(err).Code != what {
			t.Errorf("%s: %v", what, err)
		}
	}
	if _, err := b.upload(b.As("Developer"), a.ID, "/a,/b\n"); fault.From(err).Code != "NO-PERMISSION" {
		t.Error(err)
	}
	out, _ := b.upload(b.own, a.ID, "/a,/b\n/b,/a\n")
	if len(out.Loops) == 0 {
		t.Errorf("%+v", out)
	}
	set := func(tok string) M {
		return M{"id": a.ID, "name": a.Name, "add": []M{}, "remove": []string{}, "token": tok}
	}
	b.own.Refused("domains.redirects.set", set(out.Token), a.Name, "DOM-06-E1")
	b.As("Administrator").Refused("domains.redirects.set", set(out.Token), a.Name, "DOM-TABLE-GONE")
	b.w.pass(tableLife + time.Minute)
	b.own.Refused("domains.redirects.set", set(out.Token), a.Name, "DOM-TABLE-GONE")
	for _, x := range []M{{"from": "", "to": "/a"}, {"from": "/a\nb", "to": "/x"}, {"from": "/a", "to": "javascript:alert(1)"}, {"from": "/a", "to": "//evil\r\nX: y"}} {
		x["permanent"] = false
		if _, err := b.own.Try("domains.redirects.set", M{"id": a.ID, "name": a.Name, "add": []M{x}, "remove": []string{}}, a.Name); err == nil {
			t.Errorf("%v was accepted", x)
		}
	}
}

func TestDOM06_T07_T08_FiftyThousand(t *testing.T) {
	dir, w := dirWithKey(t), newWorld(t)
	w.patience = entry.Patience - 4*time.Second // as in the product: this state is large
	b := startIn(t, dir, w)
	a := b.connected("shop.example")
	var s strings.Builder
	s.WriteString("from,to\n")
	for i := range entrance.MaxRedirects {
		fmt.Fprintf(&s, "/old/%05d,/new/%05d\n", i, i)
	}
	began := time.Now()
	out, err := b.upload(b.own, a.ID, s.String())
	if err != nil || out.Redirects != entrance.MaxRedirects || len(out.Problems) != 0 {
		t.Fatal(out.Redirects, out.Problems, err)
	}
	read := time.Since(began)
	began = time.Now()
	b.own.Do("domains.redirects.set", M{"id": a.ID, "name": a.Name, "add": []M{}, "remove": []string{}, "token": out.Token}, a.Name, nil)
	t.Log("read in", read, "in force after", time.Since(began))
	if n := len(b.site(a.ID).Redirects); n != entrance.MaxRedirects {
		t.Fatal(n)
	}
	b.w.do(func() { b.w.listen[4000] = true })
	t.Log("a route beside them changes in", b.setRoutes(a, route(a.Routes[0].ID, "/", 4000)).TookMs, "ms")
	var p redirectPage
	b.own.Do("domains.redirects.find", M{"id": a.ID, "text": "/old/499", "limit": 10}, "", &p)
	if p.Total != 100 || len(p.Redirects) != 10 || p.Redirects[0].From != "/old/49900" {
		t.Fatal(p.Total, len(p.Redirects))
	}
	b.own.Do("domains.redirects.find", M{"id": a.ID, "after": p.Redirects[9].From, "limit": 1}, "", &p)
	if p.Redirects[0].From != "/old/49910" {
		t.Fatalf("%+v", p.Redirects)
	}
	b.own.Do("domains.redirects.find", M{"id": a.ID, "text": "%"}, "", &p)
	if p.Total != 0 {
		t.Fatal("% is a letter, not a pattern")
	}
	_ = b.Close()
	b = startIn(t, dir, w)
	var v versionsOut
	b.own.Do("domains.versions", M{"id": a.ID}, "", &v)
	b.own.Do("domains.versions.back", M{"id": a.ID, "name": a.Name, "version": v.Versions[len(v.Versions)-1].Version}, a.Name, nil)
	if n := len(b.site(a.ID).Redirects); n != 0 {
		t.Fatal(n)
	}
}
