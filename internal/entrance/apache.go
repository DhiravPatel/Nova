package entrance

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
)

// ApacheModules are needed for the files that Render writes for Apache.
var ApacheModules = []string{"alias", "authz_core", "headers", "lbmethod_byrequests", "mime", "proxy", "proxy_balancer", "proxy_http", "proxy_wstunnel", "rewrite", "slotmem_shm", "ssl"}

// Apache: all decisions are made by mod_rewrite, which compares the decoded path
// with merged slashes. What was sent is kept in NOVA_URI, and applications get
// it from there. Redirects stand in the settings as a tree of rules, because a
// table in a file would be opened by processes that have no rights in Root.
//
// Apache has nothing to ask the gate with and reports no numbers. A notice that
// lets people through is shown to everybody.
func apache(s *State, l Layout, out map[string][]byte) error {
	sites, err := understand(s)
	if err != nil {
		return err
	}
	if l.Modules != nil {
		var missing []string
		for _, m := range ApacheModules {
			if !slices.Contains(l.Modules, m) && !slices.Contains(l.Modules, m+"_module") {
				missing = append(missing, m)
			}
		}
		if len(missing) > 0 {
			return fault.New(409, "DOM-MODULES", "Apache lacks modules that addresses of NOVA need: "+strings.Join(missing, ", ")+".", "Switch them on and try again.").With("modules", missing)
		}
	}
	for _, x := range sites {
		if x.Gate != nil {
			return fault.New(409, "DOM-NO-GATE", "Apache cannot protect an address with a sign-in.", "Remove the protection, or use Caddy or nginx.").With("site", x.ID)
		}
	}
	p := &page{}
	p.WriteString(head)
	for _, port := range l.Listen {
		if port == l.HTTPS {
			p.put(`Listen %d https`, port)
		} else {
			p.put(`Listen %d`, port)
		}
	}
	apacheHost(p, l, l.HTTP, []string{LiveName})
	p.put(`RewriteEngine On`)
	// A page with status 200 that needs no file.
	p.put(`ErrorDocument 200 "%d"`, s.Version)
	p.put(`RewriteRule "^%s$" - [R=200,L]`, LivePath)
	p.put(`RewriteRule ^ - [R=404,L]`)
	p.put(`</VirtualHost>`)
	for _, x := range sites {
		if x.secured && x.Port > 0 {
			p.put(`Listen %d https`, x.Port)
		}
		if x.secured && x.number() && x.Port == 0 && !l.Alone {
			p.fail("a bare address needs a port of its own beside other sites")
		}
	}
	if l.Alone {
		// A browser names no server when it opens a bare address, so then the
		// certificate of this first host is shown.
		first := slices.ContainsFunc(sites, func(x *site) bool { return x.secured && x.number() && x.Port == 0 })
		for _, x := range sites {
			if x.secured && x.Port == 0 && (!first || x.number()) { // for unknown names
				apacheHost(p, l, l.HTTPS, []string{LiveName})
				apacheTLS(p, s, l, x)
				p.put(`RewriteEngine On`)
				p.put(`RewriteRule ^ - [R=404,L]`)
				p.put(`</VirtualHost>`)
				break
			}
		}
	}
	out["00-nova.conf"] = p.Bytes()
	if p.err != nil {
		return p.err
	}
	for _, x := range sites {
		p := &page{}
		p.WriteString(head)
		if len(x.table.exacts()) > 0 {
			t := &page{}
			t.WriteString(head)
			for _, line := range t.apacheTable(l, x.table.exacts(), 0) {
				t.WriteString(line + "\n")
			}
			if t.err != nil {
				return t.err
			}
			out["redirects-"+x.ID+".map"] = t.Bytes()
		}
		apacheSite(p, s, l, x)
		if p.err != nil {
			return p.err
		}
		out["site-"+x.ID+".conf"] = p.Bytes()
	}
	return nil
}

func apacheHost(p *page, l Layout, port int, names []string) {
	hosts := append([]string{"*:" + strconv.Itoa(port)}, l.at(p, port)...)
	p.put(`<VirtualHost %s>`, strings.Join(hosts, " "))
	p.put(`ServerName %s`, hostOf(names[0]))
	for _, n := range names[1:] {
		p.put(`ServerAlias %s`, hostOf(n))
	}
	for _, n := range names {
		if strings.Contains(n, ":") { // Apache compares without brackets
			p.put(`ServerAlias %s`, n)
		}
	}
}

