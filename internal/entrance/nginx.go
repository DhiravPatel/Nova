package entrance

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// nginx: every name of a variable, an upstream and a log format begins with
// nova_, and everything else stands inside of server blocks, so nothing here
// changes what other sites of the same nginx do.
//
// Three habits of nginx shape this file. A true "if" with anything but "return"
// switches try_files off, so decisions are made in maps. "return" comes before the
// question to the gate, so a protected route only asks and then hands over to a
// place with a name, which does the work. And tables compare without regard to
// capitals and refuse long keys, so redirects are found in steps (see steps).
func nginx(s *State, l Layout, out map[string][]byte) error {
	sites, err := understand(s)
	if err != nil {
		return err
	}
	p := &page{}
	p.WriteString(head)
	longest := 0
	for _, x := range sites {
		for _, e := range x.table.exacts() {
			longest = max(longest, len(e.from.path)+1)
		}
	}
	nginxShared(p, s, l, sites, (longest+stepSize-1)/stepSize)
	out["00-nova.conf"] = p.Bytes()
	if p.err != nil {
		return p.err
	}
	for _, x := range sites {
		p := &page{}
		p.WriteString(head)
		if len(x.table.all) > 0 {
			t := &page{}
			t.WriteString(head)
			nginxTable(t, x)
			if t.err != nil {
				return t.err
			}
			out["redirects-"+x.ID+".map"] = t.Bytes()
			p.put("include %s/redirects-%s.map;", l.Current(), x.ID)
		}
		nginxSite(p, s, l, x)
		if p.err != nil {
			return p.err
		}
		out["site-"+x.ID+".conf"] = p.Bytes()
	}
	return nil
}

func nginxShared(p *page, s *State, l Layout, sites []*site, steps int) {
	p.put(`map $request_uri $nova_bad {`)
	p.put(`"~%s" 1;`, evilExpr)
	p.put(`"~%s" "";`, shapeExpr)
	p.put(`default 1;`)
	p.put(`}`)
	p.put(`map $request_uri $nova_odd {`)
	p.put(`"~%s" 1;`, oddExpr)
	p.put(`default "";`)
	p.put(`}`)
	p.put(`map $uri $nova_hidden {`)
	p.put(`"~%s" 1;`, hiddenWell)
	p.put(`"~%s" "";`, shownWell)
	p.put(`"~%s" 1;`, hiddenDot)
	p.put(`default "";`)
	p.put(`}`)
	nginxFile(p, "$uri", "nova_file")
	p.put(`map $request_uri $nova_sent {`)
	p.put(`"~^(?<nova_x>[^?]*)" $nova_x;`)
	p.put(`}`)
	p.put(`map $args $nova_and {`)
	p.put(`"" "";`)
	p.put(`default "&$args";`)
	p.put(`}`)
	for i := range steps {
		p.put(`map "$uri|" $nova_c%d {`, i+1)
		skip := ""
		if i > 0 {
			skip = fmt.Sprintf(".{%d}", i*stepSize)
		}
		p.put(`"~^%s(?<nova_x>.{1,%d})" $nova_x;`, skip, stepSize)
		p.put(`default "";`)
		p.put(`}`)
	}
	// Only WebSocket: other protocols (h2c) would open a tunnel to the
	// application that neither routes nor the gate look into.
	p.put(`map $http_upgrade $nova_upgrade {`)
	p.put(`"~*^websocket$" websocket;`)
	p.put(`default "";`)
	p.put(`}`)
	p.put(`map $nova_upgrade $nova_connection {`)
	p.put(`websocket upgrade;`)
	p.put(`default "";`)
	p.put(`}`)
	// The cookie of the gate is cut. What still has it afterwards came from
	// no browser and is cut completely.
	p.put(`map $http_cookie $nova_cookie_1 {`)
	p.put(`"~^ *%s=[^;]*(?:; *)?(?<nova_x>.*)$" $nova_x;`, GateCookie)
	p.put(`"~^(?<nova_x>.*?); *%s=[^;]*(?<nova_y>.*)$" "$nova_x$nova_y";`, GateCookie)
	p.put(`default $http_cookie;`)
	p.put(`}`)
	p.put(`map $nova_cookie_1 $nova_cookie {`)
	p.put(`"~%s" "";`, GateCookie)
	p.put(`default $nova_cookie_1;`)
	p.put(`}`)
	if slices.ContainsFunc(sites, func(x *site) bool { return len(x.noticed()) > 0 }) {
		p.put(`map $http_accept $nova_form {`)
		p.put(`"~*%s" "";`, wantsPage)
		p.put(`"~*%s" .json;`, wantsData)
		p.put(`default "";`)
		p.put(`}`)
	}
	for _, f := range answerFields(HeadersStrict) {
		p.put(`map $upstream_http_%s $nova_h_%s {`, variable(f[0]), variable(f[0]))
		p.put(`"" %s;`, p.q(f[1]))
		p.put(`default "";`)
		p.put(`}`)
	}
	// The format names a variable that only a reporting site sets, and nginx
	// refuses names that nobody sets.
	if s.Traffic != nil && slices.ContainsFunc(s.Sites, func(x Site) bool { return x.Record && x.Certificate != "" }) {
		nginxTraffic(p, s.Traffic)
	}

	// The first server of a port answers for unknown names. If nobody else
	// is on this nginx, it is this one, which shows nothing.
	p.put(`server {`)
	nginxListen(p, l, l.HTTP, "")
	p.put(`server_name %s;`, LiveName)
	p.put(`access_log off;`)
	p.put(`location = %s {`, LivePath)
	p.put(`default_type text/plain;`)
	p.put(`return 200 "%d";`, s.Version)
	p.put(`}`)
	p.put(`location / {`)
	p.put(`return 404;`)
	p.put(`}`)
	p.put(`}`)
	certificate, number := "", false
	for _, x := range sites {
		if x.secured && x.Port == 0 && !number {
			// A browser names no server when it opens a bare address, so then the
			// certificate of this server is shown.
			certificate, number = x.Certificate, x.number()
		}
	}
	if number && !l.Alone {
		p.fail("a bare address needs a port of its own beside other sites")
	}
	if certificate == "" {
		return
	}
	p.put(`server {`)
	nginxListen(p, l, l.HTTPS, " ssl"+nginxH2(l))
	p.put(`server_name %s;`, LiveName)
	nginxTLS(p, s, l, certificate)
	if l.has(1, 19, 4) && !number {
		p.put(`ssl_reject_handshake on;`)
	}
	p.put(`access_log off;`)
	p.put(`return 444;`)
	p.put(`}`)
}

