package core

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

func TestEndedNamesTheCause(t *testing.T) {
	late, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	stopped, stop := context.WithCancel(t.Context())
	stop()
	own := fault.New(409, "OWN", "a", "b")
	for _, x := range []struct {
		ctx  context.Context
		err  error
		code string
	}{
		{late, sql.ErrTxDone, "TOO-SLOW"},
		{stopped, sql.ErrTxDone, "STOPPED"},
		{late, own, "OWN"},
		{t.Context(), sql.ErrTxDone, "INTERNAL"},
	} {
		if f := fault.From(ended(x.ctx, x.err)); f.Code != x.code {
			t.Errorf("%v: %s instead of %s", x.err, f.Code, x.code)
		}
	}
	if ended(late, nil) != nil {
		t.Error("success became a failure")
	}
	if !errors.Is(ended(stopped, io.EOF), io.EOF) {
		t.Error("the end of a stream is lost")
	}
}
