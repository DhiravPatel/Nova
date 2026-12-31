package core

import (
	"testing"
	"time"
)

// The other parts write times without milliseconds. Reading them as "no time"
// once made each certificate look expired and ordered new ones without an end.
func TestParseTime(t *testing.T) {
	want := time.Date(2027, 3, 31, 14, 36, 58, 0, time.UTC)
	for _, s := range []string{"2027-03-31T14:36:58Z", "2027-03-31T14:36:58.000Z", "2027-03-31T20:06:58+05:30", FormatTime(want)} {
		if got := ParseTime(s); !got.Equal(want) || got.Location() != time.UTC {
			t.Errorf("%s: %v", s, got)
		}
	}
	if !ParseTime("").IsZero() || !ParseTime("yesterday").IsZero() {
		t.Error("what is no time has to be the zero time")
	}
}