func apacheTLS(p *page, s *State, l Layout, x *site) {
	p.put(`SSLEngine on`)
	p.put(`SSLCertificateFile %s`, p.q(l.Chain(x.Certificate)))
	p.put(`SSLCertificateKeyFile %s`, p.q(l.Key(x.Certificate)))
	if s.Oldest == TLS13 {
		p.put(`SSLProtocol -all +TLSv1.3`)
	} else {
		p.put(`SSLProtocol -all +TLSv1.2 +TLSv1.3`)
	}
	p.put(`SSLHonorCipherOrder off`)
	p.put(`SSLSessionTickets off`)
	p.put(`<IfModule mod_http2.c>`)
	p.put(`Protocols h2 http/1.1`)
	p.put(`</IfModule>`)
}

func apacheStart(p *page) {
	p.put(`AllowEncodedSlashes On`)
	p.put(`LimitRequestBody 0`)
	p.put(`RewriteEngine On`)
	p.put(`RewriteCond %%{THE_REQUEST} "^[^ ]+ ([^ ]*)"`)
	p.put(`RewriteRule ^ - [E=NOVA_URI:%%1]`)
	p.put(`RewriteCond %%{ENV:NOVA_URI} "!%s" [OR]`, shapeExpr)
	p.put(`RewriteCond %%{ENV:NOVA_URI} "%s"`, evilExpr)
	p.put(`RewriteRule ^ - [R=400,L]`)
	p.put(`RewriteCond %%{ENV:NOVA_URI} "^([^?]*)"`)
	p.put(`RewriteRule ^ - [E=NOVA_SENT:%%1]`)
}

