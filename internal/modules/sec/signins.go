package sec

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// All sign-ins (SEC-07): NOVA, SSH, the console and raised rights. The helper
// reads the records of the system; Core keeps the visits, folds what repeats
// and marks what is new for an account.

const (
	visitsEvery = 2 * time.Minute
	gapsEvery   = 3 * time.Hour
	beatLength  = 10 * time.Minute
	foldWithin  = 70 * time.Minute // a machine that comes every hour is one line
	lookBack    = 91 * 24 * time.Hour
	mostVisits  = 500
	usualVisits = 20 // before that, no hour is called unusual

	stateVisits    = "visits-since"
	stateVisitMark = "visits"
	stateRecords   = "records-since"

	viaNova = "nova"
)

// Marks of a visit.
const (
	markPlace = "new-place"
	markKey   = "new-key"
	markFirst = "first-use"
	markRaise = "first-raise"
	markHour  = "unusual-hour"
)

// Visit is one sign-in, or several equal ones shortly after each other.
type Visit struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // nova, ssh, console or raise
	Account string `json:"account"`
	Person  string `json:"person"`
	Name    string `json:"name"` // of the person, if NOVA knows them
	// Key: the name comes from the owner of the key and not from the account.
	Key    bool   `json:"key"`
	From   string `json:"from"`
	Method string `json:"method"`
	// As: whose rights were taken. Program: with what.
	As      string `json:"as"`
	Program string `json:"program"`
	Device  string `json:"device"`
	At      string `json:"at"`
	Last    string `json:"last"`
	Ended   string `json:"ended"`
	Count   int    `json:"count"`
	Failed  bool   `json:"failed"`
	// Full: the account has full control of the server.
	Full  bool     `json:"full"`
	Marks []string `json:"marks"`
	// Answer of the person: asked, mine, other or empty.
	Answer string `json:"answer"`
	// Mine: the person who looks is the one concerned.
	Mine bool `json:"mine"`
}

// Failures of one day, as numbers.
type Failures struct {
	Day     string `json:"day"`
	Service string `json:"service"`
	Count   int    `json:"count"`
	Origins int    `json:"origins"`
}

type Gap struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Start: the beginning of the records has jumped forward.
	Start bool `json:"start"`
}

type Visits struct {
	Visits   []Visit    `json:"visits"`
	More     bool       `json:"more"`
	Failures []Failures `json:"failures"`
	Gaps     []Gap      `json:"gaps"`
	// Problem is SEC-07-E1.
	Problem *fault.Fault `json:"problem,omitempty"`
	Since   string       `json:"since"`
	// Trouble: why the records of the system could not be read.
	Trouble string `json:"trouble"`
}

type visitsIn struct {
	Show   string `json:"show"`   // successful, failed or all
	Period string `json:"period"` // day, week, month, quarter or year
	Person string `json:"person"`
}

var periods = map[string]int{"day": 1, "week": 7, "month": 30, "quarter": 91, "year": 365}

type signins interface {
	SignIns(ctx context.Context, since time.Time, limit int) ([]iam.SignIn, error)
}

// place is what counts as one place: the network of a provider gives one
// customer changing addresses out of it.
func place(a netip.Addr) string {
	a = a.Unmap().WithZone("")
	if !a.IsValid() || a.IsLoopback() || fw.IsPrivate(a) {
		return ""
	}
	n := 24
	if a.Is6() {
		n = 48
	}
	p, err := a.Prefix(n)
	if err != nil {
		return ""
	}
	return p.String()
}

