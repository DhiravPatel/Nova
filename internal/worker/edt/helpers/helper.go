package helpers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/edt/guest"
	"github.com/nova-desktop/nova/internal/worker/edt/tasks"
	"github.com/nova-desktop/nova/internal/worker/edt/tools"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Phases of a helper and the reasons why it has stopped.
const (
	Off      = "off"
	Starting = "starting"
	Ready    = "ready"

	Idle     = "idle"
	Memory   = "memory"   // it reached its limit
	Pressure = "pressure" // the whole server is short of memory
	Paused   = "paused"   // a build needs the memory
	Person   = "person"
	Crash    = "crash"
	Failed   = "failed" // it could not be started
)

// State is what the status line shows.
type State struct {
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Phase    string `json:"phase"`
	Reason   string `json:"reason,omitempty"`
	MemoryMB int    `json:"memoryMB"`
	LimitMB  int    `json:"limitMB"`
	Detail   string `json:"detail,omitempty"`
	// Triggers are the characters after which proposals are asked for.
	Triggers  []string `json:"triggers"`
	Signature []string `json:"signature"`
}

type key struct{ person, root, part, kind string }

type doc struct {
	text    []uint16
	version int // for the helper
	mine    int // as the browser counts
	users   int
}

// Module holds all helpers of this account.
type Module struct {
	House *guest.House
	Store store
	// Peaks remembers how much memory helpers have needed.
	Peaks string
	// Free replaces the look at the memory of the server, for tests.
	Room  func() (free, total int64)
	Waits func() float64

	mu     sync.Mutex
	all    map[key]*helper
	paused time.Time // until then no helper starts by itself
	loop   bool
}

func Default() *Module {
	return &Module{House: guest.Default(), Store: newStore(), Peaks: filepath.Join(filepath.Dir(unit.Root()), "helpers.json"), Room: guest.Room, Waits: guest.Waits, all: map[key]*helper{}}
}

type helper struct {
	m    *Module
	key  key
	kind Kind
	root string // the folder that it works on

	mu       sync.Mutex
	in       OpenIn
	phase    string
	reason   string
	detail   string
	starting chan struct{}
	g        *guest.Guest
	w        *wire
	limit    int
	memory   int
	peak     int
	docs     map[string]*doc // by path below the project
	subs     map[*sub]bool
	used     time.Time
	alone    time.Time // since when nobody listens
	crashes  []time.Time
	full     bool // wants whole texts
	pull     bool
	prepare  bool
	resolves bool
	triggers []string
	signs    []string
	wrong    map[string][]json.RawMessage // problems as the helper sent them
	timer    *time.Timer
	files    map[safefs.Name]string
	looked   time.Time
	wait     time.Duration
}

func (m *Module) helper(in OpenIn, k Kind) *helper {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := key{in.Person, string(in.Dir), in.Part, k.ID}
	h := m.all[id]
	if h == nil {
		h = &helper{m: m, key: id, kind: k, root: filepath.Join(string(in.Dir), in.Part), phase: Off, docs: map[string]*doc{}, subs: map[*sub]bool{}, wrong: map[string][]json.RawMessage{}}
		m.all[id] = h
	}
	if !m.loop {
		m.loop = true
		go m.watch()
	}
	return h
}

func (h *helper) state() State {
	s := State{Kind: h.kind.ID, Title: h.kind.Title, Phase: h.phase, Reason: h.reason, MemoryMB: h.memory, LimitMB: h.limit, Detail: h.detail, Triggers: h.triggers, Signature: h.signs}
	if s.Triggers == nil {
		s.Triggers = []string{}
	}
	if s.Signature == nil {
		s.Signature = []string{}
	}
	return s
}

// tell sends something to everybody who listens. h.mu is held.
func (h *helper) tell(n News) {
	for s := range h.subs {
		s.put(n)
	}
}

func (h *helper) tellState() { s := h.state(); h.tell(News{State: &s}) }