// nginxFile makes the three forms of a path that a folder needs: _f as it is, _i
// with index.html for folders, and _d for the question whether it is one.
func nginxFile(p *page, from, name string) {
	p.put(`map %s $%s_i {`, from, name)
	p.put(`"~^(?<nova_x>.*/)$" "${nova_x}index.html";`)
	p.put(`default %s;`, from)
	p.put(`}`)
	p.put(`map %s $%s_d {`, from, name)
	p.put(`"~/$" "/.nova-none";`)
	p.put(`default %s;`, from)
	p.put(`}`)
}

func variable(field string) string { return strings.ToLower(strings.ReplaceAll(field, "-", "_")) }

// nginxFormat is read by ParseReport.
const nginxFormat = `'{"k":%s,"s":"$nova_site","t":$msec,"m":"$request_method","p":"$nova_path","c":$status,"b":$body_bytes_sent,"d":$request_time,"v":"$nova_visitor","o":"$nova_origin","a":"$nova_agent","u":"$upstream_addr"}'`

func nginxTraffic(p *page, t *Traffic) {
	p.put(`map $request_uri $nova_path {`)
	p.put(`"~^(?<nova_x>[^?]{1,1000})" $nova_x;`)
	p.put(`default "";`)
	p.put(`}`)
	p.put(`map $remote_addr $nova_visitor {`)
	switch t.Visitors {
	case Full:
		p.put(`default $remote_addr;`)
	case Shortened:
		p.put(`"~^(?<nova_x>[0-9]+[.][0-9]+[.][0-9]+)[.]" "$nova_x.0";`)
		// The first three groups. nginx may write one group of zeros as "::", then less is kept.
		p.put(`"~^(?<nova_x>[0-9a-f]+:[0-9a-f]+:[0-9a-f]+):" "$nova_x::";`)
		p.put(`"~^(?<nova_x>[0-9a-f]+:[0-9a-f]+)::" "$nova_x::";`)
		p.put(`"~^(?<nova_x>[0-9a-f]+)::" "$nova_x::";`)
		p.put(`default "";`)
	default:
		p.put(`default "";`)
	}
	p.put(`}`)
	p.put(`map $http_referer $nova_origin {`)
	p.put(`"~*^https?://(?:[^/?#@]*@)?(?<nova_x>[^/?#@:]{1,253})" $nova_x;`)
	p.put(`default "";`)
	p.put(`}`)
	p.put(`map $http_user_agent $nova_agent {`)
	p.put(`"~^(?<nova_x>.{1,200})" $nova_x;`)
	p.put(`default "";`)
	p.put(`}`)
	p.put(`log_format nova_report escape=json %s;`, fmt.Sprintf(nginxFormat, p.q(t.Key)))
}

