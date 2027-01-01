package dep

import (
	"context"
	"errors"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// webhooks stop when everybody is signed out (IAM-17): whoever can send a
// message of a code host can start a release. The pause is the one that people
// see at the environment.
type webhooks struct{ m *Module }

func (w webhooks) PauseAll(ctx context.Context) (out []core.Object, err error) {
	for _, a := range w.m.list(nil) {
		for _, e := range a.Envs {
			if e.Gone != "" || e.Trigger == nil || e.Trigger.Hook == "" || e.Trigger.Paused {
				continue
			}
			id := e.Trigger.Hook
			_, e2 := w.m.editEnv(ctx, a.ID, e.Name, func(e *Env) error {
				if e.Trigger != nil && e.Trigger.Hook == id {
					e.Trigger.Paused = true
				}
				return nil
			})
			if e2 != nil {
				err = errors.Join(err, e2)
				continue
			}
			out = append(out, core.Object{Kind: "webhook", ID: id, Name: a.Name + ", " + e.Name})
		}
	}
	return out, err
}

func (w webhooks) Release(ctx context.Context, id string) error {
	for _, a := range w.m.list(nil) {
		for _, e := range a.Envs {
			if e.Gone != "" || e.Trigger == nil || e.Trigger.Hook != id {
				continue
			}
			_, err := w.m.editEnv(ctx, a.ID, e.Name, func(e *Env) error {
				if e.Trigger != nil && e.Trigger.Hook == id {
					e.Trigger.Paused = false
				}
				return nil
			})
			return err
		}
	}
	return nil
}

func (m *Module) pausesInEmergencies() {
	if i, ok := core.Use[*iam.Module](m.k, "iam"); ok {
		i.Pauses("webhook", webhooks{m})
	}
}
