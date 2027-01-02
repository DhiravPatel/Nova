package cards

import (
	"net"
	"testing"
)

func TestNET01_WayIsTested(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	o := way(t.Context(), [2][]string{{"127.0.0.1:1", l.Addr().String()}, {"[::1]:1", "[::1]:2"}})
	if o.V4.State != "works" || o.V4.From != "127.0.0.1" || o.V6.State == "works" {
		t.Fatalf("%+v", o)
	}
}
