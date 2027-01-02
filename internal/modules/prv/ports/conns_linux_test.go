package ports

import (
	"io"
	"net"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestNET03_RealConnections(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	held := make(chan net.Conn, 2)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			held <- c
		}
	}()
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write(make([]byte, 1234))
	s := <-held
	_, _ = io.ReadFull(s, make([]byte, 1234))
	w := NewWatcher()
	look := func() (in, out Stream) {
		t.Helper()
		begun := time.Now()
		x, err := w.Look(Search{Text: strconv.Itoa(port)})
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(begun); d > time.Second {
			t.Errorf("one look took %v", d)
		}
		for _, r := range x.Streams {
			if r.Door == port && r.Direction == In {
				in = r
			} else if r.Door == port {
				out = r
			}
		}
		return in, out
	}
	in, out := look()
	if in.Open != 1 || in.Received < 1234 || in.ID != os.Getpid() || !in.Inner || out.Open != 1 || out.Sent < 1234 || out.ID != os.Getpid() {
		t.Fatalf("%+v\n%+v", in, out)
	}
	c.Close() // the other side never closes
	time.Sleep(50 * time.Millisecond)
	if in, _ = look(); in.Left != 1 {
		t.Fatalf("%+v", in)
	}
	s.Close()
}
