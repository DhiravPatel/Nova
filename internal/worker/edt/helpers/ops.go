package helpers

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/edt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type LookIn struct {
	Dir  safefs.Name `json:"dir"`
	Bins []string    `json:"bins,omitempty"`
}

// Offer is a helper as the editor offers it.
type Offer struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Exts      []string `json:"exts"`
	Installed bool     `json:"installed"`
	// Download is the size of what would be fetched, From where it lies.
	Download int64  `json:"download,omitempty"`
	From     string `json:"from,omitempty"`
	Version  string `json:"version,omitempty"`
	// Missing: node, or program if it can only be installed by hand.
	Missing string `json:"missing,omitempty"`
	NeedMB  int    `json:"needMB"`
	State   *State `json:"state,omitempty"`
}

type LookOut struct {
	Helpers []Offer `json:"helpers"`
	FreeMB  int     `json:"freeMB"`
	TotalMB int     `json:"totalMB"`
	// BudgetMB is what a helper would get without a choice.
	BudgetMB int `json:"budgetMB"`
}

// Look tells which helpers there are. Nothing is started or fetched.
func (m *Module) Look(in LookIn, person string) LookOut {
	free, total := m.Room()
	out := LookOut{Helpers: []Offer{}, FreeMB: int(free >> 20), TotalMB: int(total >> 20), BudgetMB: m.budget(0)}
	m.mu.Lock()
	peaks := m.peaks()
	running := map[string]*helper{}
	for k, h := range m.all {
		if k.person == person && k.root == string(in.Dir) {
			running[k.kind] = h
		}
	}
	m.mu.Unlock()
	for _, k := range Kinds {
		o := Offer{ID: k.ID, Title: k.Title, Exts: k.Exts, NeedMB: cmp.Or(peaks[string(in.Dir)+"\x00"+k.ID], k.Need)}
		switch f, ok := k.file(); {
		case m.Store.has(k), program(k, in.Bins) != "":
			o.Installed = true
		case ok:
			o.Download, o.From, o.Version = f.Size, registry, k.Package.Version
		default:
			o.Missing = "program"
		}
		if k.Node && node(in.Bins) == "" {
			o.Missing = "node"
		}
		if h := running[k.ID]; h != nil {
			h.mu.Lock()
			s := h.state()
			h.mu.Unlock()
			o.State = &s
		}
		out.Helpers = append(out.Helpers, o)
	}
	return out
}

type InstallIn struct {
	Kind string `json:"kind"`
}

type Step struct {
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
}

// OpenIn begins the use of a helper.
type OpenIn struct {
	Person string      `json:"person"`
	Dir    safefs.Name `json:"dir"`
	// Part limits the helper to a folder of the project.
	Part        string   `json:"part,omitempty"`
	Kind        string   `json:"kind"`
	MemoryMB    int      `json:"memoryMB"` // 0: a quarter of the free memory
	IdleMinutes int      `json:"idleMinutes"`
	Bins        []string `json:"bins,omitempty"`
}

// Say is a message of the browser.
type Say struct {
	// Do: open, change, close, ask, start or stop.
	Do      string `json:"do"`
	Path    string `json:"path,omitempty"` // below the project
	Version int    `json:"version,omitempty"`
	// Text is the whole text, Edits are changes one after the other, after
	// which the text has Size units.
	Text  *string    `json:"text,omitempty"`
	Edits []edt.Edit `json:"edits,omitempty"`
	Size  int        `json:"size,omitempty"`

	ID   int    `json:"id,omitempty"`
	What string `json:"what,omitempty"` // complete, details, hover, signature, define, uses, rename, actions, act
	At   Pos    `json:"at,omitzero"`
	End  Pos    `json:"end,omitzero"`
	// Word is what is typed already, Key the character that started it.
	Word     string `json:"word,omitempty"`
	Key      string `json:"key,omitempty"`
	N        int    `json:"n,omitempty"`
	Name     string `json:"name,omitempty"`
	MemoryMB int    `json:"memoryMB,omitempty"`
}

