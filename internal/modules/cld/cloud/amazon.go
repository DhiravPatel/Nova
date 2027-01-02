package cloud

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

type amazon struct {
	web
	access Access
	now    func() time.Time
}

func sum(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(s))
	return h.Sum(nil)
}

func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// signature is Signature Version 4 for a form that is sent to EC2.
func signature(x Access, host, body string, now time.Time) (at, auth string) {
	at = now.UTC().Format("20060102T150405Z")
	scope := at[:8] + "/" + x.Region + "/ec2/aws4_request"
	const signed = "content-type;host;x-amz-date"
	ask := strings.Join([]string{"POST", "/", "", "content-type:" + formType, "host:" + host, "x-amz-date:" + at, "", signed, digest(body)}, "\n")
	k := []byte("AWS4" + x.Secret)
	for _, p := range []string{at[:8], x.Region, "ec2", "aws4_request"} {
		k = sum(k, p)
	}
	sig := hex.EncodeToString(sum(k, strings.Join([]string{"AWS4-HMAC-SHA256", at, scope, digest(ask)}, "\n")))
	return at, "AWS4-HMAC-SHA256 Credential=" + x.Key + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + sig
}

const formType = "application/x-www-form-urlencoded; charset=utf-8"

func (a *amazon) ask(ctx context.Context, action string, v url.Values, into any) error {
	if v == nil {
		v = url.Values{}
	}
	v.Set("Action", action)
	v.Set("Version", "2016-11-15")
	body := v.Encode()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, a.base, strings.NewReader(body))
	if err != nil {
		return odd()
	}
	r.Header.Set("Content-Type", formType)
	at, auth := signature(a.access, r.URL.Host, body, a.now())
	r.Header.Set("X-Amz-Date", at)
	r.Header.Set("Authorization", auth)
	n, b, err := a.send(r)
	if err != nil {
		return err
	}
	if n != http.StatusOK {
		var e struct {
			Code string `xml:"Errors>Error>Code"`
		}
		_ = xml.Unmarshal(b, &e)
		switch e.Code {
		case "UnauthorizedOperation":
			return denied("ec2:" + action)
		case "AuthFailure", "InvalidClientTokenId", "SignatureDoesNotMatch":
			return denied("")
		case "RequestLimitExceeded":
			n = http.StatusTooManyRequests
		case "InvalidInstanceID.NotFound", "InvalidGroup.NotFound":
			n = http.StatusNotFound
		}
		return status(n, e.Code, "ec2:"+action)
	}
	if into != nil && xml.Unmarshal(b, into) != nil {
		return odd()
	}
	return nil
}

type awsRange struct {
	V4   string `xml:"cidrIp"`
	V6   string `xml:"cidrIpv6"`
	Note string `xml:"description"`
}

type awsRule struct {
	Proto  string     `xml:"ipProtocol"`
	From   *int       `xml:"fromPort"`
	To     *int       `xml:"toPort"`
	V4     []awsRange `xml:"ipRanges>item"`
	V6     []awsRange `xml:"ipv6Ranges>item"`
	Groups []struct {
		ID    string `xml:"groupId"`
		Owner string `xml:"userId"`
	} `xml:"groups>item"`
	Lists []struct {
		ID string `xml:"prefixListId"`
	} `xml:"prefixListIds>item"`
}

type awsGroup struct {
	ID   string    `xml:"groupId"`
	Name string    `xml:"groupName"`
	VPC  string    `xml:"vpcId"`
	In   []awsRule `xml:"ipPermissions>item"`
	Out  []awsRule `xml:"ipPermissionsEgress>item"`
}

