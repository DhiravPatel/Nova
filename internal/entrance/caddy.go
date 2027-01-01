package entrance

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Caddy: a Caddyfile for 2.6.2 and later. Each site is one "route", because
// only there things happen in the order in which they are written ("handle" sorts
// them), and each inner route ends with an answer. Paths are
// compared with path_regexp, never with path, which ignores capitals. The
// first expression keeps the path as Caddy has cleaned it in {re.nova.1}; what
// was sent is {http.request.orig_uri}.
func caddy(s *State, l Layout, out map[string][]byte) error {
	sites, err := understand(s)
	if err != nil {
		return err
	}
	p := &page{}
	p.WriteString(head)
	p.put(`http://%s:%d {`, LiveName, l.HTTP)
	p.put("@live path_regexp ^%s$", LivePath)
	p.put(`respond @live "%d" 200`, s.Version)
	p.put(`respond 404`)
	p.put(`}`)
	out["00-nova.caddy"] = p.Bytes()
	for _, x := range sites {
		p := &page{}
		p.WriteString(head)
		if len(x.table.exacts()) > 0 {
			t := &page{}
			t.WriteString(head)
			caddyTable(t, x.table.exacts(), 0)
			if t.err != nil {
				return t.err
			}
			out["redirects-"+x.ID+".map"] = t.Bytes()
		}
		caddySite(p, s, l, x)
		if p.err != nil {
			return p.err
		}
		out["site-"+x.ID+".caddy"] = p.Bytes()
	}
	return nil
}

func caddyNames(p *page, scheme string, names []string, port int) {
	list := make([]string, len(names))
	for i, n := range names {
		list[i] = fmt.Sprintf("%s://%s:%d", scheme, hostOf(n), port)
	}
	p.put(`%s {`, strings.Join(list, ", "))
}

func caddyTLS(p *page, s *State, l Layout, x *site) {
	files := ""
	if !l.Automatic {
		files = p.q(l.Chain(x.Certificate)) + " " + p.q(l.Key(x.Certificate)) + " "
	}
	p.put(`tls %s{`, files)
	if s.Oldest == TLS13 {
		p.put(`protocols tls1.3`)
	} else {
		p.put(`protocols tls1.2 tls1.3`)
	}
	p.put(`}`)
}

const caddyURI = "{http.request.orig_uri}"

// caddyStart refuses what no browser sends and keeps the pieces of the address.
func caddyStart(p *page) {
	p.put("@shape not vars_regexp %s `%s`", caddyURI, shapeExpr)
	p.put(`respond @shape 400`)
	p.put("@evil vars_regexp %s `%s`", caddyURI, evilExpr)
	p.put(`respond @evil 400`)
}