type Problem struct {
	Range    Range  `json:"range"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	Code     string `json:"code,omitempty"`
	Source   string `json:"source"`
	Unused   bool   `json:"unused,omitempty"`
}

type Problems struct {
	Path    safefs.Name `json:"path"`
	Version int         `json:"version,omitempty"`
	Items   []Problem   `json:"items"`
}

type Place struct {
	// Path is below the project, or absolute if it lies outside.
	Path  safefs.Name `json:"path"`
	Range Range       `json:"range"`
	Text  string      `json:"text"`
	Dep   bool        `json:"dep,omitempty"`
}

type Param struct {
	From int    `json:"from"`
	To   int    `json:"to"`
	Docs string `json:"docs,omitempty"`
}

type Signature struct {
	Label  string  `json:"label"`
	Docs   string  `json:"docs,omitempty"`
	Params []Param `json:"params"`
}

type Action struct {
	N         int    `json:"n"`
	Title     string `json:"title"`
	Preferred bool   `json:"preferred,omitempty"`
}

// Answer is the reply to a question; only the fitting field is set.
type Answer struct {
	ID         int            `json:"id"`
	Error      string         `json:"error,omitempty"`
	Items      []Item         `json:"items,omitempty"`
	Incomplete bool           `json:"incomplete,omitempty"`
	Item       *Item          `json:"item,omitempty"`
	Text       string         `json:"text,omitempty"`
	Range      *Range         `json:"range,omitempty"`
	Signatures []Signature    `json:"signatures,omitempty"`
	Active     int            `json:"active,omitempty"`
	Param      int            `json:"param,omitempty"`
	Places     []Place        `json:"places,omitempty"`
	Files      []edt.EditFile `json:"files,omitempty"`
	Actions    []Action       `json:"actions,omitempty"`
}

// News is a message to the browser.
type News struct {
	State    *State    `json:"state,omitempty"`
	Problems *Problems `json:"problems,omitempty"`
	Answer   *Answer   `json:"answer,omitempty"`
	// Again: the text of this file is needed completely.
	Again string `json:"again,omitempty"`
}

const (
	textMax = 1 << 20
	docsMax = 100
)

// sub is one window that listens.
type sub struct {
	h    *helper
	out  chan News
	gone context.CancelFunc
	open map[string]bool

	mu    sync.Mutex
	items []json.RawMessage
	acts  []json.RawMessage
}

// put never waits: a browser that does not read loses the connection instead
// of stopping the helper.
func (s *sub) put(n News) {
	select {
	case s.out <- n:
	default:
		s.gone()
	}
}

// Open serves one window until it leaves.
func (m *Module) Open(ctx context.Context, in OpenIn, recv func() (Say, error), send func(News) error) error {
	k, err := kindOf(in.Kind)
	if err != nil {
		return err
	}
	if in.Dir.CheckPath() != nil || in.Part != "" && safefs.Name(in.Part).CheckRelative() != nil {
		return fault.Invalid("dir", "This folder is not valid.")
	}
	if st, err := os.Stat(filepath.Join(string(in.Dir), in.Part)); err != nil || !st.IsDir() {
		return fault.Invalid("dir", "This folder does not exist.")
	}
	if in.MemoryMB != 0 && in.MemoryMB < 128 {
		return fault.Invalid("memoryMB", "A helper needs at least 128 MB.")
	}
	in.IdleMinutes = min(max(in.IdleMinutes, 5), 60)
	h := m.helper(in, k)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &sub{h: h, out: make(chan News, 2000), gone: cancel, open: map[string]bool{}}
	h.mu.Lock()
	h.in = in
	h.subs[s] = true
	st := h.state()
	h.mu.Unlock()
	s.put(News{State: &st})
	defer s.leave()
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case n := <-s.out:
				if send(n) != nil {
					return
				}
			}
		}
	})
	talk := make(chan struct{})
	go func() { // recv ends with the stream
		defer close(talk)
		for {
			x, err := recv()
			if err != nil {
				return
			}
			s.hear(ctx, x)
		}
	}()
	select {
	case <-ctx.Done():
	case <-talk:
	}
	cancel()
	return nil
}

func (s *sub) leave() {
	h := s.h
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs, s)
	for p := range s.open {
		h.close(p)
	}
	if len(h.subs) == 0 {
		h.alone = time.Now()
	}
}

// close forgets a text that no window shows any more. h.mu is held.
func (h *helper) close(path string) {
	d := h.docs[path]
	if d == nil {
		return
	}
	if d.users--; d.users > 0 {
		return
	}
	delete(h.docs, path)
	delete(h.wrong, path)
	if h.phase == Ready {
		_ = h.w.tell("textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": uriOf(filepath.Join(h.key.root, path))}})
	}
}

func (s *sub) hear(ctx context.Context, x Say) {
	h := s.h
	if x.Path != "" && (safefs.Name(x.Path).CheckRelative() != nil || len(x.Path) > 4096) {
		return
	}
	switch x.Do {
	case "start":
		h.mu.Lock()
		if x.MemoryMB >= 128 {
			h.in.MemoryMB = x.MemoryMB
		}
		h.mu.Unlock()
		go func() { _ = h.ensure(context.WithoutCancel(ctx), true) }()
	case "stop":
		go h.halt(Person)
	case "open":
		if x.Text == nil || x.Path == "" || len(*x.Text) > textMax {
			return
		}
		h.mu.Lock()
		d := h.docs[x.Path]
		switch {
		case d == nil && len(h.docs) >= docsMax:
			h.mu.Unlock()
			return
		case d == nil:
			d = &doc{version: 1}
			h.docs[x.Path] = d
			d.text, d.mine, d.users = utf16.Encode([]rune(*x.Text)), x.Version, 1
			s.open[x.Path] = true
			if h.phase == Ready {
				h.show(h.w, x.Path, d)
			}
		default:
			if !s.open[x.Path] {
				s.open[x.Path] = true
				d.users++
			}
			h.replace(x.Path, d, utf16.Encode([]rune(*x.Text)), x.Version, nil)
		}
		h.again(50 * time.Millisecond)
		h.mu.Unlock()
		go func() { _ = h.ensure(context.WithoutCancel(ctx), false) }()
	case "change":
		h.mu.Lock()
		d := h.docs[x.Path]
		if d == nil || !s.open[x.Path] {
			h.mu.Unlock()
			return
		}
		if x.Text != nil {
			if len(*x.Text) <= textMax {
				h.replace(x.Path, d, utf16.Encode([]rune(*x.Text)), x.Version, nil)
			}
		} else if t, ok := change(d.text, x.Edits); ok && len(t) == x.Size && len(t) <= textMax {
			h.replace(x.Path, d, t, x.Version, x.Edits)
		} else {
			s.put(News{Again: x.Path})
		}
		h.again(250 * time.Millisecond)
		h.mu.Unlock()
		go func() { _ = h.ensure(context.WithoutCancel(ctx), false) }()
	case "close":
		h.mu.Lock()
		if s.open[x.Path] {
			delete(s.open, x.Path)
			h.close(x.Path)
		}
		h.mu.Unlock()
	case "ask":
		go func() {
			ctx, cancel := context.WithTimeout(ctx, quickAsk)
			defer cancel()
			a := Answer{}
			err := h.ensure(ctx, false)
			if err == nil {
				a, err = s.answer(ctx, x)
			}
			if a.ID = x.ID; err != nil {
				a = Answer{ID: x.ID, Error: reason(err)}
			}
			s.put(News{Answer: &a})
		}()
	}
}

func reason(err error) string {
	var f *fault.Fault
	var e *wireError
	switch {
	case errors.As(err, &f):
		return f.Message
	case errors.As(err, &e):
		return short(e.Message, 500)
	case errors.Is(err, context.DeadlineExceeded):
		return "The helper did not answer in time."
	}
	return "The helper could not answer."
}

// replace gives a text its new content. h.mu is held.
func (h *helper) replace(path string, d *doc, text []uint16, mine int, edits []edt.Edit) {
	d.mine = mine
	if slices.Equal(d.text, text) {
		return
	}
	d.text = text
	d.version++
	if h.phase != Ready {
		return
	}
	l := []any{}
	if edits == nil || h.full {
		l = append(l, map[string]any{"text": string(utf16.Decode(text))})
	} else {
		for _, e := range edits {
			l = append(l, map[string]any{"range": Range{Pos{e.Line, e.Col}, Pos{e.EndLine, e.EndCol}}, "text": e.Text})
		}
	}
	_ = h.w.tell("textDocument/didChange", map[string]any{"textDocument": map[string]any{"uri": uriOf(filepath.Join(h.key.root, path)), "version": d.version}, "contentChanges": l})
}

// change applies edits one after the other.
func change(t []uint16, edits []edt.Edit) ([]uint16, bool) {
	place := func(line, col int) (int, bool) {
		at := 0
		for ; line > 0; line-- {
			i := slices.Index(t[at:], '\n')
			if i < 0 {
				return 0, false
			}
			at += i + 1
		}
		return at + col, line == 0 && col >= 0 && at+col <= len(t)
	}
	for _, e := range edits {
		a, ok := place(e.Line, e.Col)
		b, ok2 := place(e.EndLine, e.EndCol)
		if !ok || !ok2 || b < a {
			return nil, false
		}
		t = slices.Concat(t[:a], utf16.Encode([]rune(e.Text)), t[b:])
	}
	return t, true
}

func (s *sub) answer(ctx context.Context, x Say) (a Answer, err error) {
	h := s.h
	w, ok := h.ready()
	if !ok {
		return a, errOff
	}
	at := map[string]any{"textDocument": map[string]any{"uri": uriOf(filepath.Join(h.key.root, x.Path))}, "position": x.At}
	switch x.What {
	case "complete":
		why := map[string]any{"triggerKind": 1}
		if x.Key != "" {
			why = map[string]any{"triggerKind": 2, "triggerCharacter": x.Key}
		}
		at["context"] = why
		var raw json.RawMessage
		if err := w.ask(ctx, "textDocument/completion", at, &raw); err != nil {
			return a, err
		}
		return s.proposals(raw, x.Word), nil
	case "details":
		s.mu.Lock()
		if x.N < 0 || x.N >= len(s.items) {
			s.mu.Unlock()
			return a, errors.New("no such item")
		}
		raw := s.items[x.N]
		s.mu.Unlock()
		h.mu.Lock()
		can := h.resolves
		h.mu.Unlock()
		if can {
			if err := w.ask(ctx, "completionItem/resolve", raw, &raw); err != nil {
				return a, err
			}
		}
		var r rawItem
		if err := json.Unmarshal(raw, &r); err != nil {
			return a, err
		}
		i := r.item(x.N)
		a.Item = &i
		return a, nil
	case "hover":
		var r struct {
			Contents json.RawMessage `json:"contents"`
			Range    *Range          `json:"range"`
		}
		err := w.ask(ctx, "textDocument/hover", at, &r)
		return Answer{Text: markdown(r.Contents), Range: r.Range}, err
	case "signature":
		return signature(ctx, w, at)
	case "define", "uses":
		method := "textDocument/definition"
		if x.What == "uses" {
			method = "textDocument/references"
			at["context"] = map[string]any{"includeDeclaration": true}
		}
		var raw json.RawMessage
		if err := w.ask(ctx, method, at, &raw); err != nil {
			return a, err
		}
		a.Places = h.places(locations(raw))
		return a, nil
	case "rename":
		if x.Name == "" || len(x.Name) > 500 || strings.ContainsAny(x.Name, "\r\n\x00") {
			return a, fault.Invalid("name", "This is not a possible name.")
		}
		h.mu.Lock()
		prepare := h.prepare
		h.mu.Unlock()
		if prepare {
			var raw json.RawMessage
			if err := w.ask(ctx, "textDocument/prepareRename", at, &raw); err != nil {
				return a, err
			}
			if string(raw) == "null" {
				return a, fault.New(409, "EDT-NO-NAME", "Nothing at this place can be renamed.", "Put the cursor on a name.")
			}
		}
		at["newName"] = x.Name
		var e workspaceEdit
		if err := w.ask(ctx, "textDocument/rename", at, &e); err != nil {
			return a, err
		}
		a.Files, err = h.prepared(e)
		return a, err
	case "actions":
		return s.actions(ctx, w, x)
	case "act":
		s.mu.Lock()
		if x.N < 0 || x.N >= len(s.acts) {
			s.mu.Unlock()
			return a, errors.New("no such action")
		}
		raw := s.acts[x.N]
		s.mu.Unlock()
		var e struct {
			Edit *workspaceEdit `json:"edit"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return a, err
		}
		if e.Edit == nil {
			if err := w.ask(ctx, "codeAction/resolve", raw, &e); err != nil {
				return a, err
			}
		}
		if e.Edit == nil {
			return a, fault.New(409, "EDT-NO-FIX", "The helper has no change for this.", "Solve it by hand.")
		}
		a.Files, err = h.prepared(*e.Edit)
		return a, err
	}
	return a, fault.Invalid("what", "This question is not known.")
}