// readVisits fetches what is new.
func (m *Module) readVisits(ctx context.Context) {
	m.visiting.Lock()
	defer m.visiting.Unlock()
	c, cancel := m.system(ctx, "security.signins.read", "SEC-07")
	defer cancel()
	now := m.now()
	in := secapi.SigninsIn{After: m.state(c, stateVisitMark)}
	first, again := in.After == "", false
	if first {
		in.Since = now.Add(-lookBack)
	}
	a, err := core.Call[secapi.Signins](c, c.Helper(), secapi.OpSignins, in)
	if err != nil && !first && fault.From(err).Status < 500 {
		// The records do not know the mark any more.
		again, in = true, secapi.SigninsIn{Since: now.Add(-lookBack)}
		a, err = core.Call[secapi.Signins](c, c.Helper(), secapi.OpSignins, in)
	}
	m.mu.Lock()
	m.visitTrouble = ""
	if err != nil {
		m.visitTrouble = fault.From(err).Message
	}
	m.mu.Unlock()
	if err != nil {
		m.k.Log.Debug("the sign-ins were not read", "err", err)
		return
	}
	m.mu.Lock()
	refused := m.refused
	m.refused = map[string]int{}
	m.mu.Unlock()
	known := m.state(c, stateVisits) != ""
	var told []Visit
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if !known {
			if _, err := tx.ExecContext(c, `INSERT INTO sec_state VALUES (?,?) ON CONFLICT DO NOTHING`, stateVisits, core.FormatTime(now)); err != nil {
				return err
			}
		}
		for _, s := range a.Signins {
			v, err := m.noteVisit(c, tx, s, known)
			if err != nil {
				return err
			}
			if v != nil && len(v.Marks) > 0 {
				told = append(told, *v)
			}
		}
		for _, e := range a.Ended {
			if _, err := tx.ExecContext(c, `UPDATE sec_visit SET ended = ? WHERE ref = ? AND kind <> 'nova' AND ended = '' AND last <= ?`, core.FormatTime(e.At), e.Ref, core.FormatTime(e.At)); err != nil {
				return err
			}
		}
		for _, t := range a.Tried {
			if again { // these days were counted before, at least in part
				if _, err := tx.ExecContext(c, `INSERT INTO sec_tried VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET count = max(count, excluded.count)`, t.Day, serviceSSH, t.From.String(), t.Count); err != nil {
					return err
				}
			} else if err := failures(c, tx, t.Day, serviceSSH, t.From.String(), t.Count); err != nil {
				return err
			}
		}
		for from, n := range refused {
			if err := failures(c, tx, now.UTC().Format(time.DateOnly), serviceNova, from, n); err != nil {
				return err
			}
		}
		b := core.FormatTime(now.UTC().Truncate(beatLength))
		if _, err := tx.ExecContext(c, `INSERT INTO sec_beat VALUES (?) ON CONFLICT DO NOTHING`, b); err != nil {
			return err
		}
		_, err := tx.ExecContext(c, `INSERT INTO sec_state VALUES (?,?) ON CONFLICT DO UPDATE SET value = excluded.value`, stateVisitMark, a.Mark)
		return err
	})
	if err != nil {
		m.k.Log.Warn("the sign-ins were not kept", "err", err)
		return
	}
	if err := m.novaVisits(c, now); err != nil {
		m.k.Log.Warn("the sign-ins of NOVA were not kept", "err", err)
	}
	for _, v := range told {
		m.unusual(ctx, v)
	}
}

