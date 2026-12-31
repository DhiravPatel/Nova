package entrance

import (
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// apacheText walks through the files in the order of Apache, because LoadModule
// and Define decide about the sections that follow them.
type apacheText struct {
	r       *reader
	root    string // ServerRoot
	modules map[string]bool
	defined map[string]string
	listens []*node
}

var apacheVariable = regexp.MustCompile(`\$\{[A-Za-z0-9_:]+\}`)

func (a *apacheText) file(name string, stack []string) []*node {
	if len(stack) >= maxNested || slices.Contains(stack, name) {
		a.r.broken[name] = true
		return nil
	}
	b, ok := a.r.open(name)
	if !ok {
		return nil
	}
	stack = append(slices.Clone(stack), name)
	lines := strings.Split(string(b), "\n")
	at := 0
	next := func() (*node, bool) {
		for at < len(lines) {
			line, start := strings.TrimSpace(lines[at]), at+1
			at++
			for strings.HasSuffix(line, `\`) && at < len(lines) {
				line = line[:len(line)-1] + " " + strings.TrimSpace(lines[at])
				at++
				if len(line) > maxFile/8 {
					a.r.over = true
					return nil, false
				}
			}
			if line == "" || line[0] == '#' {
				continue
			}
			n := &node{file: name, line: start}
			if line[0] == '<' {
				n.open = true
				line = strings.TrimSuffix(line[1:], ">")
			}
			w := apacheWords(line)
			if len(w) == 0 {
				continue
			}
			for i := range w[1:] {
				w[i+1] = apacheVariable.ReplaceAllStringFunc(w[i+1], func(s string) string {
					if v, ok := a.defined[s[2:len(s)-1]]; ok {
						return v
					}
					return s
				})
			}
			n.name, n.args = strings.ToLower(w[0]), w[1:]
			return n, a.r.count()
		}
		return nil, false
	}

	var block func(end string, depth int, live bool) []*node
	block = func(end string, depth int, live bool) []*node {
		var out []*node
		if depth > maxNested*2 {
			a.r.over = true
			return nil
		}
		for {
			n, ok := next()
			if !ok {
				if end != "" {
					a.r.broken[name] = true
				}
				return out
			}
			if n.open && strings.HasPrefix(n.name, "/") {
				if n.name != "/"+end {
					a.r.broken[name] = true
				}
				return out
			}
			if n.open {
				switch n.name {
				case "ifmodule", "ifdefine", "ifversion", "iffile":
					out = append(out, block(n.name, depth+1, live && a.holds(n))...)
				default:
					n.block = block(n.name, depth+1, live)
					if live {
						out = append(out, n)
					}
				}
				continue
			}
			if !live {
				continue
			}
			switch n.name {
			case "serverroot":
				if p := absolute(a.root, n.arg(0)); p != "" {
					a.root = strings.TrimPrefix(p, "/")
				}
			case "loadmodule":
				a.modules[n.arg(0)] = true
				a.modules[strings.TrimSuffix(path.Base(n.arg(1)), ".so")+".c"] = true
			case "define":
				if len(a.defined) < 1000 && len(n.arg(1)) < 1000 {
					a.defined[n.arg(0)] = n.arg(1)
				}
			case "undefine":
				delete(a.defined, n.arg(0))
			case "listen":
				a.listens = append(a.listens, n)
			case "include", "includeoptional":
				files := a.r.glob(a.root, n.arg(0))
				for _, f := range files {
					more := a.file(f, stack)
					if len(more) == 0 && n.name == "include" && len(files) == 1 {
						if _, ok := a.r.open(f); !ok {
							out = append(out, n)
						}
					}
					out = append(out, more...)
				}
			default:
				out = append(out, n)
			}
			if a.r.over {
				return out
			}
		}
	}
	return block("", 0, true)
}

// holds decides about <IfModule> and the like. Without any LoadModule nobody
// knows the modules; then the section counts, which can only make a site special.
func (a *apacheText) holds(n *node) bool {
	w, not := strings.CutPrefix(n.arg(0), "!")
	switch n.name {
	case "ifmodule":
		return len(a.modules) == 0 || a.modules[w] != not
	case "ifdefine":
		_, ok := a.defined[w]
		return ok != not
	}
	return true
}

func apacheWords(s string) []string {
	var out []string
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		if q := s[0]; q == '"' || q == '\'' {
			var b strings.Builder
			i := 1
			for ; i < len(s) && s[i] != q; i++ {
				if s[i] == '\\' && i+1 < len(s) && (s[i+1] == q || s[i+1] == '\\') {
					i++
				}
				b.WriteByte(s[i])
			}
			out = append(out, b.String())
			s = s[min(i+1, len(s)):]
			continue
		}
		i := strings.IndexAny(s, " \t\r")
		if i < 0 {
			i = len(s)
		}
		out = append(out, s[:i])
		s = s[i:]
	}
	return out
}

// Rules without an effect for visitors that NOVA does not have as well.
var apachePlain = words(`serveradmin errorlog customlog loglevel logformat errorlogformat transferlog globallog servertokens serversignature traceenable timeout keepalive maxkeepaliverequests keepalivetimeout requestreadtimeout hostnamelookups usecanonicalname usecanonicalphysicalport
	pidfile mutex user group defaultruntimedir serverroot accessfilename coredumpdirectory enablemmap enablesendfile fileetag limitrequestbody limitrequestfields limitrequestfieldsize limitrequestline adddefaultcharset
	startservers minsparethreads maxsparethreads threadlimit threadsperchild maxrequestworkers maxconnectionsperchild serverlimit minspareservers maxspareservers listenbacklog threadstacksize
	sslprotocol sslciphersuite sslhonorcipherorder sslcompression sslsessiontickets sslsessioncache sslsessioncachetimeout sslusestapling sslstaplingcache sslstaplingrespondertimeout sslstaplingreturnrespondererrors sslopensslconfcmd ssloptions sslrandomseed sslpassphrasedialog sslcryptodevice sslcertificatechainfile sslinsecurerenegotiation sslstrictsnivhostcheck
	indexoptions indexorderdefault indexignore indexstylesheet addicon addiconbyencoding addiconbytype defaulticon adddescription readmename headername
	extendedstatus proxystatus seerequesttail typesconfig removetype addencoding addlanguage addcharset languagepriority forcelanguagepriority defaultlanguage mimemagicfile addoutputfilterbytype deflatecompressionlevel deflatememlevel deflatewindowsize deflatebuffersize brotlicompressionquality browsermatch browsermatchnocase
	proxypassreverse proxypassreversecookiedomain proxypassreversecookiepath proxypreservehost proxytimeout proxyrequests proxyvia proxyaddheaders proxyiobuffersize proxyreceivebuffersize proxybadheader proxywebsocketfallbacktoproxyhttp allowencodedslashes protocols protocolshonororder h2direct h2upgrade h2push loadmodule namevirtualhost cgidsocket scriptsock`)

var apacheFields = map[string]string{
	"x-forwarded-proto":  "https http %{REQUEST_SCHEME}s expr=%{REQUEST_SCHEME}",
	"x-forwarded-scheme": "https http",
	"x-forwarded-ssl":    "on off",
	"x-forwarded-port":   "443 80 %{SERVER_PORT}s",
	"x-forwarded-for":    "%{REMOTE_ADDR}s",
	"x-real-ip":          "%{REMOTE_ADDR}s expr=%{REMOTE_ADDR}",
}

// ground is what a site gets from the main settings.
type ground struct {
	docs    *node
	index   *node
	folders []*node // <Directory>
	odd     *node   // concerns every site
	files   *node   // concerns sites with files only
	pass    []*node
	alias   []*node
	pools   map[string]*node
}

func (r *reader) apache(first string) []*draft {
	a := &apacheText{r: r, root: path.Dir(first), modules: map[string]bool{}, defined: map[string]string{}}
	nodes := a.file(first, nil)
	g := ground{pools: map[string]*node{}}
	var hosts []*node
	for _, n := range nodes {
		if n.name == "virtualhost" && n.open {
			hosts = append(hosts, n)
			continue
		}
		g.take(n)
	}
	var out []*draft
	for _, h := range hosts[:min(len(hosts), maxFound)] {
		out = append(out, a.host(h, h.block, g))
	}
	// Without sites everything comes from the main settings, as on Red Hat.
	if len(hosts) == 0 && g.docs != nil {
		main := &node{file: g.docs.file, line: g.docs.line, name: g.docs.name, args: g.docs.args}
		main.block = append(main.block, a.listens...)
		out = append(out, a.host(main, nil, g))
	}
	return out
}

// take understands a rule outside of sites, and the same rules in sites.
func (g *ground) take(n *node) {
	switch {
	case apachePlain[n.name]:
	case n.name == "documentroot":
		g.docs = n
	case n.name == "directoryindex":
		g.index = n
	case n.name == "proxypass":
		g.pass = append(g.pass, n)
	case n.name == "alias":
		if to := n.arg(1); n.arg(0) != "/icons/" || !strings.HasPrefix(to, "/usr/share/") {
			g.alias = append(g.alias, n)
		}
	case n.name == "proxy" && n.open && strings.HasPrefix(n.arg(0), "balancer://"):
		g.pools[strings.TrimPrefix(n.arg(0), "balancer://")] = n
	case n.name == "directory" && n.open:
		g.folders = append(g.folders, n)
	case n.name == "options":
		if apacheRuns(n) && g.files == nil {
			g.files = n
		}
	case n.name == "errordocument" && n.arg(0) == "403" && strings.HasPrefix(n.arg(1), "/.noindex"):
	case (n.name == "files" || n.name == "filesmatch") && n.open:
		if !apacheHides(n) && !apacheOnly(n, "ssloptions") && g.files == nil {
			g.files = n
		}
	case (n.name == "location" || n.name == "locationmatch") && n.open:
		g.location(n)
	case n.name == "requestheader":
		value := strings.TrimPrefix(n.arg(2), "early")
		if how := strings.ToLower(n.arg(0)); how == "unset" && strings.EqualFold(n.arg(1), "proxy") ||
			how == "set" && len(n.args) == 3 && value != "" && known(apacheFields, n.arg(1), value) {
			return
		}
		g.strange(n)
	case n.name == "addtype" && !strings.Contains(strings.ToLower(n.arg(0)), "httpd") && !strings.Contains(strings.ToLower(n.arg(0)), "x-server"):
	case n.name == "addhandler" && n.arg(0) == "type-map":
	case n.name == "addtype" || n.name == "addhandler" || n.name == "sethandler" || n.name == "addoutputfilter":
		// PHP and the like: NOVA would show the program instead of running it.
		if g.files == nil {
			g.files = n
		}
	default:
		g.strange(n)
	}
}

func (g *ground) strange(n *node) {
	if g.odd == nil {
		g.odd = n
	}
}

// location accepts what the packages bring along, and an application in a block.
func (g *ground) location(n *node) {
	for _, m := range n.block {
		if m.name == "sethandler" && (m.arg(0) == "server-status" || m.arg(0) == "server-info" || m.arg(0) == "balancer-manager") {
			return
		}
	}
	if n.name == "location" && len(n.args) == 1 && strings.HasPrefix(n.arg(0), "/") {
		var pass *node
		for _, m := range n.block {
			switch {
			case m.name == "proxypass" && m.arg(0) != "!" && pass == nil:
				pass = &node{file: m.file, line: m.line, name: m.name, args: append([]string{n.arg(0)}, m.args...)}
			case m.name == "proxypassreverse", m.name == "require" && m.all() == "all granted":
			default:
				g.strange(n)
				return
			}
		}
		if pass != nil {
			g.pass = append(g.pass, pass)
		}
		return
	}
	if apacheOnly(n, "options errordocument") && n.arg(0) == "^/+$" {
		return // the welcome page of Red Hat
	}
	g.strange(n)
}

func apacheOnly(n *node, names string) bool {
	w := words(names)
	return !slices.ContainsFunc(n.block, func(m *node) bool { return !w[m.name] })
}

// apacheHides is true for the usual rule that closes .htaccess.
func apacheHides(n *node) bool {
	p := strings.TrimPrefix(n.arg(len(n.args)-1), "^")
	return (strings.HasPrefix(p, ".ht") || strings.HasPrefix(p, `\.`)) && len(n.block) == 1 && n.block[0].name == "require" && n.block[0].all() == "all denied"
}

func apacheRuns(n *node) bool {
	for _, o := range n.args {
		switch strings.ToLower(strings.TrimPrefix(o, "+")) {
		case "indexes", "followsymlinks", "symlinksifownermatch", "none", "includesnoexec":
		default:
			if !strings.HasPrefix(o, "-") {
				return true
			}
		}
	}
	return false
}

func (a *apacheText) host(h *node, rules []*node, g ground) *draft {
	d := newDraft(h)
	if h.name == "virtualhost" {
		for _, at := range h.args {
			a.address(d, h, at)
		}
	} else {
		for _, l := range h.block {
			a.address(d, l, l.arg(0))
		}
	}
	above := g
	g.folders, g.pass, g.alias = slices.Clone(g.folders), nil, nil
	g.pools = map[string]*node{}
	for k, v := range above.pools {
		g.pools[k] = v
	}
	var leads []*node
	var rewrite []*node
	secure := false
	for _, n := range rules {
		switch n.name {
		case "servername", "serveralias":
			for _, s := range n.args {
				_, s2, ok := strings.Cut(s, "://")
				if !ok {
					s2 = s
				}
				if host, _, ok := strings.Cut(s2, ":"); ok {
					s2 = host
				}
				d.name(n, s2)
			}
		case "sslengine":
			secure = strings.EqualFold(n.arg(0), "on")
		case "sslcertificatefile":
			d.Certificate = absolute(a.root, n.arg(0))
		case "sslcertificatekeyfile":
			d.Key = absolute(a.root, n.arg(0))
		case "redirect", "redirectpermanent", "redirecttemp":
			leads = append(leads, n)
		case "rewriteengine", "rewritecond", "rewriterule":
			rewrite = append(rewrite, n)
		default:
			g.take(n)
		}
	}
	if slices.Contains(d.Ports, 443) && !secure && h.name == "virtualhost" {
		d.odd(h)
	}
	d.odd2(g.odd)
	g.pass, g.alias = append(g.pass, above.pass...), append(g.alias, above.alias...)

	sockets := a.rewrites(d, rewrite)
	if len(d.site.Routes) > 0 || len(leads) > 0 {
		if len(leads) > 0 {
			apacheLeads(d, leads)
		}
		if len(leads) > 0 && len(rewrite) > 0 {
			d.odd(leads[0])
		}
		if len(g.pass) > 0 {
			d.odd(g.pass[0])
		}
		return d
	}

	var before []string
	for _, p := range g.pass {
		at := p.arg(0)
		// The first line wins for Apache, the longest one for NOVA.
		if slices.ContainsFunc(before, func(b string) bool { return within(at, b) && strings.Trim(at, "/") != strings.Trim(b, "/") }) {
			d.odd(p)
		}
		before = append(before, at)
		if strings.HasPrefix(at, strings.TrimSuffix(ProofPath, "/")) {
			continue
		}
		if p.arg(1) == "!" {
			if !slices.ContainsFunc(g.alias, func(n *node) bool { return strings.Trim(n.arg(0), "/") == strings.Trim(at, "/") }) {
				a.folder(d, p, at, g.docs, g)
			}
			continue
		}
		a.pass(d, p, g.pools)
	}
	for _, n := range g.alias {
		if len(n.args) != 2 || strings.HasSuffix(n.arg(0), "/") != strings.HasSuffix(n.arg(1), "/") {
			d.odd(n)
			continue
		}
		// A line that leads to an application is asked first.
		if i := slices.IndexFunc(before, func(b string) bool { return within(n.arg(0), b) }); i >= 0 && g.pass[i].arg(1) != "!" {
			d.odd(n)
			continue
		}
		a.folder(d, n, n.arg(0), &node{file: n.file, line: n.line, name: n.name, args: n.args[1:]}, g)
	}
	if !slices.ContainsFunc(d.site.Routes, func(r Route) bool { return r.Path == "/" }) && d.strange == nil {
		if g.docs == nil {
			d.odd(h)
		} else {
			a.folder(d, g.docs, "/", g.docs, g)
		}
	}
	// WebSockets go the same way as everything else for NOVA.
	for _, n := range sockets {
		b, rest, err := backend("http://" + strings.TrimPrefix(n.arg(1), "ws://"))
		if err != nil || rest != "/$1" || !slices.ContainsFunc(d.site.Routes, func(r Route) bool {
			return r.Path == "/" && r.Target.Kind == Ports && len(r.Target.Ports) == 1 && r.Target.Ports[0].at() == b.at()
		}) {
			d.odd(n)
		}
	}
	return d
}

// within is true if the path a is b or lies below it.
func within(a, b string) bool {
	b = strings.TrimSuffix(b, "/")
	return a == b || strings.HasPrefix(a, b+"/")
}

func (a *apacheText) address(d *draft, n *node, at string) {
	host, port := at, ""
	if i := strings.LastIndexByte(at, ':'); i >= 0 && !strings.HasSuffix(at, "]") {
		host, port = at[:i], at[i+1:]
	} else if _, err := strconv.Atoi(at); err == nil {
		host, port = "*", at
	}
	p, err := strconv.Atoi(port)
	if port == "" || port == "*" {
		// Every port with a Listen.
		for _, l := range a.listens {
			s := l.arg(0)
			if q, err := strconv.Atoi(s[strings.LastIndexByte(s, ':')+1:]); err == nil {
				d.port(n, q)
			}
		}
	} else if err != nil {
		d.odd(n)
		return
	} else {
		d.port(n, p)
	}
	if host == "*" || host == "_default_" {
		return
	}
	ip, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		d.odd(n)
		return
	}
	d.listen(ip, p)
}

var (
	apacheAll   = words(`^ ^(.*)$ ^/?(.*) ^/?(.*)$ ^/(.*) ^/(.*)$ (.*) .* ^.*$ ^(.*)`)
	apacheMoves = regexp.MustCompile(`^https://(%\{SERVER_NAME\}|%\{HTTP_HOST\}|[A-Za-z0-9.-]+)(%\{REQUEST_URI\}|/\$1|\$1)$`)
)

// rewrites understands the lines of Certbot, the way from http to https, and
// returns the usual lines for WebSockets.
func (a *apacheText) rewrites(d *draft, l []*node) (sockets []*node) {
	on := false
	var when []*node
	for _, n := range l {
		switch n.name {
		case "rewriteengine":
			on = strings.EqualFold(n.arg(0), "on")
		case "rewritecond":
			when = append(when, n)
		case "rewriterule":
			conditions := when
			when = nil
			if !on {
				continue
			}
			flags := strings.ToUpper(n.arg(2))
			has := func(f string) bool {
				return slices.Contains(strings.FieldsFunc(flags, func(c rune) bool { return strings.ContainsRune("[], ", c) }), f)
			}
			if strings.HasPrefix(n.arg(1), "ws://") && apacheAll[n.arg(0)] && has("P") && len(conditions) > 0 && !slices.ContainsFunc(conditions, func(c *node) bool {
				v := strings.ToLower(c.arg(1))
				return !(strings.EqualFold(c.arg(0), "%{HTTP:Upgrade}") && strings.Trim(v, "=^$") == "websocket" || strings.EqualFold(c.arg(0), "%{HTTP:Connection}") && strings.Trim(v, "=^$") == "upgrade")
			}) {
				sockets = append(sockets, n)
				continue
			}
			m := apacheMoves.FindStringSubmatch(n.arg(1))
			permanent := has("R=301") || has("R=PERMANENT") || has("R=308")
			if m == nil || !apacheAll[n.arg(0)] || !permanent && !has("R") && !has("R=302") || len(d.site.Routes) > 0 ||
				m[2] == "/$1" && !strings.HasPrefix(n.arg(0), "^/") || m[2] == "$1" && strings.HasPrefix(n.arg(0), "^/") {
				d.odd(n)
				continue
			}
			// Either the condition is always true at port 80, or the names of all conditions together are the names of the site.
			named := map[string]bool{}
			for i, c := range conditions {
				switch {
				case c.arg(0) == "%{HTTPS}" && (strings.EqualFold(c.arg(1), "off") || strings.EqualFold(c.arg(1), "!=on") || strings.EqualFold(c.arg(1), "!on")) && len(conditions) == 1 && !slices.Contains(d.Ports, 443):
				case c.arg(0) == "%{SERVER_NAME}" && strings.HasPrefix(c.arg(1), "=") && (i == len(conditions)-1 || strings.EqualFold(c.arg(2), "[OR]")):
					named[strings.ToLower(c.arg(1)[1:])] = true
				default:
					d.odd(c)
				}
			}
			if len(named) > 0 {
				for _, name := range d.site.Names {
					if !named[name] {
						d.odd(n)
					}
				}
			}
			host := m[1]
			if strings.HasPrefix(host, "%") {
				host = "$host"
			}
			d.moves(n, "https", host, permanent)
		}
	}
	if len(when) > 0 {
		d.odd(when[0])
	}
	return sockets
}

func apacheLeads(d *draft, l []*node) {
	n := l[0]
	args, permanent := n.args, n.name == "redirectpermanent"
	if n.name == "redirect" && len(args) == 3 {
		switch strings.ToLower(args[0]) {
		case "permanent", "301", "308":
			permanent = true
		case "temp", "302", "307":
		default:
			d.odd(n)
			return
		}
		args = args[1:]
	}
	if len(args) != 2 || args[0] != "/" || len(l) > 1 || !strings.HasSuffix(args[1], "/") || strings.ContainsAny(args[1], "{}%$") {
		for _, n := range l {
			d.target(n.arg(len(n.args) - 1))
		}
		d.odd(n)
		return
	}
	d.route(n, "/", false, Target{Kind: Leads, To: args[1] + restMark, Permanent: permanent})
}

func (a *apacheText) pass(d *draft, n *node, pools map[string]*node) {
	at, to := n.arg(0), n.arg(1)
	bad := func() { d.target(to); d.odd(n) }
	for _, o := range n.args[min(2, len(n.args)):] {
		switch k, _, _ := strings.Cut(strings.ToLower(o), "="); k {
		case "retry", "timeout", "connectiontimeout", "keepalive", "upgrade", "nocanon", "max", "min", "smax", "ttl", "acquire", "disablereuse", "enablereuse", "flushpackets", "flushwait", "ping":
		default:
			d.odd(n)
		}
	}
	t := Target{Kind: Ports}
	var uri string
	if name, ok := strings.CutPrefix(to, "balancer://"); ok {
		name, uri = cutSlash(name)
		pool := pools[name]
		if pool == nil {
			bad()
			return
		}
		for _, m := range pool.block {
			switch {
			case m.name == "balancermember":
				b, rest, err := backend(m.arg(0))
				if err != nil || strings.Trim(rest, "/") != "" {
					bad()
					return
				}
				for _, o := range m.args[1:] {
					switch k, v, _ := strings.Cut(strings.ToLower(o), "="); k {
					case "loadfactor":
						b.Weight, _ = strconv.Atoi(v)
					case "retry", "timeout", "connectiontimeout", "keepalive", "route":
					default:
						d.odd(m)
					}
				}
				if checkBackend(b, Rules{}) != nil {
					d.odd(m)
				}
				t.Ports = append(t.Ports, b)
			case m.name == "proxyset" && strings.EqualFold(m.all(), "lbmethod=byrequests"), m.name == "require" && m.all() == "all granted":
			default:
				d.odd(m)
			}
		}
		if len(t.Ports) == 0 || len(t.Ports) > MaxBackends {
			bad()
			return
		}
	} else {
		if rest, ok := strings.CutPrefix(to, "ws://"); ok {
			to = "http://" + rest
		}
		b, rest, err := backend(to)
		if err != nil || !strings.HasPrefix(to, "http://") {
			bad()
			return
		}
		uri, t.Ports = rest, []Backend{b}
	}
	switch same := uri == at || at == "/" && uri == "/"; {
	case same:
		d.route(n, at, false, t)
	case strings.Trim(uri, "/") == "" && strings.HasSuffix(uri, "/") == strings.HasSuffix(at, "/") && at != "/":
		d.route(n, at, true, t)
	default:
		bad()
	}
}

func cutSlash(s string) (string, string) {
	if i := strings.IndexByte(s, '/'); i >= 0 {
		return s[:i], s[i:]
	}
	return s, ""
}

// folder shows files, if nothing else has a say about them.
func (a *apacheText) folder(d *draft, n *node, at string, to *node, g ground) {
	if to == nil {
		d.odd(n)
		return
	}
	folder := absolute(a.root, to.arg(0))
	if folder == "" {
		d.target(to.arg(0))
		d.odd(to)
		return
	}
	d.odd2(g.files)
	if g.index != nil && g.index.arg(0) != "index.html" {
		d.odd(g.index)
	}
	// The section with the longest path decides who may see the files.
	var closed, open *node
	longest := -1
	for _, s := range g.folders {
		p := absolute(a.root, s.arg(0))
		if len(s.args) != 1 || p == "" || strings.ContainsAny(p, "*?[") {
			d.odd(s)
			continue
		}
		above := p == "/" || within(folder, p)
		if !above && !within(p, folder) {
			continue
		}
		for _, m := range s.block {
			switch {
			case m.name == "require" && above && (m.all() == "all granted" || m.all() == "all denied"):
				if len(p) >= longest {
					longest = len(p)
					if closed, open = nil, m; m.arg(1) == "denied" {
						closed, open = m, nil
					}
				}
			case m.name == "require" && m.all() == "all granted":
			case m.name == "allowoverride" && strings.EqualFold(m.all(), "none"), m.name == "options" && !apacheRuns(m):
			case m.name == "directoryindex" && m.arg(0) == "index.html":
			case apachePlain[m.name]:
			default:
				d.odd(m)
			}
		}
	}
	if closed != nil && open == nil {
		d.odd(closed)
	}
	t := Target{Kind: Folder, Folder: folder}
	d.route(n, at, n.name == "alias", t)
}
