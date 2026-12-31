package unit

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestAnswers(t *testing.T) {
	for name, x := range map[string]struct {
		says string
		want bool
	}{
		"good": {"HTTP/1.1 200 OK\r\n\r\n", true}, "missing": {"HTTP/1.1 404 Not Found\r\n\r\n", true}, "broken": {"HTTP/1.1 503 No\r\n\r\n", false},
		"interim": {"HTTP/1.1 103 Early Hints\r\nLink: </a>\r\n\r\nHTTP/1.1 500 No\r\n\r\n", false}, "another protocol": {"SSH-2.0-x\r\n", false},
		"nothing": {"", false}, "endless line": {strings.Repeat("x", 200<<10), false},
	} {
		t.Run(name, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			asked := make(chan string, 4)
			go func() {
				for {
					c, err := l.Accept()
					if err != nil {
						return
					}
					b := make([]byte, 4096)
					n, _ := c.Read(b)
					asked <- string(b[:n])
					_, _ = io.WriteString(c, x.says)
					c.Close()
				}
			}()
			if got := answers(context.Background(), l.Addr().(*net.TCPAddr).Port, "/up?a=1"); got != x.want {
				t.Errorf("got %v", got)
			}
			if a := <-asked; !strings.HasPrefix(a, "GET /up?a=1 HTTP/1.1\r\nHost: localhost:") {
				t.Errorf("asked %q", a)
			}
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, p := range []string{"/a\r\nX: y", "/a b", "a"} {
		if answers(ctx, 1, p) {
			t.Errorf("%q was accepted", p)
		}
	}
}
