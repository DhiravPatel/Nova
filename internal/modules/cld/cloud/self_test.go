package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

const leak = "AKIAIOSFODNN7EXAMPLE"

// describe is a local stand-in for a description service. It fails the test
// if anybody asks for a path that could hold a key.
func describe(t *testing.T, h http.HandlerFunc) (*asker, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.String())
		mu.Unlock()
		p := r.URL.Path
		if i := strings.Index(p, "security-credentials/"); i >= 0 && len(p) > i+len("security-credentials/") || strings.Contains(p, "token") && p != "/latest/api/token" || strings.Contains(p, "identity-credentials") || strings.Contains(p, "oauth2") {
			t.Errorf("asked for a key: %s", p)
		}
		if r.Host != "169.254.169.254" {
			t.Errorf("host = %q", r.Host)
		}
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return &asker{service: strings.TrimPrefix(s.URL, "http://")}, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(seen) }
}

func code(err error) string {
	if f := new(fault.Fault); errors.As(err, &f) {
		return f.Code
	}
	return ""
}

func amazonSelf(older bool, role, data string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/latest/api/token" {
			if r.Header.Get("X-aws-ec2-metadata-token-ttl-seconds") == "" {
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write([]byte("the-step-before"))
			return
		}
		if r.Header.Get("X-aws-ec2-metadata-token") != "the-step-before" && !older {
			w.WriteHeader(401)
			return
		}
		answer := map[string]string{
			"/latest/meta-data/":                          "ami-id\n",
			"/latest/dynamic/instance-identity/document":  `{"instanceId":"i-0123456789abcdef0","instanceType":"t3.micro","region":"ap-south-1","availabilityZone":"ap-south-1a","privateIp":"172.31.1.2"}`,
			"/latest/meta-data/public-ipv4":               "203.0.113.9",
			"/latest/meta-data/security-groups":           "launch-wizard-1\nsecond\x1b[31m",
			"/latest/meta-data/block-device-mapping/":     "ami\nroot\nebs1\n",
			"/latest/meta-data/iam/security-credentials/": role,
			"/latest/user-data":                           data,
		}[r.URL.Path]
		if answer == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(answer))
	}
}

func TestCLD01_T01_AsksInTheProtectedForm(t *testing.T) {
	a, seen := describe(t, amazonSelf(false, "web-role", "#!/bin/sh\necho hello\n"))
	s, err := a.Self(t.Context(), SelfIn{Provider: AWS})
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != "i-0123456789abcdef0" || s.Kind != "t3.micro" || s.Region != "ap-south-1" || len(s.Public) != 1 || s.Public[0].String() != "203.0.113.9" || s.Disks != 2 {
		t.Fatalf("%+v", s)
	}
	if s.Older != "no" || s.Role != "web-role" || !s.RoleKnown || !s.Startup || !s.StartupKnown || len(s.Secrets) != 0 {
		t.Fatalf("%+v", s)
	}
	if len(s.Groups) != 2 || strings.ContainsRune(s.Groups[1], 0x1b) {
		t.Fatalf("groups = %q", s.Groups)
	}
	if l := seen(); l[0] != "PUT /latest/api/token" {
		t.Fatalf("the first question was %s", l[0])
	}
}

func TestCLD01_T02_SecretsInStartupDataAreNamedAndNeverReturned(t *testing.T) {
	a, _ := describe(t, amazonSelf(true, "", "export AWS_ACCESS_KEY_ID="+leak+"\nDB_PASSWORD=hunter2-very-long\n"))
	s, err := a.Self(t.Context(), SelfIn{Provider: AWS})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Secrets) == 0 || s.Older != "yes" || s.Role != "" || !s.RoleKnown {
		t.Fatalf("%+v", s)
	}
	b, _ := json.Marshal(s)
	if strings.Contains(string(b), leak) || strings.Contains(string(b), "hunter2") {
		t.Fatalf("the answer holds a secret: %s", b)
	}
}

func TestCLD01_E1_SilenceIsNotAnAnswer(t *testing.T) {
	odd := map[string]http.HandlerFunc{
		"no step before": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) },
		"refused":        func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		"elsewhere": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1:1/", http.StatusFound)
		},
		"no form":  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"too long": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, selfMost+2)) },
	}
	for name, h := range odd {
		for _, p := range []string{AWS, Ocean, Azure} {
			a, _ := describe(t, h)
			if _, err := a.Self(t.Context(), SelfIn{Provider: p}); code(err) != "CLD-01-E1" {
				t.Errorf("%s at %s: %v", name, p, err)
			}
		}
	}
	a := &asker{service: "127.0.0.1:1"}
	start := time.Now()
	if _, err := a.Self(t.Context(), SelfIn{Provider: Hetzner}); code(err) != "CLD-01-E1" {
		t.Errorf("nobody there: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("the silence took too long")
	}
	if _, err := a.Self(t.Context(), SelfIn{Provider: "http://evil.example/"}); err == nil {
		t.Error("an unknown provider was asked")
	}
}

