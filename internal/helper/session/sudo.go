package session

import (
	"encoding/json"
	"slices"
	"strconv"

	"github.com/nova-desktop/nova/internal/accounts"
)

// sudoRights reads the JSON of cvtsudoers and reports whether any rule gives
// the account rights through sudo: "sudo" if a password is asked for,
// "sudo-without-password" otherwise. Every rule counts, whatever command it
// names, because most programs that run as root can be talked into more. What
// it does not understand counts as well.
func sudoRights(raw []byte, a accounts.Account, groups []string) []string {
	if len(raw) == 0 {
		return nil
	}
	var f struct {
		Specs []struct {
			Users []map[string]any `json:"User_List"`
			Cmnds []struct {
				Options []map[string]any `json:"Options"`
			} `json:"Cmnd_Specs"`
		} `json:"User_Specs"`
	}
	if json.Unmarshal(raw, &f) != nil {
		return []string{"unknown"}
	}
	found, free := false, false
	for _, s := range f.Specs {
		if !concerns(s.Users, a, groups) {
			continue
		}
		found = true
		for _, c := range s.Cmnds {
			for _, o := range c.Options {
				if v, ok := o["authenticate"].(bool); ok && !v {
					free = true
				}
			}
		}
	}
	switch {
	case free:
		return []string{"sudo-without-password"}
	case found:
		return []string{"sudo"}
	}
	return nil
}

func concerns(users []map[string]any, a accounts.Account, groups []string) bool {
	hit := false
	for _, u := range users {
		not, _ := u["negated"].(bool)
		match, known := false, false
		if n, ok := u["username"].(string); ok {
			match, known = n == "ALL" || n == a.Name, true
		}
		if n, ok := number(u["userid"]); ok {
			match, known = n == a.UID, true
		}
		if n, ok := u["usergroup"].(string); ok {
			match, known = slices.Contains(groups, n), true
		}
		if n, ok := number(u["usergid"]); ok {
			match, known = n == a.GID, true
		}
		if !known {
			// A net group, an outside group or something new.
			match = !not
		}
		if match {
			hit = !not // the last one that fits decides, as in sudo
		}
	}
	return hit
}

func number(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), true
	case string:
		n, err := strconv.Atoi(x)
		return n, err == nil
	}
	return 0, false
}
