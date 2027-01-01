package fil

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/accounts"
)

// sudoers is what counts in a set of rules: who has full rights for certain.
type sudoers struct {
	root   bool
	people []string
	// other is set if sudo asks for the password of root or of another
	// account, which may not exist.
	other bool
}

// member is an entry of a list in the output of cvtsudoers.
type member map[string]any

func (m member) not() bool { v, _ := m["negated"].(bool); return v }

type ruleSet struct {
	Defaults []struct {
		Options []map[string]any
	}
	Specs []struct {
		Users []member `json:"User_List"`
		Hosts []member `json:"Host_List"`
		Cmnds []struct {
			Users   []member `json:"runasusers"`
			Groups  []member `json:"runasgroups"`
			Options []map[string]any
			Cmnds   []member `json:"Commands"`
		} `json:"Cmnd_Specs"`
	} `json:"User_Specs"`
}

// readSudoers reads what "cvtsudoers -f json -e" says. Every doubt counts
// against full rights: a rule that is limited to a server, a time or some
// commands, or that is given to a group which cannot be looked up.
func readSudoers(raw string, sys accounts.Reader) (*sudoers, error) {
	i := strings.IndexByte(raw, '{') // warnings may stand in front
	if i < 0 {
		return nil, errors.New("no rules were shown")
	}
	var set ruleSet
	if err := json.NewDecoder(strings.NewReader(raw[i:])).Decode(&set); err != nil {
		return nil, err
	}
	all, err := sys.All()
	if err != nil {
		return nil, err
	}
	people, err := sys.People()
	if err != nil {
		return nil, err
	}
	out := &sudoers{}
	for _, d := range set.Defaults {
		for _, o := range d.Options {
			for _, k := range []string{"rootpw", "targetpw", "runaspw"} {
				if v, there := o[k]; there && v != false {
					out.other = true
				}
			}
		}
	}
	full := func(a accounts.Account) (bool, error) {
		g, err := sys.Groups(a)
		return err == nil && set.full(a, g), err
	}
	if i := slices.IndexFunc(all, func(a accounts.Account) bool { return a.Name == "root" && a.UID == 0 }); i >= 0 {
		if out.root, err = full(all[i]); err != nil {
			return nil, err
		}
	}
	for _, a := range people {
		ok, err := full(a)
		if err != nil {
			return nil, err
		}
		if ok {
			out.people = append(out.people, a.Name)
		}
	}
	return out, nil
}

// full follows the rules in their order; as in sudo the last one decides.
func (s *ruleSet) full(a accounts.Account, groups []string) bool {
	has := false
	for _, r := range s.Specs {
		sure, maybe := meant(r.Users, a, groups, false), meant(r.Users, a, groups, true)
		for _, c := range r.Cmnds {
			grants := sure && every(r.Hosts, "hostname") && (every(c.Users, "username") || len(c.Users) == 0 && len(c.Groups) == 0 || onlyRoot(c.Users))
			for _, o := range c.Options {
				for k := range o {
					if k == "notbefore" || k == "notafter" {
						grants = false
					}
				}
			}
			for _, m := range c.Cmnds {
				switch {
				case m.not():
					has = has && !maybe
				case m["command"] == "ALL" && grants:
					has = true
				}
			}
		}
	}
	return has
}

// every is true for a list that means ALL without an exception.
func every(l []member, key string) bool {
	return slices.ContainsFunc(l, func(m member) bool { return m[key] == "ALL" }) && !slices.ContainsFunc(l, member.not)
}

func onlyRoot(l []member) bool {
	return slices.ContainsFunc(l, func(m member) bool { return m["username"] == "root" }) && !slices.ContainsFunc(l, member.not)
}

// meant tells whether a list of accounts means this one. doubt is the answer
// for entries that cannot be looked up here, such as net groups.
func meant(l []member, a accounts.Account, groups []string, doubt bool) bool {
	hit := false
	for _, m := range l {
		fits := false
		switch {
		case m["username"] != nil:
			fits = m["username"] == "ALL" || m["username"] == a.Name
		case m["userid"] != nil:
			fits = number(m["userid"]) == a.UID
		case m["usergroup"] != nil:
			n, _ := m["usergroup"].(string)
			fits = slices.Contains(groups, n)
		case m["usergid"] != nil:
			fits = number(m["usergid"]) == a.GID
		case m.not() != doubt:
			fits = true // the worse of both answers
		}
		if fits {
			hit = !m.not()
		}
	}
	return hit
}

func number(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case string:
		if n, err := strconv.Atoi(x); err == nil {
			return n
		}
	}
	return -1
}

// sudoKeeps refuses rules with which nobody, or only root, would be left. It
// does not matter that there was nobody before either: an account that NOVA
// does not count among the people would be locked out without a warning.
func sudoKeeps(before, after *sudoers) error {
	switch {
	case !after.root:
		return lockedOut("With this content root itself would have no full rights in sudo.", "Keep the line “root ALL=(ALL:ALL) ALL”.", 0)
	case len(after.people) == 0:
		next := "Keep a line that gives at least one person all commands, such as “%sudo ALL=(ALL:ALL) ALL”."
		if len(before.people) > 0 {
			next = "Keep all commands for at least one person, such as “" + before.people[0] + "”."
		}
		return lockedOut("With this content no person would have full rights any more.", next, 0)
	case after.other && !before.other:
		return lockedOut("With this content sudo would ask for the password of another account, which may have none.", "Take out rootpw, targetpw and runaspw.", 0)
	}
	return nil
}