const itemsMax = 300

func (s *sub) proposals(raw json.RawMessage, word string) Answer {
	var l struct {
		Incomplete bool              `json:"isIncomplete"`
		Items      []json.RawMessage `json:"items"`
	}
	if json.Unmarshal(raw, &l) != nil {
		_ = json.Unmarshal(raw, &l.Items)
	}
	type pair struct {
		raw  json.RawMessage
		item rawItem
	}
	var all []pair
	word = strings.ToLower(word)
	for _, b := range l.Items {
		var r rawItem
		if json.Unmarshal(b, &r) == nil && r.Label != "" {
			if len(l.Items) > itemsMax && !letters(word, strings.ToLower(cmp.Or(r.Filter, r.Label))) {
				l.Incomplete = true
				continue
			}
			all = append(all, pair{b, r})
		}
	}
	if len(all) > itemsMax {
		l.Incomplete = true
		starts := func(p pair) int {
			if strings.HasPrefix(strings.ToLower(cmp.Or(p.item.Filter, p.item.Label)), word) {
				return 0
			}
			return 1
		}
		slices.SortStableFunc(all, func(a, b pair) int {
			return cmp.Or(starts(a)-starts(b), cmp.Compare(cmp.Or(a.item.Sort, a.item.Label), cmp.Or(b.item.Sort, b.item.Label)))
		})
		all = all[:itemsMax]
	}
	a := Answer{Incomplete: l.Incomplete, Items: []Item{}}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = s.items[:0:0]
	for i, p := range all {
		s.items = append(s.items, p.raw)
		a.Items = append(a.Items, p.item.item(i))
	}
	return a
}

