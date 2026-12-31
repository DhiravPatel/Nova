package wire

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	typeCAA    = dnsmessage.Type(257)
	classCHAOS = dnsmessage.ClassCHAOS

	recordsMax = 256
	udpSize    = 1232 // fits into every path without fragments
	tcpTime    = 1500 * time.Millisecond
)

// udpTimes are the patience for the first and the repeated question.
var udpTimes = []time.Duration{700 * time.Millisecond, 1000 * time.Millisecond}

var (
	errForbidden = errors.New("NOVA asks nothing at this address")
	errBudget    = errors.New("the name leads to too many questions")
	errSilent    = errors.New("no answer in time")
	errForeign   = errors.New("the answer does not belong to the question")
)

type question struct {
	name    string // small letters, without the last dot; "" is the root
	kind    dnsmessage.Type
	class   dnsmessage.Class // 0: internet
	recurse bool
	// unchecked asks a resolver to pass on what has wrong signatures.
	unchecked bool
}

type record struct {
	name   string
	kind   dnsmessage.Type
	ttl    uint32
	addr   netip.Addr // A, AAAA
	target string     // NS, CNAME, SOA (the name server)
	least  uint32     // SOA: how long a missing name is remembered
	data   []byte     // CAA, TXT
}

type reply struct {
	code                       dnsmessage.RCode
	own                        bool // the server is responsible for the name
	answer, authority, further []record
}

func plain(n dnsmessage.Name) string { return strings.ToLower(strings.TrimSuffix(n.String(), ".")) }

// below tells whether name is zone or lies in it.
func below(name, zone string) bool {
	return zone == "" || name == zone || strings.HasSuffix(name, "."+zone)
}

// mixed changes letters to capitals by chance. Servers repeat the question as
// it was, so a forged answer must also guess this (besides number and port).
func mixed(name string) string {
	b := []byte(name)
	dice := make([]byte, len(b))
	_, _ = rand.Read(dice)
	for i, c := range b {
		if 'a' <= c && c <= 'z' && dice[i]&1 == 1 {
			b[i] = c - 32
		}
	}
	return string(b)
}

func pack(q question, edns bool) (msg []byte, id uint16, asked dnsmessage.Question, err error) {
	var r [2]byte
	_, _ = rand.Read(r[:])
	id = binary.BigEndian.Uint16(r[:])
	n, err := dnsmessage.NewName(mixed(q.name) + ".")
	if err != nil {
		return nil, 0, asked, err
	}
	asked = dnsmessage.Question{Name: n, Type: q.kind, Class: q.class}
	if asked.Class == 0 {
		asked.Class = dnsmessage.ClassINET
	}
	b := dnsmessage.NewBuilder(make([]byte, 0, 512), dnsmessage.Header{ID: id, RecursionDesired: q.recurse, CheckingDisabled: q.unchecked})
	err = errors.Join(b.StartQuestions(), b.Question(asked))
	if edns {
		var h dnsmessage.ResourceHeader
		err = errors.Join(err, h.SetEDNS0(udpSize, dnsmessage.RCodeSuccess, false), b.StartAdditionals(), b.OPTResource(h, dnsmessage.OPTResource{}))
	}
	if err != nil {
		return nil, 0, asked, err
	}
	msg, err = b.Finish()
	return msg, id, asked, err
}

// unpack reads an answer. cut says that it did not fit; sure is false if the
// server has not repeated capitals and small letters.
func unpack(msg []byte, id uint16, asked dnsmessage.Question) (rep *reply, cut, sure bool, err error) {
	var p dnsmessage.Parser
	h, err := p.Start(msg)
	if err != nil {
		return nil, false, false, err
	}
	if h.ID != id || !h.Response || h.OpCode != 0 {
		return nil, false, false, errForeign
	}
	q, err := p.AllQuestions()
	if err != nil {
		return nil, false, false, err
	}
	rep = &reply{code: h.RCode, own: h.Authoritative}
	if len(q) == 0 && (h.RCode == dnsmessage.RCodeFormatError || h.RCode == dnsmessage.RCodeNotImplemented) {
		return rep, false, true, nil // old servers that do not know the extension
	}
	if len(q) != 1 || q[0].Type != asked.Type || q[0].Class != asked.Class || !strings.EqualFold(q[0].Name.String(), asked.Name.String()) {
		return nil, false, false, errForeign
	}
	sure = q[0].Name.String() == asked.Name.String()
	if h.Truncated {
		return rep, true, sure, nil
	}
	if rep.answer, err = section(&p, asked.Class, p.AnswerHeader, p.SkipAnswer); err == nil {
		if rep.authority, err = section(&p, asked.Class, p.AuthorityHeader, p.SkipAuthority); err == nil {
			rep.further, err = section(&p, asked.Class, p.AdditionalHeader, p.SkipAdditional)
		}
	}
	return rep, false, sure, err
}

