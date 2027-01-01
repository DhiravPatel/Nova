package fields

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/logline"
)

// Names of the known forms.
const (
	Plain    = "plain"
	JSON     = "json"
	Pairs    = "pairs" // key=value
	Access   = "access"
	NginxErr = "nginx-error"
	ApacheEr = "apache-error"
	Syslog   = "syslog"
	Klog     = "kubernetes"
	Python   = "python"
	Java     = "java"
	Postgres = "postgresql"
	MySQL    = "mysql"
	Redis    = "redis"
	Monolog  = "php"
	Ruby     = "ruby"
	Own      = "own"
)

// Field is a part of a line with its common name.
type Field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	// As is the name that the program uses, if it is another one.
	As string `json:"as,omitempty"`
	// Nested: Value is JSON that can be unfolded.
	Nested bool `json:"nested,omitempty"`
}

// Line is a line that was understood.
type Line struct {
	Format  string  `json:"format"`
	Message string  `json:"message"`
	Level   string  `json:"level,omitempty"`
	Fields  []Field `json:"fields"`
}

const (
	mostFields = 100
	longest    = 2000 // of one value
	deepest    = 4
)

// common maps the names that programs use to one for all of them, so that
// "status" means the same whoever wrote it.
var common = map[string]string{}

func init() {
	for name, l := range map[string]string{
		"status":   "status statuscode status_code http_status httpstatus response_status http.status_code http.response.status_code res.statuscode",
		"method":   "method http_method verb request_method http.method http.request.method req.method",
		"path":     "path uri url request_uri request_path http.path http.target url.path req.url",
		"duration": "duration duration_ms latency latency_ms elapsed elapsed_ms response_time responsetime request_time time_taken took took_ms",
		"client":   "client ip remote_addr remoteaddr remote_ip client_ip clientip remote_host x_forwarded_for req.remoteaddress",
		"user":     "user user_id userid username user_name uid remote_user",
		"customer": "customer customer_id customerid tenant tenant_id account_id",
		"request":  "request request_id requestid req_id reqid req.id x_request_id correlation_id",
		"trace":    "trace trace_id traceid",
		"error":    "error err exception error.message err.message",
		"stack":    "stack stacktrace stack_trace error.stack err.stack error.stack_trace",
		"message":  "message msg text body",
		"level":    "level severity lvl loglevel log_level levelname log.level",
		"time":     "time ts timestamp @timestamp datetime asctime eventtime",
		"program":  "program logger module component service caller_module log.logger",
		"agent":    "agent user_agent useragent http_user_agent http.user_agent",
		"size":     "size bytes body_bytes_sent bytes_sent content_length response_size",
		"host":     "host hostname vhost server server_name",
		"process":  "process pid process_id",
		"referrer": "referrer referer http_referer",
	} {
		for a := range strings.FieldsSeq(l) {
			common[a] = name
		}
	}
}

// Common returns the name that all programs share for a field.
func Common(name string) string {
	n := strings.ToLower(strings.ReplaceAll(name, "-", "_"))
	if c, ok := common[n]; ok {
		return c
	}
	return n
}

type form struct {
	name string
	expr *regexp.Regexp
}

