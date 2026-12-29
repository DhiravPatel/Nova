package core

import "sync"

// keyLock lets only one at a time work under the same key.
type keyLock struct {
	mu sync.Mutex
	m  map[string]*keyEntry
}

type keyEntry struct {
	mu    sync.Mutex
	users int
}

func (l *keyLock) lock(key string) (unlock func()) {
	l.mu.Lock()
	if l.m == nil {
		l.m = map[string]*keyEntry{}
	}
	e := l.m[key]
	if e == nil {
		e = &keyEntry{}
		l.m[key] = e
	}
	e.users++
	l.mu.Unlock()
	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		l.mu.Lock()
		defer l.mu.Unlock()
		if e.users--; e.users == 0 {
			delete(l.m, key)
		}
	}
}