func caddySite(p *page, s *State, l Layout, x *site) {
	caddyNames(p, "http", x.Names, l.HTTP)
	p.put(`route {`)
	caddyStart(p)
	if !l.Automatic { // otherwise Caddy answers the authority by itself
		p.put("@proof path_regexp `^%s[A-Za-z0-9_-]+$`", literal(ProofPath))
		p.put(`route @proof {`)
		p.put(`root * %s`, p.q(l.Proof))
		p.put(`header Content-Type text/plain`)
		p.put(`file_server {`)
		p.put(`disable_canonical_uris`)
		p.put(`}`)
		p.put(`}`)
		p.put("@authority path_regexp `^%s`", literal(ProofPath))
		p.put(`respond @authority 404`)
	}
	if x.secured {
		to := "{http.request.host}"
		if x.ToMain {
			to = x.main
		}
		p.put(`header Location "https://%s%s%s"`, to, l.portOf(x), caddyURI)
		p.put(`respond 301`)
	} else {
		text, retry := waiting()
		caddyPage(p, text, retry)
	}
	p.put(`}`)
	p.put(`}`)
	if !x.secured {
		return
	}
	if len(x.other) > 0 {
		caddyNames(p, "https", x.other, l.HTTPS)
		caddyTLS(p, s, l, x)
		p.put(`route {`)
		caddyStart(p)
		p.put(`header Location "https://%s%s%s"`, x.main, l.port(), caddyURI)
		p.put(`respond 301`)
		p.put(`}`)
		p.put(`}`)
	}

	if x.number() {
		// A browser names no server when it opens a bare address, so only a site
		// without a name has a certificate for it.
		p.put(`https://:%d {`, l.https(x))
	} else {
		caddyNames(p, "https", x.names, l.https(x))
	}
	caddyTLS(p, s, l, x)
	if s.Traffic != nil && x.Record {
		caddyTraffic(p, s.Traffic, x)
	}
	p.put(`route {`)
	if x.number() {
		hosts := make([]string, len(x.names))
		for i, n := range x.names {
			hosts[i] = n // Caddy compares without brackets
		}
		p.put(`@foreign not host %s`, strings.Join(hosts, " "))
		p.put(`abort @foreign`)
	}
	caddyStart(p)
	if x.Hooks {
		p.put("@hook path_regexp `^%s(?:/|$)`", literal(strings.TrimSuffix(HookPath, "/")))
		p.put(`route @hook {`)
		p.put(`vars nova_stage hook`)
		p.put(`request_body {`)
		p.put(`max_size %d`, HookMax)
		p.put(`}`)
		caddyHand(p, l, x)
		p.put(`}`)
	}
	if x.Notice != nil {
		caddyPage(p, html(x.Notice.Title, x.Notice.Text), x.Notice.again())
		p.put(`}`)
		p.put(`}`)
		return
	}
	for _, f := range answerFields(x.Headers) {
		p.put(`header ?%s %s`, f[0], p.q(f[1]))
	}
	if x.door() {
		p.put(`request_header %s {http.request.header.X-Forwarded-For}`, DoorField)
	}
	for _, f := range spellings(append([]string{UserField}, believed...)...) {
		p.put(`request_header -%s`, f)
	}
	// Other protocols than WebSocket (h2c) would open a tunnel to the
	// application that neither routes nor the gate look into.
	p.put("@tunnel not header_regexp Upgrade `^(?i:websocket)$`")
	p.put(`request_header @tunnel -Upgrade`)
	// Always true; it keeps the path.
	p.put("@nova path_regexp nova `^(.*)$`")
	p.put(`vars @nova nova_seen 1`)
	caddyKeep(p, "{nova_sent}", caddyURI, `^([^?]*)`)
	p.put("map %s {nova_first} {nova_more} {", caddyURI)
	p.put("`~^[^?]*[?](.+)$` \"?$1\" \"&$1\"")
	p.put(`default "" ""`)
	p.put(`}`)

	gate := literal(strings.TrimSuffix(GatePath, "/"))
	p.put("@gate path_regexp `^%s(?:/|$)`", gate)
	p.put(`route @gate {`)
	if x.Gate == nil && !x.asks() {
		p.put(`respond 404`)
	} else {
		p.put(`vars nova_stage ask`)
		caddyHand(p, l, x)
	}
	p.put(`}`)
	for _, i := range x.noticed() {
		caddyNotice(p, l, x, i)
	}
	if x.Gate != nil {
		caddyGate(p, l, x)
	}
	if x.Gate != nil || x.asks() {
		caddyCut(p)
	}
	for _, f := range spellings(gateFields...) {
		p.put(`request_header -%s`, f)
	}
	p.put(`request_header -%s*`, gatePrefix)
	caddyRedirects(p, l, x)
	for i, r := range x.lanes {
		p.put("@r%d path_regexp `%s`", i, r.expr())
		p.put(`route @r%d {`, i)
		caddyRoute(p, l, i, r)
		p.put(`}`)
	}
	p.put(`respond 404`)
	p.put(`}`)
	p.put(`handle_errors {`)
	p.put(`route {`)
	for _, i := range x.noticed() {
		if n := x.lanes[i].route.Notice; n.People { // the gate did not answer
			p.put(`@notice_%d vars nova_stage notice_%d`, i, i)
			p.put(`route @notice_%d {`, i)
			caddyWords(p, n)
			p.put(`}`)
		}
	}
	if x.Gate != nil || x.asks() {
		// The gate did not answer: closed, never open.
		p.put(`@ask vars nova_stage ask`)
		p.put(`route @ask {`)
		text, retry := closed()
		caddyPage(p, text, retry)
		p.put(`}`)
	}
	p.put(`respond {http.error.status_code}`)
	p.put(`}`)
	p.put(`}`)
	p.put(`}`)
}