// The expressions of Go take linear time, whatever a line says.
var forms = []form{
	{Access, regexp.MustCompile(`^(?:(?P<host>[\w.:-]+) )?(?P<client>[0-9a-fA-F.:]{3,45}|[\w.-]+) \S+ (?P<user>\S+) \[(?P<time>[^\]]{10,40})\] "(?:(?P<method>[A-Z]{3,10}) (?P<path>\S*)(?: (?P<protocol>[\w/.]+))?|(?P<line>[^"]*))" (?P<status>\d{3}) (?P<size>\d+|-)(?: "(?P<referrer>(?:[^"\\]|\\.)*)" "(?P<agent>(?:[^"\\]|\\.)*)")?(?: (?P<rest>.*))?$`)},
	{NginxErr, regexp.MustCompile(`^(?P<time>\d{4}/\d\d/\d\d \d\d:\d\d:\d\d) \[(?P<level>\w+)\] (?P<process>\d+)#\d+: (?:\*(?P<connection>\d+) )?(?P<message>.*?)(?:, client: (?P<client>[^,]+))?(?:, server: (?P<host>[^,]*))?(?:, request: "(?P<method>[A-Z]+) (?P<path>\S+)[^"]*")?(?:, upstream: "(?P<upstream>[^"]*)")?(?:, host: "(?P<asked>[^"]*)")?(?:, referrer: "(?P<referrer>[^"]*)")?$`)},
	{ApacheEr, regexp.MustCompile(`^\[(?P<time>\w{3} \w{3} [\d ]\d \d\d:\d\d:\d\d(?:\.\d+)? \d{4})\] \[(?:(?P<program>\w*):)?(?P<level>\w+)\] (?:\[pid (?P<process>\d+)[^\]]*\] )?(?:\[client (?P<client>[^\]]+)\] )?(?P<message>.*)$`)},
	{Java, regexp.MustCompile(`^(?P<time>\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d[.,]\d{3}\S*) +(?P<level>TRACE|DEBUG|INFO|WARN|ERROR|FATAL) +(?:(?P<process>\d+) --- )?(?:\[(?P<thread>[^\]]{1,100})\] )+(?P<program>[\w.$\[\]/-]+) *[:-]+ (?P<message>.*)$`)},
	{Java, regexp.MustCompile(`^(?P<time>\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d[.,]\d{3}\S*) +\[(?P<thread>[^\]]{1,100})\] +(?P<level>TRACE|DEBUG|INFO|WARN|ERROR|FATAL) +(?P<program>[\w.$\[\]/-]+) *[:-]+ (?P<message>.*)$`)},
	{Monolog, regexp.MustCompile(`^\[(?P<time>\d{4}-\d\d-\d\d[T ][\d:.]+[^\]]{0,10})\] (?P<program>[\w-]+)\.(?P<level>[A-Z]+): (?P<message>.*)$`)},
	{Ruby, regexp.MustCompile(`^[DIWEFA], \[(?P<time>\S+) #(?P<process>\d+)\] +(?P<level>[A-Z]+) -- (?P<program>[^:]*): (?P<message>.*)$`)},
	{Postgres, regexp.MustCompile(`^(?P<time>\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(?:\.\d+)? \w+) \[(?P<process>\d+)\](?: (?P<user>[^@\s]+)@(?P<database>\S+))?:? ?(?:\[[\d-]+\] )?(?P<level>LOG|ERROR|FATAL|PANIC|WARNING|NOTICE|INFO|DETAIL|HINT|STATEMENT|CONTEXT|DEBUG\d?): +(?P<message>.*)$`)},
	{MySQL, regexp.MustCompile(`^(?P<time>\d{4}-\d\d-\d\d[T ]+\d\d?:\d\d:\d\d\S*) (?P<thread>\d+) \[(?P<level>\w+)\] (?:\[(?P<code>MY-\d+)\] )?(?:\[(?P<program>\w+)\] )?(?P<message>.*)$`)},
	{Redis, regexp.MustCompile(`^(?P<process>\d+):(?P<role>[XCSM]) (?P<time>\d\d \w{3} \d{4} \d\d:\d\d:\d\d\.\d+) (?P<mark>[.\-*#]) (?P<message>.*)$`)},
	{Klog, regexp.MustCompile(`^(?P<letter>[IWEF])(?P<time>\d{4} \d\d:\d\d:\d\d\.\d+) +(?P<process>\d+) (?P<place>[\w./-]+:\d+)\] (?P<message>.*)$`)},
	{Python, regexp.MustCompile(`^(?P<time>\d{4}-\d\d-\d\d \d\d:\d\d:\d\d,\d{3}) +-? ?(?:\[?(?P<program>[\w.]+)\]? *-? *)?\[?(?P<level>DEBUG|INFO|WARNING|ERROR|CRITICAL)\]? *[-:]? *(?P<message>.*)$`)},
	{Python, regexp.MustCompile(`^(?P<level>DEBUG|INFO|WARNING|ERROR|CRITICAL):(?P<program>[\w.]+):(?P<message>.*)$`)},
	{Syslog, regexp.MustCompile(`^(?P<time>[A-Z][a-z]{2} [ \d]\d \d\d:\d\d:\d\d|\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\S*) (?P<host>[\w.-]+) (?P<program>[^\s:\[]+)(?:\[(?P<process>\d+)\])?: (?P<message>.*)$`)},
}

