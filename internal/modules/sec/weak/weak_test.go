package weak

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/rpc"
)

const noble = "Ubuntu:24.04:LTS"

// stand is a local stand-in for both sources.
func stand(t *testing.T, h http.HandlerFunc) *source {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return &source{osv: s.URL, kev: s.URL + "/kev", client: s.Client()}
}

func call[Out any](t *testing.T, s *source, op string, in any) (Out, error) {
	t.Helper()
	b, _ := json.Marshal(in)
	r, err := s.handlers()[op](t.Context(), rpc.Peer{}, rpc.Request{Op: op, Params: b}, nil)
	o, _ := r.(Out)
	return o, err
}

func TestSEC08_T11_AsksWithNamesAndVersionsOnly(t *testing.T) {
	rounds := 0
	s := stand(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var q map[string][]map[string]any
		_ = json.Unmarshal(b, &q)
		for _, x := range q["queries"] {
			for k := range x {
				if k != "package" && k != "version" && k != "page_token" {
					t.Errorf("the question holds %q", k)
				}
			}
		}
		rounds++
		if rounds == 1 {
			fmt.Fprint(w, `{"results":[{"vulns":[{"id":"USN-1","modified":"m"}],"next_page_token":"p"},{}]}`)
			return
		}
		if len(q["queries"]) != 1 || q["queries"][0]["page_token"] != "p" {
			t.Errorf("second round: %s", b)
		}
		fmt.Fprint(w, `{"results":[{"vulns":[{"id":"../../evil","modified":"m"},{"id":"UBUNTU-CVE-2024-1","modified":"m"}]}]}`)
	})
	m, err := call[Matched](t, s, OpMatch, MatchIn{System: noble, Packages: []Package{{"openssl", "3.0.13-0ubuntu3.1"}, {"bash", "5.2"}}})
	if err != nil || len(m.Marks) != 2 || len(m.Marks[0]) != 2 || len(m.Marks[1]) != 0 {
		t.Fatalf("%+v %v", m, err)
	}
}

func TestSEC08_T12_TheNoticeOfTheDistributionCounts(t *testing.T) {
	s := stand(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/vulns/UBUNTU-CVE-2024-6387":
			fmt.Fprint(w, `{"id":"UBUNTU-CVE-2024-6387","details":"A \u001b[31mrace\nin sshd","upstream":["CVE-2024-6387"],"severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"},{"type":"Ubuntu","score":"high"}],
				"affected":[{"package":{"name":"openssh","ecosystem":"Ubuntu:22.04:LTS"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"1:8.9"}]}]},
				{"package":{"name":"openssh","ecosystem":"Ubuntu:24.04:LTS"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"1:9.6p1-3ubuntu13.3"}]}]}]}`)
		case "/v1/vulns/DEBIAN-CVE-2020-1":
			fmt.Fprint(w, `{"id":"DEBIAN-CVE-2020-1","withdrawn":"2024-01-01T00:00:00Z","affected":[{"package":{"name":"x","ecosystem":"Ubuntu:24.04:LTS"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"}]}]}]}`)
		case "/v1/vulns/USN-2":
			fmt.Fprint(w, `{"id":"USN-3"}`)
		default:
			w.WriteHeader(404)
		}
	})
	d, err := call[Details](t, s, OpDetails, DetailsIn{System: noble, IDs: []string{"UBUNTU-CVE-2024-6387", "DEBIAN-CVE-2020-1", "USN-2", "USN-404"}})
	if err != nil || len(d.Details) != 2 || len(d.Lost) != 2 {
		t.Fatalf("%+v %v", d, err)
	}
	for _, x := range d.Details {
		if x.ID == "DEBIAN-CVE-2020-1" {
			if !x.Gone || len(x.Fixed) != 0 || x.Severity != "unknown" {
				t.Errorf("%+v", x)
			}
			continue
		}
		if x.Fixed["openssh"] != "1:9.6p1-3ubuntu13.3" || x.Severity != "high" || x.Names[0] != "CVE-2024-6387" || strings.ContainsRune(x.Title, 0x1b) {
			t.Errorf("%+v", x)
		}
	}
}

func TestSEC08_T13_OddAnswersAreNoData(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"error":     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		"html":      func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>") },
		"empty":     func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "{}") },
		"elsewhere": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/other", 302) },
	} {
		s := stand(t, h)
		s.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		if m, err := call[Matched](t, s, OpMatch, MatchIn{System: noble, Packages: []Package{{"bash", "5"}}}); err == nil {
			t.Errorf("%s: %+v", name, m)
		}
		if a, err := call[Attacks](t, s, OpAttacks, struct{}{}); err == nil {
			t.Errorf("%s: %+v", name, a)
		}
	}
	s := stand(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"dateReleased":"2026-12-30T10:00:00Z","vulnerabilities":[{"cveID":"CVE-2024-6387","dateAdded":"2024-07-01"},{"cveID":"x","dateAdded":"y"}]}`)
	})
	if a, err := call[Attacks](t, s, OpAttacks, struct{}{}); err != nil || a.Date != "2026-12-30" || len(a.Days) != 1 {
		t.Errorf("%+v %v", a, err)
	}
}

func TestSEC08_T05_HostileValues(t *testing.T) {
	s := stand(t, func(http.ResponseWriter, *http.Request) { t.Error("the source was asked") })
	for _, x := range []MatchIn{{}, {System: "Ubuntu:24.04:LTS/../x"}, {System: noble, Packages: []Package{{"a b", "1"}}}, {System: noble, Packages: []Package{{"bash", "1\n"}}}, {System: noble, Packages: make([]Package, MostPackages+1)}} {
		if _, err := call[Matched](t, s, OpMatch, x); err == nil {
			t.Errorf("accepted %+v", x.System)
		}
	}
	for _, x := range []DetailsIn{{}, {System: noble, IDs: []string{"../x"}}, {System: noble, IDs: make([]string, MostDetails+1)}} {
		if _, err := call[Details](t, s, OpDetails, x); err == nil {
			t.Errorf("accepted %+v", x)
		}
	}
	for _, a := range []string{osvAddress, kevAddress} {
		if !strings.HasPrefix(a, "https://") {
			t.Error(a)
		}
	}
}