func nginxListen(p *page, l Layout, port int, more string) {
	p.put(`listen %d%s;`, port, more)
	if !l.NoIPv6 {
		p.put(`listen [::]:%d%s;`, port, more)
	}
	for _, a := range l.at(p, port) {
		p.put(`listen %s%s;`, a, more)
	}
}

func nginxH2(l Layout) string {
	if !l.has(1, 25, 1) && l.Alone {
		return " http2"
	}
	return ""
}

func nginxTLS(p *page, s *State, l Layout, certificate string) {
	if l.has(1, 25, 1) {
		p.put(`http2 on;`)
	}
	p.put(`ssl_certificate %s;`, p.q(l.Chain(certificate)))
	p.put(`ssl_certificate_key %s;`, p.q(l.Key(certificate)))
	if s.Oldest == TLS13 {
		p.put(`ssl_protocols TLSv1.3;`)
	} else {
		p.put(`ssl_protocols TLSv1.2 TLSv1.3;`)
		p.put(`ssl_ciphers ECDHE-ECDSA-AES128-GCM-SHA256:ECDHE-RSA-AES128-GCM-SHA256:ECDHE-ECDSA-AES256-GCM-SHA384:ECDHE-RSA-AES256-GCM-SHA384:ECDHE-ECDSA-CHACHA20-POLY1305:ECDHE-RSA-CHACHA20-POLY1305;`)
	}
	p.put(`ssl_prefer_server_ciphers off;`)
	p.put(`ssl_session_tickets off;`)
}

func nginxNames(p *page, names []string) {
	line := "server_name"
	for _, n := range names {
		if n = hostOf(n); len(n) > 40 && n[0] != '[' { // the table for names has a limit that only the whole nginx can change
			line += ` "~^` + literal(n) + `$"`
		} else {
			line += " " + n
		}
	}
	p.put(`%s;`, line)
}

