package alr

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime"
	"net/mail"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
)

// Message is what leaves the server: never a secret and never a line of a
// log (ALR-R4).
type Message struct {
	Kind     string        `json:"kind"` // alert, resolved, mixed, test
	Server   string        `json:"server"`
	Label    string        `json:"label"`
	At       string        `json:"at"`
	Severity string        `json:"severity"`
	Alerts   []AlertInMail `json:"alerts"`
	Code     string        `json:"code,omitempty"`
	More     int           `json:"more,omitempty"` // left out because of the length
	// Title and Note belong to messages that are about no single alert.
	Title string `json:"title,omitempty"`
	Note  string `json:"note,omitempty"`
	// Link is the address at which people use NOVA, as far as it is known.
	Link string `json:"link,omitempty"`
}

type AlertInMail struct {
	ID       string `json:"id"`
	What     string `json:"what"` // open, again, repeat, taken, closed, resolved
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Object   string `json:"object"`
	Kind     string `json:"objectKind"`
	Began    string `json:"began"`
	Ended    string `json:"ended,omitempty"`
	Detail   string `json:"detail,omitempty"`
	First    string `json:"first"`
	By       string `json:"by,omitempty"`
	Note     string `json:"note,omitempty"`
	Cause    string `json:"cause,omitempty"` // the alert in the same message that explains it
	Link     string `json:"link,omitempty"`
}

const mostAlerts = 20

func inMail(t told) AlertInMail {
	return AlertInMail{ID: t.ID, What: t.what, Rule: t.Rule, Severity: t.Severity, Title: t.Title, Object: t.Object.Name, Kind: t.Object.Kind, Began: t.Began, Ended: t.Resolved, Detail: t.Detail, First: t.First, By: t.By, Cause: t.Cause, Note: noteFor(t)}
}

func noteFor(t told) string {
	if t.what == "closed" {
		return t.Note
	}
	return ""
}

func title(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// address is the address at which somebody last proved a channel. Core itself
// does not know how people reach it. An address of the computer in front of
// them, as with an SSH tunnel, leads nowhere on another one and is left out.
func (m *Module) address() string { return m.meta(context.Background(), "address") }

func (m *Module) rememberAddress(c *core.Ctx) {
	u, err := url.Parse(c.Meta.Origin)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return
	}
	h := u.Hostname()
	if a, err := netip.ParseAddr(h); h == "localhost" || strings.HasSuffix(h, ".localhost") || err == nil && a.IsLoopback() {
		return
	}
	m.setMeta(c, "address", "https://"+u.Host)
}

func (msg Message) place() string {
	if msg.Label != "" && msg.Label != "personal" {
		return msg.Server + " (" + title(msg.Label) + ")"
	}
	return msg.Server
}

// Subject is one line that says everything important.
func (msg Message) Subject() string {
	if msg.Kind == "test" {
		return oneLine(fmt.Sprintf("%s: test message from NOVA", msg.place()))
	}
	if len(msg.Alerts) == 0 {
		return oneLine(msg.place() + ": " + msg.Title)
	}
	n := len(msg.Alerts) + msg.More
	a := msg.Alerts[0]
	s := title(a.Severity)
	switch a.What {
	case "resolved":
		s = "Solved"
	case "taken":
		s = "Taken by " + a.By
	case "closed":
		s = "Closed"
	}
	t := fmt.Sprintf("[%s] %s: %s", s, msg.place(), a.Title)
	if n > 1 {
		t += fmt.Sprintf(" And %d more.", n-1)
	}
	return oneLine(t)
}

func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
}

func when(s string) string {
	t := core.ParseTime(s)
	return t.Format("2 January 2006, 15:04") + " UTC"
}

// Text is the whole message in words.
func (msg Message) Text() string {
	var b strings.Builder
	if msg.Kind == "test" {
		fmt.Fprintf(&b, "This is a test message from NOVA on %s.\n", msg.place())
		if msg.Code != "" {
			fmt.Fprintf(&b, "\nIf you can read this, the way works. Enter this number in NOVA to confirm it: %s\n", msg.Code)
		} else {
			b.WriteString("\nNOVA repeats this test regularly. There is nothing to do.\n")
		}
		return b.String()
	}
	if len(msg.Alerts) == 0 {
		fmt.Fprintf(&b, "%s\n%s\n\nServer: %s\n", oneLine(msg.Title), oneLine(msg.Note), msg.place())
		return b.String()
	}
	for i, a := range msg.Alerts {
		if i > 0 {
			b.WriteString("\n")
		}
		if a.Cause != "" && a.What != "resolved" && i > 0 {
			fmt.Fprintf(&b, "Explained by the first one: %s\n", oneLine(a.Title))
			continue
		}
		switch a.What {
		case "resolved":
			fmt.Fprintf(&b, "Solved: %s\nIt began on %s and ended on %s.\n", oneLine(a.Title), when(a.Began), when(a.Ended))
			continue
		case "taken":
			fmt.Fprintf(&b, "%s takes care of this: %s\n", a.By, oneLine(a.Title))
			continue
		case "closed":
			fmt.Fprintf(&b, "Closed by a person, although it goes on: %s\nReason: %s\n", oneLine(a.Title), oneLine(a.Note))
			continue
		case "repeat":
			fmt.Fprintf(&b, "%s, still open: %s\n", title(a.Severity), oneLine(a.Title))
		case "again":
			fmt.Fprintf(&b, "%s, open again: %s\n", title(a.Severity), oneLine(a.Title))
		default:
			fmt.Fprintf(&b, "%s: %s\n", title(a.Severity), oneLine(a.Title))
		}
		if a.Detail != "" {
			fmt.Fprintf(&b, "%s\n", oneLine(a.Detail))
		}
		fmt.Fprintf(&b, "Since %s. First step: %s.\n", when(a.Began), a.First)
		if msg.Link != "" {
			fmt.Fprintf(&b, "%s\n", msg.Link+"/#/alerts?tab=alerts&alert="+url.QueryEscape(a.ID))
		}
	}
	if msg.More > 0 {
		fmt.Fprintf(&b, "\n%d more are listed in NOVA.\n", msg.More)
	}
	fmt.Fprintf(&b, "\nServer: %s\n", msg.place())
	return b.String()
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func mailBody(msg Message, id, from string, to []string, now time.Time) ([]byte, error) {
	f, err := mail.ParseAddress(from)
	if err != nil {
		return nil, err
	}
	var list []string
	for _, t := range to {
		a, err := mail.ParseAddress(t)
		if err != nil {
			return nil, err
		}
		list = append(list, a.String())
	}
	_, domain, _ := strings.Cut(f.Address, "@")
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\nAuto-Submitted: auto-generated\r\nMIME-Version: 1.0\r\n", f, strings.Join(list, ", "),
		mime.QEncoding.Encode("utf-8", cut(msg.Subject(), 180)), now.UTC().Format(time.RFC1123Z), id, domain)
	if msg.Severity == Critical {
		b.WriteString("Importance: high\r\n")
	}
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	e := base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(msg.Text(), "\n", "\r\n")))
	for len(e) > 76 {
		b.WriteString(e[:76] + "\r\n")
		e = e[76:]
	}
	b.WriteString(e + "\r\n")
	return b.Bytes(), nil
}

