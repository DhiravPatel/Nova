package entrance

import (
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type caddyWord struct {
	s      string
	line   int
	quoted bool
}

// caddyLines cuts a Caddyfile into lines of words.
func (r *reader) caddyLines(name string) [][]caddyWord {
	b, ok := r.open(name)
	if !ok {
		return nil
	}
	s := strings.ReplaceAll(string(b), "\r", "")
	var out [][]caddyWord
	var now []caddyWord
	line := 1
	flush := func() {
		if len(now) > 0 {
			out, now = append(out, now), nil
		}
	}
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == '\n':
			flush()
			line++
			i++
		case c == ' ' || c == '\t':
			i++
		case c == '\\' && i+1 < len(s) && s[i+1] == '\n':
			line++
			i += 2
		case c == '#':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		default:
			w := caddyWord{line: line}
			var b strings.Builder
			if c == '"' || c == '`' {
				w.quoted = true
				for i++; i < len(s) && s[i] != c; i++ {
					if c == '"' && s[i] == '\\' && i+1 < len(s) && s[i+1] == '"' {
						i++
					}
					if s[i] == '\n' {
						line++
					}
					b.WriteByte(s[i])
				}
				if i >= len(s) {
					r.broken[name] = true
				}
				i++
			} else {
				for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' {
					if s[i] == '\\' && i+1 < len(s) && s[i+1] != '\n' {
						b.WriteByte(s[i])
						i++
					}
					b.WriteByte(s[i])
					i++
				}
			}
			w.s = b.String()
			if mark, ok := strings.CutPrefix(w.s, "<<"); ok && !w.quoted && mark != "" && i < len(s) && s[i] == '\n' {
				// A text over several lines; it ends with its mark.
				for i++; ; {
					line++
					l, rest, more := strings.Cut(s[i:], "\n")
					if end, ok := strings.CutPrefix(strings.TrimSpace(l), mark); ok && (end == "" || end[0] == ' ') {
						i += strings.Index(l, mark) + len(mark)
						break
					}
					if !more {
						r.broken[name] = true
						i = len(s)
						break
					}
					i = len(s) - len(rest)
				}
				w.quoted = true
			}
			now = append(now, w)
			if !r.count() {
				return nil
			}
		}
	}
	flush()
	return out
}

type caddyText struct {
	r        *reader
	snippets map[string][]*node
}

var caddyArgs = regexp.MustCompile(`\{args[.\[](\d+)\]?\}`)

// file reads one file into rules with blocks.
func (c *caddyText) file(name string, stack []string) []*node {
	if len(stack) >= maxNested || slices.Contains(stack, name) {
		c.r.broken[name] = true
		return nil
	}
	lines, at := c.r.caddyLines(name), 0
	stack = append(slices.Clone(stack), name)
	var block func(depth int) []*node
	block = func(depth int) []*node {
		var out []*node
		for at < len(lines) && !c.r.over {
			l := lines[at]
			at++
			if len(l) == 1 && l[0].s == "}" && !l[0].quoted {
				if depth == 0 {
					c.r.broken[name] = true
				}
				return out
			}
			n := &node{file: name, line: l[0].line}
			last := l[len(l)-1]
			if last.s == "{" && !last.quoted {
				n.open, l = true, l[:len(l)-1]
			}
			for i, w := range l {
				// A block in one line is not known to Caddy either.
				if !w.quoted && (w.s == "{" || w.s == "}") {
					c.r.broken[name] = true
				}
				if i == 0 {
					n.name = w.s
				} else {
					n.args = append(n.args, w.s)
				}
			}
			// Addresses of a site may go on in the next line.
			for depth == 0 && !n.open && strings.HasSuffix(last.s, ",") && at < len(lines) {
				l = lines[at]
				at++
				last = l[len(l)-1]
				if last.s == "{" && !last.quoted {
					n.open, l = true, l[:len(l)-1]
				}
				for _, w := range l {
					n.args = append(n.args, w.s)
				}
			}
			if n.open {
				if depth >= maxNested {
					c.r.over = true
					return out
				}
				n.block = block(depth + 1)
			}
			if s, ok := strings.CutPrefix(n.name, "("); ok && depth == 0 && n.open && len(n.args) == 0 {
				c.snippets[strings.TrimSuffix(s, ")")] = n.block
				continue
			}
			if n.name == "import" {
				out = append(out, c.bring(n, stack)...)
				continue
			}
			out = append(out, n)
		}
		if depth > 0 {
			c.r.broken[name] = true
		}
		return out
	}
	return block(0)
}

