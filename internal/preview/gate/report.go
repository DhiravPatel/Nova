package gate

import "github.com/nova-desktop/nova/internal/entrance"

// parse reads one line of the web server.
func parse(b []byte) (hit, bool) {
	r, ok := entrance.ParseReport(b)
	if !ok {
		return hit{}, false
	}
	return hit{key: r.Key, site: r.Site, visitor: oneAddress(r.Visitor), path: r.Path, origin: r.Origin, agent: r.Agent,
		status: r.Status, bytes: r.Bytes, tookMs: r.Took.Milliseconds(), port: r.Port}, true
}