// Formats are the forms that a person can choose.
func Formats() []string {
	out := []string{JSON, Pairs}
	for _, f := range forms {
		if !slices.Contains(out, f.name) {
			out = append(out, f.name)
		}
	}
	return append(out, Plain)
}

// Reader understands the lines of one source.
type Reader struct {
	Format string         // "" tries all known forms for every line
	Own    *regexp.Regexp // with Format Own
}

// Read takes a line apart. ok is false if it does not have the form.
func (r *Reader) Read(s string) (Line, bool) {
	first, rest, _ := strings.Cut(s, "\n")
	var l Line
	ok := false
	switch r.Format {
	case "":
		for _, f := range append([]string{JSON}, known...) {
			if l, ok = as(f, first); ok {
				break
			}
		}
	case Own:
		if r.Own != nil {
			l, ok = match(Own, r.Own, first)
		}
	default:
		l, ok = as(r.Format, first)
	}
	if !ok {
		l = Line{Format: Plain, Message: first}
	}
	if rest != "" {
		l.Message += "\n" + rest
		if l.get("stack") == "" && Trace(rest) {
			l.Fields = append(l.Fields, Field{Name: "stack", Value: short(rest)})
		}
	}
	if l.Level == "" {
		l.Level = logline.Level(s)
	}
	if l.Fields == nil {
		l.Fields = []Field{}
	}
	return l, ok
}

var known = func() (out []string) {
	for _, f := range forms {
		if !slices.Contains(out, f.name) {
			out = append(out, f.name)
		}
	}
	return append(out, Pairs)
}()

func as(format, s string) (Line, bool) {
	switch format {
	case JSON:
		return object(s)
	case Pairs:
		return pairs(s)
	case Plain:
		return Line{Format: Plain, Message: s}, true
	}
	for _, f := range forms {
		if f.name == format {
			if l, ok := match(f.name, f.expr, s); ok {
				return l, true
			}
		}
	}
	return Line{}, false
}

