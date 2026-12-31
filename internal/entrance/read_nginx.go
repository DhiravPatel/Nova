package entrance

import (
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// nginxParse cuts a file into rules and puts included files in their place.
func (r *reader) nginxParse(name, base string, stack []string) []*node {
	if len(stack) >= maxNested || slices.Contains(stack, name) {
		r.broken[name] = true
		return nil
	}
	b, ok := r.open(name)
	if !ok {
		return nil
	}
	p := &nginxText{r: r, name: name, base: base, s: string(b), line: 1, stack: append(slices.Clone(stack), name)}
	return p.block(0)
}

type nginxText struct {
	r     *reader
	name  string
	base  string
	stack []string
	s     string
	i     int
	line  int
}

// word returns the next word; end is ';', '{', '}' or 0 at the end of the file.
func (p *nginxText) word() (w string, end byte) {
	for p.i < len(p.s) {
		switch c := p.s[p.i]; c {
		case '\n':
			p.line++
			p.i++
		case ' ', '\t', '\r':
			p.i++
		case '#':
			if n := strings.IndexByte(p.s[p.i:], '\n'); n >= 0 {
				p.i += n
			} else {
				p.i = len(p.s)
			}
		case ';', '{', '}':
			p.i++
			return "", c
		case '"', '\'':
			var b strings.Builder
			for p.i++; p.i < len(p.s) && p.s[p.i] != c; p.i++ {
				if p.s[p.i] == '\n' {
					p.line++
				}
				if p.s[p.i] == '\\' && p.i+1 < len(p.s) && strings.IndexByte(`"'\`, p.s[p.i+1]) >= 0 {
					p.i++
				}
				b.WriteByte(p.s[p.i])
			}
			if p.i >= len(p.s) {
				p.r.broken[p.name] = true
				return "", 0
			}
			p.i++
			return b.String(), 1
		default:
			start := p.i
			for p.i < len(p.s) && strings.IndexByte(" \t\r\n;", p.s[p.i]) < 0 && (p.s[p.i] != '{' || p.i > start && p.s[p.i-1] == '$') {
				if p.s[p.i] == '\\' && p.i+1 < len(p.s) {
					p.i++
				}
				p.i++
			}
			p.i = min(p.i, len(p.s))
			return p.s[start:p.i], 1
		}
	}
	return "", 0
}

func (p *nginxText) block(depth int) []*node {
	var out []*node
	for !p.r.over {
		var n *node
		for {
			w, end := p.word()
			if end == 1 {
				if n == nil {
					n = &node{file: p.name, line: p.line, name: w}
				} else if n.args = append(n.args, w); !p.r.count() {
					return out
				}
				continue
			}
			switch {
			case end == '}' && n == nil && depth > 0:
				return out
			case end == 0 && n == nil && depth == 0:
				return out
			case end == ';' && n == nil:
				continue
			case end == 0 || end == '}' || n == nil:
				p.r.broken[p.name] = true
				return out
			}
			if end == '{' {
				n.open = true
				switch {
				case strings.HasSuffix(n.name, "_by_lua_block"):
					p.skip()
				case depth >= maxNested:
					p.r.over = true
				default:
					n.block = p.block(depth + 1)
				}
			}
			break
		}
		if !p.r.count() {
			return out
		}
		if n.name == "include" && !n.open {
			before := len(out)
			for _, f := range p.r.glob(p.base, n.arg(0)) {
				more := p.r.nginxParse(f, p.base, p.stack)
				if p.r.broken[f] {
					p.r.broken[p.name] = p.r.broken[p.name] || depth > 0
				}
				out = append(out, more...)
			}
			if len(out) == before && !strings.ContainsAny(n.arg(0), "*?[") {
				if files := p.r.glob(p.base, n.arg(0)); len(files) == 1 {
					if _, ok := p.r.open(files[0]); !ok {
						out = append(out, n) // cannot be read, so nobody knows what it does
					}
				}
			}
			continue
		}
		out = append(out, n)
	}
	return out
}

// skip passes over a block in another language.
func (p *nginxText) skip() {
	for depth := 1; p.i < len(p.s); p.i++ {
		switch p.s[p.i] {
		case '\n':
			p.line++
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				p.i++
				return
			}
		}
	}
	p.r.broken[p.name] = true
}

func words(s string) map[string]bool {
	m := map[string]bool{}
	for w := range strings.FieldsSeq(s) {
		m[w] = true
	}
	return m
}

// Rules that change nothing for visitors which NOVA does not do as well.
var nginxPlain = words(`access_log error_log log_not_found log_subrequest open_log_file_cache server_tokens sendfile sendfile_max_chunk tcp_nopush tcp_nodelay aio directio output_buffers
	keepalive_timeout keepalive_requests keepalive_time send_timeout client_body_timeout client_header_timeout client_max_body_size client_body_buffer_size client_header_buffer_size large_client_header_buffers reset_timedout_connection
	gzip gzip_vary gzip_proxied gzip_comp_level gzip_buffers gzip_http_version gzip_types gzip_min_length gzip_disable gzip_static brotli brotli_comp_level brotli_types brotli_static brotli_min_length
	ssl_protocols ssl_ciphers ssl_prefer_server_ciphers ssl_session_cache ssl_session_timeout ssl_session_tickets ssl_dhparam ssl_ecdh_curve ssl_stapling ssl_stapling_verify ssl_trusted_certificate ssl_buffer_size ssl_early_data ssl_conf_command
	http2 http2_push_preload http2_max_concurrent_streams resolver resolver_timeout open_file_cache open_file_cache_valid open_file_cache_min_uses open_file_cache_errors server_name_in_redirect port_in_redirect absolute_redirect
	proxy_http_version proxy_cache_bypass proxy_read_timeout proxy_send_timeout proxy_connect_timeout proxy_buffering proxy_buffer_size proxy_buffers proxy_busy_buffers_size proxy_request_buffering proxy_max_temp_file_size
	proxy_temp_file_write_size proxy_headers_hash_max_size proxy_headers_hash_bucket_size proxy_socket_keepalive proxy_next_upstream proxy_next_upstream_tries proxy_next_upstream_timeout proxy_no_cache underscores_in_headers`)

// Rules at the level of http that only define something.
var nginxDefines = words(`server upstream map geo types default_type log_format limit_req_zone limit_conn_zone proxy_cache_path fastcgi_cache_path proxy_temp_path client_body_temp_path fastcgi_temp_path uwsgi_temp_path scgi_temp_path split_clients
	types_hash_max_size types_hash_bucket_size server_names_hash_bucket_size server_names_hash_max_size map_hash_max_size map_hash_bucket_size variables_hash_max_size variables_hash_bucket_size real_ip_header set_real_ip_from real_ip_recursive
	fastcgi_buffers fastcgi_buffer_size fastcgi_read_timeout charset_types ignore_invalid_headers`)

// What applications usually get and NOVA sets by itself.
var nginxFields = map[string]string{
	"host":               "$host $http_host $host:$server_port $server_name",
	"x-real-ip":          "$remote_addr",
	"x-forwarded-for":    "$proxy_add_x_forwarded_for $remote_addr",
	"x-forwarded-proto":  "$scheme https $http_x_forwarded_proto",
	"x-forwarded-scheme": "$scheme https",
	"x-forwarded-host":   "$host $http_host $server_name",
	"x-forwarded-server": "$host $server_name $hostname",
	"x-forwarded-port":   "$server_port 443",
	"upgrade":            "$http_upgrade",
	"connection":         "upgrade Upgrade $connection_upgrade $http_connection keep-alive close",
	"accept-encoding":    "",
	"proxy":              "",
}

// place is what a location inherits.
type place struct {
	root  string
	try   *node
	index *node
	odd   *node // a rule with an effect that NOVA does not have
}

func (r *reader) nginx(first string) []*draft {
	base := path.Dir(first)
	var out []*draft
	for _, h := range r.nginxParse(first, base, nil) {
		if h.name != "http" {
			continue
		}
		up := map[string]*node{}
		var above place
		for _, n := range h.block {
			if n.name == "upstream" {
				up[n.arg(0)] = n
			}
			if !nginxDefines[n.name] {
				above.take(n, base)
			}
		}
		for _, n := range h.block {
			if n.name == "server" && n.open && len(out) < maxFound {
				out = append(out, nginxServer(n, above, up, base))
			}
		}
	}
	return out
}

// take understands the rules that are allowed at each level.
func (p *place) take(n *node, base string) {
	switch {
	case nginxPlain[n.name]:
	case n.name == "root" && len(n.args) == 1 && absolute(base, n.arg(0)) != "":
		p.root = absolute(base, n.arg(0))
	case n.name == "index":
		p.index = n
	case n.name == "try_files":
		p.try = n
	case n.name == "autoindex" && n.arg(0) == "off":
	case n.name == "proxy_redirect" && (n.arg(0) == "off" || n.arg(0) == "default"):
	case n.name == "proxy_cache" && n.arg(0) == "off", n.name == "auth_basic" && n.arg(0) == "off":
	case n.name == "ssl_verify_client" && n.arg(0) == "off":
	case n.name == "proxy_set_header" && len(n.args) == 2 && known(nginxFields, n.arg(0), n.arg(1)):
	case n.name == "error_page" && p.packaged(n):
	case p.odd == nil:
		p.odd = n
	}
}

// packaged is true for the error pages in the settings of the packages: the one
// for a fault of the server itself, and the one for 404 of the first page there.
func (p *place) packaged(n *node) bool {
	to := n.arg(len(n.args) - 1)
	for _, code := range n.args[:max(len(n.args)-1, 0)] {
		if !(to == "/50x.html" && strings.HasPrefix(code, "5") || to == "/404.html" && code == "404" && p.root == "/usr/share/nginx/html") {
			return false
		}
	}
	return len(n.args) > 1
}

func known(fields map[string]string, name, value string) bool {
	list, ok := fields[strings.ToLower(name)]
	return ok && (value == "" || slices.Contains(strings.Fields(list), value))
}

func nginxServer(s *node, p place, up map[string]*node, base string) *draft {
	d := newDraft(s)
	var locations, conditions []*node
	var answer *node
	listens := false
	for _, n := range s.block {
		switch n.name {
		case "listen":
			listens = true
			nginxListens(d, n)
		case "server_name":
			for _, a := range n.args {
				d.name(n, a)
			}
		case "ssl":
		case "ssl_certificate":
			d.Certificate = absolute(base, n.arg(0))
		case "ssl_certificate_key":
			d.Key = absolute(base, n.arg(0))
		case "location":
			locations = append(locations, n)
		case "if":
			conditions = append(conditions, n)
		case "return":
			answer = n
		default:
			p.take(n, base)
		}
	}
	if !listens {
		d.port(s, 80)
	}
	d.odd2(p.odd)
	if answer != nil || len(conditions) > 0 {
		nginxAnswer(d, s, answer, conditions, locations)
		return d
	}

	// The rest decides about files only after all routes are known.
	type later struct {
		n *node
		p place
	}
	var quiet []later
	for _, l := range locations {
		how, at := "", l.arg(0)
		if len(l.args) == 2 {
			how, at = l.arg(0), l.arg(1)
		}
		q := p
		q.odd, q.try = nil, nil // try_files of the server is not passed on to locations
		var pass, alias, ends *node
		var deny bool
		for _, n := range l.block {
			switch n.name {
			case "proxy_pass":
				pass = n
			case "alias":
				alias = n
			case "return":
				ends = n
			case "deny":
				if deny = n.arg(0) == "all"; !deny {
					q.take(n, base)
				}
			default:
				q.take(n, base)
			}
		}
		if (how == "" || how == "^~") && strings.HasPrefix(at, strings.TrimSuffix(ProofPath, "/")) {
			continue // NOVA answers the authority by itself
		}
		if how == "=" && pass == nil && alias == nil && ends == nil && !deny || (how == "~" || how == "~*") && deny && strings.HasPrefix(at, `/\.`) {
			quiet = append(quiet, later{l, q})
			continue
		}
		d.odd2(q.odd)
		// A name with a * for NOVA means the same as a beginning for nginx: "/api" is also "/api-old".
		p2 := at
		if !strings.HasSuffix(at, "/") {
			p2 += "*"
		}
		switch {
		case how != "" && how != "^~" || len(l.args) == 0 || len(l.args) > 2 || strings.Contains(at, "*") || deny:
			if pass != nil {
				d.target(pass.arg(0))
			}
			d.odd(l)
		case ends != nil:
			d.odd(ends)
		case pass != nil:
			nginxPass(d, l, pass, at, p2, up)
		case alias != nil:
			f := absolute(base, alias.arg(0))
			if f == "" || strings.HasSuffix(at, "/") != strings.HasSuffix(alias.arg(0), "/") || !strings.HasSuffix(at, "/") {
				d.odd(alias)
			}
			nginxFolder(d, l, at, f, at != "/", q)
		default:
			nginxFolder(d, l, p2, q.root, false, q)
		}
	}
	if !slices.ContainsFunc(d.site.Routes, func(r Route) bool { return r.Path == "/" }) && d.strange == nil {
		if p.root == "" {
			d.odd(s)
		} else {
			nginxFolder(d, s, "/", p.root, false, p)
		}
	}
	// Exceptions for single files change nothing if the files are shown
	// anyway, and closed names with a dot are closed in folders of NOVA.
	for _, l := range quiet {
		d.odd2(l.p.odd)
		for _, r := range d.site.Routes {
			if r.Target.Kind != Folder || l.n.arg(0) == "=" && l.n.arg(1) != "/50x.html" && (r.Path != "/" || r.Target.Folder != l.p.root || r.Target.Whole) {
				d.odd(l.n)
			}
		}
	}
	return d
}

func (d *draft) odd2(n *node) {
	if n != nil {
		d.odd(n)
	}
}

func nginxListens(d *draft, n *node) {
	at, port := n.arg(0), 80
	for _, a := range n.args[min(1, len(n.args)):] {
		if a == "quic" || a == "proxy_protocol" {
			d.odd(n)
		}
	}
	if p, err := strconv.Atoi(at); err == nil {
		d.port(n, p)
		return
	}
	host := at
	if i := strings.LastIndexByte(at, ':'); i >= 0 && !strings.HasSuffix(at, "]") {
		p, err := strconv.Atoi(at[i+1:])
		if err != nil {
			d.odd(n)
			return
		}
		host, port = at[:i], p
	}
	d.port(n, port)
	switch host {
	case "*", "":
		return
	case "localhost":
		host = "127.0.0.1"
	}
	a, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		d.odd(n)
		return
	}
	d.listen(a, port)
}

var nginxMove = regexp.MustCompile(`^(https?)://(\$host|\$server_name|\$http_host|[A-Za-z0-9.-]+)\$request_uri$`)

// nginxAnswer understands a server that only leads elsewhere, also in the
// form of Certbot: one condition for each name and 404 for the rest.
func nginxAnswer(d *draft, s, answer *node, conditions, locations []*node) {
	for _, l := range locations {
		if !strings.HasPrefix(l.arg(len(l.args)-1), strings.TrimSuffix(ProofPath, "/")) {
			d.odd(l)
		}
	}
	named := map[string]bool{}
	for _, c := range conditions {
		name := strings.TrimSuffix(c.arg(2), ")")
		if len(c.args) != 3 || c.arg(0) != "($host" || c.arg(1) != "=" || len(c.block) != 1 || c.block[0].name != "return" || c.block[0].arg(0) != "301" || c.block[0].arg(1) != "https://$host$request_uri" {
			d.odd(c)
			return
		}
		named[name] = true
	}
	if len(conditions) > 0 {
		for _, n := range d.site.Names {
			if !named[n] {
				d.odd(conditions[0])
			}
		}
		if answer == nil || answer.arg(0) != "404" {
			d.odd(conditions[0])
		}
		d.moves(conditions[0], "https", "$host", true)
		return
	}
	code, to := answer.arg(0), answer.arg(1)
	if len(answer.args) == 1 {
		code, to = "302", code
	}
	m := nginxMove.FindStringSubmatch(to)
	if m == nil || code != "301" && code != "302" && code != "307" && code != "308" {
		d.target(to)
		d.odd(answer)
		return
	}
	d.moves(answer, m[1], m[2], code == "301" || code == "308")
}

// moves is a site that leads to another address with the same path.
func (d *draft) moves(n *node, scheme, host string, permanent bool) {
	if strings.HasPrefix(host, "$") {
		if len(d.site.Names) == 0 {
			d.target(scheme + "://…")
			d.odd(n)
			return
		}
		host = d.site.Names[0]
	}
	d.route(n, "/", false, Target{Kind: Leads, To: scheme + "://" + host + "/" + restMark, Permanent: permanent})
}

// nginxPass leads to an application. at is the location, p the same as a path of NOVA.
func nginxPass(d *draft, l, pass *node, at, p string, up map[string]*node) {
	to := pass.arg(0)
	bad := func() { d.target(to); d.odd(pass) }
	rest, ok := strings.CutPrefix(to, "http://")
	if !ok || len(pass.args) != 1 || strings.Contains(to, "$") {
		bad()
		return
	}
	name, uri := rest, ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		name, uri = rest[:i], rest[i:]
	}
	strip := false
	switch {
	case uri == "" || at == "/" && uri == "/" || strings.HasSuffix(at, "/") && uri == at:
	case uri == "/" && strings.HasSuffix(at, "/"):
		strip = true
	default:
		bad()
		return
	}
	t := Target{Kind: Ports}
	if u := up[name]; u != nil {
		for _, n := range u.block {
			switch n.name {
			case "server":
				b, uri, err := backend(n.arg(0))
				if err != nil || uri != "" {
					bad()
					return
				}
				for _, a := range n.args[1:] {
					k, v, _ := strings.Cut(a, "=")
					switch k {
					case "weight":
						b.Weight, _ = strconv.Atoi(v)
					case "max_fails", "fail_timeout", "max_conns":
					default:
						d.odd(n)
					}
				}
				if checkBackend(b, Rules{}) != nil {
					d.odd(n)
				}
				t.Ports = append(t.Ports, b)
			case "keepalive", "keepalive_timeout", "keepalive_requests", "keepalive_time", "zone":
			default:
				d.odd(n)
			}
		}
		if len(t.Ports) == 0 || len(t.Ports) > MaxBackends {
			bad()
			return
		}
	} else {
		b, _, err := backend(name)
		if err != nil {
			bad()
			return
		}
		t.Ports = []Backend{b}
	}
	d.route(l, p, strip, t)
}

func nginxFolder(d *draft, l *node, p, folder string, strip bool, q place) {
	if folder == "" {
		d.odd(l)
		return
	}
	t := Target{Kind: Folder, Folder: folder}
	if q.index != nil && !indexes(q.index.args) {
		d.odd(q.index)
	}
	if q.try != nil {
		a := q.try.args
		for len(a) > 0 && (a[0] == "$uri" || a[0] == "$uri/" || a[0] == "$uri/index.html") {
			a = a[1:]
		}
		switch {
		case len(a) == len(q.try.args) || len(a) > 2 || len(a) == 2 && a[1] != "=404":
			d.odd(q.try)
		case len(a) == 1 && a[0] == "=404":
		case len(a) > 0 && a[0] == "/index.html" && p == "/":
			t.Whole = true
		default:
			d.odd(q.try)
		}
	}
	d.route(l, p, strip, t)
}
