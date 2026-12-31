package web

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/helper/safety"
)

// Return is `nova entrance-return [start]`. systemd calls it when the helper
// has ended, however that happened, and with "start" while the machine starts,
// before the web server does.
func Return(ctx context.Context, args []string) error {
	h := here()
	if os.Getuid() != 0 || len(h.table) == 0 {
		return nil
	}
	if len(args) == 0 || args[0] != "start" {
		return h.recover(ctx, true)
	}
	if !exists(h.at(openFile)) {
		return nil
	}
	free, err := h.lock(ctx, 0)
	if err != nil {
		return err
	}
	defer free()
	return h.back(ctx, false)
}

// Leave is called when NOVA is removed from the server. The addresses go on
// working without it: Caddy gets its certificates by itself from now on, and
// for the others out hears until when the present ones last. deep also removes
// what only NOVA itself would need. Everything is an ordinary setting of the
// web server; protected addresses stay closed, because nobody answers for them.
func Leave(ctx context.Context, deep bool, out io.Writer) error {
	h := here()
	if len(h.table) == 0 {
		return nil
	}
	return h.farewell(ctx, deep, out)
}

func (h *helper) farewell(ctx context.Context, deep bool, out io.Writer) error {
	n, srv, err := h.ready()
	if errors.Is(err, errNone) {
		return h.recover(ctx, true)
	}
	if err != nil {
		return err
	}
	free, err := h.settled(ctx)
	if err != nil {
		return err
	}
	defer free()
	s, err := h.state()
	if err != nil {
		return err
	}
	// Nobody writes proofs any more, and the account that did is deleted.
	if err := clearProofs(h.layout.Proof); err != nil {
		return err
	}
	if len(s.Sites) == 0 {
		return nil
	}
	fmt.Fprintf(out, "Your %d addresses keep working. Their settings are ordinary files of %s in %s.\n", len(s.Sites), srv.unit, h.layout.Root)
	if gated := slices.ContainsFunc(s.Sites, func(x entrance.Site) bool { return x.Gate != nil }); gated {
		fmt.Fprintln(out, "Protected addresses stay closed, because NOVA no longer checks who comes. Take the rule out of their files to open them.")
	}
	own := false
	if srv.kind == entrance.Caddy {
		if err := h.release(ctx, srv, n, s); err != nil {
			fmt.Fprintf(out, "Caddy could not take over the certificates: %v\n", err)
		} else {
			fmt.Fprintln(out, "From now on, Caddy gets and renews their certificates by itself.")
			own = true
		}
	}
	if !own {
		h.ends(s, out)
	}
	if deep {
		v := h.current()
		h.prune(v)
		l, _ := os.ReadDir(h.at("versions"))
		for _, e := range l {
			if e.Name() != number12(v) {
				err = errors.Join(err, os.RemoveAll(h.at("versions", e.Name())))
			}
		}
	}
	return err
}

// release writes the state once more, without NOVA's certificates and without
// the reports for NOVA, and exchanges it like every other one. There is no
// Core that could confirm it, so the test and the running service decide.
func (h *helper) release(ctx context.Context, srv server, n note, s entrance.State) error {
	l, err := h.layoutOf(ctx, srv, n)
	if err != nil {
		return err
	}
	l.Automatic = true
	x := exchange{From: h.current(), To: h.current() + 1, Before: n}
	s.Version, s.Traffic = x.To, nil
	for i := range s.Sites {
		s.Sites[i].Record = false
	}
	files, err := h.render(srv, &s, l)
	if err != nil {
		return err
	}
	gid, err := h.group(ctx, srv)
	if err != nil {
		return err
	}
	if err := h.version(x.To, files, gid); err != nil {
		return err
	}
	after, loaded, err := h.change(ctx, srv, l, n, x)
	if err != nil {
		return broken(err, h.back(ctx, loaded))
	}
	return h.commit(after)
}

// ends says until when the certificates last.
func (h *helper) ends(s entrance.State, out io.Writer) {
	var first time.Time
	var names []string
	for _, x := range s.Sites {
		if x.Certificate == "" || len(x.Names) == 0 {
			continue
		}
		b, err := small(h.layout.Chain(x.Certificate), mostChain)
		if err != nil {
			continue
		}
		var c []*x509.Certificate
		if c, err = parseChain(b); err != nil {
			continue
		}
		if first.IsZero() || c[0].NotAfter.Before(first) {
			first = c[0].NotAfter
		}
		names = append(names, x.Names[0]+" ("+c[0].NotAfter.Format("2 January 2006")+")")
	}
	if len(names) == 0 {
		return
	}
	fmt.Fprintf(out, "Nobody renews their certificates any more. Get new ones before %s, for example with certbot. They end on:\n  %s\n", first.Format("2 January 2006"), strings.Join(names, "\n  "))
}

// clearProofs empties the folder that an account without rights could write
// to, without following a link out of it, and gives it to root.
func clearProofs(p string) error {
	r, err := os.OpenRoot(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer r.Close()
	l, err := fs.ReadDir(r.FS(), ".")
	for _, e := range l {
		err = errors.Join(err, r.RemoveAll(e.Name()))
	}
	if os.Getuid() == 0 {
		err = errors.Join(err, os.Lchown(p, 0, 0))
	}
	return errors.Join(err, safety.SyncDir(filepath.Dir(p)))
}
