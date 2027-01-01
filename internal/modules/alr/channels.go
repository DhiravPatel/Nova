package alr

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/big"
	"net/mail"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
)

// Kinds of channels. The desktop is always there and is no channel here.
var channelKinds = []string{"email", "slack", "discord", "teams", "telegram", "ntfy", "pagerduty", "webhook"}

// Config is the part of a channel that may be shown.
type Config struct {
	Host       string   `json:"host,omitempty"`
	Port       int      `json:"port,omitempty"`
	Security   string   `json:"security,omitempty"`
	User       string   `json:"user,omitempty"`
	From       string   `json:"from,omitempty"`
	To         []string `json:"to,omitempty"`
	OwnNetwork bool     `json:"ownNetwork,omitempty"`
	Server     string   `json:"server,omitempty"` // ntfy
	Target     string   `json:"target,omitempty"` // topic or chat
}

// Secret is sealed and never leaves Core again, except to the sender.
type Secret struct {
	URL      string `json:"url,omitempty"`
	Key      string `json:"key,omitempty"`
	Password string `json:"password,omitempty"`
}

// Channel is a way to a person.
type Channel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Severity string `json:"severity"` // from this one on
	Config   Config `json:"config"`
	// Hint shows where a secret address leads, never the address.
	Hint     string       `json:"hint,omitempty"`
	HasKey   bool         `json:"hasKey"`
	State    string       `json:"state"` // new, asked, works, fails
	Owner    string       `json:"owner"`
	ProvenAt string       `json:"provenAt,omitempty"`
	TestedAt string       `json:"testedAt,omitempty"`
	GoodAt   string       `json:"goodAt,omitempty"`
	BadAt    string       `json:"badAt,omitempty"`
	Reason   string       `json:"reason,omitempty"`
	Notice   *fault.Fault `json:"notice,omitempty"`

	code    string
	sealed  []byte
	person  string
	removed string
}

func (c *Channel) object() core.Object {
	return core.Object{Kind: "channel", ID: c.ID, Name: c.Name}
}

const channelColumns = `id,name,kind,severity,config,secret,person,proven_at,code,tested_at,good_at,bad_at,reason,removed_at`

func (m *Module) channels(ctx context.Context, where string, args ...any) ([]*Channel, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT `+channelColumns+` FROM alr_channel `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Channel{}
	for rows.Next() {
		c := &Channel{}
		var conf string
		if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.Severity, &conf, &c.sealed, &c.person, &c.ProvenAt, &c.code, &c.TestedAt, &c.GoodAt, &c.BadAt, &c.Reason, &c.removed); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(conf), &c.Config); err != nil {
			return nil, err
		}
		switch {
		case c.BadAt != "":
			c.State = "fails"
		case c.ProvenAt != "":
			c.State = "works"
		case c.code != "" && c.GoodAt != "":
			c.State, c.Notice = "asked", fault.Spec("ALR-03-E2")
		default:
			c.State = "new"
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (m *Module) channel(ctx context.Context, id string) (*Channel, error) {
	l, err := m.channels(ctx, `WHERE id=? AND removed_at=''`, id)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fault.NotFound()
	}
	return l[0], nil
}

func (m *Module) secret(c *Channel) (s Secret, err error) {
	if len(c.sealed) == 0 {
		return s, nil
	}
	b, err := m.box.Open(c.sealed, "alr_channel", c.ID)
	if err != nil {
		return s, fault.New(500, "ALR-SEALED", "The access data of this channel cannot be opened any more.", "Enter them again.")
	}
	return s, json.Unmarshal(b, &s)
}

type channelIn struct {
	ID       string  `json:"id"` // empty for a new one
	Name     string  `json:"name"`
	Kind     string  `json:"kind"`
	Severity string  `json:"severity"`
	Config   Config  `json:"config"`
	Secret   *Secret `json:"secret"` // left out: keep the present one
}

func (i channelIn) Object() core.Object { return core.Object{Kind: "channel", ID: i.ID, Name: i.Name} }

var (
	topic = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	chat  = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{4,40})$`)
	bot   = regexp.MustCompile(`^[0-9]{5,15}:[A-Za-z0-9_-]{20,60}$`)
)