func nginxSite(p *page, s *State, l Layout, x *site) {
	// Port 80.
	p.put(`server {`)
	nginxListen(p, l, l.HTTP, "")
	nginxNames(p, x.Names)
	p.put(`access_log off;`)
	p.put(`absolute_redirect off;`)
	p.put(`if ($nova_bad) {`)
	p.put(`return 400;`)
	p.put(`}`)
	p.put(`location ~ "^%s[A-Za-z0-9_-]+$" {`, literal(ProofPath))
	p.put(`root %s;`, p.q(l.Proof))
	p.put(`default_type text/plain;`)
	p.put(`try_files $uri =404;`)
	p.put(`}`)
	p.put(`location ~ "^%s" {`, literal(ProofPath))
	p.put(`return 404;`)
	p.put(`}`)
	p.put(`location / {`)
	if x.secured {
		to := "$host"
		if x.ToMain {
			to = x.main
		}
		p.put(`return 301 https://%s%s$request_uri;`, to, l.portOf(x))
	} else {
		text, retry := waiting()
		nginxPage(p, text, retry)
	}
	p.put(`}`)
	p.put(`}`)
	if !x.secured {
		return
	}
	if len(x.other) > 0 {
		p.put(`server {`)
		nginxListen(p, l, l.HTTPS, " ssl"+nginxH2(l))
		nginxNames(p, x.other)
		nginxTLS(p, s, l, x.Certificate)
		p.put(`access_log off;`)
		p.put(`if ($nova_bad) {`)
		p.put(`return 400;`)
		p.put(`}`)
		p.put(`return 301 https://%s%s$request_uri;`, x.main, l.port())
		p.put(`}`)
	}

	for i, r := range x.lanes {
		if r.route.Target.Kind == Folder && r.route.Strip && r.path != "/" {
			name := fmt.Sprintf("nova_s%d_r%d", x.n, i)
			p.put(`map $uri $%s_f {`, name)
			p.put(`"~^%s(?<nova_x>/.*)$" $nova_x;`, literal(r.path))
			p.put(`default "/";`)
			p.put(`}`)
			nginxFile(p, "$"+name+"_f", name)
		}
		if r.route.Target.Kind == Ports {
			nginxUpstreams(p, x, i, r.route.Target)
		}
		if r.route.Target.Release {
			nginxKeep(p, x, i, r)
		}
		if r.route.Strip && r.path != "/" && r.route.Target.Kind == Ports || r.route.Target.Kind == Leads && r.to.rest {
			p.put(`map $request_uri $nova_s%d_r%d_rest {`, x.n, i)
			p.put(`"~%s" $nova_x;`, named(r.restExpr()))
			p.put(`default "";`)
			p.put(`}`)
		}
	}
	if len(x.open) > 0 {
		p.put(`map "$nova_odd$nova_asked" $nova_s%d_open {`, x.n)
		for _, o := range x.open {
			p.put(`"~%s" 1;`, o.expr())
		}
		p.put(`default "";`)
		p.put(`}`)
	}

	p.put(`server {`)
	nginxListen(p, l, l.https(x), " ssl"+nginxH2(l))
	nginxNames(p, x.names)
	nginxTLS(p, s, l, x.Certificate)
	p.put(`absolute_redirect off;`)
	p.put(`large_client_header_buffers 4 32k;`)
	p.put(`underscores_in_headers off;`)
	if s.Traffic != nil && x.Record {
		p.put(`set $nova_site %s;`, p.q(x.ID))
		p.put(`access_log syslog:server=127.0.0.1:%d,tag=nova,nohostname nova_report;`, s.Traffic.Port)
	} else {
		p.put(`access_log off;`)
	}
	p.put(`if ($nova_bad) {`)
	p.put(`return 400;`)
	p.put(`}`)
	gate := literal(strings.TrimSuffix(GatePath, "/"))
	if x.Hooks {
		p.put(`location ~ "^%s(?:/|$)" {`, literal(strings.TrimSuffix(HookPath, "/")))
		p.put(`client_max_body_size %d;`, HookMax)
		p.put(`proxy_pass http://unix:%s;`, l.GateSocket)
		p.put(`proxy_connect_timeout 2s;`)
		p.put(`proxy_read_timeout 30s;`)
		nginxGateFields(p, x)
		p.put(`}`)
	}
	if x.Notice != nil {
		p.put(`location / {`)
		nginxPage(p, html(x.Notice.Title, x.Notice.Text), x.Notice.again())
		p.put(`}`)
		p.put(`}`)
		return
	}
	for _, f := range answerFields(x.Headers) {
		p.put(`add_header %s $nova_h_%s always;`, f[0], variable(f[0]))
	}
	// Here and not at the routes: a field there would switch those above off.
	if slices.ContainsFunc(x.lanes, func(r lane) bool { return r.route.Target.Release }) {
		p.put(`set $nova_keep "";`)
		p.put(`add_header Cache-Control $nova_keep;`)
	}
	if slices.ContainsFunc(x.lanes, func(r lane) bool { return r.route.Target.sticks() }) {
		p.put(`set $nova_stay "";`)
		p.put(`add_header Set-Cookie $nova_stay always;`)
	}
	nginxProxy(p, l, x)
	if x.Gate != nil || x.asks() {
		nginxGate(p, l, x)
	} else {
		p.put(`location ~ "^%s(?:/|$)" {`, gate)
		p.put(`return 404;`)
		p.put(`}`)
	}
	for _, i := range x.noticed() {
		n := x.lanes[i].route.Notice
		p.put(`location = "%s-n%d" {`, GatePath, i)
		p.put(`internal;`)
		nginxPage(p, n.page(), n.again())
		p.put(`}`)
		p.put(`location = "%s-n%d.json" {`, GatePath, i)
		p.put(`internal;`)
		nginxWords(p, "application/json", n.data(), n.again())
		p.put(`}`)
	}
	for i, r := range x.lanes {
		nginxPlace(p, l, x, r.expr(), strconv.Itoa(i), r.route.Notice, func() { nginxRoute(p, l, x, i, r) })
	}
	if len(x.lanes) == 0 || x.lanes[len(x.lanes)-1].path != "/" {
		nginxPlace(p, l, x, "^/", "none", nil, func() { p.put(`return 404;`) })
	}
	p.put(`}`)
}

