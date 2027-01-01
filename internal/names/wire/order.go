package wire

import (
	"context"
	"crypto"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mholt/acmez/v3/acme"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/names"
)

const (
	orderTime = 6 * time.Minute
	tidyTime  = 10 * time.Second
	aheadTime = 12 * time.Second // for looking whether the names lead here
	aheadMost = 8                // names at the same time
	chainMost = 10
	// shortLived is the name that the public authority gives to certificates of six days.
	shortLived = "shortlived"
)

type wanted struct {
	names   []string
	request *x509.CertificateRequest
	key     crypto.Signer
	expect  []netip.Addr
	follows string // identifier of the former certificate
}

func readOrder(in names.OrderIn) (o wanted, err error) {
	if len(in.Names) == 0 || len(in.Names) > entrance.MaxNames {
		return o, invalid("names", "An order needs between one and fifty names.")
	}
	for _, n := range in.Names {
		s, ok := hostname(n)
		if a, err := netip.ParseAddr(n); err == nil && (public(a) || a.IsLoopback()) && a.String() == n {
			s, ok = n, true // the bare address of NOVA (INS-09); see order for loopback
		}
		if !ok {
			return o, invalid("names", "One of the names is not a full name.")
		}
		if !slices.Contains(o.names, s) {
			o.names = append(o.names, s)
		}
	}
	if o.request, err = x509.ParseCertificateRequest(in.Request); err != nil || o.request.CheckSignature() != nil {
		return o, invalid("request", "The request for the certificate cannot be read.")
	}
	var asked []string
	for _, n := range o.request.DNSNames {
		asked = append(asked, strings.ToLower(n))
	}
	for _, n := range o.request.IPAddresses {
		if a, ok := netip.AddrFromSlice(n); ok {
			asked = append(asked, a.Unmap().String())
		}
	}
	slices.Sort(asked)
	if !slices.Equal(slices.Compact(asked), slices.Sorted(slices.Values(o.names))) {
		return o, invalid("request", "The request is for other names than the order.")
	}
	if o.key, err = parseKey(in.Key); err != nil {
		return o, err
	}
	for _, s := range in.Expect {
		a, err := netip.ParseAddr(s)
		if err != nil {
			return o, invalid("expect", "One of the addresses of this server is not an address.")
		}
		o.expect = append(o.expect, clean(a))
	}
	if in.Replaces != "" {
		c, err := leafOf(in.Replaces)
		if err != nil {
			return o, invalid("replaces", "The former certificate cannot be read.")
		}
		// Without this field an authority cannot be told; the order works all the same.
		if len(c.AuthorityKeyId) > 0 {
			o.follows, _ = acme.ARIUniqueIdentifier(c)
		}
	}
	return o, nil
}

func (p *Part) order(ctx context.Context, in names.OrderIn, step func(names.OrderStep) error) error {
	o, err := readOrder(in)
	if err != nil {
		return err
	}
	if !p.dev && slices.ContainsFunc(o.names, func(n string) bool { a, err := netip.ParseAddr(n); return err == nil && !public(a) }) {
		return invalid("names", "A certificate needs a public address.")
	}
	ctx, cancel := context.WithTimeout(ctx, orderTime)
	defer cancel()
	t, err := p.authority(in.Authority)
	if err != nil {
		return err
	}
	defer t.close()
	dir, err := t.GetDirectory(ctx)
	if err != nil {
		return t.fault(ctx, err, "")
	}
	// Authorities count failed proofs. What can be seen from here is not even tried there.
	var may []string
	if dir.Meta != nil {
		may = dir.Meta.CAAIdentities
	}
	if err := p.ahead(ctx, o, may, in.Root != ""); err != nil {
		return err
	}
	me, err := t.GetAccount(ctx, acme.Account{PrivateKey: o.key})
	if err != nil {
		return t.fault(ctx, err, "")
	}
	me.PrivateKey = o.key
	want := acme.Order{}
	for _, n := range o.names {
		kind := "dns"
		if _, err := netip.ParseAddr(n); err == nil {
			kind = "ip" // RFC 8738
			// Authorities give these only for a few days, and only if that is asked for.
			if dir.Meta != nil && dir.Meta.Profiles[shortLived] != "" {
				want.Profile = shortLived
			}
		}
		want.Identifiers = append(want.Identifiers, acme.Identifier{Type: kind, Value: n})
	}
	if dir.RenewalInfo != "" {
		want.Replaces = o.follows
	}
	got, err := t.NewOrder(ctx, me, want)
	if x, ok := problem(err); ok && want.Replaces != "" && x.Type != acme.ProblemTypeRateLimited && x.Status < 500 {
		// Already replaced, or made by another account: then it is a new order.
		want.Replaces = ""
		got, err = t.NewOrder(ctx, me, want)
	}
	if err != nil {
		return t.fault(ctx, err, "")
	}
	if len(got.Authorizations) > 2*entrance.MaxNames {
		return refusedFault("malformed", "the authority wants too many proofs")
	}
	if err := step(names.OrderStep{Step: "ready"}); err != nil {
		return err
	}
	if err := p.prove(ctx, t, me, got, in.Rehearse, step); err != nil {
		return err
	}
	if in.Rehearse {
		return step(names.OrderStep{Step: "done", Rehearsed: true})
	}
	if err := step(names.OrderStep{Step: "issuing"}); err != nil {
		return err
	}
	if got, err = t.FinalizeOrder(ctx, me, got, in.Request); err != nil {
		return t.fault(ctx, err, "")
	}
	chains, err := t.GetCertificateChain(ctx, me, got.Certificate)
	if len(chains) == 0 {
		if err == nil {
			return refusedFault("badCertificate", "the answer has no certificate")
		}
		return t.fault(ctx, err, "")
	}
	// An error beside a chain only means that another choice could not be fetched.
	chain, err := checkChain(chains[0].ChainPEM, o)
	if err != nil {
		return err
	}
	return step(names.OrderStep{Step: "done", Chain: chain})
}