// caddyHand gives a request to the gate as it is.
func caddyHand(p *page, l Layout, x *site) {
	p.put(`reverse_proxy unix/%s {`, l.GateSocket)
	p.put(`header_up %s %s`, gateSite, p.q(x.ID))
	p.put(`header_up %s {http.request.remote.host}`, gateAddress)
	caddyPatience(p)
	p.put(`}`)
}

// caddyAsk begins the question to the gate.
func caddyAsk(p *page, l Layout, x *site) {
	p.put(`reverse_proxy unix/%s {`, l.GateSocket)
	p.put(`method GET`)
	p.put(`rewrite %s`, gateCheck)
	p.put(`header_up %s %s`, gateSite, p.q(x.ID))
	p.put(`header_up %s {http.request.remote.host}`, gateAddress)
	p.put(`header_up %s {http.request.method}`, gateMethod)
	p.put(`header_up %s %s`, gateURI, caddyURI)
	caddyPatience(p)
}

// caddyNotice shows the notice of a route before anything else is looked at.
// Whoever the gate knows goes on, if the notice says so.
func caddyNotice(p *page, l Layout, x *site, i int) {
	r := x.lanes[i]
	n := r.route.Notice
	p.put(`@n%d {`, i)
	p.put("path_regexp `%s`", r.expr())
	if i > 0 { // the routes that come first
		p.put(`not {`)
		all := make([]string, i)
		for j, o := range x.lanes[:i] {
			all[j] = "(?:" + strings.TrimPrefix(o.expr(), "^") + ")"
		}
		p.put("path_regexp `^(?:%s)`", strings.Join(all, "|"))
		p.put(`}`)
	}
	p.put(`}`)
	p.put(`route @n%d {`, i)
	if n.People {
		p.put(`vars nova_stage notice_%d`, i)
		caddyAsk(p, l, x)
		p.put(`header_up -%s`, gateToken) // programs do not pass
		p.put(`@yes status 200`)
		p.put(`handle_response @yes {`)
		p.put(`vars nova_stage answered`)
		p.put(`}`)
		p.put(`handle_response {`)
		caddyWords(p, n)
		p.put(`}`)
		p.put(`}`)
	} else {
		caddyWords(p, n)
	}
	p.put(`}`)
}

func caddyWords(p *page, n *Notice) {
	p.put(`@data {`)
	p.put("header_regexp Accept `(?i:%s)`", wantsData)
	p.put("not header_regexp Accept `(?i:%s)`", wantsPage)
	p.put(`}`)
	p.put(`route @data {`)
	caddyAnswer(p, "application/json", "`"+p.raw(n.data())+"`", n.again())
	p.put(`}`)
	caddyPage(p, n.page(), n.again())
}

func caddyPatience(p *page) {
	p.put(`transport http {`)
	p.put(`dial_timeout 2s`)
	p.put(`response_header_timeout 30s`)
	p.put(`}`)
}

func caddyGate(p *page, l Layout, x *site) {
	ask := `*`
	if len(x.open) > 0 {
		p.put(`@ask {`)
		p.put(`not {`)
		p.put("not vars_regexp %s `%s`", caddyURI, oddExpr)
		all := make([]string, len(x.open))
		for i, o := range x.open {
			all[i] = "(?:" + strings.TrimPrefix(o.expr(), "^") + ")"
		}
		p.put("path_regexp `^(?:%s)`", strings.Join(all, "|"))
		p.put(`}`)
		p.put(`}`)
		ask = `@ask`
	}
	p.put(`route %s {`, ask)
	p.put(`vars nova_stage ask`)
	caddyAsk(p, l, x)
	if x.Gate.PassName {
		p.put(`@named {`)
		p.put(`status 200`)
		p.put(`header %s *`, UserField)
		p.put(`}`)
		p.put(`handle_response @named {`)
		p.put(`request_header %s {http.reverse_proxy.header.%s}`, UserField, UserField)
		p.put(`vars nova_stage answered`)
		p.put(`}`)
	}
	p.put(`@yes status 200`)
	p.put(`handle_response @yes {`)
	p.put(`vars nova_stage answered`)
	p.put(`}`)
	p.put(`@go {`)
	p.put(`status 401`)
	p.put(`header %s *`, gateTo)
	p.put(`}`)
	p.put(`handle_response @go {`)
	p.put(`header Location {http.reverse_proxy.header.%s}`, gateTo)
	p.put(`respond 302`)
	p.put(`}`)
	p.put(`@no status 401`)
	p.put(`handle_response @no {`)
	p.put(`respond 401`)
	p.put(`}`)
	p.put(`handle_response {`)
	text, retry := closed()
	caddyPage(p, text, retry)
	p.put(`}`)
	p.put(`}`)
	p.put(`}`)
}