func failures(ctx context.Context, tx *sql.Tx, day, service, origin string, n int) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO sec_tried VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET count = count + excluded.count`, day, service, origin, n)
	return err
}

// noteVisit keeps one sign-in. It answers with a new visit, or nil if it
// belongs to one before.
func (m *Module) noteVisit(ctx context.Context, tx *sql.Tx, s secapi.Signin, judge bool) (*Visit, error) {
	from, net := "", ""
	if s.From.IsValid() {
		from, net = s.From.String(), place(s.From)
	}
	at := core.FormatTime(s.At)
	var id, last, ref string
	err := tx.QueryRowContext(ctx, `SELECT id, last, ref FROM sec_visit WHERE kind = ? AND account = ? AND origin = ? AND method = ? AND fingerprint = ? AND as_account = ? AND failed = ? ORDER BY last DESC LIMIT 1`,
		s.Kind, s.Account, from, s.Method, s.Fingerprint, s.As, s.Failed).Scan(&id, &last, &ref)
	if err != nil && !none(err) {
		return nil, err
	}
	if err == nil {
		t := core.ParseTime(last)
		if !s.At.After(t) && (ref == s.Ref || s.At.Before(t)) {
			return nil, nil // read before
		}
		if s.At.Sub(t) < foldWithin && s.At.UTC().Format(time.DateOnly) == t.UTC().Format(time.DateOnly) {
			_, err := tx.ExecContext(ctx, `UPDATE sec_visit SET last = ?, ended = '', count = count + 1, ref = ? WHERE id = ?`, at, s.Ref, id)
			return nil, err
		}
	}
	marks := []string{}
	if judge && !s.Failed && s.Account != "" {
		if marks, err = m.marks(ctx, tx, s, net); err != nil {
			return nil, err
		}
	}
	v := Visit{ID: core.NewID(), Kind: s.Kind, Account: s.Account, From: from, Method: s.Method, As: s.As, Program: s.Program, At: at, Last: at, Count: 1, Failed: s.Failed, Marks: marks}
	v.Person = m.concerned(ctx, s.Account, s.Fingerprint)
	b, _ := json.Marshal(marks)
	_, err = tx.ExecContext(ctx, `INSERT INTO sec_visit (id,kind,ref,account,person,origin,net,method,fingerprint,as_account,program,device,at,last,ended,count,failed,marks,answer) VALUES (?,?,?,?,?,?,?,?,?,?,?,'',?,?,'',1,?,?,'')`,
		v.ID, v.Kind, s.Ref, v.Account, v.Person, from, net, v.Method, s.Fingerprint, v.As, v.Program, at, at, v.Failed, string(b))
	return &v, err
}

// concerned is the person behind a sign-in: the owner of the key, or the only
// person who uses the account.
func (m *Module) concerned(ctx context.Context, account, fingerprint string) string {
	if fingerprint != "" {
		if p, _ := m.ownerOf(ctx, fingerprint); p != "" {
			return p
		}
	}
	id := ""
	for _, p := range m.somebodies(ctx) {
		if p.Account == account && account != "" {
			if id != "" {
				return ""
			}
			id = p.ID
		}
	}
	return id
}

// marks says what is new for this account, not what is rare in general.
func (m *Module) marks(ctx context.Context, tx *sql.Tx, s secapi.Signin, net string) ([]string, error) {
	out := []string{}
	has := func(where string, args ...any) (yes bool, err error) {
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sec_visit WHERE failed = 0 AND account = ? AND `+where+`)`, append([]any{s.Account}, args...)...).Scan(&yes)
		return yes, err
	}
	if s.Kind == secapi.ViaRaise {
		before, err := has(`kind = 'raise' AND as_account = ?`, s.As)
		if err == nil && !before && (s.As == "root" || s.As == "") {
			out = append(out, markRaise)
		}
		return out, err
	}
	before, err := has(`kind IN ('ssh','console')`)
	if err != nil {
		return out, err
	}
	if !before {
		return append(out, markFirst), nil
	}
	if net != "" {
		same, err := has(`net = ?`, net)
		if err != nil {
			return out, err
		}
		if !same {
			out = append(out, markPlace)
		}
	}
	if s.Fingerprint != "" {
		same, err := has(`fingerprint = ?`, s.Fingerprint)
		if err != nil {
			return out, err
		}
		if !same {
			out = append(out, markKey)
		}
	}
	odd, err := oddHour(ctx, tx, s)
	if odd {
		out = append(out, markHour)
	}
	return out, err
}