func apacheSite(p *page, s *State, l Layout, x *site) {
	apacheHost(p, l, l.HTTP, x.Names)
	proof := strings.TrimSuffix(l.Proof+ProofPath, "/")
	p.put(`Alias %s %s`, p.q(ProofPath), p.q(proof+"/"))
	p.put(`<Directory %s>`, p.q(proof))
	p.put(`Require all granted`)
	p.put(`Options None`)
	p.put(`AllowOverride None`)
	p.put(`ForceType text/plain`)
	p.put(`</Directory>`)
	if !x.secured {
		text, retry := waiting()
		apachePage(p, text, retry)
	}
	apacheStart(p)
	p.put(`RewriteRule "^%s[A-Za-z0-9_-]+$" - [L]`, literal(ProofPath))
	p.put(`RewriteRule "^%s" - [R=404,L]`, literal(ProofPath))
	if x.secured {
		to := "%{SERVER_NAME}"
		if x.ToMain {
			to = x.main
		}
		p.put(`UseCanonicalName Off`)
		p.put(`RewriteRule ^ "https://%s%s%%{ENV:NOVA_SENT}" [R=301,NE,L]`, to, l.portOf(x))
	} else {
		p.put(`RewriteRule ^ - [R=503,L]`)
	}
	p.put(`</VirtualHost>`)
	if !x.secured {
		return
	}
	if len(x.other) > 0 {
		apacheHost(p, l, l.HTTPS, x.other)
		apacheTLS(p, s, l, x)
		apacheStart(p)
		p.put(`RewriteRule ^ "https://%s%s%%{ENV:NOVA_SENT}" [R=301,NE,L]`, x.main, l.port())
		p.put(`</VirtualHost>`)
	}

	apacheHost(p, l, l.https(x), x.names)
	apacheTLS(p, s, l, x)
	if x.Notice != nil {
		apachePage(p, html(x.Notice.Title, x.Notice.Text), x.Notice.again())
		apacheStart(p)
		apacheHook(p, l, x)
		p.put(`RewriteRule ^ - [R=503,L]`)
		p.put(`</VirtualHost>`)
		return
	}
	p.put(`UseCanonicalName Off`)
	p.put(`ProxyPreserveHost On`)
	p.put(`ProxyErrorOverride Off`)
	p.put(`ProxyTimeout 3600`)
	p.put(`ProxyAddHeaders On`)
	for _, f := range spellings(append(append([]string{UserField}, believed...), gateFields...)...) {
		if x.door() && f == "X-Forwarded-For" {
			continue // kept for the field below; Apache adds the visitor behind it
		}
		p.put(`RequestHeader unset %s early`, f)
	}
	if x.door() {
		p.put(`RequestHeader unset %s early`, DoorField)
		p.put(`RequestHeader set %s expr=%%{HTTP:X-Forwarded-For}`, DoorField)
	}
	p.put(`RequestHeader set X-Forwarded-Proto https`)
	p.put(`RequestHeader set X-Real-IP expr=%%{REMOTE_ADDR}`)
	for _, f := range answerFields(x.Headers) {
		p.put(`Header setifempty %s %s`, f[0], p.q(f[1]))
	}
	if slices.ContainsFunc(x.lanes, func(r lane) bool { return r.route.Target.Release }) {
		p.put(`Header set Cache-Control "%s" env=NOVA_PAGE`, keepNot)
		p.put(`Header set Cache-Control "%s" env=NOVA_KEEP`, keepLong)
	}
	if slices.ContainsFunc(x.lanes, func(r lane) bool { return r.route.Target.sticks() }) {
		p.put(`Header always add Set-Cookie "%s=.%%{BALANCER_WORKER_ROUTE}e; Path=/; Secure; HttpOnly; SameSite=Lax" "expr=-n reqenv('NOVA_STAY') && -n reqenv('BALANCER_ROUTE_CHANGED')"`, WayCookie)
	}
	apacheNotices(p, x)
	for i, r := range x.lanes {
		switch t := r.route.Target; t.Kind {
		case Ports:
			for _, scheme := range []string{"http", "ws"} {
				p.put(`<Proxy "balancer://nova-s%d-r%d-%s">`, x.n, i, scheme)
				// A target that was away for a moment is tried again at once
				// if there is no other.
				retry := 5
				if len(t.Ports) == 1 {
					retry = 0
				}
				for _, b := range t.Ports {
					route := ""
					if t.sticks() {
						route = " route=" + x.mark(b)
					}
					p.put(`BalancerMember %s://%s loadfactor=%d retry=%d connectiontimeout=10 flushpackets=on%s`, scheme, b.at(), b.Weight, retry, route)
				}
				if t.sticks() {
					p.put(`ProxySet stickysession=%s`, WayCookie)
				}
				p.put(`</Proxy>`)
			}
		case Folder:
			if t.Release {
				// Whoever builds a release could put any link there. The copy of the
				// helper has none.
				top := t.Folder
				if home, ok := HomeOfRelease(t.Folder); ok {
					top = home + "/.local"
				}
				p.put(`<Directory %s>`, p.q(top))
				p.put(`Options None`)
				p.put(`AllowOverride None`)
				p.put(`</Directory>`)
				p.put(`<Directory %s>`, p.q(t.Folder))
				p.put(`Require all granted`)
				p.put(`</Directory>`)
				continue
			}
			p.put(`<Directory %s>`, p.q(t.Folder))
			p.put(`Require all granted`)
			p.put(`Options SymLinksIfOwnerMatch`)
			p.put(`AllowOverride None`)
			p.put(`</Directory>`)
		}
	}
	// Files are only shown and never run, whatever other settings say about
	// their names. This does not concern applications, which have no file.
	p.put(`<FilesMatch "">`)
	p.put(`SetHandler default-handler`)
	p.put(`</FilesMatch>`)

	apacheStart(p)
	p.put(`RewriteRule "^%s(?:/|$)" - [R=404,L]`, literal(strings.TrimSuffix(GatePath, "/")))
	apacheHook(p, l, x)
	for _, i := range x.noticed() {
		for j := range i { // the routes that come first
			p.put(`RewriteCond %%{REQUEST_URI} "!%s"`, x.lanes[j].expr())
		}
		p.put(`RewriteRule "%s" - [E=NOVA_NOTICE:%d]`, x.lanes[i].expr(), i)
	}
	if len(x.noticed()) > 0 {
		p.put(`RewriteCond %%{ENV:NOVA_NOTICE} "."`)
		p.put(`RewriteCond %%{HTTP:Accept} "%s" [NC]`, wantsData)
		p.put(`RewriteCond %%{HTTP:Accept} "!%s" [NC]`, wantsPage)
		p.put(`RewriteRule ^ "%s-n%%{ENV:NOVA_NOTICE}.json" [PT,L]`, GatePath)
		p.put(`RewriteCond %%{ENV:NOVA_NOTICE} "."`)
		p.put(`RewriteRule ^ "%s-n%%{ENV:NOVA_NOTICE}" [PT,L]`, GatePath)
	}
	if len(x.table.exacts()) > 0 {
		p.put(`Include %s/redirects-%s.map`, l.Current(), x.ID)
	}
	for _, e := range x.table.patterns() {
		rest := ""
		if e.to.rest {
			rest = "%1"
			p.put(`RewriteCond %%{ENV:NOVA_URI} "%s"`, e.from.restExpr())
		}
		p.put(`RewriteRule "%s" "%s" %s`, e.from.expr(), p.apacheGoal(l, e.to, rest), apacheMove(e.to, e.permanent))
	}
	for i, r := range x.lanes {
		apacheRoute(p, l, x, i, r)
	}
	p.put(`RewriteRule ^ - [R=404,L]`)
	p.put(`</VirtualHost>`)
}

