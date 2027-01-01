package upd

import (
	"strings"
	"testing"
)

func someMarks() *marks {
	m := newMarks(map[string]bool{"upd.check": true})
	m.same("person", "Anna Lee", "anna", "alee")
	m.same("project", "shop")
	m.same("server", "falcon")
	return m
}

func TestUPD10_MarksAreTheSameEverywhere(t *testing.T) {
	m := someMarks()
	for in, want := range map[string]string{
		"Anna Lee signed in as alee":                                    "[person 1] signed in as [person 1]",
		"plan for banana":                                               "plan for banana",
		"open /home/anna/My Project/x.txt: no such file":                "open [path 1]: no such file",
		"again /home/anna/My Project/x.txt: gone":                       "again [path 1]: gone",
		"dial tcp 203.0.113.7:443: refused":                             "dial tcp [address 1]:443: refused",
		"to 203.0.113.7.":                                               "to [address 1].",
		"from 2001:db8::7":                                              "from [address 2]",
		"127.0.0.1:8443 and ::1 stay":                                   "127.0.0.1:8443 and ::1 stay",
		"nova-core.service and upd.check and version 1.2.3-beta.4 stay": "nova-core.service and upd.check and version 1.2.3-beta.4 stay",
		"GET https://shop.example.org/a":                                "GET https:[path 2]",
		"mail to someone@example.org":                                   "mail to [mail 1]",
		"host www.example.org":                                          "host [address 3]",
		"The file “letter to mum.odt” is gone":                          "The file [name 1] is gone",
		"on FALCON": "on [server 1]",
		"/usr/bin/nova and /run/nova/worker-alee.sock": "",
		"02:42:ac:11:00:02":                            "",
	} {
		got := m.clean(in)
		if want == "" {
			if strings.Contains(got, "alee") || strings.Contains(got, "02:42") {
				t.Errorf("%q → %q", in, got)
			}
			continue
		}
		// The numbers depend on the order, which is random here.
		if digits(got) != digits(want) {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
	if a, b := m.clean("/srv/a"), m.clean("x /srv/a"); "x "+a != b {
		t.Errorf("%q and %q", a, b)
	}
}

func digits(s string) string {
	return marked.ReplaceAllStringFunc(s, func(x string) string { k, _, _ := strings.Cut(x, " "); return k + " n]" })
}

func FuzzMarks(f *testing.F) {
	for _, s := range []string{"a /home/anna/x: y", "“anna”", "~/x ./y /", "[person 9] anna", "//", "1.2.3.4:x", "anna@falcon /srv/shop/..."} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := someMarks().clean("x=" + s + " anna falcon 198.51.100.4 done")
		if strings.Contains(out, "anna falcon") || strings.Contains(out, "198.51.100.4") {
			t.Fatalf("%q → %q", s, out)
		}
	})
}