// oddHour: none of at least twenty visits was within an hour of this time of
// the day.
func oddHour(ctx context.Context, tx *sql.Tx, s secapi.Signin) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT at, last FROM sec_visit WHERE failed = 0 AND account = ? AND kind IN ('ssh','console') ORDER BY at DESC LIMIT 1000`, s.Account)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	n, h := 0, s.At.Local().Hour()
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return false, err
		}
		n++
		from, to := core.ParseTime(a).Local().Hour(), core.ParseTime(b).Local().Hour()
		for x := from - 1; x <= to+1; x++ {
			if (x+24)%24 == h {
				return false, rows.Err()
			}
		}
	}
	return n >= usualVisits, rows.Err()
}

// novaVisits takes over the sessions of NOVA. A new device is announced there
// already (IAM-15), so here it is only marked.
func (m *Module) novaVisits(ctx context.Context, now time.Time) error {
	p, ok := core.Use[signins](m.k, "iam")
	if !ok {
		return nil
	}
	l, err := p.SignIns(ctx, now.Add(-lookBack), 5000)
	if err != nil {
		return err
	}
	slices.Reverse(l) // the oldest first
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		for _, s := range l {
			r, err := tx.ExecContext(ctx, `UPDATE sec_visit SET ended = ? WHERE kind = 'nova' AND ref = ?`, s.Ended, s.Ref)
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n > 0 {
				continue
			}
			net := ""
			if a, err := netip.ParseAddr(s.From); err == nil && !s.Tunnel {
				net = place(a)
			}
			marks := []string{}
			if net != "" {
				var other, same bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sec_visit WHERE kind = 'nova' AND person = ?), EXISTS(SELECT 1 FROM sec_visit WHERE person = ? AND net = ?)`, s.Person, s.Person, net).Scan(&other, &same); err != nil {
					return err
				}
				if other && !same {
					marks = append(marks, markPlace)
				}
			}
			from := s.From
			if s.Tunnel {
				from = ""
			}
			b, _ := json.Marshal(marks)
			if _, err := tx.ExecContext(ctx, `INSERT INTO sec_visit (id,kind,ref,account,person,origin,net,method,fingerprint,as_account,program,device,at,last,ended,count,failed,marks,answer) VALUES (?,'nova',?,'',?,?,?,?,'','','',?,?,?,?,1,0,?,'')`,
				core.NewID(), s.Ref, s.Person, from, net, s.Method, s.Device, s.At, s.At, s.Ended, string(b)); err != nil {
				return err
			}
		}
		return nil
	})
}

func visitObject(v Visit) core.Object {
	return core.Object{Kind: "account", ID: v.Account, Name: v.Account}
}

// unusual announces a marked visit and asks the person concerned.
func (m *Module) unusual(ctx context.Context, v Visit) {
	reasons := slices.DeleteFunc(slices.Clone(v.Marks), func(s string) bool { return s == markHour })
	if len(reasons) == 0 {
		return // an hour alone wakes nobody
	}
	m.k.Emit("login.unusual", visitObject(v), core.Data{"account": v.Account, "origin": v.From, "reason": reasons, "kind": v.Kind, "at": v.At})
	if err := m.askPerson(ctx, v); err != nil {
		m.k.Log.Warn("a person was not asked about a sign-in", "err", err)
	}
}

func visitCause(id string) string { return "sec.visit:" + id }

func (m *Module) askPerson(ctx context.Context, v Visit) error {
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok || v.Person == "" {
		return nil
	}
	way := map[string]string{secapi.ViaSSH: "over SSH", secapi.ViaConsole: "at the console", secapi.ViaRaise: "with administrator rights", viaNova: "in NOVA"}[v.Kind]
	body := "Account " + v.Account + " " + way + ", " + core.ParseTime(v.At).Local().Format("2 January, 15:04") + " (time of the server)"
	if v.From != "" {
		body += ", from " + v.From
	}
	type answer = answerIn
	if err := d.Tell(ctx, v.Person, dsk.Note{Cause: visitCause(v.ID), Need: core.SignedIn, Severity: dsk.Warning, Kind: dsk.KindNews, Module: "SEC", Title: "Was that you?", Body: body + ".", Object: visitObject(v),
		Actions: []dsk.NoteAction{{Label: "This was me", Action: "security.signins.mine", Input: answer{v.ID}}, {Label: "This was not me", Action: "security.signins.other", Input: answer{v.ID}}}}); err != nil {
		return err
	}
	_, err := m.k.Records.Exec(ctx, `UPDATE sec_visit SET answer = 'asked' WHERE id = ? AND answer = ''`, v.ID)
	return err
}