// check brings the fields into their form and refuses everything that does
// not belong to the kind.
func (i *channelIn) check(s *Secret) error {
	i.Name = strings.TrimSpace(i.Name)
	if n := utf8.RuneCountInString(i.Name); n < 1 || n > 60 || oneLine(i.Name) != i.Name {
		return fault.Invalid("name", "Enter a name of 1 to 60 characters.")
	}
	if !slices.Contains(channelKinds, i.Kind) {
		return fault.Invalid("kind", "Choose one of the offered kinds.")
	}
	if severityRank(i.Severity) == 0 {
		return fault.Invalid("severity", "Choose notice, warning or critical.")
	}
	in, c := i.Config, Config{}
	key, password := s.Key, s.Password
	address := s.URL
	*s = Secret{}
	needURL := func() error {
		u, err := sender.CheckURL(address)
		if err != nil {
			return err
		}
		// The sender decides after resolving the name; this only answers sooner.
		if a, err := netip.ParseAddr(u.Hostname()); err == nil && !sender.Outside(a, false) || u.Hostname() == "localhost" {
			return fault.Invalid("url", "Messages are not sent to addresses inside the own network.")
		}
		s.URL = address
		return nil
	}
	switch i.Kind {
	case "email":
		c.Host, c.Port, c.Security, c.User, c.From, c.OwnNetwork = strings.TrimSpace(in.Host), in.Port, in.Security, in.User, strings.TrimSpace(in.From), in.OwnNetwork
		if c.Host == "" || strings.ContainsAny(c.Host, " /@:\r\n\t") {
			return fault.Invalid("host", "Enter the name of the mail server, such as mail.example.org.")
		}
		if !slices.Contains([]int{25, 465, 587, 2465, 2525, 2587}, c.Port) {
			return fault.Invalid("port", "Use a port for mail: 587, 465, 2525 or 25.")
		}
		if !slices.Contains([]string{"tls", "starttls", "none"}, c.Security) || c.Security == "none" && (!c.OwnNetwork || c.User != "") {
			return fault.Invalid("security", "Choose an encrypted way. Without encryption mail is only sent in the own network and without a password.")
		}
		if _, err := mail.ParseAddress(c.From); err != nil {
			return fault.Invalid("from", "This is not an email address.")
		}
		if len(in.To) == 0 || len(in.To) > 20 {
			return fault.Invalid("to", "Enter between 1 and 20 addresses.")
		}
		for _, t := range in.To {
			if _, err := mail.ParseAddress(t); err != nil {
				return fault.Invalid("to", "This is not an email address.")
			}
			c.To = append(c.To, strings.TrimSpace(t))
		}
		if strings.ContainsAny(c.User, "\r\n") {
			return fault.Invalid("user", "Enter the name without line breaks.")
		}
		if c.User != "" && password == "" {
			return fault.Invalid("password", "Enter the password of the mail account.")
		}
		s.Password = password
		if c.User == "" {
			s.Password = ""
		}
	case "slack", "discord", "teams":
		if err := needURL(); err != nil {
			return err
		}
	case "webhook":
		if err := needURL(); err != nil {
			return err
		}
		if key != "" && (len(key) < 16 || len(key) > 200) {
			return fault.Invalid("key", "The key for signing needs 16 to 200 characters.")
		}
		s.Key = key
	case "telegram":
		if c.Target = strings.TrimSpace(in.Target); !chat.MatchString(c.Target) {
			return fault.Invalid("target", "Enter the number of the chat, or the name of a channel with @.")
		}
		if !bot.MatchString(key) {
			return fault.Invalid("key", "Enter the key that Telegram gave for the bot.")
		}
		s.Key = key
	case "ntfy":
		if c.Server = strings.TrimRight(strings.TrimSpace(in.Server), "/"); c.Server == "" {
			c.Server = "https://ntfy.sh"
		}
		if _, err := sender.CheckURL(c.Server); err != nil {
			return fault.Invalid("server", "Enter a complete address that begins with https://.")
		}
		if c.Target = strings.TrimSpace(in.Target); !topic.MatchString(c.Target) {
			return fault.Invalid("target", "A topic has 1 to 64 letters, digits, - or _.")
		}
		if strings.ContainsAny(key, "\r\n ") || len(key) > 200 {
			return fault.Invalid("key", "This is not a key of ntfy.")
		}
		s.Key = key
	case "pagerduty":
		if len(key) != 32 || strings.ContainsAny(key, "\r\n /") {
			return fault.Invalid("key", "Enter the integration key. It has 32 characters.")
		}
		s.Key = key
	}
	i.Config = c
	return nil
}

