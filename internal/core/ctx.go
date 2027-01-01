package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/ticket"
)

// Ctx accompanies one wish.
type Ctx struct {
	context.Context
	K       *Kernel
	Person  *Person  // nil before the sign-in and on the console
	Session *Session // nil in jobs
	Meta    Meta
	Action  Action
	Target  Object
	After   *int64 // last number the browser has seen, for streams

	token      string
	auditID    string
	newSession *NewSession
	device     string
	clear      bool
	recorded   bool      // the intention is in the audit log, so the result follows
	begun      time.Time // of a wish; zero in a stream
	stream     *openStream
	done       func() // of a program, see Kernel.Programs
	allowance  *Allowance

	mu   sync.Mutex
	note Data
}

// Token is the cookie value; only IAM needs it.
func (c *Ctx) Token() string { return c.token }

// SetSession gives the browser a new session cookie. Only IAM uses it.
func (c *Ctx) SetSession(token string, maxAge time.Duration) {
	c.newSession, c.clear = &NewSession{token, maxAge}, false
}

// ClearSession removes the session cookie from the browser.
func (c *Ctx) ClearSession() { c.newSession, c.clear = nil, true }

// SetDevice marks the browser as known, so that guessing by others does not
// slow it down. The mark gives no rights. Only IAM uses it.
func (c *Ctx) SetDevice(token string) { c.device = token }

// over gives back what Kernel.Programs counted, once.
func (c *Ctx) over() {
	if fn := c.done; fn != nil {
		c.done = nil
		fn()
	}
}

// Companion is the beginning of the name that the command-line companion gives
// itself. It is only noted and decides nothing.
const Companion = "nova-companion/"

// Way says how a program came, if it is known.
func (m Meta) Way() string {
	if strings.HasPrefix(m.Agent, Companion) {
		return "companion"
	}
	return ""
}

// Record writes an audit entry by itself, for actions that the kernel does not
// record because strangers could fill the log with them. phase is "intent",
// "done", "refused" or "failed".
func (c *Ctx) Record(phase string, d Data) error { return c.K.audit(c, phase, d) }

// With is the same wish with another context, for example to let a part report
// what it did after its job was stopped.
func (c *Ctx) With(ctx context.Context) *Ctx {
	return &Ctx{Context: ctx, K: c.K, Person: c.Person, Session: c.Session, Meta: c.Meta, Action: c.Action, Target: c.Target, auditID: c.auditID, begun: c.begun, stream: c.stream}
}

// Note adds a fact to the audit entry. Never a secret, never content.
func (c *Ctx) Note(key string, v any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.note == nil {
		c.note = Data{}
	}
	c.note[key] = v
}

func (c *Ctx) notes() Data {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := Data{}
	maps.Copy(d, c.note)
	return d
}

// Emit announces an event about the target of the wish.
func (c *Ctx) Emit(name string, d Data) { c.EmitFor(name, c.Target, d) }

func (c *Ctx) EmitFor(name string, o Object, d Data) {
	if d == nil {
		d = Data{}
	}
	if c.Person != nil {
		d["by"] = c.Person.Name
	}
	c.K.Events.emit(c.K.ctx, Event{Name: name, Object: o, Data: d})
}

// Can tells whether the person holds a permission at least somewhere. Ask May
// before something happens to an object.
func (c *Ctx) Can(permission string) bool {
	if d, done := basic(c.Person, permission, Object{}); done {
		return d.Allowed
	}
	return somewhere(c.Person, permission, c.moment())
}

// Part is another process of NOVA as seen from one wish.
type Part struct {
	audience, account, title string
	dial                     rpc.Dialer
}

func (c *Ctx) Worker() Part {
	acc := ""
	if c.Person != nil {
		acc = c.Person.Account
	}
	return Part{audience: "worker", account: acc, title: "Your session worker", dial: c.K.workerDial(acc)}
}

// WorkerOf is the worker of any account, for work that NOVA does for a thing
// and not for a person, such as copying the files of a project. The caller has
// decided that this is allowed; a worker can do whatever its account can.
func (c *Ctx) WorkerOf(account string) Part {
	return Part{audience: "worker", account: account, title: "The session worker of “" + account + "”", dial: c.K.workerDial(account)}
}

