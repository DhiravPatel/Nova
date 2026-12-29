package run

import "testing"

func TestRUN01_RecommendsWhatWorks(t *testing.T) {
	l := []Offer{{Version: "26", Recommended: true, LTS: true, Supported: true, Missing: "libatomic"}, {Version: "25", Supported: true}, {Version: "24", LTS: true, Supported: true}}
	recommend(l)
	if l[0].Recommended || l[1].Recommended || !l[2].Recommended {
		t.Fatalf("%+v", l)
	}
	none := []Offer{{Version: "26", Recommended: true, Supported: true, NoBuild: true}}
	if recommend(none); none[0].Recommended {
		t.Fatalf("%+v", none)
	}
}