func apachePage(p *page, text, again string) {
	p.put(`ErrorDocument 503 "%s"`, text)
	p.put(`Header always set Cache-Control no-store`)
	if again != "" {
		p.put(`Header always set Retry-After %s`, p.q(again))
	}
}

// apacheHook gives messages of a code host to the gate, with the
// fields that tell it the site and the sender.
func apacheHook(p *page, l Layout, x *site) {
	if x.Hooks {
		at := `"expr=%{REQUEST_URI} =~ m#^` + strings.TrimSuffix(HookPath, "/") + `(/|$)#"`
		p.put(`RequestHeader set %s %s %s`, gateSite, p.q(x.ID), at)
		p.put(`RequestHeader set %s expr=%%{REMOTE_ADDR} %s`, gateAddress, at)
		p.put(`RewriteRule "^%s(?:/|$)" "unix:%s|http://localhost%%{ENV:NOVA_SENT}" [P,NE,L]`, literal(strings.TrimSuffix(HookPath, "/")), l.GateSocket)
	}
}

// apacheNotices makes a place for the notice of each route and each form,
// because only a place has a text of its own for an error. Requests come
// there by a rule and never from outside: the rules refuse everything below
// GatePath before.
func apacheNotices(p *page, x *site) {
	for _, i := range x.noticed() {
		n := x.lanes[i].route.Notice
		for _, data := range []bool{false, true} {
			name := "-n" + strconv.Itoa(i)
			if data {
				name += ".json"
			}
			p.put(`<LocationMatch "^%s%s$">`, literal(GatePath), literal(name))
			p.put(`Require all granted`)
			p.put(`RedirectMatch 503 ^`)
			if data {
				p.put(`ErrorDocument 503 "%s"`, strings.NewReplacer(`\`, `\\\\`, `"`, `\"`).Replace(p.raw(n.data())))
				p.put(`Header always set Content-Type application/json`)
				p.put(`Header always set Cache-Control no-store`)
				p.put(`Header always set Retry-After %s`, p.q(n.again()))
			} else {
				apachePage(p, n.page(), n.again())
			}
			p.put(`</LocationMatch>`)
		}
	}
}

func apacheMove(g goal, permanent bool) string {
	more := ""
	if g.asks() {
		more = ",QSA"
	}
	return fmt.Sprintf("[R=%d,NE%s,L]", status(permanent), more)
}

// apacheGoal: a percent sign before a digit would mean a part of a condition.
func (p *page) apacheGoal(l Layout, g goal, rest string) string {
	esc := func(s string) string {
		p.q(s)
		return strings.ReplaceAll(s, "%", `\%`)
	}
	out := esc(g.origin + g.head)
	if g.origin == "" {
		out = "https://%{SERVER_NAME}" + l.port() + out
	}
	if g.rest {
		out += rest + esc(g.tail)
	}
	return out
}

// apacheTable returns one rule in each line, because a rule that skips others
// has to count them.
func (p *page) apacheTable(l Layout, list []entry, depth int) []string {
	var out []string
	if len(list) <= leafSize || depth > 80 {
		for _, e := range list {
			p.q(e.from.path)
			out = append(out, fmt.Sprintf(`RewriteRule "%s" "%s" %s`, "^"+literal(e.from.path)+"$", p.apacheGoal(l, e.to, ""), apacheMove(e.to, e.permanent)))
		}
		return out
	}
	for _, b := range split(list, false) {
		in := p.apacheTable(l, b.list, depth+1)
		out = append(out, fmt.Sprintf(`RewriteRule "!%s" - [S=%d]`, b.expr, len(in)))
		out = append(out, in...)
	}
	return out
}

func apacheRoute(p *page, l Layout, x *site, i int, r lane) {
	t := r.route.Target
	strip := r.route.Strip && r.path != "/"
	switch t.Kind {
	case Gone:
		p.put(`RewriteRule "%s" - [G]`, r.expr())
	case Door:
		p.put(`RewriteCond %%{HTTP:Upgrade} "^websocket$" [NC]`)
		p.put(`RewriteRule "%s" "unix:%s|ws://localhost%%{ENV:NOVA_SENT}" [P,NE,L]`, r.expr(), l.DoorSocket)
		p.put(`RewriteRule "%s" "unix:%s|http://localhost%%{ENV:NOVA_SENT}" [P,NE,L]`, r.expr(), l.DoorSocket)
	case Leads:
		rest := ""
		if r.to.rest {
			rest = "%1"
			p.put(`RewriteCond %%{ENV:NOVA_URI} "%s"`, r.restExpr())
		}
		p.put(`RewriteRule "%s" "%s" %s`, r.expr(), p.apacheGoal(l, r.to, rest), apacheMove(r.to, t.Permanent))
	case Ports:
		path := "%{ENV:NOVA_SENT}"
		if t.sticks() {
			p.put(`RewriteRule "%s" - [E=NOVA_STAY:1]`, r.expr())
		}
		for _, scheme := range []string{"ws", "http"} {
			if scheme == "ws" {
				p.put(`RewriteCond %%{HTTP:Upgrade} "^websocket$" [NC]`)
			}
			if strip { // the last condition fills %1
				path = "/%1"
				p.put(`RewriteCond %%{ENV:NOVA_URI} "%s"`, r.restExpr())
			}
			p.put(`RewriteRule "%s" "balancer://nova-s%d-r%d-%s%s" [P,NE,L]`, r.expr(), x.n, i, scheme, path)
		}
	case Folder:
		// The file is kept in NOVA_FILE. A question mark in a name would be
		// taken for the beginning of a query.
		var rules []string
		add := func(format string, args ...any) { rules = append(rules, fmt.Sprintf(format, args...)) }
		folder := strings.Trim(p.q(t.Folder), `"`)
		add(`RewriteCond %%{REQUEST_METHOD} "!^(?:GET|HEAD)$"`)
		add(`RewriteRule ^ - [R=405,L]`)
		add(`RewriteRule "%s|[?]" - [R=404,L]`, hiddenWell)
		add(`RewriteCond %%{REQUEST_URI} "!%s"`, shownWell)
		add(`RewriteRule "%s" - [R=404,L]`, hiddenDot)
		if strip {
			add(`RewriteRule ^ - [E=NOVA_FILE:/]`)
			add(`RewriteRule "^%s(/.+)$" - [E=NOVA_FILE:$1]`, literal(r.path))
		} else {
			add(`RewriteRule "^(.*)$" - [E=NOVA_FILE:$1]`)
		}
		add(`RewriteCond %%{ENV:NOVA_FILE} "!/$"`)
		add(`RewriteCond "%s%%{ENV:NOVA_FILE}" -d`, folder)
		add(`RewriteRule ^ "https://%%{SERVER_NAME}%s%%{ENV:NOVA_SENT}/" [R=301,NE,L]`, l.port())
		add(`RewriteCond %%{ENV:NOVA_FILE} "/$"`)
		add(`RewriteRule ^ - [E=NOVA_FILE:%%{ENV:NOVA_FILE}index.html]`)
		if t.Release {
			add(`RewriteCond %%{ENV:NOVA_FILE} "!%s"`, pageExpr)
			add(`RewriteCond %%{ENV:NOVA_FILE} "%s"`, t.keepExpr())
			add(`RewriteRule ^ - [E=NOVA_KEEP:1]`)
			add(`RewriteCond %%{ENV:NOVA_KEEP} "!1"`)
			add(`RewriteRule ^ - [E=NOVA_PAGE:1]`)
		}
		add(`RewriteCond "%s%%{ENV:NOVA_FILE}" -f`, folder)
		add(`RewriteRule ^ "%s%%{ENV:NOVA_FILE}" [L]`, folder)
		if t.Whole {
			if t.Release {
				add(`RewriteCond %%{ENV:NOVA_KEEP} "!1"`)
			}
			add(`RewriteCond "%s/index.html" -f`, folder)
			add(`RewriteRule ^ "%s/index.html" [L]`, folder)
		}
		add(`RewriteRule ^ - [R=404,L]`)
		n := 0
		for _, x := range rules {
			if strings.HasPrefix(x, "RewriteRule") {
				n++
			}
		}
		p.put(`RewriteRule "!%s" - [S=%d]`, r.expr(), n)
		for _, x := range rules {
			p.put("%s", x)
		}
	}
}