// caddyCut takes the cookie of the gate out.
func caddyCut(p *page) {
	// An empty word would mean something else, so the group that finds nothing stands for nothing.
	p.put("request_header Cookie `(); *%s=[^;]*` $1", GateCookie)
	p.put("request_header Cookie `^() *%s=[^;]*(?:; *)?` $1", GateCookie)
	p.put("@left header_regexp Cookie `^$|%s`", GateCookie)
	p.put(`request_header @left -Cookie`)
}

// caddyKeep makes a name for the group of an expression. (vars_regexp of Caddy
// 2.6 does not hand its groups on.)
func caddyKeep(p *page, name, from, expr string) {
	p.put("map %s %s {", from, name)
	p.put("`~%s` \"$1\"", expr)
	p.put(`default ""`)
	p.put(`}`)
}

// caddyMove answers with the redirect in {nova_to}, if there is one.
func caddyMove(p *page) {
	caddyKeep(p, "{nova_base}", "{nova_to}", `^[a-d](.*)$`)
	for _, m := range [][3]string{{"a", "{nova_first}", "301"}, {"b", "{nova_more}", "301"}, {"c", "{nova_first}", "302"}, {"d", "{nova_more}", "302"}} {
		p.put("@move_%s vars_regexp {nova_to} `^%s`", m[0], m[0])
		p.put(`route @move_%s {`, m[0])
		p.put(`header Location "{nova_base}%s"`, m[1])
		p.put(`respond %s`, m[2])
		p.put(`}`)
	}
}

func caddyTo(p *page, g goal, rest string, permanent bool) {
	more := "{nova_first}"
	if g.asks() {
		more = "{nova_more}"
	}
	p.put(`header Location "%s%s"`, p.goal(g, rest), more)
	p.put(`respond %d`, status(permanent))
}

func caddyRedirects(p *page, l Layout, x *site) {
	if len(x.table.exacts()) > 0 {
		p.put(`import %s/redirects-%s.map`, l.Current(), x.ID)
		caddyMove(p)
	}
	patterns := x.table.patterns()
	if len(patterns) == 0 {
		return
	}
	// One expression first, so that most requests do not try them all.
	for start := 0; start < len(patterns); start += 50 {
		part := patterns[start:min(start+50, len(patterns))]
		all := make([]string, len(part))
		for i, e := range part {
			all[i] = literal(e.from.path)
		}
		p.put("@some_%d path_regexp `^(?:%s)`", start, strings.Join(all, "|"))
		p.put(`route @some_%d {`, start)
		for i, e := range part {
			p.put("@p%d path_regexp `%s`", start+i, e.from.expr())
			p.put(`route @p%d {`, start+i)
			if e.to.rest {
				caddyKeep(p, "{nova_rest}", caddyURI, e.from.restExpr())
			}
			caddyTo(p, e.to, "{nova_rest}", e.permanent)
			p.put(`}`)
		}
		p.put(`}`)
	}
}

