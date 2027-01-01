package iam

import (
	"context"
	"database/sql"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
)

// The age of a session is measured with a clock that never jumps (IAM-08-T04):
// milliseconds that start with the time of day once and then only follow the
// time since the machine was started. Correcting the clock of the server ends
// no session and makes none longer, also while NOVA itself is restarted.

// uptime names this start of the machine and the time since then. Without it,
// each start of NOVA begins with the time of day again.
var uptime = func() (boot string, up time.Duration, ok bool) {
	id, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", 0, false
	}
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return "", 0, false
	}
	first, _, _ := strings.Cut(string(b), " ")
	s, err := strconv.ParseFloat(first, 64)
	return strings.TrimSpace(string(id)), time.Duration(s * float64(time.Second)), err == nil && s > 0
}

func (m *Module) startClock(ctx context.Context) error {
	m.base = m.now().UnixMilli()
	boot, up, ok := uptime()
	var was string
	var wasUp, wasAt int64
	err := m.k.DB().QueryRowContext(ctx, `SELECT boot, up, at FROM iam_clock`).Scan(&was, &wasUp, &wasAt)
	switch {
	case err != nil && !errNoRows(err):
		return err
	case err == nil && ok && was == boot && up.Milliseconds() >= wasUp:
		m.base = wasAt + up.Milliseconds() - wasUp
	case err == nil && ok:
		// Between two starts of the machine only the time of day is known. It
		// never goes back.
		m.base = max(m.base, wasAt)
	}
	m.base -= m.tick().Milliseconds()
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM iam_clock`); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO iam_clock (one, boot, up, at) VALUES (1, ?, ?, ?)`, boot, up.Milliseconds(), m.steady())
		return err
	})
}

// steady is the present moment on that clock.
func (m *Module) steady() int64 { return m.base + m.tick().Milliseconds() }

// wallOf is a moment of the steady clock as the time of day, for people.
func (m *Module) wallOf(at int64) string {
	return core.FormatTime(m.now().Add(time.Duration(at-m.steady()) * time.Millisecond))
}
