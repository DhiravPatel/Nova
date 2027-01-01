package api

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Compare lists everything in the new description that could break a program
// written for the old one (API-07). Adding is always allowed. An empty list is
// the condition for a release.
//
// Fields of inputs are never called required, because the server decides that
// with a sentence and not with a form. What goes in must still be accepted, so
// no field may disappear; what comes out must still be there, so no field may
// disappear or become one that is sometimes missing.
func Compare(old, now *Document) []string {
	var out []string
	for _, path := range slices.Sorted(maps.Keys(old.Paths)) {
		for method, a := range old.Paths[path] {
			b, ok := now.Paths[path][method]
			if !ok {
				if a.Nova.Ends == nil && a.Nova.State != "trial" {
					out = append(out, a.ID+" is gone. Announce its end a year ahead first.")
				}
				continue
			}
			if a.Nova.State == "trial" {
				continue
			}
			say := func(format string, args ...any) { out = append(out, a.ID+": "+fmt.Sprintf(format, args...)) }
			if a.Nova.Permission != b.Nova.Permission {
				say("needs the right %s instead of %s, so the tokens of today stop.", b.Nova.Permission, a.Nova.Permission)
			}
			if !a.Nova.Confirm && b.Nova.Confirm {
				say("asks for a confirmation that it did not need before.")
			}
			if b.Nova.State == "trial" {
				say("was stable and is now on trial.")
			}
			c := &comparison{old: old, now: now, say: say, seen: map[string]bool{}}
			for _, p := range a.Parameters {
				i := slices.IndexFunc(b.Parameters, func(q Parameter) bool { return q.Name == p.Name })
				if i < 0 {
					say("the parameter %s is gone.", p.Name)
					continue
				}
				c.schema("input", p.Content["application/json"].Schema, b.Parameters[i].Content["application/json"].Schema, true)
			}
			if a.RequestBody != nil && b.RequestBody != nil {
				c.schema("request", a.RequestBody.Content["application/json"].Schema, b.RequestBody.Content["application/json"].Schema, true)
			}
			c.schema("answer", a.Responses["200"].Content["application/json"].Schema, b.Responses["200"].Content["application/json"].Schema, false)
		}
	}
	return out
}

type comparison struct {
	old, now *Document
	say      func(string, ...any)
	seen     map[string]bool
}

func follow(d *Document, s *Schema) (*Schema, string) {
	if s == nil || s.Ref == "" {
		return s, ""
	}
	n := strings.TrimPrefix(s.Ref, "#/components/schemas/")
	return d.Components.Schemas[n], n
}

func typeOf(s *Schema) (name string, null bool) {
	switch t := s.Type.(type) {
	case string:
		return t, t == "null"
	case []string:
		for _, x := range t {
			if x == "null" {
				null = true
			} else {
				name = x
			}
		}
	case []any: // read from a file
		for _, x := range t {
			if x == "null" {
				null = true
			} else {
				name, _ = x.(string)
			}
		}
	}
	return name, null
}

// plain takes the "or null" off a reference.
func plain(s *Schema) (x *Schema, null bool) {
	if s != nil && len(s.AnyOf) == 2 {
		return s.AnyOf[0], true
	}
	return s, false
}

func (c *comparison) schema(at string, a, b *Schema, in bool) {
	if a == nil {
		return
	}
	if b == nil {
		c.say("%s is gone.", at)
		return
	}
	a, an := plain(a)
	b, bn := plain(b)
	a, name := follow(c.old, a)
	b, other := follow(c.now, b)
	if a == nil || b == nil {
		return
	}
	if name != "" {
		key := fmt.Sprint(name, "|", other, "|", in)
		if c.seen[key] {
			return
		}
		c.seen[key] = true
	}
	at1, n1 := typeOf(a)
	at2, n2 := typeOf(b)
	an, bn = an || n1, bn || n2
	if at1 == "" && at2 != "" && !in || at1 == "" {
		return // it could be anything, so nobody can rely on its form
	}
	switch {
	case at1 != at2 && !(at1 == "integer" && at2 == "number" && in) && !(in && at2 == ""):
		c.say("%s is now %s and was %s.", at, word(at2), word(at1))
		return
	case a.Format != b.Format:
		c.say("%s has another form of text (%q, was %q).", at, b.Format, a.Format)
	case !in && bn && !an:
		c.say("%s can now be empty (null).", at)
	case in && an && !bn:
		c.say("%s no longer takes null.", at)
	}
	for _, f := range slices.Sorted(maps.Keys(a.Properties)) {
		x, ok := b.Properties[f]
		if !ok {
			c.say("%s.%s is gone.", at, f)
			continue
		}
		if !in && slices.Contains(a.Required, f) && !slices.Contains(b.Required, f) {
			c.say("%s.%s is now sometimes missing.", at, f)
		}
		c.schema(at+"."+f, a.Properties[f], x, in)
	}
	c.schema(at+"[]", a.Items, b.Items, in)
	c.schema(at+"{}", a.Additional, b.Additional, in)
}

func word(s string) string {
	if s == "" {
		return "anything"
	}
	return s
}
