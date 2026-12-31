package wire

import (
	"context"
	"errors"
	"time"

	"github.com/nova-desktop/nova/internal/db"
)

// Open connects and returns the engine for the kind of database.
func Open(ctx context.Context, a db.Address) (db.Engine, error) {
	w, err := newWay(a)
	if err != nil {
		return nil, err
	}
	if err := w.open(ctx); err != nil {
		w.close()
		if h := new(hostKeyError); errors.As(err, &h) {
			return nil, &db.Failure{Class: db.FailHostKey, Message: "the key of the machine in between is not known or has changed"}
		}
		return nil, err
	}
	e, err := w.engine(ctx)
	if err != nil {
		w.close()
		return nil, err
	}
	return e, nil
}

// engine signs in. The engine closes the way at its end.
func (w *way) engine(ctx context.Context) (db.Engine, error) {
	if w.a.Kind == db.Postgres {
		return openPostgres(ctx, w)
	}
	return openMySQL(ctx, w)
}

// watch runs fn, which cannot be stopped from outside. If ctx ends meanwhile,
// stop asks the database, again and again, to end the statement. drop then
// gives the connection up after some time.
func watch(ctx context.Context, stop func(ctx context.Context), drop func(), fn func() error) (stopped bool, err error) {
	finished, done := make(chan struct{}), make(chan struct{})
	release := context.AfterFunc(ctx, func() {
		defer close(done)
		sctx, cancel := context.WithTimeout(context.Background(), dropTime)
		defer cancel()
		for {
			stop(sctx)
			select {
			case <-finished:
				return
			case <-sctx.Done():
				drop()
				return
			case <-time.After(repeatTime):
			}
		}
	})
	err = fn()
	close(finished)
	if release() {
		return false, err
	}
	<-done // a request on its way must not hit the next statement
	return true, err
}
