//go:build !novadev

package iam

import (
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
)

// Without the tag nothing of the development sign-in may exist, not even in a
// development folder.
func TestNoDevelopmentSignIn(t *testing.T) {
	x := newKit(t)
	x.person("dana", "Owner")
	b := iamtest.Tunnel(x.Kernel)
	b.Refused(t, "NOT-FOUND", "iam.dev-sign-in", nil)
	b.Refused(t, "NOT-FOUND", "iam.dev-confirm", ConfirmOptionsIn{"tst.destroy"})
	for _, a := range x.Actions() {
		if strings.Contains(a.Name, ".dev-") {
			t.Fatalf("%s exists", a.Name)
		}
	}
	if DevBuild || Dev(x.m.k) {
		t.Fatal("this build says that it is one for development")
	}
}