// posts turns a message into requests for one kind of channel.
func posts(kind string, conf Config, sec Secret, msg Message, id string, now time.Time) ([]sender.Post, error) {
	one := func(url string, headers map[string]string, v any) ([]sender.Post, error) {
		b, err := json.Marshal(v)
		return []sender.Post{{URL: url, Headers: headers, Body: b}}, err
	}
	text := msg.Text()
	switch kind {
	case "slack":
		// These three signs have a meaning there.
		e := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(text)
		return one(sec.URL, nil, map[string]any{"text": cut(e, 3000)})
	case "discord":
		return one(sec.URL, nil, map[string]any{"content": cut(text, 1900), "allowed_mentions": map[string]any{"parse": []string{}}})
	case "teams":
		return one(sec.URL, nil, map[string]any{"type": "message", "attachments": []any{map[string]any{"contentType": "application/vnd.microsoft.card.adaptive",
			"content": map[string]any{"type": "AdaptiveCard", "version": "1.4", "body": []any{
				map[string]any{"type": "TextBlock", "weight": "Bolder", "wrap": true, "text": cut(msg.Subject(), 300)},
				map[string]any{"type": "TextBlock", "wrap": true, "text": strings.ReplaceAll(cut(text, 3000), "\n", "\n\n")}}}}}})
	case "telegram":
		return one("https://api.telegram.org/bot"+url.PathEscape(sec.Key)+"/sendMessage", nil, map[string]any{"chat_id": conf.Target, "text": cut(text, 4000), "disable_web_page_preview": true})
	case "ntfy":
		p := map[string]int{Notice: 3, Warning: 4, Critical: 5}[msg.Severity]
		if msg.Kind != "alert" {
			p = 3
		}
		h := map[string]string{}
		if sec.Key != "" {
			h["Authorization"] = "Bearer " + sec.Key
		}
		return one(conf.Server, h, map[string]any{"topic": conf.Target, "title": cut(msg.Subject(), 200), "message": cut(text, 3500), "priority": p})
	case "pagerduty":
		var out []sender.Post
		add := func(v map[string]any) error {
			v["routing_key"] = sec.Key
			l, err := one("https://events.pagerduty.com/v2/enqueue", nil, v)
			out = append(out, l...)
			return err
		}
		if msg.Kind == "test" || len(msg.Alerts) == 0 {
			return out, add(map[string]any{"event_action": "trigger", "dedup_key": "nova-test-" + id, "payload": map[string]any{"summary": cut(strings.TrimSpace(oneLine(text)), 1000), "source": msg.Server, "severity": "info"}})
		}
		for _, a := range msg.Alerts {
			v := map[string]any{"event_action": "trigger", "dedup_key": "nova-" + a.ID}
			if a.What == "resolved" || a.What == "closed" {
				v["event_action"] = "resolve"
			} else if a.What == "taken" {
				v["event_action"] = "acknowledge"
			} else {
				v["payload"] = map[string]any{"summary": cut(msg.place()+": "+a.Title, 1000), "source": msg.Server, "severity": map[string]string{Notice: "info", Warning: "warning", Critical: "critical"}[a.Severity],
					"timestamp": a.Began, "component": a.Object, "custom_details": map[string]string{"first_step": a.First, "detail": a.Detail}}
			}
			if err := add(v); err != nil {
				return nil, err
			}
		}
		return out, nil
	case "webhook":
		b, err := json.Marshal(struct {
			Version int    `json:"version"`
			ID      string `json:"id"`
			Text    string `json:"text"`
			Message
		}{1, id, text, msg})
		if err != nil {
			return nil, err
		}
		h := map[string]string{}
		if sec.Key != "" {
			at := strconv.FormatInt(now.Unix(), 10)
			mac := hmac.New(sha256.New, []byte(sec.Key))
			mac.Write([]byte(at + "."))
			mac.Write(b)
			h["X-Nova-Time"], h["X-Nova-Signature"] = at, "sha256="+hex.EncodeToString(mac.Sum(nil))
		}
		return []sender.Post{{URL: sec.URL, Headers: h, Body: b}}, nil
	}
	return nil, fmt.Errorf("unknown kind of channel %q", kind)
}
