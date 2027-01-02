package dsk

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
)

const spaceMax = 64 << 10

var hide = redact.New(nil)

// LinkIn is an address inside NOVA: "#/files?path=/srv".
type LinkIn struct {
	Link  string `json:"link"`
	Title string `json:"title"`
}

// ThingIn is what an address points at.
type ThingIn struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Gone tells why a link leads nowhere, as far as the person may know it.
type Gone struct {
	Deleted bool   `json:"deleted"`
	At      string `json:"at,omitempty"`
	By      string `json:"by,omitempty"`
	Name    string `json:"name,omitempty"`
	// History is true if the person may open the history of the thing.
	History bool `json:"history"`
}

// WorkspaceIn names a project; Workspace is opaque like a layout.
type WorkspaceIn struct {
	Project   string          `json:"project"`
	Workspace json.RawMessage `json:"workspace,omitempty"`
}

func (in WorkspaceIn) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
}

type WorkspaceOut struct {
	Workspace json.RawMessage `json:"workspace,omitempty"`
	By        string          `json:"by,omitempty"`
	At        string          `json:"at,omitempty"`
}

var (
	link  = regexp.MustCompile(`^#/[a-z][a-z0-9-]{0,30}(\?[^\s#]*)?$`)
	ended = regexp.MustCompile(`\.(delete|remove|drop|purge|forget)(\.|$)`)
)

func (d *Desk) registerLinks() {
	k := d.k
	// What belonged to a project or a person goes with it.
	k.On("project.deleted", func(ctx context.Context, e core.Event) {
		if _, err := k.Records.Exec(ctx, `DELETE FROM dsk_workspace WHERE project=?`, e.Object.ID); err != nil {
			k.Log.Warn("the workspace of a project was not removed", "err", err)
		}
	})
	k.On("person.removed", func(ctx context.Context, e core.Event) {
		_, err := k.Records.Exec(ctx, `DELETE FROM dsk_layout WHERE person=?`, e.Object.ID)
		_, past := k.Records.Exec(ctx, `DELETE FROM dsk_layout_past WHERE person=?`, e.Object.ID)
		_, picture := k.Volatile.Exec(ctx, `DELETE FROM dsk_picture WHERE person=?`, e.Object.ID)
		if err = errors.Join(err, past, picture); err != nil {
			k.Log.Warn("the desktop of a removed person was not removed", "err", err)
		}
	})
	core.Handle(k, core.Action{Name: "desktop.link.send", Feature: "DSK-13", Permission: core.SignedIn, Risk: core.Change, Quiet: true}, d.sendLink)
	core.Handle(k, core.Action{Name: "desktop.link.look", Feature: "DSK-16", Permission: core.SignedIn, Risk: core.View}, d.lookLink)
	core.Handle(k, core.Action{Name: "desktop.workspace.get", Feature: "DSK-05", Permission: "projects.read", Risk: core.View}, func(c *core.Ctx, in WorkspaceIn) (WorkspaceOut, error) {
		var out WorkspaceOut
		var s string
		err := k.DB().QueryRowContext(c, `SELECT workspace,by_name,at FROM dsk_workspace WHERE project=?`, in.Project).Scan(&s, &out.By, &out.At)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !json.Valid([]byte(s)) {
			return WorkspaceOut{}, nil
		}
		if err == nil {
			out.Workspace = json.RawMessage(s)
		}
		return out, err
	})
	core.Handle(k, core.Action{Name: "desktop.workspace.set", Feature: "DSK-05", Permission: "projects.edit", Risk: core.Change}, d.setWorkspace)
}

// sendLink puts a link among the messages of the same person, who finds it on
// the computer.
func (d *Desk) sendLink(c *core.Ctx, in LinkIn) (struct{}, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" || utf8.RuneCountInString(title) > 200 {
		return struct{}{}, fault.Invalid("title", "Enter 1 to 200 characters.")
	}
	if len(in.Link) > 2000 || !link.MatchString(in.Link) {
		return struct{}{}, fault.Invalid("link", "This is not an address inside NOVA.")
	}
	return struct{}{}, d.Tell(c, c.Person.ID, Note{Kind: KindNews, Severity: Info, Module: "DSK", Cause: "link:" + in.Link, Title: "A link from your other device: " + hide.Text(title),
		Object: core.Object{Kind: "link", ID: in.Link, Name: hide.Text(title)}})
}

// lookLink finds the deletion of a thing in the audit log. Who may not read
// the log learns only of deletions of their own.
func (d *Desk) lookLink(c *core.Ctx, in ThingIn) (Gone, error) {
	out := Gone{History: c.MayAll("audit.read")}
	if in.Kind == "" || in.ID == "" || len(in.ID) > 4096 {
		return out, fault.Invalid("id", "Name the thing.")
	}
	// Only the newest entry counts: a path may have been used again.
	var action, at, person, by, name string
	err := d.k.DB().QueryRowContext(c, `SELECT action,at,person,person_name,object_name FROM audit WHERE object_kind=? AND object_id=? AND phase='done' ORDER BY seq DESC LIMIT 1`, in.Kind, in.ID).Scan(&action, &at, &person, &by, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err == nil && ended.MatchString(action) && (out.History || person == c.Person.ID) {
		out.Deleted, out.At, out.By, out.Name = true, at, by, name
	}
	return out, err
}

func (d *Desk) setWorkspace(c *core.Ctx, in WorkspaceIn) (struct{}, error) {
	none := struct{}{}
	if in.Project == "" {
		return none, fault.Invalid("project", "Choose a project.")
	}
	if len(in.Workspace) == 0 || string(in.Workspace) == "null" {
		_, err := d.k.Records.Exec(c, `DELETE FROM dsk_workspace WHERE project=?`, in.Project)
		return none, err
	}
	if len(in.Workspace) > spaceMax {
		return none, fault.New(413, "TOO-LARGE", "This workspace is too large to be stored.", "Close some windows.")
	}
	if in.Workspace[0] != '{' {
		return none, fault.Invalid("workspace", "The workspace has to be an object.")
	}
	// Everybody in the project gets it, so nothing that looks like a secret
	// travels along.
	if hide.Text(string(in.Workspace)) != string(in.Workspace) {
		return none, fault.Invalid("workspace", "An address in this workspace contains something that looks like a secret. Close that window.")
	}
	_, err := d.k.Records.Exec(c, `INSERT INTO dsk_workspace VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET workspace=excluded.workspace, by_name=excluded.by_name, at=excluded.at`,
		in.Project, string(in.Workspace), c.Person.Name, core.Now())
	return none, err
}
