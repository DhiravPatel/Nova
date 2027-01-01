package compose

import (
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// node is a value of a file with its place. Anchors are resolved, so that a
// mistake is shown where it was written.
type node struct {
	file      string
	line, col int
	kind      byte // 's' text, 'l' list, 'm' names with values, 'n' nothing
	tag       string
	text      string
	// secret: a part of the text came from a secret.
	secret bool
	list   []*node
	keys   []key
}

type key struct {
	name      string
	line, col int
	val       *node
}

func (n *node) get(name string) *node {
	if n != nil {
		for i := range n.keys {
			if n.keys[i].name == name {
				return n.keys[i].val
			}
		}
	}
	return nil
}

func (n *node) set(k key) {
	for i := range n.keys {
		if n.keys[i].name == k.name {
			n.keys[i] = k
			return
		}
	}
	n.keys = append(n.keys, k)
}

func (n *node) none() bool { return n == nil || n.kind == 'n' }

const (
	maxNodes = 50_000
	maxDepth = 60
)

var errLarge = errors.New("the file is too deep or unfolds to too much")

// brokenAt finds the line that makes the text unreadable: the one after the
// longest beginning that is fine. The library often names where the block
// began instead. At the end of a long file its own answer has to do.
func brokenAt(text string, said int) int {
	lines := strings.SplitAfter(text, "\n")
	for n, tries := len(lines)-1, 0; n > 0 && tries < 300 && len(text) < 100<<10; n, tries = n-1, tries+1 {
		var doc yaml.Node
		if yaml.Unmarshal([]byte(strings.Join(lines[:n], "")), &doc) == nil {
			return n + 1
		}
	}
	return said
}

// loader turns YAML into nodes. Anchors can unfold a small file into billions
// of values; the count ends that.
type loader struct {
	r     *reader
	file  string
	count int
}

var yamlLine = regexp.MustCompile(`line (\d+): (.*)`)

func (r *reader) load(f File) *node {
	d := yaml.NewDecoder(strings.NewReader(f.Text))
	var doc yaml.Node
	err := d.Decode(&doc)
	if errors.Is(err, io.EOF) {
		r.at(&node{file: f.Name, line: 1}, "empty", "The file is empty.", "Describe at least one service.")
		return nil
	}
	if err == nil {
		var more yaml.Node
		if e := d.Decode(&more); e == nil {
			r.at(&node{file: f.Name, line: more.Line}, "documents", "The file has several parts that are separated by ---.", "Keep one part in each file.")
			return nil
		} else if !errors.Is(e, io.EOF) {
			err = e
		}
	}
	if err != nil {
		line, text := 1, strings.TrimPrefix(err.Error(), "yaml: ")
		if m := yamlLine.FindStringSubmatch(text); m != nil {
			line, _ = strconv.Atoi(m[1])
			text = m[2]
		}
		line = brokenAt(f.Text, line)
		r.at(&node{file: f.Name, line: line}, "form", "This is not valid YAML: "+text+".", "Look at the spaces at the beginning of this line and the one before.")
		return nil
	}
	l := &loader{r: r, file: f.Name}
	if len(doc.Content) == 0 {
		return nil
	}
	n, err := l.take(doc.Content[0], 0)
	if err != nil {
		r.at(&node{file: f.Name, line: 1}, "large", "This file unfolds to more than NOVA reads.", "Use fewer anchors.")
		return nil
	}
	return n
}

func (l *loader) take(y *yaml.Node, depth int) (*node, error) {
	if l.count++; l.count > maxNodes || depth > maxDepth {
		return nil, errLarge
	}
	n := &node{file: l.file, line: y.Line, col: y.Column, tag: y.Tag}
	switch y.Kind {
	case yaml.AliasNode:
		x, err := l.take(y.Alias, depth+1)
		if x != nil {
			c := *x
			c.line, c.col = y.Line, y.Column
			x = &c
		}
		return x, err
	case yaml.ScalarNode:
		n.kind, n.text = 's', y.Value
		if y.Tag == "!!null" {
			n.kind, n.text = 'n', ""
		}
	case yaml.SequenceNode:
		n.kind = 'l'
		for _, c := range y.Content {
			x, err := l.take(c, depth+1)
			if err != nil {
				return nil, err
			}
			n.list = append(n.list, x)
		}
	case yaml.MappingNode:
		n.kind = 'm'
		var under []*node
		for i := 0; i+1 < len(y.Content); i += 2 {
			k := y.Content[i]
			v, err := l.take(y.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			if k.Kind != yaml.ScalarNode {
				l.r.at(&node{file: l.file, line: k.Line, col: k.Column}, "form", "A name has to be a simple text.", "")
				continue
			}
			if k.Value == "<<" && k.Tag == "!!merge" {
				if v.kind == 'l' {
					under = append(under, v.list...)
				} else {
					under = append(under, v)
				}
				continue
			}
			if n.get(k.Value) != nil {
				l.r.word(&node{file: l.file, line: k.Line, col: k.Column}, "twice", k.Value, `"`+k.Value+`" is written twice.`, "Remove one of them.")
			}
			n.set(key{k.Value, k.Line, k.Column, v})
		}
		for _, u := range under { // what is written here goes before
			for _, k := range u.keys {
				if n.get(k.name) == nil {
					n.keys = append(n.keys, k)
				}
			}
		}
	default:
		n.kind = 'n'
	}
	return n, nil
}

// ---- Several files -----------------------------------------------------------

// What a later file says replaces these, although they are lists.
var replaced = map[string]bool{"command": true, "entrypoint": true, "test": true}

// Lists with "name=value" are joined by the name.
var pairs = map[string]bool{"environment": true, "labels": true, "args": true, "extra_hosts": true, "sysctls": true, "driver_opts": true}

func join(a, b *node, name string) *node {
	switch {
	case b == nil:
		return a
	case b.tag == "!reset":
		return nil
	case a == nil || b.tag == "!override" || replaced[name]:
		return b
	}
	if pairs[name] {
		a, b = named(a, name), named(b, name)
	}
	switch name {
	case "depends_on", "networks": // either a list of names or names with settings
		if a.kind != b.kind {
			a, b = named(a, name), named(b, name)
		}
	}
	if a.kind != b.kind || a.kind == 's' || a.kind == 'n' {
		if b.kind == 'n' {
			return a
		}
		return b
	}
	out := *b
	if a.kind == 'l' {
		out.list = nil
		for _, x := range append(append([]*node{}, a.list...), b.list...) {
			if i := same(out.list, x, name); i >= 0 {
				out.list[i] = x
			} else {
				out.list = append(out.list, x)
			}
		}
		return &out
	}
	out.keys = append([]key(nil), a.keys...)
	for _, k := range b.keys {
		old := out.get(k.name)
		k.val = join(old, k.val, k.name)
		if k.val == nil {
			for i := range out.keys {
				if out.keys[i].name == k.name {
					out.keys = append(out.keys[:i:i], out.keys[i+1:]...)
					break
				}
			}
			continue
		}
		out.set(k)
	}
	return &out
}

// same finds an entry that a later one replaces: the same text, or a mount
// with the same place inside.
func same(l []*node, x *node, name string) int {
	target := func(n *node) string {
		if n.kind == 'm' {
			if t := n.get("target"); t != nil {
				return t.text
			}
			return ""
		}
		if p := strings.Split(n.text, ":"); name == "volumes" && len(p) > 1 {
			return p[1]
		}
		return n.text
	}
	for i, y := range l {
		if name == "volumes" && target(y) != "" && target(y) == target(x) || y.kind == 's' && x.kind == 's' && y.text == x.text {
			return i
		}
	}
	return -1
}

// named turns a list such as "A=1" into names with values.
func named(n *node, what string) *node {
	if n.kind != 'l' {
		return n
	}
	out := *n
	out.kind, out.list, out.keys = 'm', nil, nil
	for _, x := range n.list {
		if x.kind != 's' {
			continue // the reader complains about the original
		}
		name, v, has := strings.Cut(x.text, "=")
		if what == "extra_hosts" && !has {
			name, v, has = strings.Cut(x.text, ":")
		}
		c := *x
		if c.text = v; !has {
			c.kind = 'n'
		}
		out.set(key{name, x.line, x.col, &c})
	}
	return &out
}