func hint(s Secret) string {
	if u, err := url.Parse(s.URL); err == nil && u.Host != "" {
		return u.Host
	}
	return ""
}

func (m *Module) shown(ctx context.Context, c *Channel) *Channel {
	if s, err := m.secret(c); err == nil {
		c.Hint, c.HasKey = hint(s), s != (Secret{})
	}
	if p, err := m.k.IDs.Person(ctx, c.person); err == nil {
		c.Owner = p.Name
	}
	return c
}

func (m *Module) saveChannel(c *core.Ctx, in channelIn) (*Channel, error) {
	var old *Channel
	var sec Secret
	if in.ID != "" {
		var err error
		if old, err = m.channel(c, in.ID); err != nil {
			return nil, err
		}
		if in.Kind != old.Kind {
			return nil, fault.Invalid("kind", "The kind of a channel stays. Add a new one instead.")
		}
		if sec, err = m.secret(old); err != nil && in.Secret == nil {
			return nil, err
		}
		// A new server must never receive the password of the old one.
		if in.Secret == nil && sec != (Secret{}) && (in.Config.Host != old.Config.Host || in.Config.Server != old.Config.Server || in.Config.Port != old.Config.Port || in.Config.Security != old.Config.Security) {
			return nil, fault.Invalid("password", "Enter the password or the key again, because the server has changed.")
		}
	}
	if in.Secret != nil {
		sec = *in.Secret
	}
	if err := in.check(&sec); err != nil {
		return nil, err
	}
	id := in.ID
	if id == "" {
		var n int
		if err := m.k.DB().QueryRowContext(c, `SELECT count(*) FROM alr_channel WHERE removed_at=''`).Scan(&n); err != nil {
			return nil, err
		}
		if n >= 50 {
			return nil, fault.New(409, "ALR-MANY", "There are already 50 channels.", "Remove one that is no longer needed.")
		}
		id = core.NewID()
	}
	b, err := json.Marshal(sec) //nolint:gosec // it goes sealed into the store or only into a checksum
	if err != nil {
		return nil, err
	}
	sealed := []byte{}
	if sec != (Secret{}) {
		sealed = m.box.Seal(b, "alr_channel", id)
	}
	conf, err := json.Marshal(in.Config)
	if err != nil {
		return nil, err
	}
	// Whoever changes the way has to prove it again; a new name is harmless.
	same := false
	if old != nil {
		was, _ := json.Marshal(old.Config)
		same = string(was) == string(conf) && in.Secret == nil
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if old == nil {
			_, err := tx.Exec(`INSERT INTO alr_channel VALUES (?,?,?,?,?,?,?,?,'','','','','','','')`, id, in.Name, in.Kind, in.Severity, string(conf), sealed, c.Person.ID, core.FormatTime(m.now()))
			return err
		}
		q := `UPDATE alr_channel SET name=?, severity=?, config=?, secret=? WHERE id=?`
		if !same {
			q = `UPDATE alr_channel SET name=?, severity=?, config=?, secret=?, proven_at='', code='', good_at='', bad_at='', reason='' WHERE id=?`
		}
		_, err := tx.Exec(q, in.Name, in.Severity, string(conf), sealed, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	c.Note("kind", in.Kind)
	c.Note("recipient", recipient(in.Kind, in.Config, sec))
	c.Note("severity", in.Severity)
	if !same {
		m.Clear(channelBad, core.Object{Kind: "channel", ID: id})
	}
	m.changed()
	n, err := m.channel(c, id)
	if err != nil {
		return nil, err
	}
	return m.shown(c, n), nil
}

func recipient(kind string, c Config, s Secret) string {
	switch kind {
	case "email":
		return strings.Join(c.To, ", ")
	case "ntfy", "telegram":
		return c.Target
	}
	return hint(s)
}

type channelRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (r channelRef) Object() core.Object { return core.Object{Kind: "channel", ID: r.ID, Name: r.Name} }

// test sends a message with a number. Only the number proves that somebody
// has really read it.
func (m *Module) test(c *core.Ctx, in channelRef) (*Channel, error) {
	ch, err := m.channel(c, in.ID)
	if err != nil {
		return nil, err
	}
	c.Target = ch.object()
	c.Note("kind", ch.Kind)
	now := m.now()
	if ch.TestedAt != "" && now.Sub(core.ParseTime(ch.TestedAt)).Seconds() < 10 {
		return nil, fault.New(429, "ALR-TOO-FAST", "A test message was sent a moment ago.", "Wait ten seconds.")
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return nil, err
	}
	code := fmt.Sprintf("%06d", n)
	if _, err := m.k.Records.Exec(c, `UPDATE alr_channel SET code=?, tested_at=? WHERE id=?`, code, core.FormatTime(now), ch.ID); err != nil {
		return nil, err
	}
	msg := m.message("test", nil)
	msg.Code = code
	err = m.send(c, ch, msg, core.NewID())
	m.result(c, ch, err)
	if err != nil {
		c.Note("result", fault.From(err).Code)
		return nil, err
	}
	c.Note("result", "accepted")
	if ch, err = m.channel(c, in.ID); err != nil {
		return nil, err
	}
	return m.shown(c, ch), nil
}

type confirmIn struct {
	channelRef
	Code string `json:"code"`
}

func (m *Module) confirm(c *core.Ctx, in confirmIn) (*Channel, error) {
	ch, err := m.channel(c, in.ID)
	if err != nil {
		return nil, err
	}
	c.Target = ch.object()
	code := strings.ReplaceAll(strings.TrimSpace(in.Code), " ", "")
	if ch.code == "" || subtle.ConstantTimeCompare([]byte(code), []byte(ch.code)) != 1 {
		return nil, fault.Invalid("code", "This is not the number of the last test message.")
	}
	if _, err := m.k.Records.Exec(c, `UPDATE alr_channel SET proven_at=?, code='' WHERE id=?`, core.FormatTime(m.now()), ch.ID); err != nil {
		return nil, err
	}
	m.rememberAddress(c)
	m.remind(c)
	m.changed()
	if ch, err = m.channel(c, in.ID); err != nil {
		return nil, err
	}
	return m.shown(c, ch), nil
}

func (m *Module) remove(c *core.Ctx, in channelRef) (struct{}, error) {
	ch, err := m.channel(c, in.ID)
	if err != nil {
		return struct{}{}, err
	}
	c.Target = ch.object()
	c.Note("kind", ch.Kind)
	if _, err := m.k.Records.Exec(c, `UPDATE alr_channel SET removed_at=? WHERE id=?`, core.FormatTime(m.now()), ch.ID); err != nil {
		return struct{}{}, err
	}
	m.Clear(channelBad, ch.object())
	m.changed()
	return struct{}{}, nil
}

// restore takes a removal back for one day.
func (m *Module) restore(c *core.Ctx, in channelRef) (struct{}, error) {
	r, err := m.k.Records.Exec(c, `UPDATE alr_channel SET removed_at='' WHERE id=? AND removed_at<>''`, in.ID)
	if err != nil {
		return struct{}{}, err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return struct{}{}, fault.NotFound()
	}
	m.changed()
	return struct{}{}, nil
}
