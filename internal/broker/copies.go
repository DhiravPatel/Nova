package broker

import (
	"context"
	"io"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	copyLimit = 12 * time.Hour
	copyNext  = "Read the database's own words in the details."
)

// inside opens a running container and finds out by itself which database it
// is. What the caller believes about the kind does not count.
func (b *broker) inside(ctx context.Context, r api.Ref, change bool) (*engine, recipe.Known, error) {
	e, err := b.open(ctx, r.Engine)
	if err != nil {
		return nil, recipe.Known{}, err
	}
	if e.old && change {
		return nil, recipe.Known{}, e.tooOld()
	}
	x, _, err := e.same(ctx, r)
	if err != nil {
		return nil, recipe.Known{}, err
	}
	if x.State.Status != "running" {
		return nil, recipe.Known{}, fault.New(409, "DBS-STOPPED", "This database does not run.", "Start its container first.")
	}
	k, ok := known(x)
	if !ok {
		return nil, k, fault.New(422, "DBS-NOT-A-DATABASE", "NOVA does not recognise a database in this container.", "Choose another container.")
	}
	return e, k, nil
}

func (b *broker) dbDump(c *ops.Call, in api.DbDumpIn, s *rpc.Stream) error {
	e, k, err := b.inside(c, in.Ref, false)
	if err != nil {
		return err
	}
	cmd, err := recipe.Dump(k.Kind, in.Database, in.Access, in.Structure)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c, copyLimit)
	defer cancel()
	end := &tail{most: recipe.Tail}
	if err := e.exec(ctx, in.ID, cmd, nil, io.MultiWriter(s, end)); err != nil {
		return e.told(err, "DBS-DUMP", "The database could not be copied.", copyNext, in.Password)
	}
	if !recipe.Complete(k.Kind, end.b) {
		return fault.New(502, "DBS-DUMP", "The copy of the database is not complete.", "Try again.")
	}
	return nil
}

func (b *broker) dbLoad(c *ops.Call, in api.DbLoadIn, s *rpc.Stream) error {
	e, k, err := b.inside(c, in.Ref, true)
	if err != nil {
		return err
	}
	cmd, err := recipe.Load(k.Kind, in.From, in.To, in.Access, in.Structure)
	if err != nil {
		return err
	}
	create, err := recipe.Create(k.Kind, in.To, in.Like)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c, copyLimit)
	defer cancel()
	fail := func(err error) error {
		return e.told(err, "DBS-LOAD", "The copy could not be read into the database.", copyNext, in.Password)
	}
	exists := func(ctx context.Context) (bool, error) {
		out, err := e.script(ctx, in.ID, k.Kind, recipe.Exists(k.Kind, in.To), in.Access)
		return out == "1", err
	}
	if yes, err := exists(ctx); err != nil {
		return fail(err)
	} else if yes {
		return fault.New(409, "DBS-EXISTS", "There is a database of this name already. Nothing was changed.", "Choose another name.").With("name", in.To)
	}
	// From the moment this succeeds the database is ours to take back. If it
	// fails, somebody else may have made one of this name meanwhile.
	if create != "" {
		if _, err := e.script(ctx, in.ID, k.Kind, create, in.Access); err != nil {
			return fail(err)
		}
	}
	err = s.Send(struct{}{})
	end := &tail{most: recipe.Tail}
	if err == nil {
		err = e.exec(ctx, in.ID, cmd, io.TeeReader(s.Reader(), end), io.Discard)
	}
	if err == nil && !recipe.Complete(k.Kind, end.b) {
		err = fault.New(422, "DBS-LOAD", "This copy is not complete, so nothing of it was kept.", "Choose another copy.")
	}
	if err == nil {
		var yes bool
		if yes, err = exists(ctx); err == nil && !yes {
			err = fault.New(422, "DBS-LOAD", "This copy holds nothing of that database.", "Choose another copy.")
		}
	}
	if ask := recipe.Users(k.Kind, in.Like); err == nil && ask != "" {
		var users string
		if users, err = e.script(ctx, in.ID, k.Kind, ask, in.Access); err == nil {
			_, err = e.script(ctx, in.ID, k.Kind, recipe.Alike(in.To, users), in.Access)
		}
	}
	if err != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if _, left := e.script(ctx, in.ID, k.Kind, recipe.Drop(k.Kind, in.To), in.Access); left != nil {
			c.Log.Warn("a half-read database was left", "database", in.To, "err", withoutSecrets(left.Error(), []string{in.Password}))
		}
		return fail(err)
	}
	return nil
}
