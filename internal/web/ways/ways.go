// Package ways is what Core tells the Front Door about the ways on which people
// reach NOVA besides the inner address of the server. The inner address, where
// the SSH tunnel ends, is not in the list: it is always open and nothing can
// close it (INS-06).
package ways

import "net/netip"

// Op is the question for the list. The stream stays open and brings each new
// list. While Core is away the last one counts, but never longer than Until.
const Op = "ins.ways"

// Kinds of ways.
const (
	// Door leads through the web server of this server, which holds the
	// certificate, to the socket of the Front Door.
	Door = "door"
	// Private is a network card, where the part nova-private answers itself.
	Private = "private"
)

type Way struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Hosts are names and numbers, as they stand in the browser, without port.
	Hosts []string `json:"hosts"`
	Port  int      `json:"port"`
	// Allow are the networks of the visitors that get an answer; empty: all.
	Allow []netip.Prefix `json:"allow"`
	// Proxies are the networks of a service in front of this server. Only what
	// they say about the visitor is believed.
	Proxies []netip.Prefix `json:"proxies"`
	// Left is how long an unconfirmed way stays open, in milliseconds from now;
	// 0: until the next list.
	Left int64 `json:"left"`

	// Only for Private.
	Card  string `json:"card,omitempty"`
	Chain string `json:"chain,omitempty"`
	Key   string `json:"key,omitempty"`
}

type List struct {
	Ways []Way `json:"ways"`
}

// In is the question. Each part only gets its own ways, so the key of the
// private network never comes to the part that the internet reaches.
type In struct {
	Kind string `json:"kind"`
}
