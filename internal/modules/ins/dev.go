//go:build novadev

package ins

import (
	"database/sql"

	"github.com/nova-desktop/nova/internal/core"
)

// The development sign-in of IAM closes the claim in the same step.
func registerDev(m *Module) {
	m.k.Provide("ins.dev-claim", func(tx *sql.Tx) error {
		now := core.Now()
		if _, err := tx.Exec(`UPDATE ins_claim SET state = 'code-issued', code = x'00', created_at = ?, expires_at = ? WHERE state = 'unclaimed'`, now, now); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE ins_claim SET state = 'claimed', code = NULL, claimed_at = ? WHERE state = 'code-issued'`, now)
		return err
	})
}
