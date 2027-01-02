package trm

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/seal"
	"github.com/nova-desktop/nova/internal/worker/trm"
	"github.com/nova-desktop/nova/internal/worker/trm/past"
)

// The command history lies in the folder of the account; its key lies here,
// sealed with the master key. Neither alone can be read (TRM-08).

type HistoryIn struct {
	Search  string `json:"search,omitempty"`
	Scope   string `json:"scope"` // folder, project or server
	Folder  string `json:"folder,omitempty"`
	Project string `json:"project,omitempty"`
	Good    bool   `json:"good,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

type ForgetIn struct {
	IDs []string `json:"ids,omitempty"`
	All bool     `json:"all,omitempty"`
}

type RememberIn struct {
	On bool `json:"on"`
}

func (m *module) registerHistory() {
	k := m.k
	core.Handle(k, core.Action{Name: "terminal.history", Feature: "TRM-08"}, m.history)
	core.Handle(k, core.Action{Name: "terminal.history.forget", Feature: "TRM-08", Risk: core.Change, Quiet: true}, m.forget)
	core.Handle(k, core.Action{Name: "terminal.history.remember", Feature: "TRM-08", Risk: core.Change, Quiet: true}, m.remember)
}

func (m *module) remembers(person string) bool {
	v, _ := m.k.Settings.Get(person, setPast)
	on, _ := v.(bool)
	return on
}

func (m *module) pastKey(ctx context.Context, person string) (key []byte, err error) {
	box, err := seal.Load(m.k.Dirs.MasterKey(), "trm.past")
	if err != nil {
		return nil, err
	}
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		var s []byte
		switch err := tx.QueryRow(`SELECT sealed FROM trm_past WHERE person=?`, person).Scan(&s); {
		case err == nil:
			key, err = box.Open(s, person)
			return err
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		key = make([]byte, past.KeySize)
		_, _ = rand.Read(key)
		_, err := tx.Exec(`INSERT INTO trm_past (person,sealed) VALUES (?,?)`, person, box.Seal(key, person))
		return err
	})
	return key, err
}

func (m *module) history(c *core.Ctx, in HistoryIn) (trm.HistoryOut, error) {
	w := trm.HistoryIn{Search: in.Search, Good: in.Good, Limit: in.Limit}
	if w.Limit == 0 {
		w.Limit = 100
	}
	switch {
	case in.Scope == "folder" && in.Folder != "":
		w.Folder = in.Folder
	case in.Scope == "project" && in.Project != "":
		w.Project = in.Project
	case in.Scope == "server":
	default:
		return trm.HistoryOut{}, fault.Invalid("scope", "Choose this folder, this project or this server.")
	}
	if !m.remembers(c.Person.ID) {
		return trm.HistoryOut{}, fault.Spec("TRM-08-E1").WithStatus(409)
	}
	key, err := m.pastKey(c, c.Person.ID)
	if err != nil {
		return trm.HistoryOut{}, err
	}
	w.Key = key
	return core.Call[trm.HistoryOut](c, c.Worker(), "term.history", w)
}

func (m *module) forget(c *core.Ctx, in ForgetIn) (trm.ForgetOut, error) {
	key, err := m.pastKey(c, c.Person.ID)
	if err != nil {
		return trm.ForgetOut{}, err
	}
	return core.Call[trm.ForgetOut](c, c.Worker(), "term.forget", trm.ForgetIn{Key: key, IDs: in.IDs, All: in.All})
}

// remember counts from the next shell on.
func (m *module) remember(c *core.Ctx, in RememberIn) (RememberIn, error) {
	_, err := m.k.Settings.Set(c, c.Person.ID, c.Person.ID, setPast, in.On)
	return in, err
}