// budget is the limit in MB: what the person has chosen, or a quarter of the
// free memory, never more than half of the server.
func (m *Module) budget(want int) int {
	free, total := m.Room()
	if total == 0 {
		return cmp.Or(want, 512)
	}
	if want == 0 {
		want = int(free >> 20 / 4)
	}
	return max(128, min(want, int(total>>20/2)))
}

// tight tells whether the server as a whole is short of memory.
func (m *Module) tight() bool {
	free, total := m.Room()
	return total > 0 && free < total/16 || m.Waits() > 20
}

var errOff = fault.New(409, "EDT-HELPER-OFF", "The helper does not run.", "Start it in the status line of the editor.")

// ensure starts the helper if it has only rested. by is true if a person
// wants it now.
func (h *helper) ensure(ctx context.Context, by bool) error {
	h.mu.Lock()
	for h.phase == Starting {
		c := h.starting
		h.mu.Unlock()
		select {
		case <-c:
		case <-ctx.Done():
			return ctx.Err()
		}
		h.mu.Lock()
	}
	defer h.mu.Unlock()
	h.used = time.Now()
	if h.phase == Ready {
		return nil
	}
	if !by {
		h.m.mu.Lock()
		paused := time.Now().Before(h.m.paused)
		h.m.mu.Unlock()
		switch {
		case h.reason == Memory, h.reason == Person, h.reason == Failed, h.reason == Crash && len(h.crashes) >= 3, paused, h.reason == Pressure && h.m.tight():
			return errOff
		}
	} else {
		h.crashes = nil
	}
	c := make(chan struct{})
	h.phase, h.reason, h.detail, h.starting = Starting, "", "", c
	h.limit, h.memory = h.m.budget(h.in.MemoryMB), 0
	h.tellState()
	h.mu.Unlock()
	err := h.start()
	h.mu.Lock()
	close(c)
	if err != nil {
		if h.phase != Starting { // ended while it began, the reason is known
			return err
		}
		f := fault.From(err)
		h.phase, h.reason, h.detail = Off, Failed, strings.TrimSpace(f.Message+"\n"+f.Detail)
		h.tellState()
		return err
	}
	h.phase = Ready
	h.tellState()
	h.again(0)
	return nil
}

func (h *helper) command(in OpenIn) ([]string, map[string]string, []string, error) {
	home, _ := os.UserHomeDir()
	env := tasks.Env(home, in.Bins)
	if h.kind.Env != nil {
		maps.Copy(env, h.kind.Env(h.limit))
	}
	if p := program(h.kind, in.Bins); p != "" {
		return append([]string{p}, h.kind.Command("")...), env, nil, nil
	}
	if !h.m.Store.has(h.kind) {
		return nil, nil, nil, fault.New(409, "EDT-HELPER-ABSENT", "The "+h.kind.Title+" helper is not installed.", "Install it first.")
	}
	dir := h.m.Store.dir(h.kind)
	cmd := h.kind.Command(dir)
	if h.kind.Node {
		n := node(in.Bins)
		if n == "" {
			return nil, nil, nil, fault.New(409, "EDT-HELPER-NODE", "The "+h.kind.Title+" helper needs Node.js.", "Install it in Runtimes.")
		}
		// Node gives memory back before the kernel has to end it.
		cmd = append([]string{n, "--max-old-space-size=" + itoa(max(96, h.limit*3/4))}, cmd...)
	}
	return cmd, env, []string{dir}, nil
}