// prove shows a proof for each name and waits until the authority has seen
// all of them. The files are removed on every way out.
func (p *Part) prove(ctx context.Context, t *talk, me acme.Account, o acme.Order, rehearse bool, step func(names.OrderStep) error) (err error) {
	t.proving = true
	defer func() { t.proving = false }()
	var open, all []string // addresses of what the authority still waits for
	defer func() {
		// Open proofs count against a limit, and a rehearsal should prove
		// everything anew the next time.
		if err == nil && !rehearse {
			return
		}
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), tidyTime)
		defer cancel()
		for _, u := range all {
			if err == nil || slices.Contains(open, u) {
				_, _ = t.DeactivateAuthorization(c, me, u)
			}
		}
	}()
	type proof struct {
		a acme.Authorization
		c acme.Challenge
	}
	var todo []proof
	for _, u := range o.Authorizations {
		a, err := t.GetAuthorization(ctx, me, u)
		if err != nil {
			return t.fault(ctx, err, "")
		}
		all = append(all, u)
		name := printable(a.IdentifierValue(), 253)
		if a.Status == acme.StatusValid { // proven some days ago
			if err := step(names.OrderStep{Step: "proven", Name: name}); err != nil {
				return err
			}
			continue
		}
		open = append(open, u)
		i := slices.IndexFunc(a.Challenges, func(c acme.Challenge) bool { return c.Type == acme.ChallengeTypeHTTP01 })
		if i < 0 {
			return refusedFault("unsupportedChallenge", "this authority does not accept a proof over the web port")
		}
		remove, err := p.proofs.put(a.Challenges[i].Token, a.Challenges[i].KeyAuthorization)
		if err != nil {
			return fault.New(http.StatusInternalServerError, "NAMES-FOLDER", "The proof for the authority could not be written.", "Check that the disk has space, then try again.").WithDetail(err.Error())
		}
		defer remove()
		todo = append(todo, proof{a, a.Challenges[i]})
	}
	for _, x := range todo {
		name := printable(x.a.IdentifierValue(), 253)
		if err := step(names.OrderStep{Step: "proof", Name: name}); err != nil {
			return err
		}
		if _, err := t.InitiateChallenge(ctx, me, x.c); err != nil {
			return t.fault(ctx, err, name)
		}
	}
	for _, x := range todo {
		name := printable(x.a.IdentifierValue(), 253)
		x.a.Status = "" // ask, whatever was known before
		a, err := t.PollAuthorization(ctx, me, x.a)
		if err != nil {
			if a.Status != "" && a.Status != acme.StatusPending {
				open = slices.DeleteFunc(open, func(u string) bool { return u == x.a.Location })
			}
			return t.fault(ctx, err, name)
		}
		open = slices.DeleteFunc(open, func(u string) bool { return u == x.a.Location })
		if err := step(names.OrderStep{Step: "proven", Name: name}); err != nil {
			return err
		}
	}
	return nil
}

// checkChain lets only certificates through that fit the request.
func checkChain(b []byte, o wanted) (string, error) {
	bad := func(s string) (string, error) { return "", refusedFault("badCertificate", s) }
	var out strings.Builder
	n := 0
	for {
		var x *pem.Block
		if x, b = pem.Decode(b); x == nil {
			break
		}
		if n++; x.Type != "CERTIFICATE" || n > chainMost {
			return bad("the answer is no chain of certificates")
		}
		c, err := x509.ParseCertificate(x.Bytes)
		if err != nil {
			return bad("the certificate cannot be read")
		}
		if n == 1 {
			k, ok := c.PublicKey.(interface{ Equal(crypto.PublicKey) bool })
			if !ok || !k.Equal(o.request.PublicKey) {
				return bad("the certificate is for another key")
			}
			for _, name := range o.names {
				if c.VerifyHostname(name) != nil {
					return bad("the certificate is not for " + name)
				}
			}
			if !c.NotAfter.After(time.Now()) {
				return bad("the certificate has already ended")
			}
		}
		_ = pem.Encode(&out, &pem.Block{Type: x.Type, Bytes: x.Bytes})
	}
	if n == 0 {
		return bad("the answer has no certificate")
	}
	return out.String(), nil
}

