package col

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/trm"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

// Shared shells (COL-02). A share lives in memory and ends with Core, with the
// session of its owner, with their right, or at its time, whatever is first.
// Others never reach the shell themselves: Core attaches in the name of the
// owner and passes on what each of them may see and do. Every piece of input
// is checked here, whatever the browser of the other person shows.

const (
	watching = "watch"
	typing   = "type"

	mostWatching = 20
	mostShares   = 20 // of one person
	shareName    = "share"
)

type member struct {
	may    string
	name   string
	colour int
	typed  time.Time
	bytes  int64
	here   int                        // open views
	stop   map[int]context.CancelFunc // of its views
	joined bool
	wires  map[string]*wire
}

// wire counts the input of one window. What was not let through is counted as
// well: the window must not send it again later, when it is allowed.
type wire struct{ next, dropped uint64 }

type share struct {
	id, shell, title string
	owner, ownerName string
	session          string
	raised           bool
	from             uint64 // the first byte that others may see
	began, until     time.Time
	people           map[string]*member
	views            int // of the owner; without one nobody else types
	typed            time.Time
	n                int
	over             chan struct{}
	why              string
}

// SharePerson is somebody in a share.
type SharePerson struct {
	Person string `json:"person"`
	Name   string `json:"name"`
	May    string `json:"may"` // own, type, watch
	Here   bool   `json:"here"`
	Colour int    `json:"colour"`
	// Typing within the last seconds.
	Typing bool `json:"typing"`
}

// Share is what everybody in it sees. Nothing else about the shell is told.
type Share struct {
	ID     string        `json:"id"`
	Title  string        `json:"title"`
	Shell  string        `json:"shell,omitempty"` // for its owner only
	Mine   bool          `json:"mine"`
	May    string        `json:"may"`
	Raised bool          `json:"raised"`
	Until  string        `json:"until"`
	Owner  string        `json:"owner"`
	Held   bool          `json:"held"` // the owner is away, so nobody types
	People []SharePerson `json:"people"`
	Ended  string        `json:"ended,omitempty"` // owner, time, session, right, shell, removed
}

type Invite struct {
	Person string `json:"person"`
	May    string `json:"may"`
}

type ShareIn struct {
	Shell   string   `json:"shell"`
	Title   string   `json:"title,omitempty"`
	People  []Invite `json:"people"`
	Minutes int      `json:"minutes"`
	// Earlier: the others also see what the shell has written before.
	Earlier bool `json:"earlier,omitempty"`
}

// Object is what has to be typed.
func (in ShareIn) Object() core.Object {
	return core.Object{Kind: "shell", ID: in.Shell, Name: shareName}
}

type AllowIn struct {
	ID     string   `json:"id"`
	People []Invite `json:"people"`
}

func (in AllowIn) Object() core.Object {
	return core.Object{Kind: "share", ID: in.ID, Name: shareName}
}

type ShareOf struct {
	ID     string `json:"id"`
	Person string `json:"person,omitempty"`
}

type ShareAttachIn struct {
	ID      string  `json:"id"`
	Client  string  `json:"client"`
	From    *uint64 `json:"from,omitempty"`
	Cols    int     `json:"cols,omitempty"`
	Rows    int     `json:"rows,omitempty"`
	Visible bool    `json:"visible,omitempty"`
	Take    bool    `json:"take,omitempty"`
	Size    string  `json:"size,omitempty"`
}