func (l *Line) get(name string) string {
	for _, f := range l.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

// Get returns the values of a field under its common name, or under the one
// that the program uses.
func (l *Line) Get(name string) (out []string) {
	c, low := Common(name), strings.ToLower(name)
	switch c {
	case "message":
		return []string{l.Message}
	case "level":
		return []string{l.Level}
	}
	for _, f := range l.Fields {
		if f.Name == c || strings.ToLower(f.As) == low || strings.HasSuffix(strings.ToLower(f.As), "."+low) {
			out = append(out, f.Value)
		}
	}
	return out
}

func short(s string) string {
	if len(s) <= longest {
		return s
	}
	n := longest
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func (l *Line) add(name, v string, nested bool) {
	if len(l.Fields) >= mostFields || v == "" || v == "-" && !nested {
		return
	}
	c := Common(name)
	f := Field{Name: c, Value: short(v), Nested: nested && len(v) <= longest}
	if c != name {
		f.As = name
	}
	switch {
	case c == "message" && l.Message == "":
		l.Message = v
		return
	case c == "level" && l.Level == "":
		if l.Level = logline.Level("level=" + v); l.Level != "" {
			return
		}
	case c == "time":
		return // stands in front of every entry
	}
	l.Fields = append(l.Fields, f)
}

func match(name string, x *regexp.Regexp, s string) (Line, bool) {
	m := x.FindStringSubmatchIndex(s)
	if m == nil {
		return Line{}, false
	}
	l := Line{Format: name}
	for i, n := range x.SubexpNames() {
		if n == "" || m[2*i] < 0 {
			continue
		}
		v := s[m[2*i]:m[2*i+1]]
		switch {
		case name == Klog && n == "letter":
			l.Level = map[string]string{"I": logline.Info, "W": logline.Warning, "E": logline.Error, "F": logline.Error}[v]
		case name == Redis && n == "mark":
			l.Level = map[string]string{".": logline.Debug, "-": logline.Debug, "*": logline.Info, "#": logline.Warning}[v]
		default:
			l.add(n, v, false)
		}
	}
	if name == Access {
		switch st := l.get("status"); {
		case st >= "500":
			l.Level = logline.Error
		case st >= "400":
			l.Level = logline.Warning
		default:
			l.Level = logline.Info
		}
		l.Message = strings.TrimSpace(l.get("method") + " " + l.get("path") + l.get("line") + " " + l.get("status"))
	}
	if l.Message == "" {
		l.Message = s
	}
	return l, true
}

// object reads a line of JSON. Text in front of the brace is allowed, because
// some collectors put their own there.
func object(s string) (Line, bool) {
	t := strings.TrimSpace(s)
	if len(t) < 2 || t[0] != '{' || t[len(t)-1] != '}' {
		return Line{}, false
	}
	d := json.NewDecoder(strings.NewReader(t))
	d.UseNumber()
	var v map[string]any
	if d.Decode(&v) != nil {
		return Line{}, false
	}
	l := Line{Format: JSON}
	l.tree("", v, 0)
	return l, true
}

func (l *Line) tree(prefix string, v map[string]any, deep int) {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if len(l.Fields) >= mostFields {
			return
		}
		name := logline.Clean(prefix + k)
		switch x := v[k].(type) {
		case string:
			l.add(name, logline.Clean(strings.ReplaceAll(x, "\n", " ⏎ ")), false)
		case json.Number:
			if Common(name) == "level" {
				l.Level = logline.Level(`"level":` + x.String())
				continue
			}
			l.add(name, x.String(), false)
		case bool:
			l.add(name, map[bool]string{true: "true", false: "false"}[x], false)
		case map[string]any:
			if deep+1 < deepest {
				l.tree(name+".", x, deep+1)
				continue
			}
			b, _ := json.Marshal(x)
			l.add(name, logline.Clean(string(b)), true)
		case []any:
			b, _ := json.Marshal(x)
			l.add(name, logline.Clean(string(b)), true)
		}
	}
}

// pairs reads key=value and key="a b". It fits if most of the line has this
// form.
func pairs(s string) (Line, bool) {
	l := Line{Format: Pairs}
	n, used, lead := 0, 0, 0
	for i := 0; i < len(s); {
		if s[i] == ' ' || s[i] == '\t' {
			i++
			continue
		}
		k := i
		for i < len(s) && (letter(s[i]) || digit(s[i]) || strings.IndexByte("_.-@", s[i]) >= 0) {
			i++
		}
		if i == k || i >= len(s) || s[i] != '=' || i-k > 60 {
			for i < len(s) && s[i] != ' ' {
				i++
			}
			continue
		}
		name := s[k:i]
		i++
		v := ""
		if i < len(s) && s[i] == '"' {
			e := i + 1
			for e < len(s) && s[e] != '"' {
				if s[e] == '\\' {
					e++
				}
				e++
			}
			e = min(e, len(s))
			v = strings.NewReplacer(`\"`, `"`, `\\`, `\`, `\n`, " ⏎ ", `\t`, " ").Replace(s[i+1 : e])
			i = min(e+1, len(s))
		} else {
			e := i
			for e < len(s) && s[e] != ' ' {
				e++
			}
			v, i = s[i:e], e
		}
		if n++; n == 1 && k <= 32 && digit(s[0]) {
			lead = k // the time before the first pair
		}
		used += i - k
		l.add(name, v, false)
	}
	if n < 2 || used*2 < len(strings.TrimSpace(s))-lead {
		return Line{}, false
	}
	if l.Message == "" {
		l.Message = s
	}
	return l, true
}

// DetectFrom is the number of lines that are enough to find a form.
const DetectFrom = 200

// Found is the result of looking for a form.
type Found struct {
	Format string `json:"format"`
	Fits   int    `json:"fits"`
	Of     int    `json:"of"`
}

// Detect finds the form that fits most of the lines. Lines that go on with the
// one before do not count.
func Detect(lines []string) Found {
	var j Joiner
	heads := []string{}
	for _, l := range lines {
		if len(heads) >= 500 {
			break
		}
		if l = logline.Clean(l); strings.TrimSpace(l) != "" && !j.Continues(l) {
			heads = append(heads, l)
		}
	}
	best := Found{Format: Plain, Fits: len(heads), Of: len(heads)}
	most := 0
	for _, f := range append([]string{JSON}, known...) {
		n := 0
		for _, h := range heads {
			if _, ok := as(f, h); ok {
				n++
			}
		}
		if n > most && n*2 > len(heads) {
			most, best = n, Found{Format: f, Fits: n, Of: len(heads)}
		}
	}
	return best
}

// Fits counts the lines that have the form of a reader, and returns a few that
// do not.
func (r *Reader) Fits(lines []string) (f Found, not []string) {
	var j Joiner
	f.Format, not = r.Format, []string{}
	for _, l := range lines {
		if l = logline.Clean(l); strings.TrimSpace(l) == "" || j.Continues(l) {
			continue
		}
		f.Of++
		if _, ok := r.Read(l); ok {
			f.Fits++
		} else if len(not) < 20 {
			not = append(not, short(l))
		}
	}
	return f, not
}

// Joiner puts the lines of one error message together: without it, a filter
// for errors shows only the first of forty lines.
type Joiner struct {
	python, panics bool
	n              int
}

// MostJoined is the largest number of lines in one entry.
const MostJoined = 200

var goesOn = []string{"Caused by:", "Suppressed:", "Traceback (most recent call last)", "During handling of the above exception", "The above exception was the direct cause", "... ", "Stack trace:", "stack backtrace:", "goroutine ", "created by ", "exit status ", "[signal "}

// Continues tells whether a line belongs to the entry before it.
func (j *Joiner) Continues(l string) bool {
	yes := j.next(l)
	if j.n++; !yes || j.n > MostJoined {
		j.n = 0
		return false
	}
	return true
}

func (j *Joiner) next(l string) bool {
	if l == "" {
		return j.panics || j.python
	}
	indent := l[0] == ' ' || l[0] == '\t'
	trace := strings.HasPrefix(l, "Traceback (most recent call last)")
	if j.python {
		if indent || trace {
			return true
		}
		j.python = strings.HasPrefix(l, "During handling") || strings.HasPrefix(l, "The above exception")
		return !dated(l) // ValueError: the last line of a trace
	}
	if j.panics {
		if dated(l) {
			j.panics = false
			return false
		}
		if strings.HasPrefix(l, "exit status") {
			j.panics = false
		}
		return true
	}
	switch {
	case trace:
		j.python = true
		return true
	case strings.HasPrefix(l, "panic: ") || strings.HasPrefix(l, "fatal error: "):
		j.panics = true
		return false
	case indent:
		return strings.TrimSpace(l) != ""
	case len(l) > 2 && l[0] == '#' && digit(l[1]): // #0 /srv/shop/index.php(12)
		return true
	}
	for _, p := range goesOn {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

// Starts is the same question for a line whose predecessors are unknown.
func Starts(l string) bool { var j Joiner; return l != "" && !j.next(l) }

func dated(l string) bool {
	_, ok := Time(l[:min(len(l), 60)], time.UTC, time.Now())
	return ok
}

// Trace tells whether a text has the places of an error trace in it.
func Trace(s string) bool {
	for l := range strings.Lines(s) {
		if _, ok := Place(l); ok {
			return true
		}
	}
	return false
}