// letters tells whether all letters of q are in s in this order.
func letters(q, s string) bool {
	for _, c := range q {
		i := strings.IndexRune(s, c)
		if i < 0 {
			return false
		}
		s = s[i+len(string(c)):]
	}
	return true
}

func signature(ctx context.Context, w *wire, at map[string]any) (a Answer, err error) {
	var r struct {
		Signatures []struct {
			Label  string          `json:"label"`
			Docs   json.RawMessage `json:"documentation"`
			Active *int            `json:"activeParameter"`
			Params []struct {
				Label json.RawMessage `json:"label"`
				Docs  json.RawMessage `json:"documentation"`
			} `json:"parameters"`
		} `json:"signatures"`
		Active int  `json:"activeSignature"`
		Param  *int `json:"activeParameter"`
	}
	if err := w.ask(ctx, "textDocument/signatureHelp", at, &r); err != nil {
		return a, err
	}
	a.Signatures, a.Active = []Signature{}, r.Active
	if r.Param != nil {
		a.Param = *r.Param
	}
	for i, x := range r.Signatures {
		g := Signature{Label: short(x.Label, 4000), Docs: markdown(x.Docs), Params: []Param{}}
		if x.Active != nil && i == r.Active {
			a.Param = *x.Active
		}
		for _, p := range x.Params {
			q := Param{Docs: markdown(p.Docs)}
			var two [2]int
			var s string
			if json.Unmarshal(p.Label, &two) == nil {
				q.From, q.To = two[0], two[1]
			} else if json.Unmarshal(p.Label, &s) == nil {
				if j := strings.Index(x.Label, s); j >= 0 {
					q.From = len(utf16.Encode([]rune(x.Label[:j])))
					q.To = q.From + len(utf16.Encode([]rune(s)))
				}
			}
			g.Params = append(g.Params, q)
		}
		a.Signatures = append(a.Signatures, g)
	}
	return a, nil
}