// bring puts a snippet or other files in the place of an import.
func (c *caddyText) bring(n *node, stack []string) []*node {
	if s, ok := c.snippets[n.arg(0)]; ok && len(n.args) > 0 {
		return c.fill(s, n.args[1:], 0)
	}
	if n.arg(0) == "" || strings.Contains(n.arg(0), "{") {
		return []*node{n}
	}
	var out []*node
	files := c.r.glob(path.Dir(n.file), n.arg(0))
	for _, f := range files {
		out = append(out, c.fill(c.file(f, stack), n.args[1:], 0)...)
	}
	if len(out) == 0 && !strings.ContainsAny(n.arg(0), "*?[") {
		if _, ok := c.r.open(files[0]); !ok {
			return []*node{n}
		}
	}
	return out
}

func (c *caddyText) fill(l []*node, args []string, depth int) []*node {
	out := make([]*node, 0, len(l))
	put := func(s string) string {
		s = caddyArgs.ReplaceAllStringFunc(s, func(m string) string {
			i, err := strconv.Atoi(caddyArgs.FindStringSubmatch(m)[1])
			if err != nil || i >= len(args) {
				return m
			}
			return args[i]
		})
		if len(s) > maxFile/8 {
			c.r.over = true
			return ""
		}
		return s
	}
	for _, n := range l {
		if !c.r.count() || depth > maxNested*2 {
			c.r.over = true
			return out
		}
		m := *n
		m.name, m.args = put(n.name), make([]string, len(n.args))
		for i, a := range n.args {
			m.args[i] = put(a)
		}
		m.block = c.fill(n.block, args, depth+1)
		out = append(out, &m)
	}
	return out
}

var (
	caddyGlobal = words(`email admin log debug storage grace_period shutdown_delay default_sni fallback_sni acme_ca acme_ca_root acme_eab acme_dns key_type cert_issuer ocsp_stapling ocsp_interval renew_interval storage_clean_interval persist_config skip_install_trust on_demand_tls cert_lifetime`)
	caddyPlain  = words(`log encode request_body skip_log log_skip log_append`)
	caddyFields = map[string]string{
		"host":              "{host} {hostport} {http.request.host} {http.request.hostport}",
		"x-real-ip":         "{remote_host} {remote} {client_ip} {http.request.remote.host}",
		"x-forwarded-for":   "{remote_host} {remote} {client_ip} {http.request.remote.host}",
		"x-forwarded-proto": "{scheme} https",
		"x-forwarded-host":  "{host} {hostport}",
		"x-forwarded-port":  "{server_port} 443",
	}
)

func (r *reader) caddy(first string) []*draft {
	c := &caddyText{r: r, snippets: map[string][]*node{}}
	nodes := c.file(first, nil)
	var global *node
	if len(nodes) > 0 && nodes[0].name == "" && nodes[0].open {
		for _, n := range nodes[0].block {
			if !caddyGlobal[n.name] && global == nil {
				global = n
			}
		}
		nodes = nodes[1:]
	}
	// One site alone may stand there without braces.
	nodes = slices.DeleteFunc(nodes, func(n *node) bool { return n.name == "import" }) // files that are not there
	if len(nodes) > 1 && !nodes[0].open {
		one := *nodes[0]
		one.open, one.block = true, nodes[1:]
		nodes = []*node{&one}
	}
	var out []*draft
	for _, n := range nodes {
		if strings.HasPrefix(n.name, "&(") || n.name == "" || len(out) >= maxFound {
			continue // named routes, used by "invoke", which is not understood
		}
		out = append(out, caddyFound(n, global, path.Dir(first)))
	}
	return out
}

func caddyAddresses(n *node) []string {
	return strings.FieldsFunc(strings.Join(append([]string{n.name}, n.args...), " "), func(c rune) bool { return c == ' ' || c == ',' })
}