// nginxUpstreams writes where a route leads. If visitors stay on one side of a
// trial, each side has a group of its own, in which the others only help out.
// Who comes for the first time is divided by address and browser, so that a
// program without cookies also stays; from then on the cookie decides. The
// first target gets all that the others leave: if its share shrinks, nobody goes
// from the others back to it.
func nginxUpstreams(p *page, x *site, i int, t Target) {
	name := fmt.Sprintf("nova_s%d_r%d", x.n, i)
	if !t.sticks() {
		p.put(`upstream %s {`, name)
		for _, b := range t.Ports {
			p.put(`server %s weight=%d fail_timeout=5s;`, b.at(), b.Weight)
		}
		p.put(`keepalive 8;`)
		p.put(`}`)
		return
	}
	sum := 0
	for k, b := range t.Ports {
		sum += b.Weight
		p.put(`upstream %s_p%d {`, name, k)
		p.put(`server %s fail_timeout=5s;`, b.at())
		for j, o := range t.Ports {
			if j != k {
				p.put(`server %s weight=%d fail_timeout=5s backup;`, o.at(), o.Weight)
			}
		}
		p.put(`keepalive 8;`)
		p.put(`}`)
	}
	p.put(`split_clients "$remote_addr|$http_user_agent" $%s_new {`, name)
	for k, b := range t.Ports[1:] {
		p.put(`%.2f%% %d;`, float64(b.Weight)*100/float64(sum), k+1)
	}
	p.put(`* 0;`)
	p.put(`}`)
	p.put(`map $cookie_%s $%s_p {`, WayCookie, name)
	for k, b := range t.Ports {
		p.put(`%s %d;`, x.mark(b), k)
	}
	p.put(`default $%s_new;`, name)
	p.put(`}`)
	p.put(`map "$%s_p:$cookie_%s" $%s_stay {`, name, WayCookie, name)
	for k, b := range t.Ports {
		p.put(`"%d:%s" "";`, k, x.mark(b))
		p.put(`"~^%d:" "%s=%s; Path=/; Secure; HttpOnly; SameSite=Lax";`, k, WayCookie, x.mark(b))
	}
	p.put(`}`)
}

// nginxKeep decides how long browsers keep a file of a static release, and
// what they get for one that is not there.
func nginxKeep(p *page, x *site, i int, r lane) {
	name := fmt.Sprintf("nova_s%d_r%d", x.n, i)
	from := "$uri"
	if r.route.Strip && r.path != "/" {
		from = "$" + name + "_f"
	}
	p.put(`map %s $%s_keep {`, from, name)
	p.put(`"~%s" "%s";`, pageExpr, keepNot)
	p.put(`"~%s" "%s";`, r.route.Target.keepExpr(), keepLong)
	p.put(`default "%s";`, keepNot)
	p.put(`}`)
	p.put(`map $%s_keep $%s_else {`, name, name)
	p.put(`"%s" /.nova-none;`, keepLong)
	p.put(`default /index.html;`)
	p.put(`}`)
}

// nginxPlace writes one route, with the question to the gate if there is one.
// Whoever a notice lets through is known to the gate, so it is asked once.
func nginxPlace(p *page, l Layout, x *site, expr, name string, n *Notice, work func()) {
	body := func() {
		if len(x.table.all) > 0 {
			p.put(`if ($nova_s%d_v ~ "^[ab]") {`, x.n)
			p.put(`return 301 $nova_s%d_to;`, x.n)
			p.put(`}`)
			p.put(`if ($nova_s%d_v ~ "^[cd]") {`, x.n)
			p.put(`return 302 $nova_s%d_to;`, x.n)
			p.put(`}`)
		}
		work()
		p.put(`}`)
	}
	p.put(`location ~ "%s" {`, expr)
	if n != nil {
		show := func() { p.put(`rewrite ^ "%s-n%s$nova_form" last;`, GatePath, name) }
		if !n.People {
			show()
			p.put(`}`)
			return
		}
		p.put(`satisfy all;`)
		p.put(`auth_request %s-pass;`, GatePath)
		if x.Gate != nil && x.Gate.PassName {
			p.put(`auth_request_set $nova_name $upstream_http_nova_user;`)
		}
		p.put(`error_page 401 403 500 502 503 504 = @nova_notice_%s;`, name)
		p.put(`root /;`)
		p.put(`try_files /.nova-none @nova_%s;`, name)
		p.put(`}`)
		p.put(`location @nova_notice_%s {`, name)
		show()
		p.put(`}`)
		p.put(`location @nova_%s {`, name)
		body()
		return
	}
	if x.Gate == nil {
		body()
		return
	}
	p.put(`set $nova_asked $uri;`)
	p.put(`satisfy all;`)
	p.put(`auth_request %s-check;`, GatePath)
	p.put(`auth_request_set $nova_gate_to $upstream_http_nova_gate_to;`)
	if x.Gate.PassName {
		p.put(`auth_request_set $nova_name $upstream_http_nova_user;`)
	}
	p.put(`error_page 401 = @nova_no;`)
	p.put(`error_page 403 500 502 503 504 = @nova_closed;`)
	p.put(`root /;`)
	p.put(`try_files /.nova-none @nova_%s;`, name)
	p.put(`}`)
	p.put(`location @nova_%s {`, name)
	body()
}

