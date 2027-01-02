package updater

import (
	"crypto/ed25519"
	"strings"
	"testing"
)

func TestAPP01_TheListOfTheStoreIsFetchedAndChecked(t *testing.T) {
	s := newShop(t)
	want := map[string]int{"serial": 7}
	s.sign(KindStore, "store", want, s.notices)
	raw, err := FetchStore(t.Context(), s.d, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.asked) != 1 || s.asked[0] != "/lists/store.json nova/1.0.0 (stable)" {
		t.Errorf("says more than it needs: %v", s.asked)
	}
	var got map[string]int
	if err := OpenStore(raw, s.notices.Public().(ed25519.PublicKey), &got); err != nil || got["serial"] != 7 {
		t.Errorf("%v %v", got, err)
	}
	// Another key, another kind and a changed byte.
	if OpenStore(raw, s.versions.Public().(ed25519.PublicKey), &got) == nil {
		t.Error("the key of the versions counts for the store")
	}
	if OpenStore(s.sign("nova-other-v1", "store", want, s.notices), s.notices.Public().(ed25519.PublicKey), &got) == nil {
		t.Error("another list counts as the one of the store")
	}
	broken := append([]byte{}, raw...)
	broken[len(broken)/2] ^= 1
	if OpenStore(broken, s.notices.Public().(ed25519.PublicKey), &got) == nil {
		t.Error("a changed list counts")
	}
	s.files["lists/store.json"] = []byte(strings.Repeat("x", maxList+1))
	if _, err := FetchStore(t.Context(), s.d, "1.0.0"); err == nil {
		t.Error("took a list without an end")
	}
	delete(s.files, "lists/store.json")
	if _, err := FetchStore(t.Context(), s.d, "1.0.0"); err == nil {
		t.Error("no list, and no error")
	}
}