// plain gives one rule for each note, because a note belongs to a network.
func (r awsRule) plain() ([]Rule, error) {
	n := Rule{Proto: r.Proto}
	switch r.Proto {
	case "-1":
		n.Proto = "all"
	case "tcp", "udp":
		if r.From == nil || r.To == nil || *r.From < 0 || *r.To > 65535 || *r.From > *r.To {
			return nil, odd()
		}
		n.From, n.To = *r.From, *r.To
	case "icmp", "icmpv6":
		n.Proto = "icmp"
	default:
		n.Proto = "other"
	}
	var out []Rule
	for _, x := range slices.Concat(r.V4, r.V6) {
		p, err := nets([]string{x.V4 + x.V6})
		if err != nil {
			return nil, err
		}
		note := plainText(x.Note, 200)
		if i := slices.IndexFunc(out, func(o Rule) bool { return o.Note == note }); i >= 0 {
			out[i].Sources = append(out[i].Sources, p...)
			continue
		}
		o := n
		o.Note, o.Sources = note, p
		out = append(out, o)
	}
	var others []string
	for _, g := range r.Groups {
		others = append(others, safe(g.ID))
	}
	for _, l := range r.Lists {
		others = append(others, safe(l.ID))
	}
	if len(others) > 0 {
		o := n
		o.Sources, o.Others = []netip.Prefix{}, others
		out = append(out, o)
	}
	return out, nil
}

func (a *amazon) mine(ctx context.Context) (groups []awsGroup, subnets []string, err error) {
	var d struct {
		Instances []struct {
			ID     string `xml:"instanceId"`
			Subnet string `xml:"subnetId"`
			Cards  []struct {
				Subnet string `xml:"subnetId"`
				Groups []struct {
					ID string `xml:"groupId"`
				} `xml:"groupSet>item"`
			} `xml:"networkInterfaceSet>item"`
		} `xml:"reservationSet>item>instancesSet>item"`
	}
	if err := a.ask(ctx, "DescribeInstances", url.Values{"InstanceId.1": {a.access.Server}}, &d); err != nil {
		return nil, nil, err
	}
	if len(d.Instances) != 1 || d.Instances[0].ID != a.access.Server {
		return nil, nil, odd()
	}
	v, n := url.Values{}, map[string]bool{}
	for _, c := range d.Instances[0].Cards {
		if c.Subnet != "" && !slices.Contains(subnets, c.Subnet) {
			subnets = append(subnets, c.Subnet)
		}
		for _, g := range c.Groups {
			if !groupRule.MatchString(g.ID) {
				return nil, nil, odd()
			}
			if !n[g.ID] {
				n[g.ID] = true
				v.Set("GroupId."+strconv.Itoa(len(n)), g.ID)
			}
		}
	}
	if len(n) == 0 || len(n) > mostGroups {
		return nil, nil, odd() // a machine of Amazon always has one
	}
	var s struct {
		Groups []awsGroup `xml:"securityGroupInfo>item"`
	}
	if err := a.ask(ctx, "DescribeSecurityGroups", v, &s); err != nil {
		return nil, nil, err
	}
	if len(s.Groups) != len(n) || slices.ContainsFunc(s.Groups, func(g awsGroup) bool { return !n[g.ID] }) {
		return nil, nil, odd()
	}
	return s.Groups, subnets, nil
}

func (a *amazon) read(ctx context.Context) (w Wall, err error) {
	l, subnets, err := a.mine(ctx)
	if err != nil {
		return w, err
	}
	for _, g := range l {
		x := Group{ID: g.ID, Name: g.Name, Machines: a.others(ctx, g.ID)}
		for _, r := range g.In {
			n, err := r.plain()
			if err != nil {
				return w, err
			}
			x.Rules = append(x.Rules, n...)
		}
		w.Groups = append(w.Groups, x)
	}
	w.Layers, w.Unseen = a.layers(ctx, subnets)
	return w, nil
}

// others counts the other users of a group; -1 if that is not known.
func (a *amazon) others(ctx context.Context, group string) int {
	var d struct {
		Next  string `xml:"nextToken"`
		Cards []struct {
			ID       string `xml:"networkInterfaceId"`
			Instance string `xml:"attachment>instanceId"`
		} `xml:"networkInterfaceSet>item"`
	}
	if a.ask(ctx, "DescribeNetworkInterfaces", url.Values{"Filter.1.Name": {"group-id"}, "Filter.1.Value.1": {group}, "MaxResults": {"1000"}}, &d) != nil || d.Next != "" {
		return -1
	}
	n := map[string]bool{}
	for _, c := range d.Cards {
		switch c.Instance {
		case a.access.Server:
		case "":
			n[c.ID] = true // a balancer or a database
		default:
			n[c.Instance] = true
		}
	}
	return len(n)
}