func caddyRoute(p *page, l Layout, i int, r lane) {
	t := r.route.Target
	strip := func() {
		if r.route.Strip && r.path != "/" {
			p.put("uri path_regexp `%s` \"/$1\"", strings.TrimSuffix(r.restExpr(), "(?:[?]|$)")+"$")
		}
	}
	switch t.Kind {
	case Gone:
		p.put(`respond 410`)
	case Door:
		p.put(`reverse_proxy unix/%s {`, l.DoorSocket)
		p.put(`header_up X-Real-IP {http.request.remote.host}`)
		p.put(`transport http {`)
		p.put(`dial_timeout 10s`)
		p.put(`}`)
		p.put(`}`)
	case Leads:
		if r.to.rest {
			caddyKeep(p, "{nova_rest}", caddyURI, r.restExpr())
		}
		caddyTo(p, r.to, "{nova_rest}", t.Permanent)
	case Ports:
		strip()
		p.put(`vars nova_stage app`)
		p.put(`reverse_proxy %s {`, strings.Join(shares(t.Ports), " "))
		p.put(`header_up X-Real-IP {http.request.remote.host}`)
		if len(t.Ports) > 1 {
			if t.sticks() {
				// The first time the shares decide, then the cookie.
				p.put(`lb_policy cookie %s`, WayCookie)
			} else {
				p.put(`lb_policy round_robin`)
			}
			p.put(`lb_try_duration 3s`)
			p.put(`fail_duration 5s`)
		}
		p.put(`transport http {`)
		p.put(`dial_timeout 10s`)
		p.put(`}`)
		p.put(`}`)
	case Folder:
		p.put("@well path_regexp `%s`", hiddenWell)
		p.put(`respond @well 404`)
		p.put(`@dot {`)
		p.put("path_regexp `%s`", hiddenDot)
		p.put("not path_regexp `%s`", shownWell)
		p.put(`}`)
		p.put(`respond @dot 404`)
		p.put(`root * %s`, p.q(t.Folder))
		strip()
		p.put(`@folder {`)
		// Caddy takes the path for a pattern in which "\" hides the next character,
		// so it would find a.html for "\a.html".
		p.put("not path_regexp `/$|[\\\\]`")
		p.put(`file {`)
		p.put(`try_files {http.request.uri.path}/`)
		p.put(`}`)
		p.put(`}`)
		p.put(`route @folder {`)
		p.put(`header Location "https://{http.request.host}%s{nova_sent}/{nova_first}"`, l.port())
		p.put(`respond 301`)
		p.put(`}`)
		p.put("uri path_regexp `%s$` /index.html", slashExpr)
		p.put(`@there {`)
		p.put("not path_regexp `[\\\\]`")
		p.put(`file {http.request.uri.path}`)
		p.put(`}`)
		if t.Release {
			p.put(`@keep {`)
			p.put("path_regexp `%s`", t.keepExpr())
			p.put("not path_regexp `%s`", pageExpr)
			p.put(`}`)
		}
		serve := func() {
			if t.Release {
				// Not before the file is found, so that no error is kept.
				p.put(`header Cache-Control "%s"`, keepNot)
				p.put(`header @keep Cache-Control "%s"`, keepLong)
			}
			p.put(`file_server {`)
			p.put(`disable_canonical_uris`)
			p.put(`}`)
		}
		p.put(`route @there {`)
		serve()
		p.put(`}`)
		if t.Release {
			p.put(`respond @keep 404`)
		}
		if t.Whole {
			p.put(`@whole file /index.html`)
			p.put(`route @whole {`)
			p.put(`rewrite * /index.html`)
			serve()
			p.put(`}`)
		}
		p.put(`respond 404`)
	}
}

// shares writes a target once for each part of its weight, well mixed. Caddy
// knows weights only since 2.7.
func shares(list []Backend) []string {
	d := 0
	for _, b := range list {
		for x := b.Weight; x != 0; {
			d, x = x, d%x
		}
	}
	total := 0
	for _, b := range list {
		total += b.Weight / max(d, 1)
	}
	var out []string
	now := make([]int, len(list))
	for range total {
		best := 0
		for i, b := range list {
			now[i] += b.Weight / d
			if now[i] > now[best] {
				best = i
			}
		}
		now[best] -= total
		out = append(out, list[best].at())
	}
	return out
}

func caddyPage(p *page, text, again string) {
	caddyAnswer(p, "text/html; charset=utf-8", `"`+text+`"`, again)
}

func caddyAnswer(p *page, kind, quoted, again string) {
	p.put(`header Content-Type "%s"`, kind)
	p.put(`header Cache-Control no-store`)
	if again != "" {
		p.put(`header Retry-After %s`, p.q(again))
	}
	p.put(`respond %s 503`, quoted)
}