func section(p *dnsmessage.Parser, class dnsmessage.Class, head func() (dnsmessage.ResourceHeader, error), skip func() error) ([]record, error) {
	var out []record
	for range recordsMax {
		h, err := head()
		if errors.Is(err, dnsmessage.ErrSectionDone) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		r := record{name: plain(h.Name), kind: h.Type, ttl: h.TTL}
		if r.ttl > 1<<31 {
			r.ttl = 0 // RFC 2181
		}
		known := h.Class == class
		if known {
			switch h.Type {
			case dnsmessage.TypeA:
				var x dnsmessage.AResource
				x, err = p.AResource()
				r.addr = netip.AddrFrom4(x.A)
			case dnsmessage.TypeAAAA:
				var x dnsmessage.AAAAResource
				x, err = p.AAAAResource()
				r.addr = netip.AddrFrom16(x.AAAA)
			case dnsmessage.TypeNS:
				var x dnsmessage.NSResource
				x, err = p.NSResource()
				r.target = plain(x.NS)
			case dnsmessage.TypeCNAME:
				var x dnsmessage.CNAMEResource
				x, err = p.CNAMEResource()
				r.target = plain(x.CNAME)
			case dnsmessage.TypeSOA:
				var x dnsmessage.SOAResource
				x, err = p.SOAResource()
				r.target, r.least = plain(x.NS), x.MinTTL
			case dnsmessage.TypeTXT:
				var x dnsmessage.TXTResource
				x, err = p.TXTResource()
				r.data = []byte(strings.Join(x.TXT, ""))
			case typeCAA:
				var x dnsmessage.UnknownResource
				x, err = p.UnknownResource()
				r.data = x.Data
			default:
				known = false
			}
		}
		if !known {
			err = skip()
		} else if err == nil {
			out = append(out, r)
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, errors.New("too many records")
}

func dialDNS(ctx context.Context, network string, to netip.Addr) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, netip.AddrPortFrom(to, 53).String())
}

// ask puts one question to one server. Every question of a wish goes through
// here, so the address and the number of questions are checked in one place.
func (w *walk) ask(ctx context.Context, to netip.Addr, q question) (*reply, error) {
	if !public(to) {
		return nil, errForbidden
	}
	edns := true
	for {
		if w.left.Add(-1) < 0 {
			return nil, errBudget
		}
		rep, err := w.once(ctx, to, q, edns)
		if err == nil && edns && (rep.code == dnsmessage.RCodeFormatError || rep.code == dnsmessage.RCodeNotImplemented) {
			edns = false
			continue
		}
		return rep, err
	}
}

func (w *walk) once(ctx context.Context, to netip.Addr, q question, edns bool) (*reply, error) {
	err := errSilent
	for _, patience := range udpTimes {
		var rep *reply
		var whole bool
		rep, whole, err = w.udp(ctx, to, q, edns, patience)
		if err == nil && whole {
			return rep, nil
		}
		if err == nil {
			return w.tcp(ctx, to, q, edns)
		}
		if ctx.Err() != nil || !errors.Is(err, errSilent) {
			break
		}
	}
	return nil, err
}

func timedOut(err error) bool {
	var n net.Error
	return errors.As(err, &n) && n.Timeout()
}

// udp opens a new port for each question. whole is false if the answer has to
// be fetched again by TCP.
func (w *walk) udp(ctx context.Context, to netip.Addr, q question, edns bool, patience time.Duration) (rep *reply, whole bool, err error) {
	msg, id, asked, err := pack(q, edns)
	if err != nil {
		return nil, false, err
	}
	c, err := w.r.dial(ctx, "udp", to)
	if err != nil {
		return nil, false, err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	_ = c.SetDeadline(time.Now().Add(patience))
	if _, err = c.Write(msg); err != nil {
		return nil, false, err
	}
	buf := make([]byte, 4096)
	for {
		n, err := c.Read(buf)
		if err != nil {
			if timedOut(err) || ctx.Err() != nil {
				err = errSilent
			}
			return nil, false, err
		}
		rep, cut, sure, err := unpack(buf[:n], id, asked)
		if errors.Is(err, errForeign) {
			continue // perhaps forged; the real one may still come
		}
		if err != nil {
			return nil, false, err
		}
		return rep, !cut && sure, nil
	}
}

func (w *walk) tcp(ctx context.Context, to netip.Addr, q question, edns bool) (*reply, error) {
	msg, id, asked, err := pack(q, edns)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, tcpTime)
	defer cancel()
	c, err := w.r.dial(ctx, "tcp", to)
	if err != nil {
		if ctx.Err() != nil || timedOut(err) {
			err = errSilent
		}
		return nil, err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	if _, err = c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(msg))), msg...)); err != nil { //nolint:gosec // a question is short
		return nil, err
	}
	var size [2]byte
	if _, err = io.ReadFull(c, size[:]); err == nil {
		buf := make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err = io.ReadFull(c, buf); err == nil {
			rep, cut, _, err := unpack(buf, id, asked)
			if err == nil && cut {
				err = errors.New("the answer is cut off")
			}
			return rep, err
		}
	}
	if ctx.Err() != nil {
		err = errSilent
	}
	return nil, err
}

func first(l []record, kind dnsmessage.Type, name string) *record {
	i := slices.IndexFunc(l, func(r record) bool { return r.kind == kind && r.name == name })
	if i < 0 {
		return nil
	}
	return &l[i]
}
