//go:build novadev

package iam

import (
	"testing"

	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
)

func TestDevelopmentSignIn(t *testing.T) {
	x := newKit(t)
	iamtest.Internet(x.Kernel, "198.51.100.1").Refused(t, "NOT-FOUND", "iam.dev-sign-in", nil)
	b := iamtest.Tunnel(x.Kernel)
	b.Do(t, "iam.dev-sign-in", nil, nil)
	b.Refused(t, "IDENTITY", "tst.critical", objectIn{"shop"}, "shop")
	b.Do(t, "iam.dev-confirm", ConfirmOptionsIn{"tst.critical"}, nil)
	b.Do(t, "tst.critical", objectIn{"shop"}, nil, "shop")
	iamtest.Tunnel(x.Kernel).Do(t, "iam.dev-sign-in", nil, nil) // the same person again
	if x.one(`SELECT count(*) FROM iam_identity`) != "1" {
		t.Fatal("a second Owner")
	}
	x.m.k.Dirs.Dev = false // such a build on a real server
	b.Refused(t, "NOT-FOUND", "iam.dev-sign-in", nil)
}
