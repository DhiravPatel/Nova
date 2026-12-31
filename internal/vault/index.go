package vault

import (
	"context"
	"iter"
	"maps"
	"slices"
	"sync"
	"time"
)

// Loc is where a piece lies.
type Loc struct {
	Pack string    `json:"pack"` // name of the object
	Off  int64     `json:"off"`
	Len  int64     `json:"len"`
	At   time.Time `json:"at"` // when the pack was stored
}

// Member is a piece inside of a pack.
type Member struct {
	ID  ID    `json:"id"`
	Off int64 `json:"off"`
	Len int64 `json:"len"`
}

// Pack is a stored object with many pieces.
type Pack struct {
	Name   string    `json:"name"`
	Size   int64     `json:"size"`
	At     time.Time `json:"at"`
	Pieces []Member  `json:"pieces"`
}

// Usage of a pack, as counted by Clean.
type Usage struct {
	Name  string
	Size  int64
	Used  int64     // bytes of pieces that a copy needs
	Idle  time.Time // since when nothing of it is needed
	Whole bool      // every piece is needed
}

// Index knows which pieces lie at one target. It can always be made again from
// the target; Core keeps it in a file of its own.
type Index interface {
	Find(ctx context.Context, id ID) (Loc, bool, error)
	// Add notes a stored pack. listed: it already stands in an index object at
	// the target.
	Add(ctx context.Context, p Pack, listed bool) error
	// Unlisted returns packs that stand in no index object yet, Listed marks all.
	Unlisted(ctx context.Context) ([]Pack, error)
	Listed(ctx context.Context) error

	// Clean begins with Forget, marks what is needed and then looks at Usage.
	Forget(ctx context.Context) error
	Mark(ctx context.Context, ids []ID) error
	Marked(ctx context.Context, id ID) (bool, error)
	Usage(ctx context.Context, now time.Time) ([]Usage, error)
	Pack(ctx context.Context, name string) (Pack, error)
	Remove(ctx context.Context, packs []string) error
	All(ctx context.Context) iter.Seq2[Pack, error]
}

// Memory is an Index without a file: for reading a target without NOVA, and
// for tests.
type Memory struct {
	mu     sync.Mutex
	loc    map[ID]Loc
	packs  map[string]Pack
	open   map[string]bool // not listed yet
	marked map[ID]bool
	idle   map[string]time.Time
}

func NewMemory() *Memory {
	return &Memory{loc: map[ID]Loc{}, packs: map[string]Pack{}, open: map[string]bool{}, marked: map[ID]bool{}, idle: map[string]time.Time{}}
}

func (m *Memory) Find(_ context.Context, id ID) (Loc, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.loc[id]
	return l, ok, nil
}

func (m *Memory) Add(_ context.Context, p Pack, listed bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.packs[p.Name] = p
	if !listed {
		m.open[p.Name] = true
	}
	for _, x := range p.Pieces {
		// The newest one counts: it stays longest at targets that delete by age.
		if old, ok := m.loc[x.ID]; !ok || old.At.Before(p.At) {
			m.loc[x.ID] = Loc{p.Name, x.Off, x.Len, p.At}
		}
	}
	return nil
}

func (m *Memory) Unlisted(context.Context) ([]Pack, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Pack
	for _, n := range slices.Sorted(maps.Keys(m.open)) {
		out = append(out, m.packs[n])
	}
	return out, nil
}

func (m *Memory) Listed(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.open)
	return nil
}

func (m *Memory) Forget(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.marked)
	return nil
}

func (m *Memory) Mark(_ context.Context, ids []ID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		m.marked[id] = true
	}
	return nil
}

func (m *Memory) Marked(_ context.Context, id ID) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.marked[id], nil
}

func (m *Memory) Usage(_ context.Context, now time.Time) ([]Usage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Usage
	for _, n := range slices.Sorted(maps.Keys(m.packs)) {
		p := m.packs[n]
		u := Usage{Name: n, Size: p.Size, Whole: true}
		for _, x := range p.Pieces {
			if m.marked[x.ID] && m.loc[x.ID].Pack == n {
				u.Used += x.Len
			} else {
				u.Whole = false
			}
		}
		if u.Used > 0 {
			delete(m.idle, n)
		} else if m.idle[n].IsZero() {
			m.idle[n] = now
		}
		u.Idle = m.idle[n]
		out = append(out, u)
	}
	return out, nil
}

func (m *Memory) Pack(_ context.Context, name string) (Pack, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.packs[name]
	if !ok {
		return p, ErrAbsent
	}
	return p, nil
}

func (m *Memory) Remove(_ context.Context, packs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, n := range packs {
		for _, x := range m.packs[n].Pieces {
			if m.loc[x.ID].Pack == n {
				delete(m.loc, x.ID)
			}
		}
		delete(m.packs, n)
		delete(m.open, n)
		delete(m.idle, n)
	}
	// A piece may lie in another pack, too.
	for _, p := range m.packs {
		for _, x := range p.Pieces {
			if _, ok := m.loc[x.ID]; !ok {
				m.loc[x.ID] = Loc{p.Name, x.Off, x.Len, p.At}
			}
		}
	}
	return nil
}

func (m *Memory) All(context.Context) iter.Seq2[Pack, error] {
	m.mu.Lock()
	l := slices.Collect(maps.Values(m.packs))
	m.mu.Unlock()
	return func(yield func(Pack, error) bool) {
		for _, p := range l {
			if !yield(p, nil) {
				return
			}
		}
	}
}