type answerIn struct {
	ID string `json:"id"`
}

func (m *Module) answer(what string) func(c *core.Ctx, in answerIn) (empty, error) {
	return func(c *core.Ctx, in answerIn) (empty, error) {
		v, err := m.visit(c, in.ID)
		if err != nil || c.Person == nil || v.Person != c.Person.ID {
			return empty{}, fault.NotFound()
		}
		if _, err := m.k.Records.Exec(c, `UPDATE sec_visit SET answer = ? WHERE id = ?`, what, v.ID); err != nil {
			return empty{}, err
		}
		c.Note("account", v.Account)
		c.Note("from", v.From)
		c.Note("at", v.At)
		if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok {
			if err := d.Settle(c, visitCause(v.ID), c.Person.Name); err != nil {
				m.k.Log.Debug("the question stays in the list", "err", err)
			}
			if what == "other" {
				body := "Account " + v.Account
				if v.From != "" {
					body += " from " + v.From
				}
				if err := d.TellAll(c, dsk.Note{Cause: "sec.stranger:" + v.ID, Need: "security.read", Severity: "critical", Kind: dsk.KindNews, Module: "SEC", Title: c.Person.Name + " did not sign in there", Object: visitObject(v),
					Body: body + ", " + core.ParseTime(v.At).Local().Format("2 January, 15:04") + ". Lock the account and refuse its keys in the Security Center, then look at what was done."}); err != nil {
					m.k.Log.Warn("nobody was told about a strange sign-in", "err", err)
				}
			}
		}
		return empty{}, nil
	}
}

const visitColumns = `SELECT id, kind, account, person, fingerprint, origin, method, as_account, program, device, at, last, ended, count, failed, marks, answer FROM sec_visit `

func scanVisit(row interface{ Scan(...any) error }) (v Visit, fingerprint string, err error) {
	var marks string
	if err = row.Scan(&v.ID, &v.Kind, &v.Account, &v.Person, &fingerprint, &v.From, &v.Method, &v.As, &v.Program, &v.Device, &v.At, &v.Last, &v.Ended, &v.Count, &v.Failed, &marks, &v.Answer); err != nil {
		return v, "", err
	}
	v.Marks = []string{}
	return v, fingerprint, json.Unmarshal([]byte(marks), &v.Marks)
}

func (m *Module) visit(ctx context.Context, id string) (Visit, error) {
	v, _, err := scanVisit(m.k.DB().QueryRowContext(ctx, visitColumns+`WHERE id = ?`, id))
	return v, err
}

