package wire

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/db"
)

// testTime is less than the five seconds of the specification, because the
// answer also has to get back.
const testTime = 4500 * time.Millisecond

type trial struct {
	db.Test
	start time.Time
}

var steps = []string{db.StepVia, db.StepName, db.StepPort, db.StepTLS, db.StepAccount, db.StepDatabase}

func (t *trial) add(state, detail string, took time.Duration) {
	t.Steps = append(t.Steps, db.Step{Name: steps[len(t.Steps)], State: state, Detail: detail, TookMs: took.Milliseconds()})
	t.start = time.Now()
}

func (t *trial) ok(detail string)   { t.add("ok", detail, time.Since(t.start)) }
func (t *trial) skip(detail string) { t.add("skipped", detail, 0) }

// fail ends the test: what comes later cannot be known.
func (t *trial) fail(err error) db.Test {
	f := db.Failed(err)
	if f == nil {
		f = &db.Failure{Class: db.FailOther, Message: short(err.Error())}
	}
	t.Failure = f
	t.add("failed", f.Message, time.Since(t.start))
	for len(t.Steps) < len(steps) {
		t.skip("")
	}
	return t.Test
}

// Test takes the way apart and names the first step that fails.
func Test(ctx context.Context, a db.Address) db.Test {
	ctx, cancel := context.WithTimeout(ctx, testTime)
	defer cancel()
	t := &trial{start: time.Now()}
	w, err := newWay(a)
	if err != nil {
		// The step that the wrong part belongs to.
		at := map[string]int{db.FailName: 1, db.FailPort: 2, db.FailTLS: 3}
		n, ok := at[db.Failed(err).Class]
		if !ok {
			n = 4
		}
		for len(t.Steps) < n {
			t.skip("")
		}
		return t.fail(err)
	}
	defer w.close()

	if a.Via == nil {
		t.skip("")
	} else if err := w.open(ctx); err != nil {
		var h *hostKeyError
		if errors.As(err, &h) {
			t.HostKey = h.key
			m := "the key of this machine is not known yet"
			if a.Via.HostKey != "" {
				m = "the machine shows another key than the known one"
			}
			err = &db.Failure{Class: db.FailHostKey, Message: m}
		}
		return t.fail(err)
	} else {
		t.ok(a.Via.Host)
	}

	if _, err := netip.ParseAddr(a.Host); err == nil {
		t.skip(a.Host)
	} else if w.ssh != nil {
		t.skip("looked up by the machine in between")
	} else {
		l, err := net.DefaultResolver.LookupHost(ctx, a.Host)
		if err != nil {
			f := reach(err)
			if f == nil {
				f = &db.Failure{Class: db.FailName, Message: "the name could not be looked up"}
			}
			return t.fail(f)
		}
		t.ok(strings.Join(l[:min(len(l), 4)], ", "))
	}

	c, err := w.dial(ctx, w.target)
	if err != nil {
		f := reach(err)
		if f == nil {
			f = &db.Failure{Class: db.FailPort, Message: "the port does not answer"}
		}
		if f.Class == db.FailName { // found out over there
			t.Steps = t.Steps[:1]
		}
		return t.fail(f)
	}
	port := time.Since(t.start)
	begun := time.Now()
	w.ready = c // one connection only: some databases count those that end early
	e, err := w.engine(ctx)
	version, at, _ := w.cert.state()
	if err != nil {
		f := db.Failed(err)
		if c.(*line).got.Load() == 0 && (f.Class == db.FailConnection || f.Class == db.FailTimeout) {
			t.start = begun
			return t.fail(&db.Failure{Class: db.FailPort, Message: "something answers at this port, but no database of this kind"})
		}
		t.add("ok", c.RemoteAddr().String(), port)
		t.start = begun
		if f.Class == db.FailTLS {
			t.Certificate, t.Fingerprint = w.cert.unknown()
		}
		if w.tls != nil && (f.Class == db.FailTLS || f.Class == db.FailNoTLS || version == "") {
			return t.fail(f)
		}
		t.encryption(version, at)
		// Both databases look at the account first and at the database then.
		if f.Class == db.FailDatabase || f.Code == "42501" || f.Code == "1044" {
			t.ok(a.User)
		}
		return t.fail(f)
	}
	h := e.Hello()
	e.Close()
	t.add("ok", c.RemoteAddr().String(), port)
	t.start = begun
	t.encryption(version, at)
	t.ok(h.User)
	t.ok(h.Database)
	t.Hello = &h
	return t.Test
}

func (t *trial) encryption(version string, at time.Time) {
	if version == "" {
		start := t.start
		t.skip("")
		t.start = start
		return
	}
	t.add("ok", version, at.Sub(t.start))
	t.start = at
}
