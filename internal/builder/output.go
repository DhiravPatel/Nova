package builder

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	newsWait = 300 * time.Millisecond // at most 500
	newsMax  = 128 << 10              // of text in one message
	lineMax  = 8 << 10                // longer lines are divided
	// Of each step the first and the last lines are kept, together 50 MB.
	lineCost  = 64 // of a line in memory, beside its text
	keepFirst = 10 << 20
	keepLast  = 40 << 20
)

// news sends what happens to Core. A Core that does not read holds the step up.
type news struct {
	s     *rpc.Stream
	first int64 // keepFirst, less in tests
	last  int64

	mu    sync.Mutex
	lines []release.Line
	size  int
	err   error
}

func (n *news) send(m release.News) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.flush()
	if n.err == nil {
		n.err = n.s.Send(m)
	}
	return n.err
}

func (n *news) add(l release.Line) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.lines = append(n.lines, l)
	if n.size += len(l.Text) + 100; n.size >= newsMax {
		n.flush()
	}
}

// flush needs the lock.
func (n *news) flush() {
	if len(n.lines) > 0 && n.err == nil {
		n.err = n.s.Send(release.News{Lines: n.lines})
	}
	n.lines, n.size = nil, 0
}

// stepLog takes the output of one step.
type stepLog struct {
	n    *news
	step string

	mu    sync.Mutex
	flows [2]*flow // the output and the errors
	sent  int64
	ring  []release.Line
	held  int64
	lost  int
	said  bool

	stop chan struct{}
	over sync.WaitGroup
}

func (n *news) log(step string, f *forms) *stepLog {
	l := &stepLog{n: n, step: step, flows: [2]*flow{newFlow(f), newFlow(f)}, stop: make(chan struct{})}
	l.over.Go(func() {
		t := time.NewTicker(newsWait)
		defer t.Stop()
		quiet := false
		for {
			select {
			case <-l.stop:
				return
			case <-t.C:
			}
			// A line that may hold a part of a secret waits for one round.
			l.mu.Lock()
			if quiet {
				l.flush()
			}
			quiet = !quiet
			l.mu.Unlock()
			n.mu.Lock()
			n.flush()
			n.mu.Unlock()
		}
	})
	return l
}

func (l *stepLog) flush() {
	for i, f := range l.flows {
		for _, s := range f.Flush() {
			l.put(i == 1, s)
		}
	}
}

func (l *stepLog) line(bad bool, s string) {
	i := 0
	if bad {
		i = 1
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.flows[i].Line(logline.Clean(s)) {
		l.put(bad, s)
	}
}

func (l *stepLog) put(bad bool, s string) {
	x := release.Line{Step: l.step, At: time.Now().UTC(), Bad: bad, Text: s}
	size := int64(len(s)) + lineCost
	if l.sent+size <= l.n.first && len(l.ring) == 0 && l.lost == 0 {
		l.sent += size
		l.n.add(x)
		return
	}
	if !l.said {
		l.said = true
		l.n.add(release.Line{Step: l.step, At: x.At, Text: "[This step writes very much. Its last lines follow when it ends.]"})
	}
	l.ring = append(l.ring, x)
	l.held += size
	for l.held > l.n.last && len(l.ring) > 0 {
		l.held -= int64(len(l.ring[0].Text)) + lineCost
		l.ring[0] = release.Line{}
		l.ring = l.ring[1:]
		l.lost++
	}
}

// close passes the rest on. Nothing may read into the log any more.
func (l *stepLog) close() {
	close(l.stop)
	l.over.Wait()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.flush()
	if l.lost > 0 {
		l.n.add(release.Line{Step: l.step, At: time.Now().UTC(), Text: fmt.Sprintf("[%d lines were left out here.]", l.lost)})
	}
	for _, x := range l.ring {
		l.n.add(x)
	}
	l.ring = nil
}

// read divides an output into lines until it ends. A bar of progress that
// overwrites itself becomes lines, too.
func (l *stepLog) read(bad bool, r io.Reader) {
	b := bufio.NewReaderSize(r, lineMax)
	var line []byte
	give := func() {
		if len(line) > 0 {
			l.line(bad, string(line))
			line = line[:0]
		}
	}
	after := byte(0)
	for {
		c, err := b.ReadByte()
		if err != nil {
			give()
			if !errors.Is(err, io.EOF) {
				_, _ = io.Copy(io.Discard, r)
			}
			return
		}
		switch {
		case c == '\n':
			if len(line) == 0 && after != '\r' && after != 0xff {
				l.line(bad, "")
			}
			give()
		case c == '\r':
			give()
		default:
			if line = append(line, c); len(line) >= lineMax {
				give()
				after = 0xff // the line is not over
				continue
			}
		}
		after = c
	}
}