func (h *helper) start() error {
	h.mu.Lock()
	in := h.in
	cmd, env, read, err := h.command(in)
	limit := h.limit
	h.mu.Unlock()
	if err != nil {
		return err
	}
	tmp := ""
	spec := guest.Spec{ID: guest.NewID("help"), Title: h.kind.Title + " helper", Dir: h.root, Command: cmd, Env: env, Memory: int64(limit) << 20}
	if !h.kind.Free && unit.CanConfine() {
		// It reads the project and writes nothing but its own cache.
		if tmp, err = os.MkdirTemp("", "nova-help-"); err != nil {
			return err
		}
		env["HOME"], env["TMPDIR"], env["XDG_CACHE_HOME"] = tmp, tmp, tmp
		spec.Sandbox = &unit.Sandbox{Must: true, Read: append(append(tools.Around(string(in.Dir), in.Bins), read...), filepath.Dir(filepath.Dir(cmd[0]))), Write: []string{tmp, "/dev"}}
	}
	clean := func() {
		if tmp != "" {
			_ = os.RemoveAll(tmp)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	g, err := h.m.House.Start(ctx, spec)
	if err != nil {
		clean()
		return err
	}
	w := newWire(g.In, g.Out)
	w.heard, w.asked = h.heard, h.asked
	go w.run()
	h.mu.Lock()
	h.g, h.w = g, w
	h.mu.Unlock()
	go func() {
		<-w.done
		h.ended(g)
		clean()
	}()
	uri := uriOf(h.root)
	var a struct {
		Capabilities struct {
			Sync       json.RawMessage `json:"textDocumentSync"`
			Completion struct {
				Triggers []string `json:"triggerCharacters"`
				Resolve  bool     `json:"resolveProvider"`
			} `json:"completionProvider"`
			Signature struct {
				Triggers []string `json:"triggerCharacters"`
			} `json:"signatureHelpProvider"`
			Diagnostic json.RawMessage `json:"diagnosticProvider"`
			Rename     json.RawMessage `json:"renameProvider"`
		} `json:"capabilities"`
	}
	if err := w.ask(ctx, "initialize", map[string]any{"processId": nil, "clientInfo": map[string]any{"name": "NOVA"}, "rootUri": uri, "rootPath": h.root, "workspaceFolders": []any{map[string]any{"uri": uri, "name": filepath.Base(h.root)}}, "capabilities": abilities}, &a); err != nil {
		if errors.Is(err, errGone) {
			return fault.New(502, "EDT-HELPER-START", "The "+h.kind.Title+" helper ended while it was starting.", "Open the details.").WithDetail(g.Said(10))
		}
		g.Stop()
		return fault.New(502, "EDT-HELPER-START", "The "+h.kind.Title+" helper did not answer.", "Try again, or work without it.").WithDetail(err.Error())
	}
	_ = w.tell("initialized", map[string]any{})
	h.mu.Lock()
	defer h.mu.Unlock()
	c := a.Capabilities
	var kind int
	var long struct {
		Change int `json:"change"`
	}
	if json.Unmarshal(c.Sync, &kind) != nil {
		_ = json.Unmarshal(c.Sync, &long)
		kind = long.Change
	}
	yes := func(b json.RawMessage) bool { return len(b) > 0 && string(b) != "null" && string(b) != "false" }
	h.full, h.pull, h.resolves = kind != 2, yes(c.Diagnostic), c.Completion.Resolve
	h.prepare = strings.Contains(string(c.Rename), "prepareProvider\":true") || strings.Contains(string(c.Rename), "prepareProvider\": true")
	h.triggers, h.signs = c.Completion.Triggers, c.Signature.Triggers
	h.files = nil
	for p, d := range h.docs {
		h.show(w, p, d)
	}
	return nil
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

var abilities = map[string]any{
	"general": map[string]any{"positionEncodings": []string{"utf-16"}},
	"textDocument": map[string]any{
		"synchronization":    map[string]any{"didSave": false},
		"publishDiagnostics": map[string]any{"versionSupport": true, "tagSupport": map[string]any{"valueSet": []int{1, 2}}},
		"diagnostic":         map[string]any{},
		"completion": map[string]any{"contextSupport": true, "completionItem": map[string]any{"snippetSupport": true, "deprecatedSupport": true, "labelDetailsSupport": true, "documentationFormat": []string{"markdown", "plaintext"},
			"resolveSupport": map[string]any{"properties": []string{"documentation", "detail", "additionalTextEdits"}}}},
		"hover":         map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
		"signatureHelp": map[string]any{"signatureInformation": map[string]any{"documentationFormat": []string{"markdown", "plaintext"}, "parameterInformation": map[string]any{"labelOffsetSupport": true}, "activeParameterSupport": true}},
		"definition":    map[string]any{"linkSupport": true},
		"references":    map[string]any{},
		"rename":        map[string]any{"prepareSupport": true},
		"codeAction": map[string]any{"isPreferredSupport": true, "dataSupport": true, "resolveSupport": map[string]any{"properties": []string{"edit"}},
			"codeActionLiteralSupport": map[string]any{"codeActionKind": map[string]any{"valueSet": []string{"quickfix", "source.organizeImports", "source.fixAll"}}}},
	},
	"workspace": map[string]any{"configuration": true, "workspaceFolders": true, "applyEdit": false, "workspaceEdit": map[string]any{"documentChanges": true}, "didChangeWatchedFiles": map[string]any{"dynamicRegistration": true}, "diagnostics": map[string]any{"refreshSupport": true}},
}

// asked answers what helpers want to know. They may not change anything.
func (h *helper) asked(method string, params json.RawMessage) any {
	switch method {
	case "workspace/configuration":
		var p struct {
			Items []struct {
				Section string `json:"section"`
			} `json:"items"`
		}
		_ = json.Unmarshal(params, &p)
		out := make([]any, len(p.Items))
		for i, x := range p.Items {
			out[i] = h.setting(x.Section)
		}
		return out
	case "workspace/workspaceFolders":
		return []any{map[string]any{"uri": uriOf(h.root), "name": filepath.Base(h.root)}}
	case "workspace/applyEdit":
		return map[string]any{"applied": false, "failureReason": "The person decides about changes."}
	case "workspace/diagnostic/refresh":
		h.mu.Lock()
		h.again(100 * time.Millisecond)
		h.mu.Unlock()
		return nil
	case "client/registerCapability", "client/unregisterCapability", "window/workDoneProgress/create", "window/showMessageRequest",
		"workspace/semanticTokens/refresh", "workspace/inlayHint/refresh", "workspace/codeLens/refresh", "workspace/inlineValue/refresh", "workspace/foldingRange/refresh":
		return nil
	}
	return errUnknown
}

func (h *helper) setting(section string) any {
	if h.kind.ID != "python" {
		return nil
	}
	h.mu.Lock()
	bins := h.in.Bins
	h.mu.Unlock()
	switch section {
	case "python":
		if p := find("python3", append(slices.Clone(bins), "/usr/local/bin", "/usr/bin")); p != "" {
			return map[string]any{"pythonPath": p}
		}
	case "python.analysis":
		return map[string]any{"diagnosticMode": "openFilesOnly", "autoImportCompletions": true, "useLibraryCodeForTypes": true}
	}
	return map[string]any{}
}

// heard takes what the helper says by itself.
func (h *helper) heard(method string, params json.RawMessage) {
	if method != "textDocument/publishDiagnostics" {
		return
	}
	var p struct {
		URI     string            `json:"uri"`
		Version *int              `json:"version"`
		Items   []json.RawMessage `json:"diagnostics"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	path := relative(h.key.root, pathOf(p.URI))
	if path == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if d := h.docs[string(path)]; d != nil && p.Version != nil && *p.Version != d.version {
		return // about an older text
	}
	h.problems(string(path), p.Items)
}

// problems keeps and tells what is wrong in a file. h.mu is held.
func (h *helper) problems(path string, items []json.RawMessage) {
	if len(items) == 0 && len(h.wrong[path]) == 0 && h.docs[path] == nil {
		return
	}
	if len(items) > 1000 {
		items = items[:1000]
	}
	h.wrong[path] = items
	out := Problems{Path: safefs.Name(path), Items: []Problem{}}
	if d := h.docs[path]; d != nil {
		out.Version = d.mine
	}
	for _, b := range items {
		var x struct {
			Range    Range           `json:"range"`
			Severity int             `json:"severity"`
			Code     json.RawMessage `json:"code"`
			Source   string          `json:"source"`
			Message  string          `json:"message"`
			Tags     []int           `json:"tags"`
		}
		if json.Unmarshal(b, &x) != nil {
			continue
		}
		p := Problem{Range: x.Range, Severity: "error", Message: short(x.Message, 2000), Code: strings.Trim(string(x.Code), `"`), Source: cmp.Or(x.Source, h.kind.ID), Unused: slices.Contains(x.Tags, 1)}
		switch x.Severity {
		case 2:
			p.Severity = "warning"
		case 3, 4:
			p.Severity = "info"
		}
		out.Items = append(out.Items, p)
	}
	h.tell(News{Problems: &out})
}

// again asks for the problems of the open files after a moment, if the helper
// waits for that. h.mu is held.
func (h *helper) again(after time.Duration) {
	if !h.pull || h.phase != Ready {
		return
	}
	if h.timer != nil {
		h.timer.Stop()
	}
	h.timer = time.AfterFunc(after, h.fetch)
}

func (h *helper) fetch() {
	h.mu.Lock()
	w := h.w
	type one struct {
		path    string
		version int
	}
	var l []one
	for p, d := range h.docs {
		l = append(l, one{p, d.version})
	}
	h.mu.Unlock()
	// What changed last comes first.
	slices.SortFunc(l, func(a, b one) int { return cmp.Or(b.version-a.version, cmp.Compare(a.path, b.path)) })
	for _, x := range l[:min(len(l), 20)] {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		var r struct {
			Kind  string            `json:"kind"`
			Items []json.RawMessage `json:"items"`
		}
		err := w.ask(ctx, "textDocument/diagnostic", map[string]any{"textDocument": map[string]any{"uri": uriOf(filepath.Join(h.key.root, x.path))}}, &r)
		cancel()
		if errors.Is(err, errGone) {
			return
		}
		h.mu.Lock()
		if d := h.docs[x.path]; err == nil && d != nil && d.version == x.version && r.Kind != "unchanged" {
			h.problems(x.path, r.Items)
		}
		h.mu.Unlock()
	}
}

// show tells the helper about an open text. h.mu is held.
func (h *helper) show(w *wire, path string, d *doc) {
	_ = w.tell("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": uriOf(filepath.Join(h.key.root, path)), "languageId": languageID(path), "version": d.version, "text": string(utf16.Decode(d.text))}})
}

func (h *helper) ready() (*wire, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.used = time.Now()
	return h.w, h.phase == Ready
}

// halt ends the helper for a reason.
func (h *helper) halt(reason string) {
	h.mu.Lock()
	for h.phase == Starting {
		c := h.starting
		h.mu.Unlock()
		<-c
		h.mu.Lock()
	}
	g := h.g
	if h.phase != Ready || g == nil {
		if reason == Person {
			h.phase, h.reason = Off, Person
			h.tellState()
		}
		h.mu.Unlock()
		return
	}
	h.phase, h.reason = Off, reason
	h.keepPeak()
	h.tellState()
	h.g = nil
	h.mu.Unlock()
	g.Stop()
}

// ended is called when the helper is gone, for whatever reason.
func (h *helper) ended(g *guest.Guest) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st := g.Over(ctx)
	h.mu.Lock()
	mine := h.g == g // otherwise halt did it
	if mine {
		h.g = nil
		if h.phase == Ready || h.phase == Starting {
			h.phase, h.reason = Off, Crash
			if st.Reason == unit.ByMemory {
				h.reason, h.memory = Memory, h.limit
			} else {
				h.detail = g.Said(10)
				now := time.Now()
				h.crashes = append(slices.DeleteFunc(h.crashes, func(t time.Time) bool { return now.Sub(t) > 5*time.Minute }), now)
			}
			h.keepPeak()
			h.tellState()
		}
	}
	h.mu.Unlock()
	if mine {
		g.Stop()
	}
}