var caddyAddress = regexp.MustCompile(`^(?:(https?)://)?(\[[0-9a-fA-F:.]+\]|[^:/{}\[\]]*)(?::(\d{1,5}))?(/.*)?$`)

func caddyFound(s, global *node, base string) *draft {
	d := newDraft(s)
	// Snippets may have other places than the site, the address is always there.
	for _, a := range caddyAddresses(s) {
		m := caddyAddress.FindStringSubmatch(a)
		if m == nil || m[4] != "" && m[4] != "/" {
			d.odd(s)
			continue
		}
		if m[2] != "" && m[2] != "*" {
			d.name(s, m[2])
		}
		switch {
		case m[3] != "":
			p, _ := strconv.Atoi(m[3])
			if p == 443 && m[1] == "http" || p == 80 && m[1] == "https" {
				d.odd(s)
			}
			d.port(s, p)
		case m[1] == "http":
			d.port(s, 80)
		default:
			// Caddy itself leads from 80 to 443.
			d.port(s, 80)
			d.port(s, 443)
		}
	}
	d.odd2(global)
	for _, n := range s.block {
		switch n.name {
		case "tls":
			switch {
			case len(n.args) == 2 && !n.open:
				d.Certificate, d.Key = absolute(base, n.arg(0)), absolute(base, n.arg(1))
			case len(n.args) == 1 && strings.Contains(n.arg(0), "@") && !n.open:
			default:
				d.odd(n)
			}
		case "bind":
			for _, a := range n.args {
				ip, err := netip.ParseAddr(strings.Trim(a, "[]"))
				if err != nil {
					d.odd(n)
					continue
				}
				for _, p := range d.Ports {
					d.listen(ip, p)
				}
			}
		}
	}
	caddyBlock(d, s, s.block, "/", false, "", 0)
	if !slices.ContainsFunc(d.site.Routes, func(r Route) bool { return r.Path == "/" }) {
		d.odd(s)
	}
	return d
}

// caddyPath cuts a path in front of the other words off.
func caddyPath(args []string) (at string, rest []string, ok bool) {
	if len(args) == 0 {
		return "/", args, true
	}
	switch a := args[0]; {
	case a == "*" || a == "/*":
		return "/", args[1:], true
	case strings.HasPrefix(a, "@"):
		return "", args[1:], false
	case strings.HasPrefix(a, "/"):
		// "/a" is one address for Caddy, but everything below it for NOVA.
		return a, args[1:], strings.HasSuffix(a, "*") && strings.Count(a, "*") == 1
	}
	return "/", args, true
}

