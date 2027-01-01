package entrance

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"
)

// Report is what the web server tells about one finished request.
type Report struct {
	Key     string // Traffic.Key; a line with another one was not sent by the web server
	Site    string // Site.ID
	At      time.Time
	Method  string
	Path    string // as it was sent, percent-encoded, without query, at most 1000 bytes
	Status  int
	Bytes   int64
	Took    time.Duration
	Visitor string // address, shortened as Traffic.Visitors says; "" if it is not reported
	Origin  string // host of the page that led here, with small letters, or ""
	Agent   string // at most 200 bytes
	// Port of the target that answered, or that was tried last; 0 if the web
	// server answered by itself.
	Port int
}

// The two forms. The one of nginx is our own (see nginxFormat). Caddy only
// writes its own fields: the ones that we need besides are put into user_id,
// which nothing else uses here: "site:port origin agent", with "-" for no origin.
// The key replaces the fields of the request.
type nginxLine struct {
	K, S, M, P, V, O, A, U string
	T, D                   float64
	C                      int
	B                      int64
}

type caddyLine struct {
	User    string  `json:"user_id"`
	TS      float64 `json:"ts"`
	Request struct {
		IP     string `json:"remote_ip"`
		Method string `json:"method"`
		URI    string `json:"uri"`
		Key    string `json:"headers"`
	} `json:"request"`
	Duration float64 `json:"duration"`
	Size     int64   `json:"size"`
	Status   int     `json:"status"`
}

// ParseReport reads one datagram. It is false for everything that is not a
// complete report. Whoever calls it compares Key.
func ParseReport(line []byte) (Report, bool) {
	// nginx puts the usual beginning of syslog before it.
	i := bytes.IndexByte(line, '{')
	if i < 0 || i > 200 || len(line) > 64<<10 {
		return Report{}, false
	}
	line = line[i:]
	var r Report
	var at, took float64
	if bytes.HasPrefix(line, []byte(`{"k":`)) {
		var n nginxLine
		if json.Unmarshal(line, &n) != nil {
			return Report{}, false
		}
		r = Report{Key: n.K, Site: n.S, Method: n.M, Path: n.P, Status: n.C, Bytes: n.B, Visitor: n.V, Origin: n.O, Agent: n.A, Port: lastPort(n.U)}
		at, took = n.T, n.D
	} else {
		var c caddyLine
		if json.Unmarshal(line, &c) != nil {
			return Report{}, false
		}
		f := strings.SplitN(c.User, " ", 3)
		if len(f) != 3 {
			return Report{}, false
		}
		if f[1] == "-" {
			f[1] = ""
		}
		id, port, _ := strings.Cut(f[0], ":")
		r = Report{Key: c.Request.Key, Site: id, Port: lastPort(":" + port), Origin: f[1], Agent: f[2], Method: c.Request.Method, Path: c.Request.URI, Status: c.Status, Bytes: c.Size, Visitor: c.Request.IP}
		at, took = c.TS, c.Duration
	}
	r.Path, _, _ = strings.Cut(r.Path, "?")
	r.Path, r.Agent, r.Origin = clip(r.Path, 1000), clip(r.Agent, 200), strings.ToLower(clip(r.Origin, 253))
	if r.Key == "" || !idRule.MatchString(r.Site) || r.Status < 100 || r.Status > 599 || r.Bytes < 0 ||
		math.IsNaN(at) || at < 0 || at > 1e11 || took < 0 || took > 1e8 || len(r.Method) > 32 || len(r.Visitor) > 64 {
		return Report{}, false
	}
	r.At = time.UnixMilli(int64(at * 1000)).UTC()
	r.Took = time.Duration(took * float64(time.Second))
	return r, true
}

// lastPort reads the port of the last target that nginx has tried:
// "127.0.0.1:3000, 127.0.0.1:3001". The gate, on its socket, has none.
func lastPort(s string) int {
	n, err := strconv.Atoi(s[strings.LastIndexByte(s, ':')+1:])
	if err != nil || n < 1 || n > 65535 {
		return 0
	}
	return n
}

// clip cuts at n bytes, never inside of a letter.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}
