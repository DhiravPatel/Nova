// Package api is the API module of Core: the interface for programs. It adds
// no second set of functions. It counts the requests of access tokens, and it
// describes the actions that the other modules have registered.
package api

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

const (
	setRequests  = "api.requests-for-each-token"
	setCompanion = "api.command-line-companion-from-outside"
)

// steps of the records. The use of functions that end is kept, so that its
// report names the token (API-07).
var steps = []string{`
CREATE TABLE api_use (
  token TEXT NOT NULL, action TEXT NOT NULL, name TEXT NOT NULL, person TEXT NOT NULL,
  count INTEGER NOT NULL, first_at TEXT NOT NULL, last_at TEXT NOT NULL,
  PRIMARY KEY (token, action)
) STRICT, WITHOUT ROWID;
`}

type Module struct {
	k    *core.Kernel
	iam  *iam.Module
	tick func() time.Duration // never jumps; replaced in tests

	mu      sync.Mutex
	tokens  map[string]*counted
	people  map[string]*bucket
	running int // wishes of programs at this moment
	reading int // those among them that only read
	noted   map[string]time.Duration

	once sync.Once
	doc  *Document
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*Module, error) {
	start := time.Now()
	m := &Module{k: k, tick: func() time.Duration { return time.Since(start) }, tokens: map[string]*counted{}, people: map[string]*bucket{}, noted: map[string]time.Duration{}}
	err := errors.Join(
		k.Migrate("API", steps),
		k.Setting(core.SettingDef{Key: setRequests, Kind: core.Int, Default: 300, Min: 10, Max: 10000}),
		k.Setting(core.SettingDef{Key: setCompanion, Kind: core.Bool, Default: true}),
	)
	if err != nil {
		return nil, err
	}
	m.iam, _ = core.Use[*iam.Module](k, "iam")
	k.Programs = m.count
	m.actions()
	k.OnStart(func(context.Context) error {
		k.Every(time.Hour, m.clean)
		return nil
	})
	return m, nil
}
