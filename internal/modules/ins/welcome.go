package ins

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Welcome is how far a person has come on the way to a first result.
type Welcome struct {
	Choice  string   `json:"choice"` // "", sample, repository or look
	Done    []string `json:"done"`
	Project string   `json:"project"` // of the sample
	Hidden  bool     `json:"hidden"`
	Team    bool     `json:"team"` // somebody else was here first
	// Adopt: offer to look for what already runs here (INS-13).
	Adopt bool `json:"adopt"`
}

type WelcomeSet struct {
	Choice  *string   `json:"choice,omitempty"`
	Done    *[]string `json:"done,omitempty"`
	Project *string   `json:"project,omitempty"`
	Hidden  *bool     `json:"hidden,omitempty"`
}

// steps of the checklist, five at most.
var welcomeSteps = []string{"create", "open", "change", "see", "next"}

func (m *Module) registerWelcome() {
	core.Handle(m.k, core.Action{Name: "ins.welcome.get", Feature: "INS-14", Permission: core.SignedIn, Risk: core.View}, func(c *core.Ctx, _ struct{}) (Welcome, error) {
		return m.welcome(c)
	})
	// Quiet: ticking a step has no weight. The sample project is recorded by
	// the action that creates or deletes it.
	core.Handle(m.k, core.Action{Name: "ins.welcome.set", Feature: "INS-14", Permission: core.SignedIn, Quiet: true}, func(c *core.Ctx, in WelcomeSet) (Welcome, error) {
		w, err := m.welcome(c)
		if err != nil {
			return w, err
		}
		if in.Choice != nil {
			if w.Choice = *in.Choice; !slices.Contains([]string{"", "sample", "repository", "look"}, w.Choice) {
				return w, fault.Invalid("choice", "Choose the sample project, your own repository, or looking around.")
			}
		}
		if in.Done != nil {
			w.Done = []string{}
			for _, s := range welcomeSteps {
				if slices.Contains(*in.Done, s) {
					w.Done = append(w.Done, s)
				}
			}
			if len(w.Done) != len(*in.Done) {
				return w, fault.Invalid("done", "This step does not exist.")
			}
		}
		if in.Project != nil {
			if w.Project = *in.Project; len(w.Project) > 100 {
				return w, fault.Invalid("project", "This project does not exist.")
			}
		}
		if in.Hidden != nil {
			w.Hidden = *in.Hidden
		}
		b, _ := json.Marshal(w.Done)
		_, err = m.k.Records.Exec(c, `INSERT INTO ins_welcome VALUES (?,?,?,?,?,?) ON CONFLICT DO UPDATE SET choice = excluded.choice, done = excluded.done, project = excluded.project, hidden = excluded.hidden, changed_at = excluded.changed_at`,
			c.Person.ID, w.Choice, string(b), w.Project, w.Hidden, core.Now())
		return w, err
	})
}

func (m *Module) welcome(c *core.Ctx) (w Welcome, err error) {
	w.Done = []string{}
	var done string
	err = m.k.DB().QueryRowContext(c, `SELECT choice, done, project, hidden FROM ins_welcome WHERE person = ?`, c.Person.ID).Scan(&w.Choice, &done, &w.Project, &w.Hidden)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	} else if err == nil {
		err = json.Unmarshal([]byte(done), &w.Done)
	}
	if err != nil {
		return w, err
	}
	w.Adopt = m.k.Settings.Bool(setFound) && c.MayAll("server.adopt")
	list, err := m.iam.Owners(c)
	w.Team = len(list) > 0 && list[0].ID != c.Person.ID
	return w, err
}
