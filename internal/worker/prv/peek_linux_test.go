package prv

import (
	"net"
	"testing"
)

// The program of the port talks to a database on this server.
func TestPRV03_T02_SeesTheDatabase(t *testing.T) {
	web, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	port := web.Addr().(*net.TCPAddr).Port
	if d := databaseOf(port); d != "" {
		t.Fatalf("%q without a connection", d)
	}
	db, err := net.Listen("tcp", "127.0.0.1:27017")
	if err != nil {
		t.Skip("the port of the stand-in is taken")
	}
	defer db.Close()
	c, err := net.Dial("tcp", db.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if d := databaseOf(port); d != "mongodb" {
		t.Fatalf("%q", d)
	}
}
