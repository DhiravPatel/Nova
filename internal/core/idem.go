package core

import (
	"crypto/sha256"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

const (
	idemLife = 10 * time.Minute
	idemMax  = 4096
)

type idemEntry struct {
	at     time.Time
	action string
	input  [32]byte // only a fingerprint, because an input may hold a password
	done   chan struct{}
	res    any
	err    error
}

// idemCache makes the repetition of a wish harmless: the second one receives
// the answer of the first.
type idemCache struct {
	mu sync.Mutex
	m  map[string]*idemEntry
}

func (c *idemCache) do(key, action string, input []byte, run func() (any, error)) (any, error) {
	sum := sha256.Sum256(input)
	c.mu.Lock()
	if c.m == nil {
		c.m = map[string]*idemEntry{}
	}
	if e, ok := c.m[key]; ok {
		c.mu.Unlock()
		if e.action != action || e.input != sum {
			return nil, fault.New(422, "IDEM", "This mark was already used for a different wish.", "Reload the page and try again.")
		}
		<-e.done
		return e.res, e.err
	}
	now := time.Now()
	for k, e := range c.m {
		select {
		case <-e.done:
			if now.Sub(e.at) > idemLife || len(c.m) >= idemMax {
				delete(c.m, k)
			}
		default:
		}
	}
	e := &idemEntry{at: now, action: action, input: sum, done: make(chan struct{})}
	c.m[key] = e
	c.mu.Unlock()
	defer close(e.done)
	e.err = fault.New(500, "INTERNAL", "Something went wrong and the cause is not known.", "Look at the present state before trying again.")
	e.res, e.err = run()
	return e.res, e.err
}