// nginxProxy is for all routes to ports; nothing of it is repeated below,
// because one field there would switch all of these off.
func nginxProxy(p *page, l Layout, x *site) {
	p.put(`client_max_body_size 0;`)
	p.put(`proxy_http_version 1.1;`)
	p.put(`proxy_buffering off;`)
	p.put(`proxy_request_buffering off;`)
	p.put(`proxy_buffer_size 32k;`)
	p.put(`proxy_buffers 8 32k;`)
	p.put(`proxy_connect_timeout 10s;`)
	p.put(`proxy_read_timeout 1h;`)
	p.put(`proxy_send_timeout 1h;`)
	p.put(`proxy_redirect off;`)
	p.put(`proxy_intercept_errors off;`)
	p.put(`proxy_cache off;`)
	p.put(`proxy_pass_request_headers on;`)
	p.put(`proxy_pass_request_body on;`)
	p.put(`proxy_set_header Host $host%s;`, l.portOf(x))
	p.put(`proxy_set_header Upgrade $nova_upgrade;`)
	p.put(`proxy_set_header Connection $nova_connection;`)
	set := map[string]string{
		"X-Forwarded-For": "$remote_addr", "X-Forwarded-Host": "$host" + l.portOf(x), "X-Forwarded-Proto": "https", "X-Real-IP": "$remote_addr",
	}
	if x.door() {
		p.put(`proxy_set_header %s $http_x_forwarded_for;`, DoorField)
	}
	if x.Gate != nil || x.asks() {
		p.put(`proxy_set_header Cookie $nova_cookie;`)
		if x.Gate != nil && x.Gate.PassName {
			p.put(`set $nova_name "";`)
			set[UserField] = "$nova_name"
		}
	}
	for _, f := range spellings(append(append([]string{UserField}, believed...), gateFields...)...) {
		v := set[f]
		if v == "" {
			v = `""`
		}
		p.put(`proxy_set_header %s %s;`, f, v)
	}
}

func nginxGateFields(p *page, x *site) {
	p.put(`proxy_set_header Host $host;`)
	p.put(`proxy_set_header Connection "";`)
	p.put(`proxy_set_header %s %s;`, gateSite, p.q(x.ID))
	p.put(`proxy_set_header %s $remote_addr;`, gateAddress)
}

func nginxGate(p *page, l Layout, x *site) {
	ask := func() {
		p.put(`proxy_pass http://unix:%s:%s;`, l.GateSocket, gateCheck)
		p.put(`proxy_method GET;`)
		p.put(`proxy_pass_request_body off;`)
		p.put(`proxy_connect_timeout 2s;`)
		p.put(`proxy_read_timeout 5s;`)
		nginxGateFields(p, x)
		p.put(`proxy_set_header Content-Length "";`)
		p.put(`proxy_set_header %s $request_method;`, gateMethod)
		p.put(`proxy_set_header %s $request_uri;`, gateURI)
	}
	if x.asks() {
		// For a notice: open paths and tokens of programs do not count.
		p.put(`location = "%s-pass" {`, GatePath)
		p.put(`internal;`)
		ask()
		p.put(`proxy_set_header %s "";`, gateToken)
		p.put(`}`)
	}
	if x.Gate != nil {
		p.put(`set $nova_gate_to "";`)
		p.put(`location = "%s-check" {`, GatePath)
		p.put(`internal;`)
		if len(x.open) > 0 {
			p.put(`if ($nova_s%d_open) {`, x.n)
			p.put(`return 204;`)
			p.put(`}`)
		}
		ask()
		p.put(`}`)
	}
	p.put(`location ~ "^%s(?:/|$)" {`, literal(strings.TrimSuffix(GatePath, "/")))
	p.put(`proxy_pass http://unix:%s;`, l.GateSocket)
	p.put(`proxy_connect_timeout 2s;`)
	p.put(`proxy_read_timeout 30s;`)
	nginxGateFields(p, x)
	p.put(`error_page 502 504 = @nova_closed;`)
	p.put(`}`)
	if x.Gate != nil {
		p.put(`location @nova_no {`)
		p.put(`if ($nova_gate_to) {`)
		p.put(`return 302 $nova_gate_to;`)
		p.put(`}`)
		p.put(`return 401;`)
		p.put(`}`)
	}
	p.put(`location @nova_closed {`)
	text, retry := closed()
	nginxPage(p, text, retry)
	p.put(`}`)
}

