package aud

import (
	"encoding/json"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
)

// where is a part of the projects module.
type where interface {
	Of(path string) (core.Object, bool)
}

// reader decides for one answer which entries a person sees (PRM-05). Who
// holds audit.read on the whole server sees everything. Others see the entries
// of what their right covers, without anything that tells of the rest: no
// network address, no session, and no facts that could name other things.
type reader struct {
	c     *core.Ctx
	whole bool
	known map[core.Object]bool
	at    map[string]core.Object // of a file path
}

func newReader(c *core.Ctx) *reader {
	return &reader{c: c, whole: c.MayAll(read), known: map[core.Object]bool{}, at: map[string]core.Object{}}
}

// of is the place of a file by its name only. The entry is about the name, so
// links are not followed and no worker is asked.
func (r *reader) of(path string) core.Object {
	o, ok := r.at[path]
	if !ok {
		if w, has := core.Use[where](r.c.K, "prj.where"); has {
			o, _ = w.Of(path)
		}
		r.at[path] = o
	}
	return o
}

// may asks for a permission on the object of an entry. The place that the
// entry was written with counts first: an entry stays with its project, also
// after the object is gone.
func (r *reader) may(permission string, o core.Object) bool {
	key := core.Object{Kind: o.Kind, ID: o.ID, Project: o.Project, Env: permission}
	yes, ok := r.known[key]
	if ok {
		return yes
	}
	switch {
	case o.Project != "":
		yes = r.c.MayAt(permission, o)
	case o.ID == "":
		yes = r.c.MayAll(permission)
	case o.Kind == "project":
		o.Project = o.ID
		yes = r.c.MayAt(permission, o)
	case pathKind(o.Kind):
		at := r.of(o.ID)
		yes = at.ID != "" && r.c.MayAt(permission, core.Object{Kind: "file", ID: o.ID, Project: at.ID}) || r.c.MayAll(permission)
	default:
		yes = r.c.May(permission, o)
	}
	if len(r.known) < 50_000 {
		r.known[key] = yes
	}
	return yes
}

func pathKind(kind string) bool { return kind == "file" || kind == "folder" || kind == "repository" }

func (r *reader) sees(o core.Object) bool { return r.whole || r.may(read, o) }

// clear are facts that say something about the action itself. Everything else
// could name things outside of the right of the reader.
var clear = map[string]bool{"error": true, "reason": true, "state": true, "on": true, "verb": true, "level": true, "version": true, "rule": true, "permission": true, "env": true, "raised": true}

func trimmed(raw json.RawMessage) json.RawMessage {
	var d map[string]any
	if json.Unmarshal(raw, &d) != nil {
		return json.RawMessage(`{}`)
	}
	out := map[string]any{}
	for k, v := range d {
		switch v := v.(type) {
		case bool, float64:
			out[k] = v
		case string:
			if clear[k] {
				out[k] = v
			}
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

func (r *reader) show(e Entry) Entry {
	if !r.whole {
		e.IP, e.Session, e.Detail, e.RaisedFor, e.ProgramID = "", "", trimmed(e.Detail), "", ""
	}
	return e
}

func (r *reader) step(e core.AuditEntry) core.AuditEntry {
	if !r.whole {
		e.IP, e.Session, e.Detail = "", "", trimmed(e.Detail)
	}
	return e
}

// projects are the projects of the log that this reader sees. They are found by
// jumping through the index.
func (r *reader) projects() ([]string, error) {
	rows, err := r.c.K.DB().QueryContext(r.c, `WITH RECURSIVE p(id) AS (
		SELECT min(project) FROM audit WHERE project <> '' UNION ALL SELECT (SELECT min(project) FROM audit WHERE project <> '' AND project > p.id) FROM p WHERE p.id IS NOT NULL)
		SELECT id FROM p WHERE id IS NOT NULL LIMIT 5000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if r.may(read, core.Object{Kind: "project", ID: id, Project: id}) {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

func anys(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}