// ahead looks whether the authority will succeed: each name leads here, the
// records permit the authority, and a proof can be opened.
func (p *Part) ahead(ctx context.Context, o wanted, may []string, ownAuthority bool) error {
	ctx, cancel := context.WithTimeout(ctx, aheadTime)
	defer cancel()
	file, text := "nova-"+random(), random()
	remove, err := p.proofs.put(file, text)
	if err != nil {
		return fault.New(http.StatusInternalServerError, "NAMES-FOLDER", "The proof for the authority could not be written.", "Check that the disk has space, then try again.").WithDetail(err.Error())
	}
	defer remove()
	faults := make([]error, len(o.names))
	slots := make(chan struct{}, aheadMost)
	var wg sync.WaitGroup
	for i, n := range o.names {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			faults[i] = p.leadsHere(ctx, n, o, may, ownAuthority, entrance.ProofPath+file, text)
		})
	}
	wg.Wait()
	for _, err := range faults {
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *Part) leadsHere(ctx context.Context, name string, o wanted, may []string, ownAuthority bool, path, text string) error {
	var f found
	if a, err := netip.ParseAddr(name); err == nil {
		f.take([]record{{addr: a}}) // nothing to look up
	} else if !ownAuthority {
		w := p.dns.walk()
		z := w.zones(ctx, 0)
		f = w.find(ctx, name, z)
		if len(may) > 0 && f.err == nil {
			if c, err := z(name); err == nil {
				records, err := w.allowed(ctx, name, c, z)
				if err == nil && len(records) > 0 && !slices.ContainsFunc(records, func(r names.CAA) bool { return permits(r, may) }) {
					return forbidsFault(name, records, may, "")
				}
			}
		}
	}
	// An authority of one's own sees the names of the own network, and in some
	// networks only the system's name server may be asked.
	if _, err := netip.ParseAddr(name); err != nil && (ownAuthority || f.err != nil && len(f.v4)+len(f.v6) == 0 && reason(f.err) == names.FailedSilent) {
		l, err := p.system(ctx, name)
		if err != nil && f.err != nil {
			err = f.err
		}
		f = found{err: err}
		for _, a := range l {
			f.take([]record{{addr: a}})
		}
	}
	all := append(slices.Clone(f.v4), f.v6...)
	if len(all) == 0 {
		said := "the name has no address"
		switch {
		case f.missing:
			said = "the name does not exist"
		case f.err != nil:
			said = printable(f.err.Error(), 300)
		}
		return proofFault(name, noName, said)
	}
	own, _ := p.around()
	misses := make([]*miss, len(all))
	var wg sync.WaitGroup
	for i, a := range all {
		wg.Go(func() {
			if !slices.Contains(o.expect, a) {
				// It may still lead here, through a protective service or a
				// balancer. Whoever shows the proof has it from this server.
				misses[i] = &miss{cause: elsewhere}
				if public(a) && p.fetchProof(ctx, a, name, path, text, o.names) == nil {
					misses[i] = nil
				}
				return
			}
			misses[i] = p.fetchProof(ctx, a, name, path, text, o.names)
			if misses[i] != nil && !slices.Contains(own, a) {
				// Many routers and clouds do not lead back inside. Then the
				// address behind it counts.
				if b := p.inner(a.Is6()); b.IsValid() && p.fetchProof(ctx, b, name, path, text, o.names) == nil {
					misses[i] = nil
				}
			}
		})
	}
	wg.Wait()
	// One address of a protective service is enough: this server may be unable
	// to reach the others, for example without version 6.
	shown := ""
	for i, a := range all {
		if misses[i] == nil && shieldOf(a) != "" {
			shown = shieldOf(a)
		}
	}
	for i, a := range all {
		if m := misses[i]; m != nil && (shown == "" || shieldOf(a) != shown) {
			err := proofFault(name, m.cause, m.said)
			if m.cause == elsewhere {
				err = err.With("leads", texts(all)).With("said", a.String())
			}
			return err
		}
	}
	return nil
}

// permits compares a CAA record with the names of the authority. What follows
// a semicolon are conditions that only the authority can judge.
func permits(r names.CAA, may []string) bool {
	v, _, _ := strings.Cut(r.Value, ";")
	return r.Tag == "issue" && slices.ContainsFunc(may, func(m string) bool { return strings.EqualFold(strings.TrimSpace(v), m) })
}
