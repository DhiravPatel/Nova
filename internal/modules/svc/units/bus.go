package units

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nova-desktop/nova/internal/fault"
)

const (
	dest    = "org.freedesktop.systemd1"
	manager = dbus.ObjectPath("/org/freedesktop/systemd1")
	mgr     = dest + ".Manager."
	props   = "org.freedesktop.DBus.Properties."
)

// Bus is a connection to systemd.
type Bus struct {
	c *dbus.Conn
	// direct: the private socket of systemd, which works without the message
	// bus, for example early in the start of the machine.
	direct bool
}

// Silent is the error for a manager that does not answer.
func Silent(err error) error {
	var f *fault.Fault
	if err == nil || errors.As(err, &f) || errors.Is(err, context.Canceled) {
		return err
	}
	return fault.Spec("SVC-01-E1").WithStatus(503).WithDetail(err.Error())
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// Open connects through the system's message bus. Reading needs no rights.
func Open(ctx context.Context) (*Bus, error) {
	if !exists("/run/systemd/system") {
		return nil, fault.Unsupported("The service manager systemd")
	}
	c, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err != nil {
		return nil, Silent(err)
	}
	return &Bus{c: c}, nil
}

// OpenUser connects to the manager of the present account's own area.
func OpenUser(ctx context.Context) (*Bus, error) {
	dir := "/run/user/" + itoa(os.Getuid())
	if !exists(dir + "/bus") {
		return nil, nil // no own area, or it is asleep
	}
	c, err := dbus.Connect("unix:path="+dir+"/bus", dbus.WithContext(ctx))
	if err != nil {
		return nil, Silent(err)
	}
	return &Bus{c: c}, nil
}

// OpenRoot connects to systemd itself, with root rights and without the
// message bus in between.
func OpenRoot(ctx context.Context) (*Bus, error) {
	const p = "/run/systemd/private"
	if os.Getuid() != 0 || !exists(p) {
		return Open(ctx)
	}
	c, err := dbus.Dial("unix:path="+p, dbus.WithContext(ctx))
	if err != nil {
		return Open(ctx)
	}
	if err := c.Auth([]dbus.Auth{dbus.AuthExternal(itoa(os.Getuid()))}); err != nil {
		c.Close()
		return Open(ctx)
	}
	// If the end of the sign-in and the first call reach systemd in one piece,
	// it answers the call only when something more arrives. So the way is
	// opened with small calls, until one is answered.
	answer := make(chan *dbus.Call, 20)
	for range cap(answer) {
		c.Object(dest, "/").GoWithContext(ctx, "org.freedesktop.DBus.Peer.Ping", 0, answer)
		select {
		case r := <-answer:
			if r.Err == nil {
				return &Bus{c: c, direct: true}, nil
			}
		case <-time.After(100 * time.Millisecond):
			continue
		case <-ctx.Done():
		}
		break
	}
	c.Close()
	return Open(ctx)
}

func itoa(n int) string {
	b := []byte{}
	for {
		b = append(b, byte('0'+n%10))
		if n /= 10; n == 0 {
			break
		}
	}
	slices.Reverse(b)
	return string(b)
}

func (b *Bus) Close()           { _ = b.c.Close() }
func (b *Bus) Conn() *dbus.Conn { return b.c }

func (b *Bus) call(ctx context.Context, p dbus.ObjectPath, method string, args ...any) *dbus.Call {
	return b.c.Object(dest, p).CallWithContext(ctx, method, 0, args...)
}

func noUnit(err error) bool {
	var e dbus.Error
	return errors.As(err, &e) && (e.Name == "org.freedesktop.systemd1.NoSuchUnit" || e.Name == "org.freedesktop.systemd1.LoadFailed" || e.Name == "org.freedesktop.DBus.Error.InvalidArgs" || e.Name == "org.freedesktop.DBus.Error.UnknownObject")
}

// row is one entry of ListUnits.
type row struct {
	Name, Description, Load, Active, Sub, Following string
	Path                                            dbus.ObjectPath
	Job                                             uint32
	JobType                                         string
	JobPath                                         dbus.ObjectPath
}

// Short is a unit without its details.
type Short struct{ Name, Load, Active, Sub string }

// Find lists loaded units, narrowed by states and patterns.
func (b *Bus) Find(ctx context.Context, states, patterns []string) ([]Short, error) {
	var l []row
	if err := b.call(ctx, manager, mgr+"ListUnitsByPatterns", states, patterns).Store(&l); err != nil {
		return nil, Silent(err)
	}
	out := make([]Short, len(l))
	for i, r := range l {
		out[i] = Short{r.Name, r.Load, r.Active, r.Sub}
	}
	return out, nil
}

type file struct{ Path, State string }

// Files lists definitions, also of units that were never loaded.
func (b *Bus) Files(ctx context.Context, patterns []string) (map[string]file, error) {
	var l []file
	if err := b.call(ctx, manager, mgr+"ListUnitFilesByPatterns", []string{}, patterns).Store(&l); err != nil {
		return nil, Silent(err)
	}
	out := map[string]file{}
	for _, f := range l {
		out[f.Path[strings.LastIndexByte(f.Path, '/')+1:]] = f
	}
	return out, nil
}

func get[T any](m map[string]dbus.Variant, k string) (v T) {
	if x, ok := m[k]; ok {
		v, _ = x.Value().(T)
	}
	return v
}

func moment(usec uint64) time.Time {
	if usec == 0 || usec == 1<<64-1 {
		return time.Time{}
	}
	return time.UnixMicro(int64(usec)).UTC()
}

// ErrNoUnit means that nothing has this name.
var ErrNoUnit = errors.New("units: no such unit")

func (b *Bus) all(ctx context.Context, p dbus.ObjectPath, face string) (map[string]dbus.Variant, error) {
	var m map[string]dbus.Variant
	err := b.call(ctx, p, props+"GetAll", dest+"."+face).Store(&m)
	return m, err
}

// Get reads one unit that systemd has in its memory, by any of its names. With
// load it is also read from its file, which does not start anything.
func (b *Bus) Get(ctx context.Context, name string, load bool) (*Unit, error) {
	m := "GetUnit"
	if load {
		m = "LoadUnit"
	}
	var p dbus.ObjectPath
	if err := b.call(ctx, manager, mgr+m, name).Store(&p); err != nil {
		if noUnit(err) {
			return nil, ErrNoUnit
		}
		return nil, Silent(err)
	}
	return b.at(ctx, p)
}

func (b *Bus) at(ctx context.Context, p dbus.ObjectPath) (*Unit, error) {
	m, err := b.all(ctx, p, "Unit")
	if err != nil {
		if noUnit(err) {
			return nil, ErrNoUnit
		}
		return nil, Silent(err)
	}
	u := &Unit{Name: get[string](m, "Id"), Names: get[[]string](m, "Names"), Description: get[string](m, "Description"), Load: get[string](m, "LoadState"),
		Active: get[string](m, "ActiveState"), Sub: get[string](m, "SubState"), File: get[string](m, "FragmentPath"), FileState: get[string](m, "UnitFileState"),
		Since: moment(get[uint64](m, "StateChangeTimestamp")), CanReload: get[bool](m, "CanReload"),
		TriggeredBy: get[[]string](m, "TriggeredBy"), Triggers: get[[]string](m, "Triggers"),
		RequiredBy: get[[]string](m, "RequiredBy"), BoundBy: get[[]string](m, "BoundBy"), ConsistsOf: get[[]string](m, "ConsistsOf"), RequisiteOf: get[[]string](m, "RequisiteOf"),
		Requires: get[[]string](m, "Requires"), Wants: get[[]string](m, "Wants"), BindsTo: get[[]string](m, "BindsTo"),
		Conflicts: get[[]string](m, "Conflicts"), ConflictedBy: get[[]string](m, "ConflictedBy"),
		WantedBy: get[[]string](m, "WantedBy"), DropIns: get[[]string](m, "DropInPaths"), Stale: get[bool](m, "NeedDaemonReload"),
		PropagatesStopTo: get[[]string](m, "PropagatesStopTo"), PropagatesReloadTo: get[[]string](m, "PropagatesReloadTo")}
	for _, k := range []string{"SuccessAction", "FailureAction", "StartLimitAction"} {
		if v := get[string](m, k); v != "" && v != "none" {
			u.Actions = append(u.Actions, v)
		}
	}
	if !strings.HasSuffix(u.Name, ".service") {
		return u, nil
	}
	if m, err = b.all(ctx, p, "Service"); err != nil {
		if noUnit(err) {
			return nil, ErrNoUnit
		}
		return nil, Silent(err)
	}
	u.Type, u.Main, u.Result, u.Restarts = get[string](m, "Type"), get[uint32](m, "MainPID"), get[string](m, "Result"), get[uint32](m, "NRestarts")
	u.Account, u.Group, u.BusName = get[string](m, "User"), get[string](m, "ControlGroup"), get[string](m, "BusName")
	u.ExitCode, u.ExitSignal = int(get[int32](m, "ExecMainStatus")), get[int32](m, "ExecMainCode") >= 2
	u.Began = moment(get[uint64](m, "ExecMainStartTimestamp"))
	u.Ended, u.Limit = moment(get[uint64](m, "ExecMainExitTimestamp")), u.Result == "start-limit-hit"
	if v := get[uint64](m, "MemoryCurrent"); v != 1<<64-1 {
		u.Memory = v
	}
	// Each entry begins with the path of the program. Only this is kept.
	for _, x := range get[[][]any](m, "ExecStart") {
		if len(x) > 0 {
			if s, ok := x[0].(string); ok {
				u.Programs = append(u.Programs, s)
			}
		}
	}
	return u, nil
}

// Services reads all services with their details.
func (b *Bus) Services(ctx context.Context) ([]*Unit, error) {
	var l []row
	if err := b.call(ctx, manager, mgr+"ListUnitsByPatterns", []string{}, []string{"*.service"}).Store(&l); err != nil {
		return nil, Silent(err)
	}
	files, err := b.Files(ctx, []string{"*.service"})
	if err != nil {
		return nil, err
	}
	// systemd answers one question after the other, so asking several at once
	// only saves the ways in between.
	read := func(n int, get func(int) (*Unit, error)) ([]*Unit, error) {
		out, errs := make([]*Unit, n), make([]error, n)
		var wg sync.WaitGroup
		next := make(chan int)
		for range min(n, 8) {
			wg.Go(func() {
				for i := range next {
					out[i], errs[i] = get(i)
				}
			})
		}
		for i := range n {
			next <- i
		}
		close(next)
		wg.Wait()
		for i, err := range errs {
			if errors.Is(err, ErrNoUnit) { // gone in the meantime
				out[i] = nil
			} else if err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	loaded, err := read(len(l), func(i int) (*Unit, error) {
		if l[i].Load == "not-found" { // only mentioned by others
			return nil, nil
		}
		return b.at(ctx, l[i].Path)
	})
	if err != nil {
		return nil, err
	}
	out := make([]*Unit, 0, len(l)+len(files))
	have := map[string]bool{}
	for i, u := range loaded {
		have[l[i].Name] = true
		if u == nil {
			continue
		}
		for _, n := range u.all() {
			have[n] = true
		}
		out = append(out, u)
	}
	var mine []*Unit
	for n, f := range files {
		if have[n] || strings.Contains(n, "@.") || f.State == "alias" || f.State == "bad" {
			continue
		}
		load := "loaded"
		if strings.HasPrefix(f.State, "masked") {
			load = "masked"
		}
		u := &Unit{Name: n, Names: []string{n}, Load: load, Active: "inactive", Sub: "dead", File: f.Path, FileState: f.State}
		out = append(out, u)
		if load == "loaded" && u.GroupOf() == Mine {
			mine = append(mine, u)
		}
	}
	// Definitions that people wrote are also read, because their description
	// is the name that people know. This starts nothing.
	more, err := read(len(mine), func(i int) (*Unit, error) { return b.Get(ctx, mine[i].Name, true) })
	if err != nil {
		return nil, err
	}
	for i, u := range more {
		if u != nil && u.Name == mine[i].Name && u.Load != "not-found" {
			*mine[i] = *u
		}
	}
	slices.SortFunc(out, func(a, b *Unit) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// Subscribe has systemd announce changes on this connection. The channel is
// closed with the connection.
func (b *Bus) Subscribe(ctx context.Context) (chan *dbus.Signal, error) {
	if !b.direct {
		for _, m := range [][]dbus.MatchOption{
			{dbus.WithMatchSender(dest), dbus.WithMatchInterface(dest + ".Manager")},
			{dbus.WithMatchSender(dest), dbus.WithMatchInterface("org.freedesktop.DBus.Properties"), dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchPathNamespace(manager + "/unit")},
		} {
			if err := b.c.AddMatchSignalContext(ctx, m...); err != nil {
				return nil, Silent(err)
			}
		}
	}
	ch := make(chan *dbus.Signal, 1024)
	b.c.Signal(ch)
	if err := b.call(ctx, manager, mgr+"Subscribe").Err; err != nil {
		var e dbus.Error
		if !errors.As(err, &e) || !strings.HasSuffix(e.Name, "AlreadySubscribed") {
			return nil, Silent(err)
		}
	}
	return ch, nil
}

// UnitOfPath turns the place of an object back into the name of its unit.
func UnitOfPath(p dbus.ObjectPath) string {
	s, ok := strings.CutPrefix(string(p), string(manager)+"/unit/")
	if !ok {
		return ""
	}
	var o strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '_' && i+2 < len(s) {
			hi, lo := unhex(s[i+1]), unhex(s[i+2])
			if hi >= 0 && lo >= 0 {
				o.WriteByte(byte(hi<<4 | lo))
				i += 2
				continue
			}
		}
		o.WriteByte(s[i])
	}
	return o.String()
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	}
	return -1
}

// Act starts a job of systemd and waits until it is over. The result is the
// one of systemd: done, failed, canceled, timeout, dependency, skipped.
func (b *Bus) Act(ctx context.Context, method, name string) (string, error) {
	ch, err := b.Subscribe(ctx)
	if err != nil {
		return "", err
	}
	defer b.c.RemoveSignal(ch)
	var job dbus.ObjectPath
	if err := b.call(ctx, manager, mgr+method, name, "replace").Store(&job); err != nil {
		if noUnit(err) {
			return "", ErrNoUnit
		}
		return "", err
	}
	// The announcement can be lost with a full channel, so the job itself is
	// looked at now and then.
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case s, ok := <-ch:
			if !ok {
				return "", Silent(errors.New("the connection ended"))
			}
			if s.Name == mgr+"JobRemoved" && len(s.Body) == 4 && s.Body[1] == job {
				r, _ := s.Body[3].(string)
				return r, nil
			}
		case <-t.C:
			if err := b.call(ctx, job, props+"Get", dest+".Job", "State").Err; err != nil && ctx.Err() == nil {
				select {
				case s := <-ch:
					if s != nil && s.Name == mgr+"JobRemoved" && len(s.Body) == 4 && s.Body[1] == job {
						r, _ := s.Body[3].(string)
						return r, nil
					}
				default:
				}
				u, err := b.Get(ctx, name, true)
				if err != nil {
					return "", err
				}
				if u.Active == "failed" {
					return "failed", nil
				}
				return "done", nil
			}
		}
	}
}

// Queue starts a job without waiting for it.
func (b *Bus) Queue(ctx context.Context, method, name string) error {
	return b.call(ctx, manager, mgr+method, name, "replace").Err
}

// ResetFailed forgets failures and the count of starts.
func (b *Bus) ResetFailed(ctx context.Context, name string) error {
	return b.call(ctx, manager, mgr+"ResetFailedUnit", name).Err
}

// Missing tells whether an error only means that there is no such unit.
func Missing(err error) bool { return errors.Is(err, ErrNoUnit) || noUnit(err) }

// Transient creates a unit that lives only in the memory of systemd, with its
// helpers, and starts it. props and helpers have the forms of the call
// StartTransientUnit. It is used by the safety timer alone.
func (b *Bus) Transient(ctx context.Context, name string, props, helpers any) error {
	ch, err := b.Subscribe(ctx)
	if err != nil {
		return err
	}
	defer b.c.RemoveSignal(ch)
	var job dbus.ObjectPath
	if err := b.call(ctx, manager, mgr+"StartTransientUnit", name, "replace", props, helpers).Store(&job); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case s, ok := <-ch:
			if !ok {
				return errors.New("the connection ended")
			}
			if s.Name == mgr+"JobRemoved" && len(s.Body) == 4 && s.Body[1] == job {
				if r, _ := s.Body[3].(string); r != "done" {
					return &JobError{r}
				}
				return nil
			}
		}
	}
}

// JobError is a job of systemd that did not succeed.
type JobError struct{ Result string }

func (e *JobError) Error() string { return "the unit did not start: " + e.Result }
