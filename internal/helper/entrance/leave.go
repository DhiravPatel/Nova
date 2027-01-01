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
	"github.com/nova-desktop/nova/internal/helper/entrance/api"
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
	if err := h.farewell(ctx, deep, out); err != nil || !deep {
		return err
	}
	return h.nothing()
}

// nothing removes NOVA's folder if no web server reads it any more. Files of
// somebody else that are parked there stay.
func (h *helper) nothing() error {
	n, err := h.note()
	if err != nil || n.Kind != "" || exists(h.at(openFile)) || exists(h.at("current")) {
		return err
	}
	if l, _ := os.ReadDir(h.at("parked")); len(l) > 0 {
		return nil
	}
	l, err := os.ReadDir(h.layout.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, e := range l {
		if name := e.Name(); vaultName.MatchString(name) || slices.Contains([]string{"versions", "global", "parked", lockFile}, name) {
			err = errors.Join(err, os.RemoveAll(h.at(name)))
		}
	}
	err = errors.Join(err, os.RemoveAll(h.shows))
	_ = os.Remove(h.layout.Root) // stays if something unknown is in it
	return err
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
	// NOVA's own address leads nowhere any more (INS-08).
	if slices.ContainsFunc(s.Sites, entrance.IsDoor) {
		if gone, err := h.vanished(ctx, n); err != nil {
			return err
		} else if !gone {
			if _, err := h.release(ctx, srv, n, s, false); err != nil {
				fmt.Fprintf(out, "The address of NOVA itself stays in the settings of %s and shows an error: %v\n", srv.unit, err)
			} else if n, srv, err = h.ready(); err != nil {
				return err
			} else if s, err = h.state(); err != nil {
				return err
			}
		}
	}
	if len(s.Sites) == 0 {
		// Nothing there needs NOVA's settings, so a web server that was here
		// before is as it was. One that NOVA installed goes on, empty.
		if !n.Installed && len(n.Parked) == 0 {
			if gone, err := h.vanished(ctx, n); err != nil || gone {
				return errors.Join(err, h.vacate(ctx, n))
			}
			return h.leave(ctx, srv, n, true)
		}
		return nil
	}
	if gone, err := h.vanished(ctx, n); err != nil {
		return err
	} else if gone {
		fmt.Fprintf(out, "The web server of your addresses (%s) is no longer on this server, so nobody shows them.\n", srv.unit)
		return nil
	}
	what := "Your address keeps"
	if len(s.Sites) != 1 {
		what = fmt.Sprintf("Your %d addresses keep", len(s.Sites))
	}
	fmt.Fprintf(out, "%s working. The settings are ordinary files of %s in %s.\n", what, srv.unit, h.layout.Root)
	if gated := slices.ContainsFunc(s.Sites, func(x entrance.Site) bool { return x.Gate != nil }); gated {
		fmt.Fprintln(out, "Protected addresses stay closed, because NOVA no longer checks who comes. Take the rule out of their files to open them.")
	}
	own := false
	if srv.kind == entrance.Caddy {
		// Without them in its hands, Caddy keeps reading NOVA's files.
		err := h.lend(ctx, srv, n, s)
		var closed []api.Closed
		if err == nil {
			closed, err = h.release(ctx, srv, n, s, true)
		}
		if err != nil {
			fmt.Fprintf(out, "Caddy could not take over the certificates: %v\n", err)
		} else {
			fmt.Fprintln(out, "Caddy takes the present certificates over and renews them by itself.")
			for _, x := range closed {
				fmt.Fprintf(out, "%s is no longer shown, because others than root can put links there (%s). This Caddy would follow them to its private keys.\n", x.Folder, x.Where)
			}
			own = true
		}
	}
	if !own {
		// Otherwise nginx would write a line into its log for each request that
		// it cannot report any more, some with the query.
		if s.Traffic != nil && srv.kind != entrance.Caddy {
			if _, err := h.release(ctx, srv, n, s, false); err != nil {
				fmt.Fprintf(out, "%s still tries to report requests to NOVA, which fills its log: %v\n", srv.unit, err)
			}
		}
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
		err = errors.Join(err, h.sweep(0))
	}
	return err
}

// release writes the state once more, without the reports for NOVA, without
// the address of NOVA itself and, if automatic, without NOVA's certificates, and exchanges it like every other one. There is no
// Core that could confirm it, so the test and the running service decide.
func (h *helper) release(ctx context.Context, srv server, n note, s entrance.State, automatic bool) ([]api.Closed, error) {
	l, err := h.layoutOf(ctx, srv, n)
	if err != nil {
		return nil, err
	}
	l.Automatic = automatic
	s.Sites = slices.DeleteFunc(slices.Clone(s.Sites), entrance.IsDoor)
	x := exchange{From: h.current(), To: h.current() + 1, Before: n}
	s.Version, s.Traffic = x.To, nil
	for i := range s.Sites {
		s.Sites[i].Record = false
	}
	files, closed, err := h.render(ctx, srv, &s, l)
	if err != nil {
		return nil, err
	}
	gid, err := h.group(ctx, srv)
	if err != nil {
		return nil, err
	}
	if err := h.version(x.To, files, gid); err != nil {
		return nil, err
	}
	after, loaded, err := h.change(ctx, srv, l, n, x)
	if err != nil {
		return nil, broken(err, h.back(ctx, loaded))
	}
	return closed, h.commit(after)
}

// ends says until when the certificates last.
func (h *helper) ends(s entrance.State, out io.Writer) {
	l := h.layout
	l.Vault = h.vault()
	var first time.Time
	var names []string
	for _, x := range s.Sites {
		if x.Certificate == "" || len(x.Names) == 0 {
			continue
		}
		b, err := small(l.Chain(x.Certificate), mostChain)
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
