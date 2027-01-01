package dep

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

const (
	bodyMax = 64 << 10
	textMax = 2000
)

var hostRule = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?(?::[0-9]{1,5})?$`)

// Check carries out every proof once. How often and how long is decided by
// Core.
func (m *Module) Check(ctx context.Context, in release.CheckIn) ([]release.Checked, error) {
	if err := checkUnit(in.UnitIn); err != nil {
		return nil, err
	}
	switch {
	case len(in.Checks) == 0 || len(in.Checks) > 20:
		return nil, fault.Invalid("checks", "Give between one and 20 checks.")
	case in.Port < 1024 || in.Port > 65535:
		return nil, fault.Invalid("port", "A port between 1024 and 65535 is needed.")
	case in.Host != "" && !hostRule.MatchString(in.Host):
		return nil, fault.Invalid("host", "This is not the name of a host.")
	}
	for _, k := range in.Checks {
		if err := k.Check(); err != nil {
			return nil, err
		}
	}
	hide := redact.NewPrints()
	if h := covered(in.Hand); h != nil {
		for _, v := range h.Hide {
			hide.Add("secret", v)
		}
	}
	red := redact.New(nil, *hide)
	out := []release.Checked{}
	for _, k := range in.Checks {
		began := time.Now()
		var c release.Checked
		var err error
		// Another program may have taken the port between the choice and the
		// start. Its answers prove nothing, and it is not even asked.
		mine, run := true, time.Time{}
		if in.Plan.Style == release.Folder && k.Kind != "command" {
			mine, run = m.owns(in.UnitIn, in.Port)
		}
		if !mine {
			out = append(out, release.Checked{Why: "refused"})
			continue
		}
		switch k.Kind {
		case "address":
			c = address(ctx, in.Port, in.Host, k)
			if !c.OK && !c.Database && c.Status >= 500 {
				// Many programs answer with a bare 500 and write the reason
				// into their output, where it arrives a moment later.
				for range 5 {
					if c.Database = m.speaksOfDatabase(in.UnitIn); c.Database || wait(ctx, 100*time.Millisecond) != nil {
						break
					}
				}
			}
		case "port":
			c = port(ctx, in.Port, k)
		case "command":
			c, err = m.command(ctx, in, k)
		}
		if err != nil {
			return nil, err
		}
		if c.OK && !run.IsZero() {
			// It may have ended meanwhile and left the port to somebody else.
			if still, now := m.owns(in.UnitIn, in.Port); !still || !now.Equal(run) {
				c = release.Checked{Why: "refused"}
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		c.Ms = max(c.Ms, 1)
		if k.Kind != "address" {
			c.Ms = time.Since(began).Milliseconds()
		}
		c.Text, c.To = tidyText(red, c.Text), tidyText(red, c.To)
		out = append(out, c)
	}
	return out, nil
}

// listensKnown: only Linux tells which program listens where.
const listensKnown = runtime.GOOS == "linux"

// owns proves that the release itself listens on a port, and since when it
// runs. Where nobody can tell who listens, running has to be enough.
func (m *Module) owns(in release.UnitIn, port int) (bool, time.Time) {
	s := m.Units.State(unitID(running, in))
	ok := s.Running() && s.Phase != unit.Waiting
	if listensKnown {
		ok = ok && slices.ContainsFunc(s.Listen, func(l unit.Listen) bool { return l.Port == port })
	}
	return ok, s.StartedAt
}

func tidyText(red *redact.Redactor, s string) string {
	if s == "" {
		return ""
	}
	st, l := red.Stream(), []string{}
	for x := range strings.SplitSeq(s, "\n") {
		t, _ := st.Line(logline.Clean(strings.TrimRight(x, "\r")))
		l = append(l, t)
	}
	// Cut only now: half of a secret would not be recognised any more.
	s = strings.TrimSpace(strings.Join(l, "\n"))
	if len(s) > textMax {
		s = strings.ToValidUTF8(s[:textMax], "") + "…"
	}
	return s
}

// asker reaches one port of this server and nothing else, whatever an answer
// says.
func asker(port int, limit time.Duration) *http.Client {
	to := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	return &http.Client{
		Timeout:       limit,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "tcp", to)
			},
			DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: bodyMax,
		},
	}
}

type reply struct {
	status int
	body   string
	to     string
	ms     int64
}

func ask(ctx context.Context, c *http.Client, host, path string) (reply, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1"+path, nil)
	if err != nil {
		return reply{}, err
	}
	r.Host = host
	r.Header.Set("User-Agent", "NOVA")
	r.Header.Set("Accept", "text/html,application/json;q=0.9,*/*;q=0.8")
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Forwarded-Host", host)
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	began := time.Now()
	a, err := c.Do(r)
	if err != nil {
		return reply{}, err
	}
	defer a.Body.Close()
	ms := time.Since(began).Milliseconds()
	b, err := io.ReadAll(io.LimitReader(a.Body, bodyMax))
	if err != nil && len(b) == 0 && !errors.Is(err, io.ErrUnexpectedEOF) {
		return reply{}, err
	}
	return reply{a.StatusCode, string(b), a.Header.Get("Location"), ms}, nil
}

func why(err error) string {
	var n net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &n) && n.Timeout() {
		return "time"
	}
	return "refused"
}

func fits(k release.Check, status int) bool {
	if k.Status == 0 {
		return status >= 200 && status < 300
	}
	return status == k.Status
}

func address(ctx context.Context, port int, host string, k release.Check) release.Checked {
	limit := time.Duration(k.Seconds) * time.Second
	if host == "" {
		host = "localhost:" + strconv.Itoa(port)
	}
	c := asker(port, limit)
	a, err := ask(ctx, c, host, k.Path)
	out := release.Checked{Status: a.status, Ms: a.ms}
	if err != nil {
		if out.Why = why(err); out.Why == "time" {
			out.Ms = limit.Milliseconds()
		} else if !errors.Is(err, syscall.ECONNREFUSED) {
			out.Text = "The answer is not one of a web server."
		}
		return out
	}
	out.Text = a.body
	switch {
	case !fits(k, a.status) && a.status >= 300 && a.status < 400 && a.to != "":
		out.Why, out.To = "redirect", leadsTo(a.to, host)
	case !fits(k, a.status):
		out.Why = "status"
	case k.Word != "" && !strings.Contains(a.body, k.Word):
		out.Why = "word"
	default:
		out.OK = true
		// A page that also comes for an address that cannot exist proves
		// little: it would come from a broken program, too.
		b, err := ask(ctx, asker(port, min(limit, 5*time.Second)), host, "/nova-"+strings.ToLower(rand.Text()))
		out.Easy = err == nil && fits(k, b.status) && (k.Word == "" || strings.Contains(b.body, k.Word))
	}
	out.Database = !out.OK && database(a.body)
	return out
}

// leadsTo tells where a redirect leads: a path of this application, or another
// origin. What follows a question mark may be secret.
func leadsTo(to, host string) string {
	u, err := url.Parse(to)
	if err != nil {
		return ""
	}
	name, _, _ := strings.Cut(host, ":")
	if u.Host == "" || strings.EqualFold(u.Host, host) || strings.EqualFold(u.Hostname(), name) || u.Hostname() == "127.0.0.1" {
		if u.Path == "" {
			return "/"
		}
		return u.EscapedPath()
	}
	return u.Scheme + "://" + u.Host
}

func port(ctx context.Context, port int, k release.Check) release.Checked {
	d := net.Dialer{Timeout: time.Duration(k.Seconds) * time.Second}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return release.Checked{Why: why(err)}
	}
	c.Close()
	return release.Checked{OK: true}
}

// command runs one line in the release, as Once does, but keeps nothing.
func (m *Module) command(ctx context.Context, in release.CheckIn, k release.Check) (release.Checked, error) {
	j := job{in: in.UnitIn, kind: proof, title: "check", plan: in.Plan, command: k.Command, port: in.Port, values: in.Values, hand: in.Hand, limit: time.Duration(k.Seconds) * time.Second}
	if err := j.check(); err != nil {
		return release.Checked{}, err
	}
	id := unitID(proof, in.UnitIn)
	defer m.lock(id)()
	if m.Units.State(id).Running() {
		// Of a worker that was ended in the middle of it.
		if _, err := m.Units.Stop(ctx, id); err != nil {
			return release.Checked{}, err
		}
	}
	dir, err := m.Units.Dir(id)
	if err != nil {
		return release.Checked{}, err
	}
	after := int64(0)
	if l, err := unit.Tail(dir, 1); err == nil && len(l) > 0 {
		after = l[0].N
	}
	if err := m.begin(ctx, j, "", nil); err != nil {
		return release.Checked{}, err
	}
	st, err := m.Units.Wait(ctx, id, nil)
	if err != nil {
		m.abandon(ctx, id)
		return release.Checked{}, err
	}
	e := ending(st, false)
	out := release.Checked{OK: e.Reason == "" && e.Code == 0, Status: e.Code}
	l, _ := unit.Tail(dir, 200)
	text := []string{}
	for _, x := range l {
		if x.N > after && x.S != "n" {
			text = append(text, x.T)
		}
	}
	all := strings.Join(text, "\n")
	out.Text = all
	if len(all) > textMax { // the end of an output tells more than its beginning
		out.Text = all[strings.IndexByte(all[len(all)-textMax:], '\n')+1+len(all)-textMax:]
	}
	if !out.OK {
		out.Why, out.Database = "exit", database(all)
		if e.Reason == "time" {
			out.Why = "time"
		}
	}
	return out, nil
}

// speaksOfDatabase looks at the last lines of the program itself.
func (m *Module) speaksOfDatabase(in release.UnitIn) bool {
	d, err := m.Units.Dir(unitID(running, in))
	if err != nil {
		return false
	}
	l, err := unit.Tail(d, 100)
	if err != nil {
		return false
	}
	from := 0
	for i, x := range l {
		if x.S == "n" {
			from = i
		}
	}
	return slices.ContainsFunc(l[from:], func(x unit.Line) bool { return database(x.T) })
}

// databaseRule holds what the usual libraries say when their server does not
// answer, does not let them in, or has not the expected structure.
var databaseRule = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`ECONNREFUSED[^\n]{0,60}:(?:5432|3306|27017|1433|6432)\b`, `(?:connect|dial)[^\n]{0,60}:(?:5432|3306|27017|1433|6432)\b[^\n]{0,60}(?:refused|timed? ?out|unreachable)`,
	`could not connect to server`, `connection to server (?:at|on) [^\n]{1,100} failed`, `could not translate host name`,
	`SQLSTATE\[?\(?(?:08|28|3D|42P01|42S02|HY000)`, `can(?:'|’|&#x27;|&#39;|not )t? ?(?:reach|connect to)(?: the)?(?: local| remote)? (?:database|mysql|mariadb|postgres|sql) ?(?:server)?`,
	`password authentication failed for user`, `access denied for user '`, `(?:database|role) "[^"\n]{1,80}" does not exist`, `relation "[^"\n]{1,120}" does not exist`,
	`no such table`, `unknown database '`, `table '[^'\n]{1,120}' doesn't exist`, `unable to open database file`,
	`PrismaClientInitializationError`, `SequelizeConnection\w*Error`, `Mongo(?:Network|ServerSelection)\w*Error`, `ER_(?:ACCESS_DENIED|BAD_DB|NO_SUCH_TABLE)\w*`,
	`(?:psycopg2?|sqlalchemy\.exc|django\.db\.utils|MySQLdb|pymysql\.err)\.\w*(?:OperationalError|ProgrammingError|InterfaceError)`,
	`"?(?:database|db|postgres|postgresql|mysql|mongo(?:db)?)"?\s*[:=]\s*"?(?:down|false|error|err|fail(?:ed|ure)?|unhealthy|unreachable|disconnected|unavailable|not connected)\b`,
	`database (?:is |connection )?(?:down|unavailable|unreachable|missing|not (?:reachable|available|connected)|failed|refused|lost)`,
}, "|"))

func database(text string) bool { return databaseRule.MatchString(text) }
