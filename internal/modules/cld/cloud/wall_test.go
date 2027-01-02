package cloud

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	token  = "token-0123456789-abcdefgh"
	hidden = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
)

func net4(s string) netip.Prefix { return netip.MustParsePrefix(s) }

func rule(port int, from ...string) Rule {
	r := Rule{Proto: "tcp", From: port, To: port, Note: "NOVA"}
	for _, f := range from {
		r.Sources = append(r.Sources, net4(f))
	}
	return r
}

// standin is a provider on this computer.
type standin struct {
	t     *testing.T
	mu    sync.Mutex
	calls []string
	h     func(w http.ResponseWriter, r *http.Request, body []byte)
}

func (s *standin) start(provider string) *asker {
	x := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		name := r.Method + " " + r.URL.Path
		if provider == AWS {
			v, _ := url.ParseQuery(string(b))
			name = v.Get("Action")
			if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential="+leak+"/") || strings.Contains(r.Header.Get("Authorization")+string(b), hidden) {
				s.t.Errorf("authorization = %q", r.Header.Get("Authorization"))
			}
		} else if r.Header.Get("Authorization") != "Bearer "+token {
			s.t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		s.calls = append(s.calls, name)
		s.h(w, r, b)
	}))
	s.t.Cleanup(x.Close)
	base := x.URL
	if provider == AWS {
		base += "/"
	}
	return &asker{base: map[string]string{provider: base}, client: &http.Client{Timeout: 5 * time.Second, CheckRedirect: client().CheckRedirect}}
}

func (s *standin) did(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Index(s.calls, name)
}

func accessOf(p string) Access {
	switch p {
	case AWS:
		return Access{Provider: AWS, Key: leak, Secret: hidden, Region: "ap-south-1", Server: "i-0123456789abcdef0"}
	case Ocean:
		return Access{Provider: Ocean, Token: token, Server: "42"}
	}
	return Access{Provider: Hetzner, Token: token, Server: "42"}
}

// hetznerFake keeps its firewalls and takes changes.
func hetznerFake(t *testing.T) (*standin, *asker, map[int64]*hzWall) {
	p22, p80 := "22", "80"
	note := "ssh"
	walls := map[int64]*hzWall{7: {ID: 7, Name: "web", Rules: []hzRule{
		{Direction: "in", Protocol: "tcp", Port: &p22, Sources: []string{"198.51.100.0/24"}, Targets: []string{}, Note: &note},
		{Direction: "in", Protocol: "tcp", Port: &p80, Sources: []string{"0.0.0.0/0", "::/0"}, Targets: []string{}},
		{Direction: "in", Protocol: "gre", Sources: []string{"198.51.100.1/32"}, Targets: []string{}},
		{Direction: "out", Protocol: "tcp", Port: &p80, Sources: []string{}, Targets: []string{"0.0.0.0/0"}},
	}}}
	use := map[int64][]int64{7: {42, 43}}
	s := &standin{t: t}
	s.h = func(w http.ResponseWriter, r *http.Request, b []byte) {
		out := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		part := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if part[0] == "servers" {
			l := []map[string]any{}
			for id, u := range use {
				if slices.Contains(u, 42) {
					l = append(l, map[string]any{"id": id, "status": "applied"})
				}
			}
			out(map[string]any{"server": map[string]any{"id": 42, "public_net": map[string]any{"firewalls": l}}})
			return
		}
		if len(part) == 1 {
			var in struct {
				Name  string   `json:"name"`
				Rules []hzRule `json:"rules"`
				Apply []hzUse  `json:"apply_to"`
			}
			_ = json.Unmarshal(b, &in)
			walls[8] = &hzWall{ID: 8, Name: in.Name, Rules: in.Rules}
			use[8] = []int64{in.Apply[0].Server.ID}
			out(map[string]any{"firewall": walls[8]})
			return
		}
		id, _ := strconv.ParseInt(part[1], 10, 64)
		f := walls[id]
		if f == nil {
			w.WriteHeader(404)
			out(map[string]any{"error": map[string]any{"code": "not_found", "message": "token " + token}})
			return
		}
		switch {
		case len(part) == 2:
			c := *f
			c.Applied = nil
			for _, u := range use[id] {
				x := hzUse{Type: "server"}
				x.Server = &struct {
					ID int64 `json:"id"`
				}{u}
				c.Applied = append(c.Applied, x)
			}
			out(map[string]any{"firewall": c})
		case part[3] == "set_rules":
			var in struct {
				Rules []hzRule `json:"rules"`
			}
			if err := json.Unmarshal(b, &in); err != nil {
				t.Error(err)
			}
			f.Rules = in.Rules
			out(map[string]any{"actions": []any{}})
		case part[3] == "remove_from_resources":
			use[id] = slices.DeleteFunc(use[id], func(x int64) bool { return x == 42 })
			out(map[string]any{"actions": []any{}})
		}
	}
	return s, s.start(Hetzner), walls
}