func TestCLD01_T03_TheOtherProviders(t *testing.T) {
	t.Run("hetzner", func(t *testing.T) {
		a, _ := describe(t, func(w http.ResponseWriter, r *http.Request) {
			x := map[string]string{"instance-id": "4711", "region": "eu-central", "availability-zone": "fsn1-dc14", "public-ipv4": "203.0.113.5"}[strings.TrimPrefix(r.URL.Path, "/hetzner/v1/metadata/")]
			if x == "" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(x))
		})
		s, err := a.Self(t.Context(), SelfIn{Provider: Hetzner})
		if err != nil || s.ID != "4711" || s.Region != "eu-central" || s.Kind != "" || !s.RoleKnown || s.Role != "" || s.Startup || !s.StartupKnown {
			t.Fatalf("%+v %v", s, err)
		}
	})
	t.Run("google", func(t *testing.T) {
		a, _ := describe(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Metadata-Flavor") != "Google" {
				w.WriteHeader(403)
				return
			}
			x := map[string]string{"id": "99", "machine-type": "projects/1/machineTypes/e2-micro", "zone": "projects/1/zones/europe-west3-a", "service-accounts/default/email": "x@developer.gserviceaccount.com",
				"service-accounts/default/scopes": "https://www.googleapis.com/auth/cloud-platform\n", "attributes/startup-script": "token=" + leak}[strings.TrimPrefix(r.URL.Path, "/computeMetadata/v1/instance/")]
			if x == "" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(x))
		})
		s, err := a.Self(t.Context(), SelfIn{Provider: Google})
		if err != nil || s.Kind != "e2-micro" || s.Region != "europe-west3" || s.Role == "" || !slices.Equal(s.Scopes, []string{"cloud-platform"}) || len(s.Secrets) == 0 {
			t.Fatalf("%+v %v", s, err)
		}
	})
	t.Run("azure", func(t *testing.T) {
		a, _ := describe(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Metadata") != "true" {
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write([]byte(`{"compute":{"vmId":"ab-12","vmSize":"Standard_B1s","location":"westeurope","userData":"","storageProfile":{"dataDisks":[{}]}},"network":{"interface":[{"ipv4":{"ipAddress":[{"privateIpAddress":"10.0.0.4","publicIpAddress":"203.0.113.7"}]}}]}}`))
		})
		s, err := a.Self(t.Context(), SelfIn{Provider: Azure})
		if err != nil || s.Kind != "Standard_B1s" || s.Disks != 2 || s.RoleKnown || len(s.Public) != 1 {
			t.Fatalf("%+v %v", s, err)
		}
	})
	t.Run("digitalocean", func(t *testing.T) {
		a, _ := describe(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"droplet_id":42,"region":"blr1","user_data":"","interfaces":{"public":[{"ipv4":{"ip_address":"203.0.113.8"}}]}}`))
		})
		s, err := a.Self(t.Context(), SelfIn{Provider: Ocean})
		if err != nil || s.ID != "42" || s.Region != "blr1" || len(s.Public) != 1 {
			t.Fatalf("%+v %v", s, err)
		}
	})
}

// The stand-in answers hostile words; none of them reaches Core.
func TestCLD01_T04_AnswersAreForeignText(t *testing.T) {
	a, _ := describe(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"droplet_id":42,"region":"<script>alert(1)</script>","interfaces":{"public":[{"ipv4":{"ip_address":"0.0.0.0"}},{"ipv4":{"ip_address":"; rm -rf /"}}]}}`))
	})
	s, err := a.Self(t.Context(), SelfIn{Provider: Ocean})
	if err != nil || s.Region != "" || len(s.Public) != 0 {
		t.Fatalf("%+v %v", s, err)
	}
}

func ask[Out any](t *testing.T, a *asker, op string, in any) (Out, error) {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	r, err := a.handlers()[op](context.Background(), rpc.Peer{}, rpc.Request{Op: op, Params: b}, nil)
	o, _ := r.(Out)
	return o, err
}
