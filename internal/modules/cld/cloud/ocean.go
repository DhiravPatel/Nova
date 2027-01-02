package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"

	"github.com/nova-desktop/nova/internal/fault"
)

type ocean struct {
	web
	server string
}

type doRule struct {
	Protocol string `json:"protocol"`
	Ports    string `json:"ports"`
	Sources  doFrom `json:"sources"`
}

type doFrom struct {
	Addresses []string `json:"addresses,omitempty"`
	Droplets  []int64  `json:"droplet_ids,omitempty"`
	Balancers []string `json:"load_balancer_uids,omitempty"`
	Clusters  []string `json:"kubernetes_ids,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}

type doWall struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Inbound  []json.RawMessage `json:"inbound_rules"`
	Outbound json.RawMessage   `json:"outbound_rules"`
	Droplets []int64           `json:"droplet_ids"`
	Tags     []string          `json:"tags"`
}

func (o *ocean) all(ctx context.Context) ([]doWall, error) {
	var a struct {
		Walls []doWall `json:"firewalls"`
		Links struct {
			Pages struct {
				Next string `json:"next"`
			} `json:"pages"`
		} `json:"links"`
	}
	err := o.json(ctx, http.MethodGet, "/droplets/"+o.server+"/firewalls?per_page=100", nil, &a)
	// Without the list nothing is known, which is not the same as no firewall.
	if err == nil && (a.Walls == nil || a.Links.Pages.Next != "" || len(a.Walls) > mostGroups) {
		err = odd()
	}
	return a.Walls, err
}

func (o *ocean) id() int64 { n, _ := strconv.ParseInt(o.server, 10, 64); return n }

func (o *ocean) read(ctx context.Context) (w Wall, err error) {
	l, err := o.all(ctx)
	if err != nil {
		return w, err
	}
	for _, f := range l {
		if !groupRule.MatchString(f.ID) {
			return w, odd()
		}
		g := Group{ID: f.ID, Name: f.Name}
		for _, d := range f.Droplets {
			if d != o.id() {
				g.Machines++
			}
		}
		if len(f.Tags) > 0 {
			g.Machines = -1 // every machine with the tag, which nobody has counted
		}
		for _, raw := range f.Inbound {
			n, err := doPlain(raw)
			if err != nil {
				return w, err
			}
			g.Rules = append(g.Rules, n)
		}
		w.Groups = append(w.Groups, g)
	}
	w.Open = len(w.Groups) == 0
	return w, nil
}

func doPlain(raw json.RawMessage) (n Rule, err error) {
	var r doRule
	if json.Unmarshal(raw, &r) != nil {
		return n, odd()
	}
	if n.Sources, err = nets(r.Sources.Addresses); err != nil {
		return n, err
	}
	for _, d := range r.Sources.Droplets {
		n.Others = append(n.Others, "droplet "+strconv.FormatInt(d, 10))
	}
	for _, t := range r.Sources.Tags {
		n.Others = append(n.Others, "tag "+t)
	}
	n.Others = append(append(n.Others, r.Sources.Balancers...), r.Sources.Clusters...)
	switch r.Protocol {
	case "tcp", "udp":
		var ok bool
		if n.From, n.To, ok = ports(r.Ports); !ok {
			return n, odd()
		}
		n.Proto = r.Protocol
	case "icmp":
		n.Proto = "icmp"
	default:
		return n, odd()
	}
	return n, nil
}

func (o *ocean) set(ctx context.Context, group string, rules []Rule) error {
	l, err := o.all(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(l, func(f doWall) bool { return f.ID == group })
	if i < 0 {
		return odd()
	}
	f := l[i]
	in := []json.RawMessage{}
	for _, r := range rules {
		var x json.RawMessage
		for _, raw := range f.Inbound {
			n, err := doPlain(raw)
			if err != nil {
				return err
			}
			if same(n, r) {
				x = raw
				break
			}
			// A rule that only lost networks keeps its other sources.
			var old doRule
			n.tidy()
			if json.Unmarshal(raw, &old) == nil && len(r.Others) > 0 && n.Proto == r.Proto && n.From == r.From && n.To == r.To && slices.Equal(n.Others, r.Others) {
				old.Sources.Addresses = texts(r.Sources)
				x, _ = json.Marshal(old)
			}
		}
		if x == nil {
			if len(r.Others) > 0 || r.Proto == "other" || r.Proto == "all" {
				return odd()
			}
			n := doRule{Protocol: r.Proto, Ports: portText(r), Sources: doFrom{Addresses: texts(r.Sources)}}
			if r.Proto == "icmp" {
				n.Ports = "0"
			}
			if x, err = json.Marshal(n); err != nil {
				return err
			}
		}
		in = append(in, x)
	}
	return o.json(ctx, http.MethodPut, "/firewalls/"+group, f.body(f.Name, in, f.Droplets, f.Tags), nil)
}

func (f doWall) body(name string, in []json.RawMessage, droplets []int64, tags []string) map[string]any {
	out := f.Outbound
	if len(out) == 0 {
		out = json.RawMessage("[]")
	}
	return map[string]any{"name": name, "inbound_rules": append([]json.RawMessage{}, in...), "outbound_rules": out, "droplet_ids": append([]int64{}, droplets...), "tags": append([]string{}, tags...)}
}

func (o *ocean) own(ctx context.Context, group, name string) error {
	l, err := o.all(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(l, func(f doWall) bool { return f.ID == group })
	if i < 0 {
		return odd()
	}
	f := l[i]
	if !slices.Contains(f.Droplets, o.id()) {
		return fault.New(409, "CLD-BY-LABEL", "This firewall reaches the server through a tag, so it cannot be taken off this server alone.", "Change the tag in the console of the provider.")
	}
	if err := o.json(ctx, http.MethodPost, "/firewalls", f.body(name, f.Inbound, []int64{o.id()}, nil), nil); err != nil {
		return err
	}
	return o.json(ctx, http.MethodDelete, "/firewalls/"+group+"/droplets", map[string]any{"droplet_ids": []int64{o.id()}}, nil)
}