func TestCLD03_T01_HetznerReadsAndChanges(t *testing.T) {
	_, a, walls := hetznerFake(t)
	x := accessOf(Hetzner)
	w, err := ask[Wall](t, a, OpWall, x)
	if err != nil {
		t.Fatal(err)
	}
	g := w.Groups[0]
	if len(w.Groups) != 1 || g.Name != "web" || g.Machines != 1 || len(g.Rules) != 3 || g.Rules[2].Proto != "other" || w.Open {
		t.Fatalf("%+v", w)
	}
	rules := append(slices.Clone(g.Rules), rule(443, "0.0.0.0/0", "::/0"))
	n, err := ask[Wall](t, a, OpChange, ChangeIn{Access: x, Group: g.ID, Mark: w.Mark, Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Groups[0].Rules) != 4 || n.Mark == w.Mark {
		t.Fatalf("%+v", n)
	}
	if l := walls[7].Rules; len(l) != 5 || l[0].Direction != "out" || l[3].Protocol != "gre" {
		t.Fatalf("what was there did not stay: %+v", l)
	}
	// Somebody else changed it: the old mark does nothing.
	if _, err := ask[Wall](t, a, OpChange, ChangeIn{Access: x, Group: g.ID, Mark: w.Mark, Rules: g.Rules}); code(err) != "CLD-CHANGED" {
		t.Fatalf("%v", err)
	}
	// An own group gets the same rules, and only then the shared one goes.
	o, err := ask[Wall](t, a, OpOwn, OwnIn{Access: x, Group: g.ID, Mark: n.Mark, Name: "nova-42"})
	if err != nil || len(o.Groups) != 1 || o.Groups[0].ID != "8" || o.Groups[0].Machines != 0 || len(o.Groups[0].Rules) != 4 {
		t.Fatalf("%+v %v", o, err)
	}
	if len(walls[7].Rules) != 5 {
		t.Fatal("the shared group was changed")
	}
}

func TestCLD03_T02_OceanKeepsSourcesThatAreNoNetwork(t *testing.T) {
	var put map[string]any
	wall := map[string]any{"id": "ab-1", "name": "fw", "droplet_ids": []int{42}, "tags": []string{}, "outbound_rules": []any{map[string]any{"protocol": "tcp", "ports": "all", "destinations": map[string]any{"addresses": []string{"0.0.0.0/0"}}}},
		"inbound_rules": []any{map[string]any{"protocol": "tcp", "ports": "22", "sources": map[string]any{"addresses": []string{"198.51.100.7"}, "tags": []string{"office"}}}}}
	s := &standin{t: t}
	s.h = func(w http.ResponseWriter, r *http.Request, b []byte) {
		if r.Method == http.MethodPut {
			_ = json.Unmarshal(b, &put)
			wall["inbound_rules"] = put["inbound_rules"]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"firewalls": []any{wall}})
	}
	a, x := s.start(Ocean), accessOf(Ocean)
	w, err := ask[Wall](t, a, OpWall, x)
	if err != nil || w.Groups[0].Rules[0].Others[0] != "tag office" || w.Groups[0].Rules[0].Sources[0] != net4("198.51.100.7/32") {
		t.Fatalf("%+v %v", w, err)
	}
	// The network goes, the tag stays.
	r := w.Groups[0].Rules[0]
	r.Sources = []netip.Prefix{}
	n, err := ask[Wall](t, a, OpChange, ChangeIn{Access: x, Group: "ab-1", Mark: w.Mark, Rules: []Rule{r, rule(80, "0.0.0.0/0")}})
	if err != nil {
		t.Fatal(err)
	}
	if l := n.Groups[0].Rules; len(l) != 2 || len(l[0].Others) != 1 || len(l[0].Sources) != 0 {
		t.Fatalf("%+v", l)
	}
	if o, _ := json.Marshal(put["outbound_rules"]); !strings.Contains(string(o), "destinations") {
		t.Fatalf("what may leave was lost: %s", o)
	}
	// A source that NOVA cannot make is refused, not guessed.
	r.Others = []string{"tag everybody"}
	if _, err := ask[Wall](t, a, OpChange, ChangeIn{Access: x, Group: "ab-1", Mark: n.Mark, Rules: []Rule{r}}); err == nil {
		t.Fatal("a foreign source was accepted")
	}
}