func (m *Module) registerShares() {
	k := m.k
	look := func(name string) core.Action {
		return core.Action{Name: name, Feature: "COL-02", Permission: core.SignedIn, Risk: core.View}
	}
	core.Handle(k, core.Action{Name: "share.people", Feature: "COL-02", Risk: core.View, Fresh: core.No}, func(c *core.Ctx, _ struct{}) ([]Named, error) {
		l, err := dsk.People(c, k)
		out := []Named{}
		for _, p := range l {
			if p.ID != c.Person.ID && m.knows(c.Person, p) {
				out = append(out, Named{p.ID, p.Name})
			}
		}
		return out, err
	})
	core.Handle(k, core.Action{Name: "share.start", Feature: "COL-02"}, m.share)
	core.Handle(k, core.Action{Name: "share.allow", Feature: "COL-02"}, m.allow)
	core.Handle(k, core.Action{Name: "share.remove", Feature: "COL-02", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, in ShareOf) (Share, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		s, err := m.ownShare(c, in.ID)
		if err != nil {
			return Share{}, err
		}
		x := s.people[in.Person]
		if x == nil {
			return Share{}, fault.NotFound()
		}
		c.Note("person", x.name)
		for _, stop := range x.stop {
			stop()
		}
		delete(s.people, in.Person)
		m.shareNews()
		return s.view(c.Person.ID, m.now()), nil
	})
	core.Handle(k, core.Action{Name: "share.end", Feature: "COL-02", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, in ShareOf) (struct{}, error) {
		m.mu.Lock()
		s, err := m.ownShare(c, in.ID)
		m.mu.Unlock()
		if err != nil {
			return struct{}{}, err
		}
		m.endShare(s, "owner")
		return struct{}{}, nil
	})
	core.Handle(k, look("share.list"), func(c *core.Ctx, _ struct{}) ([]Share, error) { return m.sharesOf(c.Person.ID), nil })
	core.Stream(k, look("share.watch"), m.watchShare)
	core.Stream(k, look("share.attach"), m.joinShare)
	k.OnSessionEnd(func(session string) {
		for _, s := range m.sharesWhere(func(s *share) bool { return s.session == session }) {
			m.endShare(s, "session")
		}
	})
	k.On("access.emergency-started", func(context.Context, core.Event) {
		for _, s := range m.sharesWhere(func(*share) bool { return true }) {
			m.endShare(s, "session")
		}
	})
	k.Every(shareCheck, m.checkShares)
}

const shareCheck = 2 * time.Second

// ownShare needs m.mu.
func (m *Module) ownShare(c *core.Ctx, id string) (*share, error) {
	s := m.shares[id]
	if s == nil || s.owner != c.Person.ID {
		return nil, fault.NotFound()
	}
	return s, nil
}

func (m *Module) sharesWhere(fn func(*share) bool) (out []*share) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.shares {
		if fn(s) {
			out = append(out, s)
		}
	}
	return out
}

