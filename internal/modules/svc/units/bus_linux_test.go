package units

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestSVC01_BusRoot(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, err := OpenRoot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if !b.direct {
		t.Error("not direct")
	}
	for i := range 3 {
		n := time.Now()
		u, err := b.Get(ctx, "cron.service", false)
		t.Log(i, u, err, time.Since(n))
	}
}

func TestSVC01_T04_OwnArea(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("needs an ordinary account")
	}
	b, err := OpenUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b == nil {
		t.Skip("the own area sleeps")
	}
	defer b.Close()
	l, err := b.Services(context.Background())
	if err != nil || len(l) == 0 {
		t.Fatal(l, err)
	}
	t.Log(len(l), "own services, the first is", l[0].Name)
}