func (s *sub) actions(ctx context.Context, w *wire, x Say) (a Answer, err error) {
	h := s.h
	here := Range{x.At, x.End}
	if x.End == (Pos{}) {
		here.End = x.At
	}
	wrong := []json.RawMessage{}
	h.mu.Lock()
	for _, b := range h.wrong[x.Path] {
		var d struct {
			Range Range `json:"range"`
		}
		if json.Unmarshal(b, &d) == nil && d.Range.Start.Line <= here.End.Line && d.Range.End.Line >= here.Start.Line {
			wrong = append(wrong, b)
		}
	}
	h.mu.Unlock()
	var l []json.RawMessage
	if err := w.ask(ctx, "textDocument/codeAction", map[string]any{"textDocument": map[string]any{"uri": uriOf(filepath.Join(h.key.root, x.Path))}, "range": here, "context": map[string]any{"diagnostics": wrong}}, &l); err != nil {
		return a, err
	}
	a.Actions = []Action{}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acts = nil
	for _, b := range l {
		var r struct {
			Title     string          `json:"title"`
			Command   json.RawMessage `json:"command"`
			Edit      json.RawMessage `json:"edit"`
			Data      json.RawMessage `json:"data"`
			Preferred bool            `json:"isPreferred"`
			Disabled  json.RawMessage `json:"disabled"`
		}
		// A command would be run by the helper itself; only changes are taken.
		if json.Unmarshal(b, &r) != nil || r.Title == "" || r.Disabled != nil || r.Edit == nil && r.Data == nil || len(s.acts) >= 50 {
			continue
		}
		a.Actions = append(a.Actions, Action{len(s.acts), short(r.Title, 300), r.Preferred})
		s.acts = append(s.acts, b)
	}
	return a, nil
}