func nginxRoute(p *page, l Layout, x *site, i int, r lane) {
	t := r.route.Target
	name := fmt.Sprintf("nova_s%d_r%d", x.n, i)
	strip := r.route.Strip && r.path != "/"
	switch t.Kind {
	case Gone:
		p.put(`return 410;`)
	case Door:
		p.put(`proxy_pass http://unix:%s;`, l.DoorSocket)
	case Leads:
		code, to := status(t.Permanent), p.goal(r.to, "$"+name+"_rest")
		if r.to.asks() {
			p.put(`return %d "%s$nova_and";`, code, to)
		} else {
			p.put(`return %d "%s$is_args$args";`, code, to)
		}
	case Ports:
		group := name
		if t.sticks() {
			group += "_p$" + name + "_p"
			p.put(`set $nova_stay $%s_stay;`, name)
		}
		if strip {
			p.put(`proxy_pass http://%s/$%s_rest$is_args$args;`, group, name)
		} else {
			p.put(`proxy_pass http://%s;`, group)
		}
	case Folder:
		file := "$nova_file"
		if strip {
			file = "$" + name
		}
		p.put(`root %s;`, p.q(t.Folder))
		if t.Release {
			// Whoever builds a release could put any link there. from= has to stand
			// inside of the quotes. The copy of the helper has none and no home.
			from := t.Folder
			if home, ok := HomeOfRelease(t.Folder); ok {
				from = home
			}
			p.put(`disable_symlinks on %s;`, p.q("from="+from))
			p.put(`set $nova_keep $%s_keep;`, name)
		} else {
			p.put(`disable_symlinks if_not_owner from=%s;`, p.q(t.Folder))
		}
		p.put(`if ($nova_hidden) {`)
		p.put(`return 404;`)
		p.put(`}`)
		p.put(`if (-d "$document_root%s_d") {`, file)
		p.put(`return 301 "https://$host%s$nova_sent/$is_args$args";`, l.port())
		p.put(`}`)
		if t.Whole && t.Release {
			p.put(`try_files %s_i $%s_else =404;`, file, name)
		} else if t.Whole {
			p.put(`try_files %s_i /index.html =404;`, file)
		} else {
			p.put(`try_files %s_i =404;`, file)
		}
	}
}

// goal writes where a redirect leads, with the web server's word for {rest}.
func (p *page) goal(g goal, rest string) string {
	head := strings.Trim(p.q(g.origin+g.head), `"`)
	if !g.rest {
		return head
	}
	return head + rest + strings.Trim(p.q(g.tail), `"`)
}

// named gives the one group of an expression a name.
func named(expr string) string { return strings.Replace(expr, "([^?]*)", "(?<nova_x>[^?]*)", 1) }

// nginxPage answers with a page that stands in the settings, in pieces that are
// not too long for one word.
func nginxPage(p *page, text, again string) { nginxWords(p, "text/html", text, again) }