// caddyTraffic: Caddy 2.6 writes only its own fields. user_id is free here, as
// nothing in these files signs anybody in, and it is read when the
// request is over. See ParseReport.
func caddyTraffic(p *page, t *Traffic, x *site) {
	p.put(`map {http.request.header.Referer} {nova_origin} {`)
	p.put("`~^(?i:https?)://(?:[^/?#@]*@)?([^/?#@: ]{1,253})` \"$1\"")
	p.put(`default "-"`)
	p.put(`}`)
	p.put(`map {http.request.header.User-Agent} {nova_agent} {`)
	p.put("`~^(.{1,200})` \"$1\"")
	p.put(`default ""`)
	p.put(`}`)
	p.put(`map {http.request.host} {http.auth.user.id} {`)
	p.put(`default "%s:{http.reverse_proxy.upstream.port} {nova_origin} {nova_agent}"`, x.ID)
	p.put(`}`)
	p.put(`log {`)
	p.put(`output net udp/127.0.0.1:%d`, t.Port)
	p.put(`format filter {`)
	p.put(`wrap json`)
	p.put(`fields {`)
	for _, ip := range []string{"request>remote_ip", "request>client_ip"} {
		switch {
		case t.Visitors == NoVisitor || ip == "request>client_ip":
			p.put(`%s delete`, ip)
		case t.Visitors == Shortened:
			p.put(`%s ip_mask {`, ip)
			p.put(`ipv4 24`)
			p.put(`ipv6 48`)
			p.put(`}`)
		}
	}
	p.put("request>uri regexp `^([^?]{0,1000})(?s:.*)$` \"$1\"")
	// The key stands only here, so that no other log of this Caddy ever has it.
	p.put(`request>headers replace %s`, t.Key)
	for _, f := range []string{"request>tls", "request>remote_port", "request>host", "request>proto", "resp_headers", "common_log", "bytes_read"} {
		p.put(`%s delete`, f)
	}
	p.put(`}`)
	p.put(`}`)
	p.put(`}`)
}

// leafSize is the number of redirects that Caddy compares one after the other.
const leafSize = 64

// caddyTable makes a tree: each level looks at one more letter, so that fifty
// thousand redirects take about as long as sixty.
func caddyTable(p *page, list []entry, depth int) {
	if len(list) <= leafSize || depth > 40 {
		p.put(`map {re.nova.1} {nova_to} {`)
		for _, e := range list {
			p.put(`%s %s`, p.q(e.from.path), p.q(e.kind()+e.to.String()))
		}
		p.put(`}`)
		return
	}
	for i, b := range split(list, true) {
		name := fmt.Sprintf("@t%d_%d", depth, i)
		p.put("%s path_regexp `%s`", name, b.expr)
		p.put(`route %s {`, name)
		caddyTable(p, b.list, depth+1)
		p.put(`}`)
	}
}

type branch struct {
	expr string
	list []entry
}

// split cuts a sorted list into at most 16 parts by the first letter (or byte)
// in which the paths differ.
func split(list []entry, letters bool) []branch {
	first, last := list[0].from.path, list[len(list)-1].from.path
	n := 0
	for n < len(first) && n < len(last) && first[n] == last[n] {
		n++
	}
	if letters {
		for n > 0 && n < len(last) && !utf8.RuneStart(last[n]) {
			n--
		}
	}
	at := func(e entry) (rune, int) {
		s := e.from.path[n:]
		if s == "" {
			return -1, 0
		}
		if letters {
			return utf8.DecodeRuneInString(s)
		}
		return rune(s[0]), 1
	}
	prefix := "^" + literal(first[:n])
	if !letters { // no halves of letters in the settings
		var b strings.Builder
		for i := range len(prefix) {
			if prefix[i] < 0x80 {
				b.WriteByte(prefix[i])
			} else {
				b.WriteString(code(rune(prefix[i])))
			}
		}
		prefix = b.String()
	}
	var out []branch
	if c, _ := at(list[0]); c < 0 { // the one that ends here
		out = append(out, branch{prefix + "$", list[:1]})
		list = list[1:]
	}
	size := (len(list) + 15) / 16
	for len(list) > 0 {
		end := min(size, len(list))
		from, _ := at(list[0])
		to, _ := at(list[end-1])
		for end < len(list) {
			if c, _ := at(list[end]); c != to {
				break
			}
			end++
		}
		out = append(out, branch{prefix + "[" + code(from) + "-" + code(to) + "]", list[:end]})
		list = list[end:]
	}
	return out
}

// code names a letter by its number, as it may mean something in a class.
func code(c rune) string {
	if c < 0x100 {
		return fmt.Sprintf(`\x%02x`, c)
	}
	return `\x{` + strconv.FormatInt(int64(c), 16) + `}`
}