// keepPeak remembers the need for the next question. h.mu is held.
func (h *helper) keepPeak() {
	if h.peak = max(h.peak, h.memory); h.peak == 0 {
		return
	}
	h.m.mu.Lock()
	defer h.m.mu.Unlock()
	all := h.m.peaks()
	all[h.key.root+"\x00"+h.kind.ID] = h.peak
	for k := range all {
		if len(all) <= 200 {
			break
		}
		delete(all, k)
	}
	if b, err := json.Marshal(all); err == nil {
		_ = os.MkdirAll(filepath.Dir(h.m.Peaks), 0o700)
		_, _ = safefs.WriteFile(safefs.Name(h.m.Peaks), strings.NewReader(string(b)), safefs.WriteOptions{Mode: 0o600})
	}
}

func (m *Module) peaks() map[string]int {
	out := map[string]int{}
	if b, err := os.ReadFile(m.Peaks); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// watch looks after all helpers while there are any: what they use, whether
// somebody needs them, and how the server as a whole is doing.
func (m *Module) watch() {
	for {
		time.Sleep(time.Second)
		m.mu.Lock()
		l := slices.Collect(maps.Values(m.all))
		if len(l) == 0 {
			m.loop = false
			m.mu.Unlock()
			return
		}
		paused := time.Now().Before(m.paused)
		m.mu.Unlock()
		m.round(l, paused, m.tight())
	}
}

func (m *Module) round(l []*helper, paused, tight bool) {
	var largest *helper
	most := -1
	for _, h := range l {
		h.mu.Lock()
		g, now := h.g, time.Now()
		if g == nil || h.phase != Ready {
			if len(h.subs) == 0 && now.Sub(h.alone) > time.Minute && h.phase == Off {
				m.mu.Lock()
				delete(m.all, h.key)
				m.mu.Unlock()
			}
			h.mu.Unlock()
			continue
		}
		used, peak := g.Memory()
		mb := int(used >> 20)
		h.peak = max(h.peak, int(peak>>20))
		if d := mb - h.memory; d > 4 || d < -4 {
			h.memory = mb
			h.tellState()
		}
		idle := now.Sub(h.used) > time.Duration(h.in.IdleMinutes)*time.Minute || len(h.subs) == 0 && now.Sub(h.alone) > time.Minute
		h.mu.Unlock()
		switch {
		case paused:
			h.halt(Paused)
		case idle:
			h.halt(Idle)
		default:
			if mb > most {
				largest, most = h, mb
			}
			h.changes()
		}
	}
	if tight && largest != nil {
		largest.halt(Pressure)
	}
}

// changes tells the helper which files were changed by others.
func (h *helper) changes() {
	h.mu.Lock()
	if time.Since(h.looked) < max(3*time.Second, h.wait) || len(h.subs) == 0 {
		h.mu.Unlock()
		return
	}
	h.looked = time.Now()
	before, w := h.files, h.w
	h.mu.Unlock()
	d, err := safefs.Open(safefs.Name(h.root))
	if err != nil {
		return
	}
	defer d.Close()
	now, took := tasks.Snapshot(context.Background(), d)
	h.mu.Lock()
	h.files, h.wait = now, 20*took
	h.mu.Unlock()
	if before == nil {
		return
	}
	l := []any{}
	add := func(p safefs.Name, kind int) {
		if len(l) < 500 {
			l = append(l, map[string]any{"uri": uriOf(filepath.Join(h.root, string(p))), "type": kind})
		}
	}
	for p, v := range now {
		if old, ok := before[p]; !ok {
			add(p, 1)
		} else if old != v {
			add(p, 2)
		}
	}
	for p := range before {
		if _, ok := now[p]; !ok {
			add(p, 3)
		}
	}
	if len(l) > 0 {
		_ = w.tell("workspace/didChangeWatchedFiles", map[string]any{"changes": l})
		h.mu.Lock()
		h.again(300 * time.Millisecond)
		h.mu.Unlock()
	}
}

// Pause ends all helpers for a while, because something important needs the
// memory. 0 lets them come back.
func (m *Module) Pause(d time.Duration) {
	m.mu.Lock()
	m.paused = time.Now().Add(min(max(d, 0), time.Hour))
	l := slices.Collect(maps.Values(m.all))
	m.mu.Unlock()
	if d > 0 {
		for _, h := range l {
			h.halt(Paused)
		}
		return
	}
	for _, h := range l {
		h.mu.Lock()
		back := h.reason == Paused && len(h.subs) > 0
		h.mu.Unlock()
		if back {
			go func() { _ = h.ensure(context.Background(), false) }()
		}
	}
}