func (m *Module) sharesOf(person string) []Share {
	out := []Share{}
	now := m.now()
	for _, s := range m.sharesWhere(func(s *share) bool { return s.owner == person || s.people[person] != nil }) {
		m.mu.Lock()
		out = append(out, s.view(person, now))
		m.mu.Unlock()
	}
	slices.SortFunc(out, func(a, b Share) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// view needs m.mu.
func (s *share) view(person string, now time.Time) Share {
	out := Share{ID: s.id, Title: s.title, Mine: s.owner == person, May: "own", Raised: s.raised, Until: core.FormatTime(s.until), Owner: s.ownerName, Held: s.views == 0, People: []SharePerson{
		{s.owner, s.ownerName, "own", s.views > 0, 0, now.Sub(s.typed) < 3*time.Second}}, Ended: s.why}
	if out.Mine {
		out.Shell = s.shell
	} else if x := s.people[person]; x != nil {
		out.May = x.may
	} else {
		out.May, out.People, out.Ended = "", []SharePerson{}, "removed"
		return out
	}
	for id, x := range s.people {
		out.People = append(out.People, SharePerson{id, x.name, x.may, x.here > 0, x.colour, now.Sub(x.typed) < 3*time.Second})
	}
	slices.SortFunc(out.People[1:], func(a, b SharePerson) int { return a.Colour - b.Colour })
	return out
}

func (m *Module) shareNews() { // needs m.mu
	for ch := range m.shareEars {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// invited checks the people of a share. They have to be known to the owner;
// somebody unknown gets the same answer as nobody.
func (m *Module) invited(c *core.Ctx, l []Invite, raised bool) (map[string]*member, error) {
	if len(l) == 0 {
		return nil, fault.Invalid("people", "Choose who may join.")
	}
	if len(l) > mostWatching {
		return nil, fault.Invalid("people", "Up to 20 people can join.")
	}
	out := map[string]*member{}
	for _, i := range l {
		if i.May != watching && i.May != typing {
			return nil, fault.Invalid("people", "Choose watching or typing.")
		}
		p, err := m.k.IDs.Person(c, i.Person)
		if err != nil || p.State != "active" || p.ID == c.Person.ID || !m.knows(c.Person, p) {
			return nil, fault.Invalid("people", "There is nobody here with this name.")
		}
		if raised && i.May == typing {
			return nil, fault.Spec("COL-02-E1").WithStatus(409).With("only", watching)
		}
		out[p.ID] = &member{may: i.May, name: p.Name, stop: map[int]context.CancelFunc{}, wires: map[string]*wire{}}
	}
	return out, nil
}

func told(l map[string]*member) []string {
	out := []string{}
	for _, x := range l {
		out = append(out, x.name+" ("+x.may+")")
	}
	slices.Sort(out)
	return out
}

func (m *Module) share(c *core.Ctx, in ShareIn) (out Share, err error) {
	longest := m.k.Settings.Int(setLongest)
	if in.Minutes < 5 || in.Minutes > longest {
		return out, fault.Invalid("minutes", "This is not within the limits of this server.").With("most", longest)
	}
	title := clean(in.Title)
	if length(title) > 60 || strings.Contains(title, "\n") {
		return out, fault.Invalid("title", "Use up to 60 characters.")
	}
	if c.Session == nil {
		return out, fault.SignedOut()
	}
	info, err := core.Call[keep.Info](c, c.Worker(), "term.info", trm.IDIn{ID: in.Shell})
	if err != nil {
		return out, err
	}
	// Two people can have one Linux account; the shell of the other is not mine.
	if info.Person != "" && info.Person != c.Person.ID {
		return out, fault.NotFound()
	}
	if info.State != keep.Running {
		return out, fault.New(409, "COL-SHELL-OVER", "This shell has ended.", "Open a new one.")
	}
	if info.Remote != "" && !c.Can("terminal.ssh") {
		return out, fault.New(403, "TRM-10-RIGHTS", "You may no longer use shells on other machines.", "Ask an administrator.")
	}
	people, err := m.invited(c, in.People, info.Raised != nil)
	if err != nil {
		return out, err
	}
	s := &share{id: core.NewID(), shell: in.Shell, title: title, owner: c.Person.ID, ownerName: c.Person.Name, session: c.Session.ID, raised: info.Raised != nil, people: map[string]*member{}, over: make(chan struct{}), began: m.now(), until: m.now().Add(time.Duration(in.Minutes) * time.Minute)}
	if s.title == "" {
		s.title = "Terminal of " + c.Person.Name
	}
	if !in.Earlier {
		if s.from, err = m.position(c, in.Shell); err != nil {
			return out, err
		}
	}
	m.mu.Lock()
	n := 0
	for _, x := range m.shares {
		if x.shell == in.Shell {
			m.mu.Unlock()
			return out, fault.New(409, "COL-SHARED", "This shell is already shared.", "Add people to it, or end it first.")
		}
		if x.owner == s.owner {
			n++
		}
	}
	if n >= mostShares {
		m.mu.Unlock()
		return out, fault.New(409, "COL-SHARES", "You share 20 shells, and that is the limit.", "End one of them.")
	}
	s.add(people)
	m.shares[s.id] = s
	out = s.view(c.Person.ID, m.now())
	m.shareNews()
	m.mu.Unlock()
	c.Note("people", told(people))
	c.Note("until", out.Until)
	c.Note("raised", s.raised)
	m.call(c, s, people)
	return out, nil
}

// add needs m.mu, or a share that nobody else has yet.
func (s *share) add(l map[string]*member) {
	for _, id := range slices.Sorted(func(yield func(string) bool) {
		for id := range l {
			if !yield(id) {
				return
			}
		}
	}) {
		if old := s.people[id]; old != nil {
			old.may = l[id].may
			continue
		}
		s.n++
		l[id].colour = s.n
		s.people[id] = l[id]
	}
}

// call tells the people of a share about it.
func (m *Module) call(c *core.Ctx, s *share, l map[string]*member) {
	o := core.Object{Kind: "share", ID: s.id, Name: s.title}
	for id, x := range l {
		m.k.EmitTo(id, "share.started", o, core.Data{"kind": "terminal", "may": x.may, "by": c.Person.Name})
		verb := "watch"
		if x.may == typing {
			verb = "watch and type"
		}
		m.tell(c, id, dsk.Note{Cause: "share:" + s.id, Same: true, Kind: dsk.KindRequest, Severity: dsk.Info, Object: o, Title: c.Person.Name + " shares a terminal with you", Body: "You can " + verb + ". Open it from the people in the bar."})
	}
	m.k.EmitTo(s.owner, "share.started", o, core.Data{"kind": "terminal", "people": len(l)})
}

func (m *Module) allow(c *core.Ctx, in AllowIn) (out Share, err error) {
	m.mu.Lock()
	s, err := m.ownShare(c, in.ID)
	m.mu.Unlock()
	if err != nil {
		return out, err
	}
	l, err := m.invited(c, in.People, s.raised)
	if err != nil {
		return out, err
	}
	m.mu.Lock()
	n := len(s.people)
	for id := range l {
		if s.people[id] == nil {
			n++
		}
	}
	if n > mostWatching {
		m.mu.Unlock()
		return out, fault.Invalid("people", "Up to 20 people can join.")
	}
	s.add(l)
	out = s.view(c.Person.ID, m.now())
	m.shareNews()
	m.mu.Unlock()
	c.Note("people", told(l))
	m.call(c, s, l)
	return out, nil
}

// position is the end of the output at this moment.
func (m *Module) position(c *core.Ctx, shell string) (uint64, error) {
	ctx, cancel := context.WithTimeout(c, 10*time.Second)
	defer cancel()
	end := ^uint64(0) >> 1
	call, err := core.Open(c.With(ctx), c.Worker(), "term.attach", trm.AttachIn{ID: shell, Client: "share-" + core.NewID(), From: &end, Size: keep.FitKeep})
	if err != nil {
		return 0, err
	}
	defer call.Close()
	for {
		f, err := call.Recv()
		if err != nil {
			return 0, err
		}
		if g, ok := message(f); ok && g.Attached != nil {
			return g.Attached.Live, nil
		}
	}
}

func message(f rpc.Frame) (g keep.Message, ok bool) {
	b := f.Message
	if b == nil {
		if len(f.Data) < 2 || f.Data[0] != keep.KJSON {
			return g, false
		}
		b = f.Data[1:]
	}
	return g, json.Unmarshal(b, &g) == nil
}

// endShare ends it for everybody and writes it down.
func (m *Module) endShare(s *share, why string) {
	m.mu.Lock()
	if m.shares[s.id] != s {
		m.mu.Unlock()
		return
	}
	delete(m.shares, s.id)
	s.why = why
	close(s.over)
	people := []core.Data{}
	for _, x := range s.people {
		// How much somebody typed, never what.
		people = append(people, core.Data{"name": x.name, "may": x.may, "joined": x.joined, "typed": x.bytes})
		for _, stop := range x.stop {
			stop()
		}
	}
	m.shareNews()
	m.mu.Unlock()
	slices.SortFunc(people, func(a, b core.Data) int { return strings.Compare(a["name"].(string), b["name"].(string)) })
	ctx := context.Background()
	if err := m.k.Audit.System(ctx, "share.over", "COL-02", core.Object{Kind: "share", ID: s.id, Name: s.title}, core.Data{"owner": s.ownerName, "why": why, "began": core.FormatTime(s.began), "people": people}); err != nil {
		m.k.Log.Error("the end of a shared shell could not be recorded", "err", err)
	}
}

// checkShares ends what has no ground any more. Streams notice it at once;
// this is for shares that nobody has open.
func (m *Module) checkShares(ctx context.Context) {
	for _, s := range m.sharesWhere(func(*share) bool { return true }) {
		if why := m.ground(ctx, s); why != "" {
			m.endShare(s, why)
			continue
		}
		m.sift(ctx, s)
	}
}

// sift takes out people who have left, or with whom the owner has nothing in
// common any more, such as a guest whose visit is over.
func (m *Module) sift(ctx context.Context, s *share) {
	owner, err := m.k.IDs.Person(ctx, s.owner)
	if err != nil {
		return
	}
	m.mu.Lock()
	ids := []string{}
	for id := range s.people {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		p, err := m.k.IDs.Person(ctx, id)
		if err != nil && fault.From(err).Status != 404 || err == nil && p.State == "active" && len(p.Rights(time.Now())) > 0 && m.knows(owner, p) {
			continue
		}
		m.mu.Lock()
		if x := s.people[id]; x != nil {
			for _, stop := range x.stop {
				stop()
			}
			delete(s.people, id)
			m.shareNews()
		}
		m.mu.Unlock()
	}
}

func (m *Module) ground(ctx context.Context, s *share) string {
	if !m.now().Before(s.until) {
		return "time"
	}
	p, err := m.k.IDs.Person(ctx, s.owner)
	if err != nil {
		if fault.From(err).Status == 404 {
			return "right"
		}
		return ""
	}
	if p.State != "active" || !m.holds(p, "collab.terminal") || !m.holds(p, "terminal.use") {
		return "right"
	}
	return ""
}

func (m *Module) holds(p *core.Person, permission string) bool {
	return slices.ContainsFunc(p.Rights(time.Now()), func(g core.Grant) bool { return g.Holds(permission) })
}

// watchShare tells who is there and who types. The one of the owner is also
// the sign that they see what happens: without it, nobody else types.
func (m *Module) watchShare(c *core.Ctx, in ShareOf, out *rpc.Stream) error {
	m.mu.Lock()
	s := m.shares[in.ID]
	if s == nil || s.owner != c.Person.ID && s.people[c.Person.ID] == nil {
		m.mu.Unlock()
		return fault.NotFound()
	}
	mine := s.owner == c.Person.ID && c.Session != nil && c.Session.ID == s.session
	ch := make(chan struct{}, 1)
	m.shareEars[ch] = true
	if mine {
		s.views++
	}
	m.shareNews()
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.shareEars, ch)
		if mine {
			s.views--
		}
		m.shareNews()
		m.mu.Unlock()
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	last := ""
	for {
		m.mu.Lock()
		v := s.view(c.Person.ID, m.now())
		m.mu.Unlock()
		b, _ := json.Marshal(v)
		if string(b) != last {
			if err := out.Send(v); err != nil {
				return err
			}
			last = string(b)
		}
		if v.Ended != "" {
			return nil
		}
		select {
		case <-c.Done():
			return nil
		case <-ch:
		case <-tick.C:
			if why := m.ground(c, s); why != "" {
				m.endShare(s, why)
			}
		}
	}
}

// joinShare shows the shell to one of the others.
func (m *Module) joinShare(c *core.Ctx, in ShareAttachIn, out *rpc.Stream) error {
	if in.Client == "" || len(in.Client) > 64 {
		return fault.Invalid("client", "This window has no name.")
	}
	ctx, cancel := context.WithCancel(c)
	defer cancel()
	m.mu.Lock()
	s := m.shares[in.ID]
	var x *member
	if s != nil {
		x = s.people[c.Person.ID]
	}
	if x == nil {
		m.mu.Unlock()
		return fault.NotFound()
	}
	if x.here >= 5 {
		m.mu.Unlock()
		return fault.New(429, "COL-WINDOWS", "Too many windows are open.", "Close some of them.")
	}
	s.n++ // also names this view
	n := s.n
	x.stop[n] = cancel
	x.here++
	x.joined = true
	from := s.from
	line := x.wires[in.Client]
	if line == nil {
		if len(x.wires) >= 50 {
			clear(x.wires)
		}
		line = &wire{}
		x.wires[in.Client] = line
	}
	m.shareNews()
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(x.stop, n)
		x.here--
		m.shareNews()
		m.mu.Unlock()
	}()
	// The worker of the owner, with the rights that they have now.
	o, err := m.k.ForPerson(ctx, s.owner, "share.attach", "COL-02")
	if err != nil {
		return ended(s)
	}
	if in.From != nil && *in.From > from {
		from = *in.From
	}
	call, err := core.Open(o, o.Worker(), "term.attach", trm.AttachIn{ID: s.shell, Client: "share-" + c.Person.ID + "-" + in.Client, From: &from, Cols: in.Cols, Rows: in.Rows, Visible: in.Visible, Size: keep.FitKeep})
	if err != nil {
		return err
	}
	defer call.Close()
	go func() {
		defer cancel()
		for {
			f, err := out.Recv()
			if err != nil {
				return
			}
			if !m.passIn(call, out, s, x, line, f) {
				return
			}
		}
	}()
	for {
		f, err := call.Recv()
		if err != nil {
			if ctx.Err() != nil && c.Err() == nil {
				return ended(s)
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		skipped, err := m.passOut(out, f, s.from, line)
		if err == nil && skipped > 0 {
			err = call.Send(keep.Control{Ack: &skipped})
		}
		if err != nil {
			return err
		}
	}
}

func ended(*share) error {
	return fault.New(410, "COL-SHARE-OVER", "This terminal is no longer shared with you.", "Ask its owner to share it again.")
}

// passIn hands on what one of the others sends: what their screen has shown,
// and input if they may type now. Sizes are the owner's alone.
func (m *Module) passIn(call *rpc.Call, out *rpc.Stream, s *share, x *member, line *wire, f rpc.Frame) bool {
	b := []byte(f.Message)
	if f.Message == nil {
		if len(f.Data) == 0 {
			return true
		}
		switch f.Data[0] {
		case keep.KBytes:
			if len(f.Data) <= 9 || len(f.Data) > keep.MaxPiece+9 {
				return true
			}
			at, ok := m.types(s, x, line, binary.BigEndian.Uint64(f.Data[1:]), uint64(len(f.Data)-9))
			if !ok {
				b, _ := json.Marshal(keep.Message{InputAt: &at}) // it is not sent again
				_, err := out.Write(append([]byte{keep.KJSON}, b...))
				return err == nil
			}
			_, err := call.Write(append(binary.BigEndian.AppendUint64([]byte{keep.KBytes}, at), f.Data[9:]...))
			return err == nil
		case keep.KJSON:
			b = f.Data[1:]
		default:
			return true
		}
	}
	var in keep.Control
	if json.Unmarshal(b, &in) != nil {
		return true
	}
	return call.Send(keep.Control{Ack: in.Ack, Visible: in.Visible}) == nil
}

// types decides about one piece of input and marks who it was. If it may pass,
// at is its place for the keeper, otherwise the place after it for the window.
func (m *Module) types(s *share, x *member, line *wire, pos, n uint64) (at uint64, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now, end := m.now(), pos+n
	if pos < line.dropped || end < pos {
		return line.next, false
	}
	repeated := end <= line.next
	if m.shares[s.id] != s || s.raised || x.may != typing || s.views == 0 || !now.Before(s.until) {
		if !repeated {
			line.dropped += end - max(pos, line.next)
			line.next = end
		}
		return line.next, false
	}
	line.next = max(line.next, end)
	if !repeated {
		fresh := now.Sub(x.typed) > time.Second
		x.typed = now
		x.bytes += int64(n)
		if fresh {
			m.shareNews()
		}
	}
	return pos - line.dropped, true
}

// passOut hands on the output and, of the messages, what others need. Where
// the shell lies and under which numbers it runs is not told. A browser that
// asks for a place that does not exist gets everything from the keeper, so what
// was written before the share is cut off here; skipped is then the position
// up to which it counts as read.
func (m *Module) passOut(out *rpc.Stream, f rpc.Frame, from uint64, line *wire) (skipped uint64, err error) {
	if f.Message == nil && len(f.Data) > 0 && f.Data[0] != keep.KJSON {
		if f.Data[0] == keep.KBytes {
			if len(f.Data) < 9 {
				return 0, nil
			}
			at, body := binary.BigEndian.Uint64(f.Data[1:]), f.Data[9:]
			if end := at + uint64(len(body)); end <= from {
				return end, nil
			}
			if at < from {
				f.Data = append(binary.BigEndian.AppendUint64([]byte{keep.KBytes}, from), body[from-at:]...)
			}
		}
		_, err = out.Write(f.Data)
		return 0, err
	}
	g, ok := message(f)
	if !ok {
		return 0, nil
	}
	m.mu.Lock()
	dropped := line.dropped
	m.mu.Unlock()
	if g.InputAt != nil {
		*g.InputAt += dropped
	}
	if g.Attached != nil {
		g.Attached.InputAt += dropped
		g.Attached.From = max(g.Attached.From, from)
		g.Attached.Info = bare(g.Attached.Info)
	}
	if g.Info != nil {
		i := bare(*g.Info)
		g.Info = &i
	}
	if f.Message != nil {
		return 0, out.Send(g)
	}
	b, err := json.Marshal(g)
	if err != nil {
		return 0, err
	}
	_, err = out.Write(append([]byte{keep.KJSON}, b...))
	return 0, err
}

func bare(i keep.Info) keep.Info {
	return keep.Info{V: i.V, ID: i.ID, Cols: i.Cols, Rows: i.Rows, StartedAt: i.StartedAt, ActiveAt: i.ActiveAt, State: i.State, EndedAt: i.EndedAt, ExitCode: i.ExitCode, Signal: i.Signal, Viewers: i.Viewers}
}