// caddyBlock reads a site or a handle. Caddy sorts these rules by itself: first
// handle, then redir, reverse_proxy and file_server, the longer path first.
func caddyBlock(d *draft, s *node, l []*node, at string, strip bool, root string, depth int) {
	var try *node
	for _, n := range l {
		switch n.name {
		case "root":
			p, rest, ok := caddyPath(n.args)
			// "root /srv/www" with one word is a folder, not a path.
			if len(n.args) == 1 {
				p, rest, ok = "/", n.args, true
			}
			if !ok || p != "/" || len(rest) != 1 || absolute("", rest[0]) == "" || !strings.HasPrefix(rest[0], "/") {
				d.odd(n)
				continue
			}
			root = path.Clean(rest[0])
		case "try_files":
			if a := n.args; len(a) < 2 || a[0] != "{path}" || a[len(a)-1] != "/index.html" || len(a) > 3 || len(a) == 3 && a[1] != "{path}/" && a[1] != "{path}/index.html" || at != "/" {
				d.odd(n)
			}
			try = n
		}
	}
	var handles, bare []string
	for _, n := range l {
		switch n.name {
		case "root", "try_files":
		case "tls", "bind":
			if depth > 0 {
				d.odd(n)
			}
		case "handle", "handle_path", "route":
			p, rest, ok := caddyPath(n.args)
			if !ok || len(rest) > 0 || !n.open || at != "/" || depth > 3 || n.name == "handle_path" && (p == "/" || !strings.HasSuffix(p, "/*")) || n.name == "route" && len(l) > 1 && p == "/" {
				d.odd(n)
				continue
			}
			handles = append(handles, p)
			before := len(d.site.Routes)
			caddyBlock(d, n, n.block, p, n.name == "handle_path", root, depth+1)
			if len(d.site.Routes) == before {
				d.odd(n)
			}
		case "reverse_proxy":
			p, rest, ok := caddyPath(n.args)
			p, ok2 := caddyBelow(at, p)
			t := caddyTarget(d, n, rest)
			if !ok || !ok2 {
				d.odd(n)
			}
			if len(t.Ports) == 0 {
				d.odd(n)
				continue
			}
			bare = append(bare, p)
			d.route(n, p, strip, t)
		case "file_server":
			p, rest, ok := caddyPath(n.args)
			p, ok2 := caddyBelow(at, p)
			if !ok || !ok2 || len(rest) > 0 || n.open || root == "" {
				d.odd(n)
				continue
			}
			bare = append(bare, p)
			// try_files changes the address for everything that comes later.
			if try != nil && (p != "/" || len(l) > 3) {
				d.odd(try)
			}
			d.route(n, p, strip, Target{Kind: Folder, Folder: root, Whole: try != nil})
		case "redir":
			p, rest, ok := caddyPath(n.args)
			p, ok2 := caddyBelow(at, p)
			permanent := false
			if len(rest) == 2 {
				switch rest[1] {
				case "permanent", "301", "308":
					permanent = true
				case "temporary", "302", "307":
				default:
					ok = false
				}
			}
			to := ""
			if len(rest) > 0 {
				to = rest[0]
			}
			host, found := strings.CutSuffix(to, "{uri}")
			scheme, name, web := strings.Cut(host, "://")
			if name == "{host}" {
				name = "$host"
			}
			if !ok || !ok2 || p != "/" || strip || !found || !web || scheme != "https" && scheme != "http" || strings.ContainsAny(name, "/{}") || len(rest) > 2 {
				d.target(to)
				d.odd(n)
				continue
			}
			bare = append(bare, p)
			d.moves(n, scheme, name, permanent)
		default:
			if !caddyPlain[n.name] {
				d.odd(n)
			}
		}
	}
	if try != nil && !slices.Contains(bare, "/") {
		d.odd(try)
	}
	// What is in a handle never reaches the rules beside it.
	for _, h := range handles {
		for _, b := range bare {
			if within(strings.TrimSuffix(b, "*"), strings.TrimSuffix(h, "*")) {
				d.odd(s)
			}
		}
	}
}

// caddyBelow is the path of a rule in a block that has a path itself.
func caddyBelow(at, p string) (string, bool) {
	if p == "/" || at == "/" {
		return max(at, p), true
	}
	return p, p == at
}

func caddyTarget(d *draft, n *node, to []string) Target {
	t := Target{Kind: Ports}
	for _, m := range n.block {
		switch m.name {
		case "to":
			to = append(slices.Clone(to), m.args...)
		case "header_up":
			if len(m.args) != 2 || !known(caddyFields, m.arg(0), m.arg(1)) || m.arg(1) == "" {
				d.odd(m)
			}
		case "flush_interval", "fail_duration", "max_fails", "unhealthy_latency", "lb_try_duration", "lb_try_interval", "lb_retries", "stream_timeout", "stream_close_delay", "request_buffers", "response_buffers", "buffer_requests", "buffer_responses":
		case "transport":
			if m.arg(0) != "http" || !apacheOnly(m, "dial_timeout read_timeout write_timeout response_header_timeout keepalive keepalive_idle_conns read_buffer write_buffer max_conns_per_host compression") {
				d.odd(m)
			}
		case "lb_policy":
			if len(m.args) != 1 || m.arg(0) != "random" && m.arg(0) != "round_robin" {
				d.odd(m)
			}
		default:
			d.odd(m)
		}
	}
	for _, s := range to {
		if strings.HasPrefix(s, ":") {
			s = "127.0.0.1" + s
		}
		b, rest, err := backend(s)
		if err != nil || rest != "" {
			d.target(s)
			d.odd(n)
			continue
		}
		t.Ports = append(t.Ports, b)
	}
	if len(t.Ports) > MaxBackends {
		d.odd(n)
		t.Ports = nil
	}
	return t
}
