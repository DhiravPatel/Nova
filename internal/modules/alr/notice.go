package alr

import (
	"context"
	"encoding/json"

	"github.com/nova-desktop/nova/internal/core"
)

// Messages to one person that are about no alert, for other modules: the sign-in
// uses them for new devices (IAM-15) and for a move to another address (IAM-16).

// Personal sends a message to every proven channel of a person and returns the
// identities of the deliveries. None means that the person has no channel.
// Secrets have no place in title and note (ALR-R4).
func (m *Module) Personal(ctx context.Context, person, title, note, severity string) (ids []string, err error) {
	l, err := m.channels(ctx, `WHERE removed_at='' AND proven_at<>'' AND person=?`, person)
	if err != nil {
		return nil, err
	}
	for _, ch := range l {
		msg := m.message("personal", nil)
		msg.Title, msg.Note, msg.Severity = title, note, severity
		id, err := m.put(ctx, ch.ID, msg)
		if err != nil {
			return ids, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// Arrived tells whether at least one of the deliveries has left the server.
func (m *Module) Arrived(ctx context.Context, ids []string) (bool, error) {
	b, err := json.Marshal(ids)
	if err != nil {
		return false, err
	}
	var n int
	err = m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM alr_delivery WHERE state = 'sent' AND id IN (SELECT value FROM json_each(?))`, string(b)).Scan(&n)
	return n > 0, err
}

// OpenFor counts the open alerts that a person may see, for the lock screen.
func (m *Module) OpenFor(_ context.Context, p *core.Person) (n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.live {
		if a.active() && m.k.Decide(p, "alerts.read", a.Object).Allowed {
			n++
		}
	}
	return n
}

// ChannelsOf counts the proven channels of a person.
func (m *Module) ChannelsOf(ctx context.Context, person string) (n int, err error) {
	err = m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM alr_channel WHERE removed_at = '' AND proven_at <> '' AND person = ?`, person).Scan(&n)
	return n, err
}
