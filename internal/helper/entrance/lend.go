package web

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
)

// issuerKey is the name under which Caddy keeps what its first authority has
// issued. It only decides where Caddy looks; the next one comes from there.
const issuerKey = "acme-v02.api.letsencrypt.org-directory"

var (
	storageAny  = regexp.MustCompile(`(?m)^[ \t]*storage[ \t{]`)
	storageLine = regexp.MustCompile(`(?m)^[ \t]*storage[ \t]+file_system[ \t]+(?:\{\s*root[ \t]+)?"?(/[^\s"{}]*)`)
)

// storageIn reads the place from settings of Caddy; "" is the usual one.
func storageIn(b []byte) (string, error) {
	if m := storageLine.FindSubmatch(b); m != nil {
		return string(m[1]), nil
	}
	if storageAny.Match(b) {
		return "", errors.New("Caddy keeps its certificates in a place that NOVA does not know")
	}
	return "", nil
}

// lend puts NOVA's present certificates where Caddy keeps its own, before
// NOVA leaves. Otherwise each address would show an error until Caddy has got
// a new certificate, and would stay so where no authority answers. Caddy
// renews them in time, as if it had got them itself.
func (h *helper) lend(ctx context.Context, srv server, n note, s entrance.State) error {
	u, err := h.sys.Unit(ctx, srv.unit)
	if err != nil {
		return err
	}
	account := u.Account
	if account == "" {
		account = "root"
	}
	a, err := user.Lookup(account)
	if err != nil {
		return err
	}
	uid, err1 := strconv.Atoi(a.Uid)
	gid, err2 := strconv.Atoi(a.Gid)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	storage := filepath.Join(a.HomeDir, ".local/share/caddy")
	settings := []string{srv.first}
	if n.Installed {
		if settings, err = filepath.Glob(h.at("global", "*.caddy")); err != nil {
			return err
		}
	}
	for _, p := range settings {
		b, err := small(p, 16<<20)
		if err != nil {
			return err
		}
		at, err := storageIn(b)
		if err != nil {
			return err
		}
		if at != "" {
			storage = at
		}
	}
	return h.lendTo(a.HomeDir, storage, uid, gid, s)
}

// lendTo works inside of the home of Caddy's account and never leaves it: that
// account could have put a link into the way.
func (h *helper) lendTo(home, storage string, uid, gid int, s entrance.State) error {
	in, err := filepath.Rel(home, filepath.Clean(storage))
	if err != nil || !filepath.IsLocal(in) {
		return errors.New("Caddy keeps its certificates in an unusual place: " + storage)
	}
	r, err := os.OpenRoot(home)
	if err != nil {
		return err
	}
	defer r.Close()
	l := h.layout
	l.Vault = h.vault()
	for _, x := range s.Sites {
		if x.Certificate == "" {
			continue
		}
		chain, err := small(l.Chain(x.Certificate), mostChain)
		if err != nil {
			return err
		}
		key, err := small(l.Key(x.Certificate), 1<<20)
		if err != nil {
			return err
		}
		c, err := parseChain(chain)
		if err != nil {
			return err
		}
		if time.Now().After(c[0].NotAfter) {
			continue
		}
		for _, name := range x.Names {
			if c[0].VerifyHostname(name) != nil || strings.ContainsAny(name, `/\*`) {
				continue
			}
			if there, err := fs.Glob(r.FS(), filepath.Join(in, "certificates", "*", name, name+".crt")); err != nil || len(there) > 0 {
				continue // Caddy has one of its own
			}
			at := filepath.Join(in, "certificates", issuerKey, name)
			if err := folders(r, at, uid, gid); err != nil {
				return err
			}
			about, _ := json.Marshal(map[string]any{"sans": c[0].DNSNames, "issuer_data": map[string]any{}})
			for _, f := range []struct {
				end  string
				data []byte
			}{{".key", key}, {".json", about}, {".crt", chain}} {
				if err := own(r, filepath.Join(at, name+f.end), f.data, uid, gid); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// folders makes what is missing, for Caddy's account alone.
func folders(r *os.Root, p string, uid, gid int) error {
	at := ""
	for part := range strings.SplitSeq(p, "/") {
		at = filepath.Join(at, part)
		err := r.Mkdir(at, 0o700)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err == nil {
			err = r.Lchown(at, uid, gid)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// own writes a new file that belongs to Caddy. It is never opened through
// something that is already there.
func own(r *os.Root, p string, b []byte, uid, gid int) error {
	if err := r.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := r.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Chown(uid, gid), f.Sync(), f.Close())
}