func (a *amazon) layers(ctx context.Context, subnets []string) (seen, unseen []string) {
	if len(subnets) == 0 {
		return nil, nil
	}
	v := url.Values{"Filter.1.Name": {"association.subnet-id"}}
	for i, s := range subnets {
		v.Set("Filter.1.Value."+strconv.Itoa(i+1), s)
	}
	var d struct {
		Lists []struct {
			ID      string `xml:"networkAclId"`
			Entries []struct {
				Number int    `xml:"ruleNumber"`
				Action string `xml:"ruleAction"`
				Egress bool   `xml:"egress"`
				Proto  string `xml:"protocol"`
				V4     string `xml:"cidrBlock"`
			} `xml:"entrySet>item"`
		} `xml:"networkAclSet>item"`
	}
	if a.ask(ctx, "DescribeNetworkAcls", v, &d) != nil {
		return nil, []string{"network ACL"}
	}
	for _, l := range d.Lists {
		// The usual list lets everything pass with its first rule.
		first, all := 1<<30, false
		for _, e := range l.Entries {
			if !e.Egress && e.V4 != "" && e.Number < first {
				first, all = e.Number, e.Action == "allow" && e.Proto == "-1" && e.V4 == "0.0.0.0/0"
			}
		}
		if !all {
			seen = append(seen, "network ACL "+safe(l.ID))
		}
	}
	return seen, nil
}

// one is a rule as Amazon keeps it: one network at one door.
type one struct {
	proto    string
	from, to int
	net      netip.Prefix
}

func spread(l []Rule) map[one]string {
	out := map[one]string{}
	for _, r := range l {
		for _, p := range r.Sources {
			out[one{r.Proto, r.From, r.To, p}] = r.Note
		}
	}
	return out
}

func (x one) put(v url.Values, i int, note string) {
	p := "IpPermissions." + strconv.Itoa(i) + "."
	v.Set(p+"IpProtocol", x.proto)
	v.Set(p+"FromPort", strconv.Itoa(x.from))
	v.Set(p+"ToPort", strconv.Itoa(x.to))
	k := p + "IpRanges.1."
	c := "CidrIp"
	if x.net.Addr().Is6() {
		k, c = p+"Ipv6Ranges.1.", "CidrIpv6"
	}
	v.Set(k+c, x.net.String())
	if note != "" {
		v.Set(k+"Description", awsNote(note))
	}
}

// awsNote keeps the signs that Amazon permits in a description.
func awsNote(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" ._-:/()#,@[]+=&;{}!$*", r) {
			return r
		}
		return '-'
	}, s)
}