func nginxWords(p *page, kind, text, again string) {
	all := ""
	for i := 0; text != ""; i++ {
		n := min(len(text), 3000)
		for n < len(text) && strings.Contains(text[n-5:n], `\`) {
			n-- // never inside of \uXXXX
		}
		if kind == "text/html" {
			p.put(`set $nova_text_%d %s;`, i, p.q(text[:n]))
		} else {
			p.put(`set $nova_text_%d '%s';`, i, p.raw(text[:n]))
		}
		all += fmt.Sprintf("$nova_text_%d", i)
		text = text[n:]
	}
	p.put(`default_type %s;`, kind)
	p.put(`add_header Cache-Control no-store always;`)
	if again != "" {
		p.put(`add_header Retry-After %s always;`, p.q(again))
	}
	p.put(`return 503 "%s";`, all)
}

// stepSize is the length of the pieces in which a path is looked up. The table
// of nginx refuses keys of more than about 46 bytes, and a larger limit could
// only be set for the whole nginx, where it may exist already.
const stepSize = 32

// nginxTable finds a redirect with a chain of tables: the first piece of a path
// leads to a number, number and next piece lead to another one, and the last
// piece, which ends with |, to all redirects whose paths are the same without
// regard to capitals: "path|kind|to|". One expression picks the right one.
func nginxTable(p *page, x *site) {
	s := fmt.Sprintf("$nova_s%d", x.n)
	type group struct{ key, value string }
	var groups []group
	at := map[string]int{}
	for _, e := range x.table.exacts() {
		k := lower(e.from.path) + "|"
		v := e.from.path + "|" + e.kind() + "|" + e.to.String() + "|"
		if i, ok := at[k]; ok {
			groups[i].value += v
			continue
		}
		at[k] = len(groups)
		groups = append(groups, group{k, v})
	}
	steps := 0
	if len(groups) > 0 {
		ids := map[string]int{}
		var lines [][]string
		add := func(step int, key, value string) {
			for len(lines) <= step {
				lines = append(lines, nil)
			}
			lines[step] = append(lines[step], p.q(key)+" "+p.q(value)+";")
		}
		for _, g := range groups {
			state := ""
			for step := 0; ; step++ {
				n := min(len(g.key), (step+1)*stepSize)
				key := g.key[step*stepSize : n]
				if step > 0 {
					key = state + ":" + key
				}
				if n == len(g.key) {
					add(step, key, g.value)
					break
				}
				id, ok := ids[g.key[:n]]
				if !ok {
					id = len(ids) + 1
					ids[g.key[:n]] = id
					add(step, key, strconv.Itoa(id))
				}
				state = strconv.Itoa(id)
			}
		}
		steps = len(lines)
		for i, list := range lines {
			if i == 0 {
				p.put(`map $nova_c1 %s_x1 {`, s)
			} else {
				p.put(`map "%s_x%d:$nova_c%d" %s_x%d {`, s, i, i+1, s, i+1)
				p.put(`"~^(?<nova_x>.*):$" $nova_x;`) // no more pieces
			}
			p.put(`default "";`)
			for _, line := range list {
				p.WriteString("\t" + line + "\n")
			}
			p.put(`}`)
		}
	}
	// Nothing that the visitor sent stands before the first #.
	if steps > 0 {
		p.put(`map "%s_x%d#$uri" %s_e {`, s, steps, s)
		p.put(`"~^(?:[^|#]*[|][^|#]*[|][^|#]*[|])*?(?<nova_x>/[^|#]*)[|](?<nova_y>[^|#]*)[|](?<nova_z>[^|#]*)[|][^#]*#(?P=nova_x)$" "$nova_y$nova_z";`)
		p.put(`default "";`)
		p.put(`}`)
	}
	patterns := x.table.patterns()
	p.put(`map $uri %s_q {`, s)
	for i, e := range patterns {
		p.put(`"~%s" %d;`, e.from.expr(), i)
	}
	p.put(`default "";`)
	p.put(`}`)
	p.put(`map "%s_q:$request_uri" %s_w {`, s, s)
	for i, e := range patterns {
		if e.to.rest {
			p.put(`"~^%d:%s" "%s%s";`, i, named(strings.TrimPrefix(e.from.restExpr(), "^")), e.kind(), p.goal(e.to, "$nova_x"))
		} else {
			p.put(`"~^%d:" "%s%s";`, i, e.kind(), p.goal(e.to, ""))
		}
	}
	p.put(`default "";`)
	p.put(`}`)
	if steps > 0 {
		p.put(`map %s_e %s_v {`, s, s)
		p.put(`"" %s_w;`, s)
		p.put(`default %s_e;`, s)
		p.put(`}`)
	} else {
		p.put(`map "" %s_v {`, s)
		p.put(`default %s_w;`, s)
		p.put(`}`)
	}
	p.put(`map %s_v %s_to {`, s, s)
	p.put(`"~^[ac](?<nova_x>.*)$" "$nova_x$is_args$args";`)
	p.put(`"~^[bd](?<nova_x>.*)$" "$nova_x$nova_and";`)
	p.put(`default "";`)
	p.put(`}`)
}