func (m *Module) visits(c *core.Ctx, in visitsIn) (out Visits, err error) {
	if in.Show == "" {
		in.Show = "successful"
	}
	if in.Period == "" {
		in.Period = "week"
	}
	days, ok := periods[in.Period]
	if !ok {
		return out, fault.Invalid("period", "Choose a time from a day to a year.")
	}
	where, args := `WHERE last >= ?`, []any{core.FormatTime(m.now().AddDate(0, 0, -days))}
	switch in.Show {
	case "successful":
		where += ` AND failed = 0`
	case "failed":
		where += ` AND failed = 1`
	case "all":
	default:
		return out, fault.Invalid("show", "Choose successful, failed or all.")
	}
	if in.Person != "" {
		where += ` AND person = ?`
		args = append(args, in.Person)
	}
	out = Visits{Visits: []Visit{}, Failures: []Failures{}, Gaps: []Gap{}, Since: m.state(c, stateVisits)}
	m.mu.Lock()
	out.Trouble = m.visitTrouble
	m.mu.Unlock()
	rows, err := m.k.DB().QueryContext(c, visitColumns+where+` ORDER BY last DESC LIMIT `+itoa(mostVisits+1), args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	names := map[string]string{}
	for _, p := range m.somebodies(c) {
		names[p.ID] = p.Name
	}
	var strong []string
	_ = json.Unmarshal([]byte(m.state(c, stateFull)), &strong)
	others := map[string]bool{}
	for rows.Next() {
		v, f, err := scanVisit(rows)
		if err != nil {
			return out, err
		}
		v.Name, v.Key = names[v.Person], f != "" && v.Person != ""
		v.Full = slices.Contains(strong, v.Account)
		v.Mine = c.Person != nil && v.Person == c.Person.ID
		if !v.Mine {
			others[v.Name+v.Account] = true
		}
		out.Visits = append(out.Visits, v)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if out.More = len(out.Visits) > mostVisits; out.More {
		out.Visits = out.Visits[:mostVisits]
	}
	if in.Person == "" {
		if err := m.counts(c, &out, days); err != nil {
			return out, err
		}
	}
	if len(others) > 0 {
		// Looking at other people's sign-ins leaves an entry.
		if err := c.Record("done", core.Data{"show": in.Show, "period": in.Period, "accounts": len(others), "person": in.Person}); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (m *Module) counts(c *core.Ctx, out *Visits, days int) error {
	rows, err := m.k.DB().QueryContext(c, `SELECT day, service, sum(count), count(*) FROM sec_tried WHERE day >= ? GROUP BY day, service ORDER BY day DESC, service LIMIT 1000`, m.now().UTC().AddDate(0, 0, -days).Format(time.DateOnly))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var f Failures
		if err := rows.Scan(&f.Day, &f.Service, &f.Count, &f.Origins); err != nil {
			return err
		}
		out.Failures = append(out.Failures, f)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if out.Gaps, err = m.gaps(c); err != nil {
		return err
	}
	if len(out.Gaps) > 0 {
		f := fault.Spec("SEC-07-E1")
		g := out.Gaps[0]
		f.Message = gapText(g)
		out.Problem = f
	}
	return nil
}

func gapText(g Gap) string {
	from, to := core.ParseTime(g.From).Local(), core.ParseTime(g.To).Local()
	if g.Start {
		return "The records before " + to.Format("2 January, 15:04") + " have disappeared."
	}
	return fmt.Sprintf("There are no records between %s and %s.", from.Format("15:04"), to.Format("15:04"))
}

func (m *Module) gaps(ctx context.Context) ([]Gap, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT start, stop, beginning FROM sec_gap WHERE stop > ? ORDER BY stop DESC LIMIT 50`, core.FormatTime(m.now().AddDate(0, 0, -30)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Gap{}
	for rows.Next() {
		var g Gap
		if err := rows.Scan(&g.From, &g.To, &g.Start); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// lookForGaps asks whether there are still records for the times in which the
// helper has certainly written one.
func (m *Module) lookForGaps(ctx context.Context) {
	c, cancel := m.system(ctx, "security.signins.gaps", "SEC-07")
	defer cancel()
	now := m.now()
	rows, err := m.k.DB().QueryContext(c, `SELECT at FROM sec_beat WHERE at > ? AND at < ? ORDER BY at`, core.FormatTime(now.Add(-24*time.Hour)), core.FormatTime(now.Add(-2*beatLength)))
	if err != nil {
		return
	}
	in := secapi.GapsIn{Spans: []secapi.Span{}}
	for rows.Next() {
		var s string
		if rows.Scan(&s) == nil {
			in.Spans = append(in.Spans, secapi.Span{From: core.ParseTime(s), To: core.ParseTime(s).Add(beatLength)})
		}
	}
	rows.Close()
	g, err := core.Call[secapi.Gaps](c, c.Helper(), secapi.OpGaps, in)
	if err != nil {
		m.k.Log.Debug("gaps were not looked for", "err", err)
		return
	}
	// Spans directly after each other are one gap.
	var l []secapi.Span
	for _, s := range g.Empty {
		if i := len(l) - 1; i >= 0 && !s.From.After(l[i].To) {
			l[i].To = s.To
		} else {
			l = append(l, s)
		}
	}
	keep := func(s secapi.Span, start bool) {
		if _, err := m.k.Records.Exec(c, `INSERT INTO sec_gap VALUES (?,?,?) ON CONFLICT DO UPDATE SET stop = max(stop, excluded.stop)`, core.FormatTime(s.From), core.FormatTime(s.To), start); err != nil {
			m.k.Log.Warn("a gap in the records was not kept", "err", err)
		}
	}
	for _, s := range l {
		keep(s, false)
	}
	if !g.Lasting || g.Since.IsZero() {
		return
	}
	// Old records go little by little. If most of them are gone at once,
	// somebody has removed them.
	if was := core.ParseTime(m.state(c, stateRecords)); !was.IsZero() && g.Since.Sub(was) > 24*time.Hour && now.Sub(g.Since)*4 < now.Sub(was) {
		keep(secapi.Span{From: was, To: g.Since}, true)
	}
	if err := m.setState(c, stateRecords, core.FormatTime(g.Since)); err != nil {
		m.k.Log.Debug("the beginning of the records was not noted", "err", err)
	}
}

func (m *Module) checkSignins(c *core.Ctx) ([]Finding, error) {
	m.mu.Lock()
	trouble := m.visitTrouble
	m.mu.Unlock()
	if m.state(c, stateVisits) == "" || trouble != "" {
		return nil, fault.New(503, "SEC-NO-SIGNINS", "The sign-ins were not read yet.", "Try again in some minutes.").WithDetail(trouble)
	}
	g, err := m.gaps(c)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, x := range g {
		out = append(out, Finding{Check: "records-gap", Severity: High, Object: core.Object{Kind: "sign-in", ID: "gap:" + x.From, Name: "records"}, Section: "signins", Data: core.Data{"from": x.From, "to": x.To, "start": x.Start}})
	}
	rows, err := m.k.DB().QueryContext(c, visitColumns+`WHERE answer = 'other' AND last > ? ORDER BY last DESC LIMIT 20`, core.FormatTime(m.now().AddDate(0, 0, -90)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v, _, err := scanVisit(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, Finding{Check: "sign-in-denied", Severity: Critical, Object: core.Object{Kind: "sign-in", ID: v.ID, Name: v.Account}, Section: "signins", Data: core.Data{"account": v.Account, "from": v.From, "at": v.At}})
	}
	return out, rows.Err()
}

func (m *Module) registerSignins() {
	core.Handle(m.k, core.Action{Name: "security.signins.list", Feature: "SEC-07"}, m.visits)
	core.Handle(m.k, core.Action{Name: "security.signins.ask", Feature: "SEC-07", Risk: core.Change}, func(c *core.Ctx, in answerIn) (empty, error) {
		v, err := m.visit(c, in.ID)
		if err != nil {
			return empty{}, fault.NotFound()
		}
		if v.Person == "" {
			return empty{}, fault.New(409, "SEC-NOBODY-TO-ASK", "It is not known who uses this account.", "Link the account or the key with a person first.")
		}
		c.Note("account", v.Account)
		c.Note("person", v.Person)
		return empty{}, m.askPerson(c, v)
	})
	// The person concerned answers, whatever their role is.
	for name, what := range map[string]string{"security.signins.mine": "mine", "security.signins.other": "other"} {
		core.Handle(m.k, core.Action{Name: name, Feature: "SEC-07", Permission: core.SignedIn, Risk: core.Change, Programs: core.No}, m.answer(what))
	}
	m.AddCheck(Check{Name: "signins", Feature: "SEC-07", Run: m.checkSignins})
}
