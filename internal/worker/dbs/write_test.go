package dbs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

func TestDBS14_T10_ExportWrite(t *testing.T) {
	b := newBed(t)
	in := ExportWrite{b.path(""), "out.csv"}
	c, err := b.open(context.Background(), OpExportWrite, in)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("a,b\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(b.dir + "/out.csv"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the unfinished file has its name already: %v", err)
	}
	if err := c.CloseSend(); err != nil {
		t.Fatal(err)
	}
	f, err := c.Recv()
	var out ExportWritten
	if err != nil || json.Unmarshal(f.Message, &out) != nil || out.Size != 4 || out.Path != b.path("out.csv") {
		t.Fatalf("%+v %v", out, err)
	}

	// What exists stays.
	c, err = b.open(context.Background(), OpExportWrite, in)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.Write([]byte("other"))
	_ = c.CloseSend()
	if _, err := c.Result(); fault.From(err) == nil {
		t.Error("an existing file was accepted")
	}
	if s, _ := os.ReadFile(b.dir + "/out.csv"); string(s) != "a,b\n" {
		t.Errorf("%s", s)
	}

	// An export that breaks off leaves nothing.
	in.File = "half.csv"
	c, err = b.open(context.Background(), OpExportWrite, in)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write([]byte("a,"))
	c.Close()
	for until := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		l, err := os.ReadDir(b.dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(l) == 1 {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("%v", l)
		}
	}
	for _, x := range []ExportWrite{{"relative", "a"}, {b.path(""), "../a"}, {b.path(""), ""}, {b.path("none"), "a"}} {
		c, err := b.open(context.Background(), OpExportWrite, x)
		if err != nil {
			continue
		}
		_ = c.CloseSend()
		if _, err := c.Result(); err == nil {
			t.Errorf("%+v was accepted", x)
		}
		c.Close()
	}
}