func (a *amazon) set(ctx context.Context, group string, rules []Rule) error {
	l, _, err := a.mine(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(l, func(g awsGroup) bool { return g.ID == group })
	if i < 0 {
		return odd()
	}
	var old []Rule
	for _, r := range l[i].In {
		n, err := r.plain()
		if err != nil {
			return err
		}
		old = append(old, n...)
	}
	// Sources that are no network can neither be made nor removed here.
	kept := func(l []Rule) (out []string) {
		for _, r := range l {
			if len(r.Others) > 0 {
				r.tidy()
				out = append(out, r.Proto+portText(r)+strings.Join(r.Others, " "))
			}
		}
		slices.Sort(out)
		return out
	}
	if !slices.Equal(kept(old), kept(rules)) {
		return fault.New(409, "CLD-OTHER-GROUP", "This rule lets another group of the provider in. NOVA does not change such rules.", "Change it in the console of the provider.")
	}
	was, will := spread(old), spread(rules)
	change := func(action string, from, without map[one]string, notes bool) error {
		v, n := url.Values{"GroupId": {group}}, 0
		for x, note := range from {
			if _, both := without[x]; both {
				continue
			}
			if x.proto != "tcp" && x.proto != "udp" {
				if action != "RevokeSecurityGroupIngress" || x.proto != "all" {
					return odd()
				}
				x.proto, x.from, x.to = "-1", -1, -1
			}
			n++
			if !notes {
				note = ""
			}
			x.put(v, n, note)
		}
		if n == 0 {
			return nil
		}
		return a.ask(ctx, action, v, nil)
	}
	// Opening comes before closing, so that nothing is shut in between that
	// stays open afterwards.
	if err := change("AuthorizeSecurityGroupIngress", will, was, true); err != nil {
		return err
	}
	return change("RevokeSecurityGroupIngress", was, will, false)
}

func (a *amazon) own(ctx context.Context, group, name string) error {
	l, _, err := a.mine(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(l, func(g awsGroup) bool { return g.ID == group })
	if i < 0 || l[i].VPC == "" {
		return odd()
	}
	g := l[i]
	if len(g.Out) != 1 || g.Out[0].Proto != "-1" || !slices.ContainsFunc(g.Out[0].V4, func(r awsRange) bool { return r.V4 == "0.0.0.0/0" }) {
		return fault.New(409, "CLD-OUTGOING", "This group also limits what may leave the server. NOVA does not copy such rules.", "Copy the group in the console of the provider and give the copy to this server.")
	}
	var made struct {
		ID string `xml:"groupId"`
	}
	if err := a.ask(ctx, "CreateSecurityGroup", url.Values{"GroupName": {name}, "GroupDescription": {"Made by NOVA for " + a.access.Server}, "VpcId": {g.VPC}}, &made); err != nil {
		return err
	}
	if !groupRule.MatchString(made.ID) {
		return odd()
	}
	err = a.fill(ctx, made.ID, g.In)
	if err == nil {
		v, n := url.Values{"InstanceId": {a.access.Server}, "GroupId.1": {made.ID}}, 1
		for _, x := range l {
			if x.ID != group {
				n++
				v.Set("GroupId."+strconv.Itoa(n), x.ID)
			}
		}
		err = a.ask(ctx, "ModifyInstanceAttribute", v, nil)
	}
	if err != nil {
		// The server still has its old group, so the new one is not needed.
		_ = a.ask(context.WithoutCancel(ctx), "DeleteSecurityGroup", url.Values{"GroupId": {made.ID}}, nil)
	}
	return err
}

// fill copies rules as they are, also those that let other groups in.
func (a *amazon) fill(ctx context.Context, group string, l []awsRule) error {
	if len(l) == 0 {
		return nil
	}
	v := url.Values{"GroupId": {group}}
	for i, r := range l {
		p := "IpPermissions." + strconv.Itoa(i+1) + "."
		v.Set(p+"IpProtocol", r.Proto)
		if r.From != nil && r.To != nil {
			v.Set(p+"FromPort", strconv.Itoa(*r.From))
			v.Set(p+"ToPort", strconv.Itoa(*r.To))
		}
		put := func(kind, key string, j int, value, note string) {
			k := p + kind + "." + strconv.Itoa(j+1) + "."
			v.Set(k+key, value)
			if note != "" {
				v.Set(k+"Description", awsNote(note))
			}
		}
		for j, x := range r.V4 {
			put("IpRanges", "CidrIp", j, x.V4, x.Note)
		}
		for j, x := range r.V6 {
			put("Ipv6Ranges", "CidrIpv6", j, x.V6, x.Note)
		}
		for j, x := range r.Groups {
			put("Groups", "GroupId", j, x.ID, "")
			if x.Owner != "" {
				put("Groups", "UserId", j, x.Owner, "")
			}
		}
		for j, x := range r.Lists {
			put("PrefixListIds", "PrefixListId", j, x.ID, "")
		}
	}
	return a.ask(ctx, "AuthorizeSecurityGroupIngress", v, nil)
}

// newer has the description service answer only to the protected question.
func (a *amazon) newer(ctx context.Context) error {
	return a.ask(ctx, "ModifyInstanceMetadataOptions", url.Values{"InstanceId": {a.access.Server}, "HttpTokens": {"required"}, "HttpEndpoint": {"enabled"}}, nil)
}
