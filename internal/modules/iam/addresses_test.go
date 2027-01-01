package iam

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
)

func TestKnownAddresses(t *testing.T) {
	x := newKit(t)
	p := x.person("dana", "Owner")
	now := x.m.now()
	for i, s := range []struct {
		ip, mode string
		seen     time.Duration
	}{
		{"198.51.100.1", "public", time.Hour}, {"198.51.100.1", "public", 2 * time.Hour}, {"::ffff:198.51.100.2", "public", 29 * 24 * time.Hour},
		{"198.51.100.3", "public", 31 * 24 * time.Hour}, {"198.51.100.4", "tunnel", time.Hour}, {"no address", "public", time.Hour},
	} {
		at := core.FormatTime(now.Add(-s.seen))
		if err := x.exec(`INSERT INTO iam_session (id,token,person,state,method,device,ip,mode,stay,created_at,seen_at,born,active) VALUES (?,?,?,'active','password','x',?,?,0,?,?,?,?)`,
			fmt.Sprintf("s%d", i), []byte{byte(i)}, p, s.ip, s.mode, at, at, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := x.exec(`UPDATE iam_session SET state = 'ended', token = NULL WHERE id IN ('s2','s3')`); err != nil {
		t.Fatal(err)
	}
	l, err := x.m.Known(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, a := range l {
		got = append(got, a.String())
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"198.51.100.1", "198.51.100.2"}) {
		t.Fatal(got)
	}
	// The setting names the private networks at first.
	if n := x.m.NeverBlocked(); !slices.Contains(n, netip.MustParsePrefix("10.0.0.0/8")) {
		t.Fatal(n)
	}
}