type xmlPerm struct {
	Proto string   `xml:"ipProtocol"`
	From  *int     `xml:"fromPort"`
	To    *int     `xml:"toPort"`
	V4    []string `xml:"ipRanges>item>cidrIp"`
}

func amazonFake(t *testing.T) (*standin, *asker, map[string][]xmlPerm) {
	n := func(i int) *int { return &i }
	groups := map[string][]xmlPerm{"sg-1": {{Proto: "tcp", From: n(22), To: n(22), V4: []string{"198.51.100.0/24"}}, {Proto: "tcp", From: n(8000), To: n(8100), V4: []string{"0.0.0.0/0"}}}}
	mine := []string{"sg-1"}
	s := &standin{t: t}
	s.h = func(w http.ResponseWriter, _ *http.Request, b []byte) {
		v, _ := url.ParseQuery(string(b))
		perms := func() (out []xmlPerm) {
			for i := 1; v.Get(fmt.Sprintf("IpPermissions.%d.IpProtocol", i)) != ""; i++ {
				p := fmt.Sprintf("IpPermissions.%d.", i)
				f, _ := strconv.Atoi(v.Get(p + "FromPort"))
				u, _ := strconv.Atoi(v.Get(p + "ToPort"))
				x := xmlPerm{Proto: v.Get(p + "IpProtocol"), From: &f, To: &u}
				for j := 1; v.Get(fmt.Sprintf("%sIpRanges.%d.CidrIp", p, j)) != ""; j++ {
					x.V4 = append(x.V4, v.Get(fmt.Sprintf("%sIpRanges.%d.CidrIp", p, j)))
				}
				out = append(out, x)
			}
			return
		}
		switch v.Get("Action") {
		case "DescribeInstances":
			fmt.Fprintf(w, `<R><reservationSet><item><instancesSet><item><instanceId>i-0123456789abcdef0</instanceId><networkInterfaceSet><item><subnetId>subnet-1</subnetId><groupSet><item><groupId>%s</groupId></item></groupSet></item></networkInterfaceSet></item></instancesSet></item></reservationSet></R>`, mine[0])
		case "DescribeSecurityGroups":
			type g struct {
				ID   string    `xml:"groupId"`
				Name string    `xml:"groupName"`
				VPC  string    `xml:"vpcId"`
				In   []xmlPerm `xml:"ipPermissions>item"`
				Out  []xmlPerm `xml:"ipPermissionsEgress>item"`
			}
			b, _ := xml.Marshal(struct {
				XMLName xml.Name `xml:"R"`
				G       g        `xml:"securityGroupInfo>item"`
			}{G: g{mine[0], "web", "vpc-1", groups[mine[0]], []xmlPerm{{Proto: "-1", V4: []string{"0.0.0.0/0"}}}}})
			_, _ = w.Write(b)
		case "DescribeNetworkInterfaces":
			fmt.Fprint(w, `<R><networkInterfaceSet>`)
			if v.Get("Filter.1.Value.1") == "sg-1" {
				fmt.Fprint(w, `<item><networkInterfaceId>eni-2</networkInterfaceId><attachment><instanceId>i-other</instanceId></attachment></item>`)
			}
			fmt.Fprint(w, `</networkInterfaceSet></R>`)
		case "DescribeNetworkAcls":
			w.WriteHeader(403)
			fmt.Fprint(w, `<Response><Errors><Error><Code>UnauthorizedOperation</Code><Message>arn:aws:iam::123:user/secret-name</Message></Error></Errors></Response>`)
		case "AuthorizeSecurityGroupIngress":
			groups[v.Get("GroupId")] = append(groups[v.Get("GroupId")], perms()...)
			fmt.Fprint(w, `<R/>`)
		case "RevokeSecurityGroupIngress":
			for _, p := range perms() {
				id := v.Get("GroupId")
				groups[id] = slices.DeleteFunc(groups[id], func(x xmlPerm) bool {
					return x.Proto == p.Proto && *x.From == *p.From && *x.To == *p.To && slices.Equal(x.V4, p.V4)
				})
			}
			fmt.Fprint(w, `<R/>`)
		case "CreateSecurityGroup":
			groups["sg-2"] = nil
			fmt.Fprint(w, `<R><groupId>sg-2</groupId></R>`)
		case "ModifyInstanceAttribute":
			mine[0] = v.Get("GroupId.1")
			fmt.Fprint(w, `<R/>`)
		case "ModifyInstanceMetadataOptions":
			if v.Get("HttpTokens") != "required" {
				t.Error("tokens are not required")
			}
			fmt.Fprint(w, `<R/>`)
		default:
			t.Errorf("unexpected question %q", v.Get("Action"))
		}
	}
	return s, s.start(AWS), groups
}

