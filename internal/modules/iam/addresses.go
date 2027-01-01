package iam

import (
	"context"
	"net/netip"
	"time"

	"github.com/nova-desktop/nova/internal/core"
)

// Known are the addresses from which people were signed in through the internet
// during the last 30 days. The Security Center never blocks them (SEC-06).
func (m *Module) Known(ctx context.Context) ([]netip.Addr, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT DISTINCT ip FROM iam_session WHERE mode = 'public' AND (state <> 'ended' OR seen_at > ?) LIMIT 1000`,
		core.FormatTime(m.now().Add(-30*24*time.Hour)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []netip.Addr{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		if a, err := netip.ParseAddr(s); err == nil {
			out = append(out, a.Unmap())
		}
	}
	return out, rows.Err()
}

// NeverBlocked are the networks that people have excepted from blocks.
func (m *Module) NeverBlocked() []netip.Prefix {
	l, err := parseNetworks(m.k.Settings.String("iam.never-block"))
	if err != nil {
		return nil // the setting was checked when it was stored
	}
	return l
}
