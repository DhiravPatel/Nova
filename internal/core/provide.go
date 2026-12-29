package core

import "sync"

// provided lets modules offer small interfaces to each other without
// importing each other. The provider registers at any time; the user asks at
// the moment of use and copes with absence.
type provided struct {
	mu sync.RWMutex
	m  map[string]any
}

// Provide offers a value under a name. A second one under the same name is a
// mistake of the programmer.
func (k *Kernel) Provide(name string, v any) {
	k.provided.mu.Lock()
	defer k.provided.mu.Unlock()
	if k.provided.m == nil {
		k.provided.m = map[string]any{}
	}
	if _, dup := k.provided.m[name]; dup {
		panic("provided twice: " + name)
	}
	k.provided.m[name] = v
}

// Use returns the value if it exists and has the form T.
func Use[T any](k *Kernel, name string) (T, bool) {
	k.provided.mu.RLock()
	defer k.provided.mu.RUnlock()
	v, ok := k.provided.m[name].(T)
	return v, ok
}
