package dbs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

const copyLimit = 12 * time.Hour

// carrier gives an account for one copy. PostgreSQL trusts the account of the
// system that the program runs as; for MySQL and MariaDB one is made that
// lives as long as the copy, so that the program needs no rights of root.
func (h *helper) carrier(ctx context.Context, e entrance, to string) (a recipe.Access, end func(), err error) {
	if e.Kind != recipe.MySQL && e.Kind != recipe.MariaDB {
		return recipe.Access{User: e.user}, func() {}, nil
	}
	version, err := e.script(ctx, "SELECT VERSION();\n")
	if err != nil {
		return a, nil, err
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	a = recipe.Access{User: "nova_copy_" + hex.EncodeToString(b), Password: rand.Text() + rand.Text()}
	text, err := recipe.Carrier(e.Kind, version, a.User, a.Password, to)
	if err != nil {
		return a, nil, err
	}
	h.copies.Lock()
	defer h.copies.Unlock()
	if h.running == 0 { // so every account of this kind was left by a crash
		left, _ := e.script(ctx, recipe.Carriers)
		for _, n := range strings.Fields(left) {
			if s := recipe.DropCarrier(n); s != "" {
				_, _ = e.script(ctx, s)
			}
		}
	}
	drop := func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_, _ = e.script(ctx, recipe.DropCarrier(a.User))
	}
	if _, err := e.script(ctx, text); err != nil {
		drop()
		return a, nil, told(err, "DBS-COPY-ACCOUNT", "The account for the copy could not be created.", a.Password)
	}
	h.running++
	return a, func() {
		h.copies.Lock()
		defer h.copies.Unlock()
		drop()
		h.running--
	}, nil
}

func (h *helper) dump(c *ops.Call, in DumpIn, s *rpc.Stream) error {
	// The names are checked before anything is called.
	if _, err := recipe.Dump(in.Kind, in.Database, recipe.Access{User: "x", Password: in.Password}, in.Structure); err != nil {
		return err
	}
	e, err := h.enter(c, in.Which)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c, copyLimit)
	defer cancel()
	a, end, err := h.carrier(ctx, e, "")
	if err != nil {
		return err
	}
	defer end()
	if e.Kind == recipe.Valkey || e.Kind == recipe.Redis {
		a.Password = in.Password
	}
	cmd, err := recipe.Dump(e.Kind, in.Database, a, in.Structure, e.at...)
	if err != nil {
		return err
	}
	path, err := program(e.Kind, e.Version, cmd.Argv[0])
	if err != nil {
		return err
	}
	last := &outside.Tail{Most: recipe.Tail}
	if err := child(ctx, e.runs, path, cmd, nil, io.MultiWriter(s, last)); err != nil {
		return told(err, "DBS-DUMP", "The database could not be copied.", a.Password)
	}
	if !recipe.Complete(e.Kind, last.B) {
		return fault.New(502, "DBS-DUMP", "The copy of the database is not complete.", "Try again.")
	}
	return nil
}

func (h *helper) load(c *ops.Call, in LoadIn, s *rpc.Stream) error {
	if _, err := recipe.Load(in.Kind, "", in.To, recipe.Access{User: "x"}, in.Structure); err != nil {
		return err
	}
	create, err := recipe.Create(in.Kind, in.To, in.Like)
	if err != nil {
		return err
	}
	e, err := h.enter(c, in.Which)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c, copyLimit)
	defer cancel()
	if out, err := e.script(ctx, recipe.Exists(e.Kind, in.To)); err != nil {
		return told(err, "DBS-LOAD", "The database did not answer.")
	} else if out == "1" {
		return fault.New(409, "DBS-EXISTS", "There is a database of this name already. Nothing was changed.", "Choose another name.").With("name", in.To)
	}
	// If this fails, somebody else may have made one of this name meanwhile.
	// After it, the database is ours to take back.
	if _, err := e.script(ctx, create); err != nil {
		return told(err, "DBS-LOAD", "The new database could not be created.")
	}
	if err := h.fill(ctx, e, in, s); err != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if _, left := e.script(ctx, recipe.Drop(e.Kind, in.To)); left != nil {
			c.Log.Warn("a half-read database was left", "database", in.To, "err", left)
		}
		return err
	}
	return nil
}

func (h *helper) fill(ctx context.Context, e entrance, in LoadIn, s *rpc.Stream) error {
	a, end, err := h.carrier(ctx, e, in.To)
	if err != nil {
		return err
	}
	defer end()
	cmd, err := recipe.Load(e.Kind, "", in.To, a, in.Structure, e.at...)
	if err != nil {
		return err
	}
	path, err := program(e.Kind, e.Version, cmd.Argv[0])
	if err != nil {
		return err
	}
	if err := s.Send(struct{}{}); err != nil {
		return err
	}
	last := &outside.Tail{Most: recipe.Tail}
	if err := child(ctx, e.runs, path, cmd, io.TeeReader(s.Reader(), last), io.Discard); err != nil {
		return told(err, "DBS-LOAD", "The copy could not be read into the database.", a.Password)
	}
	if !recipe.Complete(e.Kind, last.B) {
		return fault.New(422, "DBS-LOAD", "This copy is not complete, so nothing of it was kept.", "Choose another copy.")
	}
	if ask := recipe.Users(e.Kind, in.Like); ask != "" {
		users, err := e.script(ctx, ask)
		if err == nil {
			_, err = e.script(ctx, recipe.Alike(in.To, users))
		}
		return told(err, "DBS-LOAD", "The rights of the original could not be given to the copy.")
	}
	return nil
}
