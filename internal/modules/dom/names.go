package dom

import (
	"net/url"
	"strings"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
)

// tidy turns what a person has typed or pasted into the ASCII form of a full
// name: "https://Bücher.example/" is xn--bcher-kva.example.
func tidy(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) < 2000 && strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			s = u.Hostname()
		}
	}
	n, err := entrance.ASCII(strings.TrimSuffix(s, "/"))
	if err != nil {
		return "", fault.New(422, "DOM-NAME", err.Error(), "Enter a name such as shop.example.com, without path and port.").With("field", "name")
	}
	return n, nil
}

// shown is the readable form.
func shown(name string) string { return entrance.Unicode(name) }

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
