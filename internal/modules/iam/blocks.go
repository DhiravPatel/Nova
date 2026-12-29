package iam

import (
	"context"
	"fmt"
	"math"
	"net/netip"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

const blocksKept = 2000

type Block struct {
	Network  string `json:"network"`
	At       string `json:"at"`
	Until    string `json:"until"`
	Accounts int    `json:"accounts"`
	Failures int    `json:"failures"`
}

type networkIn struct {
	Network string `json:"network"`
}

func (i networkIn) Object() core.Object { return core.Object{Kind: "network", Name: i.Network} }

func (m *Module) registerBlocks() {
	core.Handle(m.k, core.Action{Name: "iam.blocks.list", Feature: "IAM-09", Risk: core.View}, func(c *core.Ctx, _ empty) ([]Block, error) {
		rows, err := m.k.DB().QueryContext(c, `SELECT network, at, until, accounts, failures FROM iam_block WHERE until > ? ORDER BY at DESC`, core.FormatTime(m.now()))
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []Block{}
		for rows.Next() {
			var b Block
			if err := rows.Scan(&b.Network, &b.At, &b.Until, &b.Accounts, &b.Failures); err != nil {
				return nil, err
			}
			out = append(out, b)
		}
		return out, rows.Err()
	})
	core.Handle(m.k, core.Action{Name: "iam.blocks.remove", Feature: "IAM-09"}, func(c *core.Ctx, in networkIn) (empty, error) {
		r, err := m.k.Records.Exec(c, `DELETE FROM iam_block WHERE network = ?`, in.Network)
		if err != nil {
			return empty{}, err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return empty{}, fault.NotFound()
		}
		return empty{}, nil
	})
}

// blocked returns the rest of the block of a network. One indexed read.
func (m *Module) blocked(ctx context.Context, n netip.Prefix) time.Duration {
	var at, until string
	if m.k.DB().QueryRowContext(ctx, `SELECT at, until FROM iam_block WHERE network = ?`, n.String()).Scan(&at, &until) != nil {
		return 0
	}
	now := m.now()
	// A clock that was set back must not turn an hour into years.
	longest := time.Duration(m.k.Settings.Int("iam.block-time")) * time.Minute
	return max(0, min(core.ParseTime(until).Sub(now), longest))
}

func (m *Module) block(ctx context.Context, n netip.Prefix, accounts, failures int) {
	if list, err := parseNetworks(m.k.Settings.String("iam.never-block")); err == nil {
		for _, x := range list {
			if x.Contains(n.Addr()) {
				return
			}
		}
	}
	now := m.now()
	until := now.Add(time.Duration(m.k.Settings.Int("iam.block-time")) * time.Minute)
	_, err := m.k.Records.Exec(ctx, `INSERT INTO iam_block SELECT ?1, ?2, ?3, ?4, ?5 WHERE (SELECT count(*) FROM iam_block) < ?6
	  ON CONFLICT DO UPDATE SET at = excluded.at, until = excluded.until, accounts = excluded.accounts, failures = excluded.failures`,
		n.String(), core.FormatTime(now), core.FormatTime(until), accounts, failures, blocksKept)
	if err != nil {
		m.k.Log.Error("a network could not be blocked", "err", err)
		return
	}
	d := core.Data{"network": n.String(), "accounts": accounts, "failures": failures, "until": core.FormatTime(until)}
	if err := m.k.Audit.System(ctx, "iam.block", "IAM-09", core.Object{Kind: "network", Name: n.String()}, d); err != nil {
		m.k.Log.Error("a block could not be recorded", "err", err)
	}
	m.k.Emit("signin.attack-detected", core.Object{Kind: "network", Name: n.String()}, core.Data{"pattern": "one-network", "networks": 1, "accounts": []string{}, "until": d["until"]})
}

// parseNetworks reads the list of networks that are never blocked and refuses
// entries that would exempt most of the internet.
func parseNetworks(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, x := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == ';' }) {
		p, err := netip.ParsePrefix(x)
		if err != nil {
			a, err := netip.ParseAddr(x)
			if err != nil {
				return nil, fault.Invalid("iam.never-block", "“"+clip(x, 50)+"” is not a network. Write it like 203.0.113.0/24.")
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		p = p.Masked()
		if !p.Addr().IsPrivate() && (p.Addr().Is4() && p.Bits() < 16 || p.Addr().Is6() && p.Bits() < 32) || p.Addr().IsPrivate() && p.Addr().Is4() && p.Bits() < 8 || p.Addr().Is6() && p.Bits() < 7 {
			return nil, fault.Spec("IAM-09-E2").With("field", "iam.never-block").With("example", "203.0.113.0/24")
		}
		out = append(out, p)
	}
	return out, nil
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func minutes(d time.Duration) string {
	n := int(math.Ceil(d.Minutes()))
	if n == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", n)
}