func (h *helper) text(path string) ([]string, []byte) {
	if rel := relative(h.key.root, path); rel != "" {
		h.mu.Lock()
		d := h.docs[string(rel)]
		h.mu.Unlock()
		if d != nil {
			return splitLines(string(utf16.Decode(d.text))), nil
		}
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4<<20 {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}
	return splitLines(strings.TrimPrefix(string(b), "\uFEFF")), b
}

func (h *helper) places(l []location) []Place {
	out := []Place{}
	texts := map[string][]string{}
	for _, x := range l[:min(len(l), 500)] {
		p := pathOf(x.URI)
		if p == "" {
			continue
		}
		t, ok := texts[p]
		if !ok {
			t, _ = h.text(p)
			texts[p] = t
		}
		q := Place{Path: relative(h.key.root, p), Range: x.Range}
		q.Dep = dependency(q.Path)
		if q.Path == "" {
			q.Path = safefs.Name(p)
		}
		if n := x.Range.Start.Line; n >= 0 && n < len(t) {
			q.Text = short(strings.TrimSpace(t[n]), 240)
		}
		if !slices.Contains(out, q) {
			out = append(out, q)
		}
	}
	return out
}

// prepared turns changes of a helper into those of the editor, with the
// version of every file that is not open. Dependencies are never changed.
func (h *helper) prepared(w workspaceEdit) ([]edt.EditFile, error) {
	all, ok := w.byPath()
	if !ok {
		return nil, fault.New(409, "EDT-NOT-ONLY-TEXT", "The helper also wants to create or move files.", "Do this by hand.")
	}
	out := []edt.EditFile{}
	for p, l := range all {
		rel := relative(h.key.root, p)
		if dependency(rel) {
			return nil, fault.New(409, "EDT-IN-DEPENDENCY", "This would change a dependency.", "Only names of this project can be renamed.")
		}
		f := edt.EditFile{Path: rel, Edits: l}
		if _, b := h.text(p); b != nil {
			f.Version = edt.Version(b)
		}
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b edt.EditFile) int { return cmp.Compare(a.Path, b.Path) })
	return out, nil
}

// Register adds the operations.
func Register(r *ops.Registry) { Default().Register(r) }

func (m *Module) Register(r *ops.Registry) {
	type lookIn struct {
		LookIn
		Person string `json:"person"`
	}
	ops.Handle(r, "help.look", func(_ *ops.Call, in lookIn) (LookOut, error) { return m.Look(in.LookIn, in.Person), nil })
	ops.Stream(r, "help.install", func(c *ops.Call, in InstallIn, s *rpc.Stream) error {
		k, err := kindOf(in.Kind)
		if err != nil {
			return err
		}
		last := time.Time{}
		return m.Store.install(c, k, func(done, total int64) {
			if time.Since(last) > 200*time.Millisecond {
				last = time.Now()
				_ = s.Send(Step{done, total})
			}
		})
	})
	ops.Handle(r, "help.pause", func(_ *ops.Call, in struct {
		Seconds int `json:"seconds"`
	}) (struct{}, error) {
		// With plenty of free memory nobody has to make room.
		if free, total := m.Room(); in.Seconds > 0 && total > 0 && free > total/2 && free > 2<<30 {
			return struct{}{}, nil
		}
		m.Pause(time.Duration(in.Seconds) * time.Second)
		return struct{}{}, nil
	})
	ops.Stream(r, "help.open", func(c *ops.Call, in OpenIn, s *rpc.Stream) error {
		return m.Open(c, in, func() (x Say, err error) {
			for {
				f, err := s.Recv()
				if err != nil {
					return x, err
				}
				if f.Message != nil {
					return x, json.Unmarshal(f.Message, &x)
				}
			}
		}, func(n News) error { return s.Send(n) })
	})
}
