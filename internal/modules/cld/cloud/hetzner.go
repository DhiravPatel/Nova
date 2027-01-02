package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/nova-desktop/nova/internal/fault"
)

type hetzner struct {
	web
	server string
}

type hzRule struct {
	Direction string   `json:"direction"`
	Protocol  string   `json:"protocol"`
	Port      *string  `json:"port,omitempty"`
	Sources   []string `json:"source_ips"`
	Targets   []string `json:"destination_ips"`
	Note      *string  `json:"description,omitempty"`
}

type hzUse struct {
	Type   string `json:"type"`
	Server *struct {
		ID int64 `json:"id"`
	} `json:"server,omitempty"`
	Label *struct {
		Selector string `json:"selector"`
	} `json:"label_selector,omitempty"`
	Resources []hzUse `json:"applied_to_resources,omitempty"`
}

type hzWall struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Rules   []hzRule `json:"rules"`
	Applied []hzUse  `json:"applied_to"`
}

func (h *hetzner) one(ctx context.Context, id string) (hzWall, error) {
	var a struct {
		Wall hzWall `json:"firewall"`
	}
	err := h.json(ctx, http.MethodGet, "/firewalls/"+id, nil, &a)
	if err == nil && strconv.FormatInt(a.Wall.ID, 10) != id {
		err = odd()
	}
	return a.Wall, err
}

func (h *hetzner) read(ctx context.Context) (w Wall, err error) {
	var a struct {
		Server struct {
			ID  int64 `json:"id"`
			Net struct {
				Walls []struct {
					ID     int64  `json:"id"`
					Status string `json:"status"`
				} `json:"firewalls"`
			} `json:"public_net"`
		} `json:"server"`
	}
	if err := h.json(ctx, http.MethodGet, "/servers/"+h.server, nil, &a); err != nil {
		return w, err
	}
	if strconv.FormatInt(a.Server.ID, 10) != h.server || a.Server.Net.Walls == nil || len(a.Server.Net.Walls) > mostGroups {
		return w, odd()
	}
	for _, x := range a.Server.Net.Walls {
		id := strconv.FormatInt(x.ID, 10)
		f, err := h.one(ctx, id)
		if err != nil {
			return w, err
		}
		g := Group{ID: id, Name: f.Name}
		others := map[int64]bool{}
		for _, u := range f.Applied {
			for _, r := range append([]hzUse{u}, u.Resources...) {
				if r.Server != nil && r.Server.ID != a.Server.ID {
					others[r.Server.ID] = true
				}
			}
		}
		g.Machines = len(others)
		for _, r := range f.Rules {
			if r.Direction != "in" {
				continue
			}
			n, err := r.plain()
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

func (r hzRule) plain() (n Rule, err error) {
	if n.Sources, err = nets(r.Sources); err != nil {
		return n, err
	}
	if r.Note != nil {
		n.Note = *r.Note
	}
	switch r.Protocol {
	case "tcp", "udp":
		if r.Port == nil {
			return n, odd()
		}
		var ok bool
		if n.From, n.To, ok = ports(*r.Port); !ok {
			return n, odd()
		}
		n.Proto = r.Protocol
	case "icmp":
		n.Proto = "icmp"
	default:
		n.Proto, n.Others = "other", []string{safe(r.Protocol)}
	}
	return n, nil
}

func (h *hetzner) set(ctx context.Context, group string, rules []Rule) error {
	f, err := h.one(ctx, group)
	if err != nil {
		return err
	}
	out := []hzRule{}
	var in []hzRule
	for _, r := range f.Rules {
		if r.Direction == "in" {
			in = append(in, r)
		} else {
			out = append(out, r) // what may leave stays as it is
		}
	}
	for _, r := range rules {
		var x hzRule
		for _, o := range in {
			if n, err := o.plain(); err == nil && same(n, r) {
				x = o
				break
			}
		}
		if x.Direction == "" {
			if r.Proto == "other" {
				return odd()
			}
			note := r.Note
			x = hzRule{Direction: "in", Protocol: r.Proto, Sources: texts(r.Sources), Targets: []string{}, Note: &note}
			if r.Proto != "icmp" {
				p := portText(r)
				x.Port = &p
			}
		}
		out = append(out, x)
	}
	return h.json(ctx, http.MethodPost, "/firewalls/"+group+"/actions/set_rules", map[string]any{"rules": out}, nil)
}

func (h *hetzner) own(ctx context.Context, group, name string) error {
	f, err := h.one(ctx, group)
	if err != nil {
		return err
	}
	id, _ := strconv.ParseInt(h.server, 10, 64)
	direct := false
	for _, u := range f.Applied {
		direct = direct || u.Type == "server" && u.Server != nil && u.Server.ID == id
	}
	if !direct {
		return fault.New(409, "CLD-BY-LABEL", "This firewall reaches the server through a label, so it cannot be taken off this server alone.", "Change the label in the console of the provider.")
	}
	me := map[string]any{"type": "server", "server": map[string]any{"id": id}}
	rules := f.Rules
	if rules == nil {
		rules = []hzRule{}
	}
	var made struct {
		Wall struct {
			ID json.Number `json:"id"`
		} `json:"firewall"`
	}
	// The new one comes first. Until the old one is gone both count together,
	// and as their rules are the same, nothing opens or closes meanwhile.
	if err := h.json(ctx, http.MethodPost, "/firewalls", map[string]any{"name": name, "rules": rules, "apply_to": []any{me}}, &made); err != nil {
		return err
	}
	return h.json(ctx, http.MethodPost, "/firewalls/"+group+"/actions/remove_from_resources", map[string]any{"remove_from": []any{me}}, nil)
}
