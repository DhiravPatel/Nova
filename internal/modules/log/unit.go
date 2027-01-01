package logs

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// UnitAsk is what a browser wishes from the output of a program of a person.
type UnitAsk struct {
	Speed  string   `json:"speed,omitempty"` // nothing is left out, so both values do the same
	Text   string   `json:"text,omitempty"`
	Levels []string `json:"levels,omitempty"`
}

func (a UnitAsk) Check() error {
	if len(a.Text) > 200 || len(a.Levels) > 5 {
		return fault.Invalid("text", "Search for at most 200 characters.")
	}
	return nil
}

// Message turns lines into what the browser receives. Secrets were hidden
// before, so a search cannot be used to guess one. after is the last line
// that was sent earlier.
func (a UnitAsk) Message(after int64, lines []unit.Line) Message {
	text := strings.ToLower(a.Text)
	out := Message{Seq: max(after, 0), Entries: []Entry{}}
	for _, l := range lines {
		out.Seq = l.N
		t, cut := logline.Shorten(logline.Clean(l.T))
		e := Entry{ID: strconv.FormatInt(l.At, 36) + "-" + strconv.FormatInt(l.N, 36), At: time.UnixMilli(l.At).UTC().Format(time.RFC3339Nano), Text: t, Level: logline.Level(t), Err: l.S == "e", Cut: cut}
		if text != "" && !strings.Contains(strings.ToLower(t), text) || len(a.Levels) > 0 && !slices.Contains(a.Levels, e.Level) {
			continue
		}
		out.Entries = append(out.Entries, e)
	}
	return out
}
