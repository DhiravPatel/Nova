package gate

import (
	"hash/maphash"
	"strings"
)

// Robots are told by what they say about themselves and by what they do. This
// is an estimate: a robot that looks and behaves like a browser is counted as
// a person, and the interface says so.

// robotWords appear in the names, in small letters, of robots that otherwise
// call themselves like a browser. Names that do not begin like one (curl/8.5,
// python-requests/2.31) need no entry.
var robotWords = []string{
	"bot", "crawl", "spider", "slurp", "scan", "monitor", "uptime", "check", "fetch", "preview", "http", "python",
	"headless", "phantomjs", "selenium", "puppeteer", "playwright", "lighthouse", "pingdom", "ptst", "gtmetrix", "facebookexternalhit",
	"archive", "feed", "nagios", "zabbix", "masscan", "zgrab", "nmap", "nikto", "sqlmap", "nuclei", "censys", "expanse", "mediapartners",
}

// probes are paths that programs ask for that look for holes. They count only
// if the site has no such page, because some sites do.
var probes = []string{
	"/.env", "/.git/", "/.aws/", "/.ssh/", "/.vscode/", "/.ds_store", "/xmlrpc.php", "/wp-config", "/wlwmanifest.xml", "/phpmyadmin", "/pma/",
	"/cgi-bin/", "/vendor/phpunit", "/boaform", "/hnap1", "/actuator", "/solr/", "/owa/", "/autodiscover", "/etc/passwd", "/eval-stdin",
}

const (
	maxAgents   = 1_000
	maxConduct  = 8_000
	tooQuick    = 300     // requests of one visitor with one program in a minute
	rememberFor = 30 * 60 // seconds
)

type robots struct {
	seed   maphash.Seed
	agents map[string]bool  // what the name says
	caught map[uint64]int64 // by conduct, until when
	pace   map[uint64]int   // requests in this minute
	minute int64
}

func newRobots(seed maphash.Seed) *robots {
	return &robots{seed: seed, agents: map[string]bool{}, caught: map[uint64]int64{}, pace: map[uint64]int{}}
}

func (r *robots) is(h hit, who uint64, minute int64) bool {
	named, known := r.agents[h.agent]
	if !known {
		named = robotName(h.agent)
		if len(r.agents) >= maxAgents {
			clear(r.agents)
		}
		// The text belongs to the line that was read; the map needs its own.
		r.agents[strings.Clone(h.agent)] = named
	}
	if named {
		return true
	}
	if minute != r.minute {
		r.minute = minute
		clear(r.pace)
		for k, until := range r.caught {
			if until <= minute {
				delete(r.caught, k)
			}
		}
	}
	probe := h.path == "/robots.txt" || h.status >= 400 && probing(h.path)
	if who == 0 {
		return probe // addresses are not reported, so nobody can be recognised
	}
	k := who ^ maphash.String(r.seed, h.agent)
	if _, ok := r.caught[k]; ok {
		return true
	}
	if _, ok := r.pace[k]; ok || len(r.pace) < maxConduct {
		r.pace[k]++
	}
	if probe || r.pace[k] > tooQuick {
		if len(r.caught) < maxConduct {
			r.caught[k] = minute + rememberFor
		}
		return true
	}
	return false
}

func robotName(agent string) bool {
	a := strings.ToLower(agent)
	if len(a) < 12 {
		return true // no browser is that short, and many robots say nothing
	}
	for _, w := range robotWords {
		if strings.Contains(a, w) {
			// An address in the name ("+http://…") is a habit of robots;
			// cubot is a maker of telephones.
			if w == "bot" && strings.Contains(a, "cubot") {
				continue
			}
			return true
		}
	}
	return !strings.HasPrefix(a, "mozilla/") && !strings.HasPrefix(a, "opera/")
}

func probing(path string) bool {
	if len(path) > 300 {
		path = path[:300]
	}
	p := strings.ToLower(path)
	for _, x := range probes {
		if strings.Contains(p, x) {
			return true
		}
	}
	return false
}