func (c *Ctx) Helper() Part {
	return Part{audience: "helper", title: "The privileged helper", dial: c.K.dials.Helper}
}

func (c *Ctx) Broker() Part {
	return Part{audience: "broker", title: "The engine broker", dial: c.K.dials.Broker}
}

// System is a context for work that NOVA does by itself. feature names why.
func (k *Kernel) System(ctx context.Context, action, feature string) *Ctx {
	return &Ctx{Context: ctx, K: k, Action: Action{Name: action, Feature: feature, Risk: Change}, auditID: NewID()}
}

// ForPerson is a context for background work with the rights of a person.
func (k *Kernel) ForPerson(ctx context.Context, person, action, feature string) (*Ctx, error) {
	p, err := k.IDs.Person(ctx, person)
	if err != nil {
		return nil, err
	}
	if p.State != "active" {
		return nil, ErrWithdrawn
	}
	c := k.System(ctx, action, feature)
	c.Person = p
	return c, nil
}

// OpStartWorker is the helper's operation "Start a Session Worker for an
// account".
const OpStartWorker = "session.start"

type StartWorker struct {
	Account string `json:"account"`
}

// workerDial connects to a Session Worker and has it started if it is absent.
func (k *Kernel) workerDial(account string) rpc.Dialer {
	return func(ctx context.Context) (net.Conn, error) {
		if account == "" {
			return nil, fault.New(409, "NO-ACCOUNT", "Your identity is not linked to a Linux account yet.", "Ask an administrator to link one.")
		}
		dial := k.dials.Worker(account)
		conn, err := dial(ctx)
		if err == nil || k.dials.Helper == nil {
			return conn, err
		}
		c := k.System(ctx, "session.start-worker", "IAM-01")
		if _, err := Call[struct{}](c, c.Helper(), OpStartWorker, StartWorker{account}); err != nil {
			return nil, err
		}
		for wait := 20 * time.Millisecond; ; wait *= 2 {
			if conn, err = dial(ctx); err == nil || wait > time.Second {
				return conn, err
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
		}
	}
}

// Open starts an operation with a stream in another part.
func Open(c *Ctx, p Part, op string, in any) (*rpc.Call, error) {
	if p.dial == nil {
		return nil, fault.Unavailable(p.title)
	}
	params, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	// The connection comes first: starting a worker may take longer than a
	// ticket lives.
	conn, err := p.dial(c)
	if err != nil {
		var f *fault.Fault
		if errors.As(err, &f) {
			return nil, f
		}
		if c.Err() != nil {
			return nil, c.Err()
		}
		return nil, fault.Unavailable(p.title).WithDetail(err.Error())
	}
	cl := ticket.Claims{Audience: p.audience, Op: op, Account: p.account, Audit: c.auditID, Person: "nova"}
	if c.Person != nil {
		cl.Person = c.Person.ID
	}
	t, err := c.K.issuer.Issue(cl, params)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return rpc.Open(c, func(context.Context) (net.Conn, error) { return conn, nil }, rpc.Request{Op: op, Ticket: t, Params: params})
}

// Call runs an operation with one answer in another part.
func Call[Out any](c *Ctx, p Part, op string, in any) (out Out, err error) {
	call, err := Open(c, p, op, in)
	if err != nil {
		return out, err
	}
	defer call.Close()
	raw, err := call.Result()
	if err != nil {
		if c.Err() != nil {
			err = c.Err()
		}
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("answer of %s: %w", op, err)
	}
	return out, nil
}

// Pipe passes a stream of another part on to the browser and back.
func Pipe(call *rpc.Call, s *rpc.Stream) error {
	defer call.Close()
	go func() {
		for {
			f, err := s.Recv()
			if err != nil {
				_ = call.CloseSend()
				return
			}
			if f.Message != nil {
				err = call.Send(f.Message)
			} else {
				_, err = call.Write(f.Data)
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		f, err := call.Recv()
		if err != nil {
			return err
		}
		if f.Message != nil {
			err = s.Send(f.Message)
		} else {
			_, err = s.Write(f.Data)
		}
		if err != nil {
			return err
		}
	}
}
