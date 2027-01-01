package cal

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

const node = `{"v0.12":{"start":"2015-02-06","end":"2016-12-31"},"v22":{"start":"2024-04-24","lts":"2024-10-29","maintenance":"2025-10-21","end":"2027-04-30","codename":"Jod"},"v24":{"start":"2025-05-06","end":"2028-04-30"},"v28":{"start":"2028-04-22","end":"2031-04-30"}}`
const python = `{"2.7":{"first_release":"2010-07-03","end_of_life":"2020-01-01"},"3.12":{"first_release":"2023-10-02","end_of_life":"2028-10"},"3.13":{"first_release":"2024-10-07","end_of_life":"2029-02"},"3.14":{"first_release":"2025-10-07","end_of_life":"2030-10"}}`

func TestRUN05_TheCalendarThatShips(t *testing.T) {
	c := Built()
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	if c.Checked() < "2027-01-01" {
		t.Error(c.Checked())
	}
	for lang, v := range map[string][2]string{"node": {"24.1.0", "2028-04-30"}, "python": {"3.11.9", "2027-10-31"}} {
		l, _ := c.Language(lang)
		x, ok := l.Find(LineOf(lang, v[0]))
		if !ok || x.End != v[1] || len(x.Changes) == 0 || x.Link == "" {
			t.Errorf("%+v", x)
		}
	}
}

func TestRUN05_OfficialLists(t *testing.T) {
	c, err := Official([]byte(node), "2027-02-01")
	if err != nil || len(c.Languages[0].Lines) != 3 || c.Languages[0].Lines[0].Line != "28" {
		t.Fatalf("%+v %v", c, err)
	}
	p, err := Official([]byte(python), "2027-02-01")
	if err != nil || len(p.Languages[0].Lines) != 3 || p.Languages[0].Lines[1].End != "2029-02-28" {
		t.Fatalf("%+v %v", p, err)
	}
	all := Built().With(c)
	n, _ := all.Language("node")
	if x, _ := n.Find("24"); len(x.Changes) == 0 || x.Name != "" && x.Name != "Krypton" {
		t.Errorf("%+v", x)
	}
	if all.Checked() != "2027-01-01" {
		t.Error("Python is still of the earlier day")
	}
	// A list that knows less than NOVA is an old one.
	if Built().Newer(c) {
		t.Error("an old list was taken for a new one")
	}
	for _, bad := range []string{"", "[]", "{}", `{"v22":{"end":"2027-04-30"}}`, `{"v22":{"end":"never"},"v24":{"end":"x"},"v26":{"end":"x"}}`, `{"v22":{"end":"9999-01-01"},"v24":{"end":"2028-04-30"},"v26":{"end":"2028-04-30"}}`} {
		if _, err := Official([]byte(bad), "2027-02-01"); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	if Order("3.9", "3.10") >= 0 || Order("9", "10") >= 0 {
		t.Error("the order of numbers")
	}
}

func TestRUN05_Load(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/node":
			_, _ = w.Write([]byte(node))
		case "/python":
			_, _ = w.Write([]byte(python))
		case "/away":
			http.Redirect(w, r, "http://example.invalid/", http.StatusFound)
		default:
			_, _ = w.Write([]byte("<html>"))
		}
	}))
	defer s.Close()
	x := NewSource()
	x.Node, x.Python = s.URL+"/node", s.URL+"/python"
	l, err := x.Load(context.Background())
	if err != nil || len(l) != 2 || !json.Valid(l[0]) {
		t.Fatal(l, err)
	}
	for _, p := range []string{"/away", "/other"} {
		if x.Node = s.URL + p; true {
			if _, err := x.Load(context.Background()); err == nil {
				t.Error(p)
			}
		}
	}
}