func TestCLD03_T03_AmazonOpensBeforeItCloses(t *testing.T) {
	s, a, groups := amazonFake(t)
	x := accessOf(AWS)
	w, err := ask[Wall](t, a, OpWall, x)
	if err != nil {
		t.Fatal(err)
	}
	if g := w.Groups[0]; g.Machines != 1 || len(g.Rules) != 2 || g.Rules[1].To != 8100 || !slices.Equal(w.Unseen, []string{"network ACL"}) {
		t.Fatalf("%+v", w)
	}
	n, err := ask[Wall](t, a, OpChange, ChangeIn{Access: x, Group: "sg-1", Mark: w.Mark, Rules: []Rule{rule(22, "203.0.113.4/32"), w.Groups[0].Rules[1]}})
	if err != nil {
		t.Fatal(err)
	}
	if l := n.Groups[0].Rules; len(l) != 2 {
		t.Fatalf("%+v", l)
	}
	if a, r := s.did("AuthorizeSecurityGroupIngress"), s.did("RevokeSecurityGroupIngress"); a < 0 || r < a {
		t.Fatalf("order: %v", s.calls)
	}
	o, err := ask[Wall](t, a, OpOwn, OwnIn{Access: x, Group: "sg-1", Mark: n.Mark, Name: "nova-x"})
	if err != nil || o.Groups[0].ID != "sg-2" || len(o.Groups[0].Rules) != 2 || o.Groups[0].Machines != 0 || len(groups["sg-1"]) != 2 {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := ask[None](t, a, OpNewer, x); err != nil {
		t.Fatal(err)
	}
}

// The example of Amazon's own documentation for Signature Version 4 uses
// another service; this one pins the form and that the secret is not in it.
func TestCLD03_T04_SignatureHoldsNoSecret(t *testing.T) {
	at, auth := signature(accessOf(AWS), "ec2.ap-south-1.amazonaws.com", "Action=DescribeInstances", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if at != "20270101T000000Z" || !strings.Contains(auth, leak+"/20270101/ap-south-1/ec2/aws4_request") || strings.Contains(auth, hidden) {
		t.Fatal(at, auth)
	}
}

func TestCLD03_T05_ErrorsNeverRepeatTheAccess(t *testing.T) {
	for _, n := range []int{200, 302, 400, 401, 403, 404, 422, 429, 500} {
		for _, p := range []string{Hetzner, Ocean, AWS} {
			s := &standin{t: t, h: func(w http.ResponseWriter, r *http.Request, _ []byte) {
				w.Header().Set("Location", "http://127.0.0.1:1/"+token)
				w.WriteHeader(n)
				fmt.Fprintf(w, `{"error":{"code":"%s and more","message":"%s"},"id":"bad %s"}`, token, r.Header.Get("Authorization"), token)
			}}
			_, err := ask[Wall](t, s.start(p), OpWall, accessOf(p))
			if err == nil {
				t.Errorf("%s %d: an empty answer counted as a wall", p, n)
				continue
			}
			b, _ := json.Marshal(err)
			if x := string(b) + err.Error(); strings.Contains(x, token) || strings.Contains(x, hidden) || strings.Contains(x, leak) {
				t.Errorf("%s %d: %s", p, n, x)
			}
		}
	}
}

func TestCLD03_T06_HostileValues(t *testing.T) {
	s, a, _ := hetznerFake(t)
	good := accessOf(Hetzner)
	bad := []Access{{}, {Provider: "evil", Token: token, Server: "1"}, {Provider: Hetzner, Token: token, Server: "1/../../x"}, {Provider: Hetzner, Token: "a\r\nHost: evil", Server: "1"}, {Provider: Hetzner, Token: token, Server: ""},
		{Provider: AWS, Key: leak, Secret: hidden, Region: "evil.example/#", Server: "i-0123456789abcdef0"}, {Provider: AWS, Key: leak, Secret: hidden, Region: "us-east-1", Server: "i-x&Action=Terminate"}}
	for _, x := range bad {
		if _, err := ask[Wall](t, a, OpWall, x); err == nil {
			t.Errorf("accepted %+v", x)
		}
	}
	if len(s.calls) != 0 {
		t.Fatalf("the provider was asked: %v", s.calls)
	}
	w, err := ask[Wall](t, a, OpWall, good)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []Rule{rule(0, "0.0.0.0/0"), rule(70000, "0.0.0.0/0"), rule(80), {Proto: "all", Sources: []netip.Prefix{net4("0.0.0.0/0")}}, {Proto: "tcp", From: 1, To: 2, Sources: []netip.Prefix{netip.PrefixFrom(netip.MustParseAddr("10.1.2.3"), 8)}}} {
		if _, err := ask[Wall](t, a, OpChange, ChangeIn{Access: good, Group: "7", Mark: w.Mark, Rules: []Rule{r}}); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	for _, g := range []string{"", "8", "7/actions", "../servers/42"} {
		if _, err := ask[Wall](t, a, OpChange, ChangeIn{Access: good, Group: g, Mark: w.Mark, Rules: []Rule{}}); err == nil {
			t.Errorf("group %q accepted", g)
		}
	}
	if s.did("POST /firewalls/7/actions/set_rules") >= 0 {
		t.Fatal("something was changed")
	}
	// A rule that cannot be read makes the whole answer unusable.
	o := &standin{t: t, h: func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		fmt.Fprint(w, `{"firewalls":[{"id":"a","name":"x","inbound_rules":[{"protocol":"tcp","ports":"22","sources":{"addresses":["everywhere"]}}]}]}`)
	}}
	if _, err := ask[Wall](t, o.start(Ocean), OpWall, accessOf(Ocean)); code(err) != "CLD-ODD" {
		t.Fatalf("%v", err)
	}
}

// The product itself may not reach this computer with access data.
func TestCLD03_T07_TheClientNeverReachesInside(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("it reached this computer") }))
	defer s.Close()
	a := &asker{base: map[string]string{Hetzner: s.URL}, client: client()}
	if _, err := ask[Wall](t, a, OpWall, accessOf(Hetzner)); code(err) != "CLD-SILENT" {
		t.Fatalf("%v", err)
	}
	for p, b := range bases {
		if !strings.HasPrefix(b, "https://") {
			t.Errorf("%s: %s", p, b)
		}
	}
}
