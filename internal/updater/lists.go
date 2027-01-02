package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/paths"
)

const maxList = 4 << 20

// Lists are the two things that can be asked for.
const (
	Versions     = "versions"
	NoticesAsked = "notices"
)

func client() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 15 * time.Second, ResponseHeaderTimeout: 30 * time.Second,
			DialContext: (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
		},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return errors.New("too many redirects")
			}
			return allowed(r.URL)
		},
	}
}

// allowed accepts encrypted addresses, and unencrypted ones only on this
// server itself (a mirror for tests). Everything that is fetched is checked
// by its signature or checksum as well.
func allowed(u *url.URL) error {
	if u.Scheme == "https" && u.Host != "" {
		return nil
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme == "http" && ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("the address %s is not encrypted", u.Redacted())
}

func get(ctx context.Context, rel install.Release, version, path string) (*http.Response, error) {
	if strings.Contains(path, "..") {
		return nil, errors.New("the path leaves the repository")
	}
	u, err := url.Parse(strings.TrimSuffix(rel.Repository, "/") + "/" + strings.TrimPrefix(path, "/"))
	if err != nil {
		return nil, err
	}
	if err := allowed(u); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	// Nothing about the server is sent, only its version and channel.
	req.Header.Set("User-Agent", "nova/"+version+" ("+rel.Channel+")")
	res, err := client().Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("%s answers with %s", u.Host, res.Status)
	}
	return res, nil
}

// keys of a kind: the one from the installation and an announced replacement.
func keys(builtin, announced string) (out []ed25519.PublicKey) {
	for _, s := range []string{builtin, announced} {
		if k, err := ParseKey(s); err == nil {
			out = append(out, k)
		}
	}
	return out
}

// Fetch asks for one list and accepts it if it is genuine and not older than
// the last one.
func Fetch(ctx context.Context, d paths.Dirs, version, what string) error {
	rel, err := install.LoadRelease(d)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	raw, err := func() ([]byte, error) {
		res, err := get(ctx, rel, version, "lists/"+what+".json")
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(io.LimitReader(res.Body, maxList+1))
		if err == nil && len(b) > maxList {
			err = errors.New("the list is too large")
		}
		return b, err
	}()
	if err != nil {
		return note(d, what, err)
	}
	return Accept(d, rel, what, raw)
}

// note keeps a failure for the About page and returns it.
func note(d paths.Dirs, what string, cause error) error {
	st, err := LoadStatus(d)
	if err != nil {
		return errors.Join(cause, err)
	}
	st.TriedAt = time.Now().UTC()
	if what == Versions {
		st.VersionsError = cause.Error()
	} else {
		st.NoticesError = cause.Error()
	}
	return errors.Join(cause, st.save(d))
}

// Accept takes a fetched or uploaded list.
func Accept(d paths.Dirs, rel install.Release, what string, raw []byte) error {
	if err := os.MkdirAll(Dir(d), 0o755); err != nil {
		return err
	}
	st, err := LoadStatus(d)
	if err != nil {
		return err
	}
	if st.VersionsAt.IsZero() && st.NoticesAt.IsZero() && st.Share == 0 {
		n, err := rand.Int(rand.Reader, big.NewInt(100))
		if err != nil {
			return err
		}
		st.Share = int(n.Int64())
	}
	now := time.Now().UTC()
	st.TriedAt = now
	switch what {
	case Versions:
		var l List
		if err := open(KindVersions, raw, keys(rel.VersionsKey, st.VersionsKey), &l); err != nil {
			return note(d, what, err)
		}
		if err := l.check(st.SeenVersions, rel.Built, now); err != nil {
			return note(d, what, err)
		}
		st.List, st.VersionsAt, st.VersionsError, st.SeenVersions = &l, now, "", Seen{l.Serial, l.Created}
		st.announce(l.Head)
	case NoticesAsked:
		var n Notices
		if err := open(KindNotices, raw, keys(rel.NoticesKey, st.NoticesKey), &n); err != nil {
			return note(d, what, err)
		}
		if err := n.check(st.SeenNotices, rel.Built, now); err != nil {
			return note(d, what, err)
		}
		st.Notices, st.NoticesAt, st.NoticesError, st.SeenNotices = &n, now, "", Seen{n.Serial, n.Created}
		st.announce(n.Head)
	default:
		return fmt.Errorf("unknown list %q", what)
	}
	if err := st.save(d); err != nil {
		return err
	}
	// The signed form is kept, because the Updater checks it once more before
	// it changes anything.
	return install.WriteFile(file(d, what+".signed.json"), raw, 0o644)
}

func (s *Status) announce(h Head) {
	if _, err := ParseKey(h.NewVersionsKey); err == nil {
		s.VersionsKey = h.NewVersionsKey
	}
	if _, err := ParseKey(h.NewNoticesKey); err == nil {
		s.NoticesKey = h.NewNoticesKey
	}
}

// trusted returns the list of versions, checked again from its signed form.
func trusted(d paths.Dirs, rel install.Release, st Status) (l List, err error) {
	raw, err := os.ReadFile(file(d, Versions+".signed.json"))
	if err != nil {
		return l, err
	}
	if err := open(KindVersions, raw, keys(rel.VersionsKey, st.VersionsKey), &l); err != nil {
		return l, err
	}
	return l, l.check(st.SeenVersions, rel.Built, time.Now())
}

// genuine compares a stored package with the signed list from which it came.
// It lies here for weeks, and going back installs it as root. Without a known
// checksum nothing is installed.
func genuine(d paths.Dirs, st Status, version, format, path string) error {
	p, ok := st.Sums[version]
	if !ok {
		// The signature counts here, not the age: nothing new is offered.
		rel, err := install.LoadRelease(d)
		if err != nil {
			return err
		}
		var l List
		if raw, err := os.ReadFile(file(d, Versions+".signed.json")); err == nil && open(KindVersions, raw, keys(rel.VersionsKey, st.VersionsKey), &l) == nil {
			if v := l.Find(version); v != nil {
				p, err = v.packageFor(format)
				ok = err == nil
			}
		}
	}
	if !ok {
		return fmt.Errorf("the stored package of version %s cannot be checked, because no signed list names it", version)
	}
	if err := fits(path, p); err != nil {
		return fmt.Errorf("the stored package of version %s: %w", version, err)
	}
	return nil
}

func (l *List) Find(version string) *Version {
	if l == nil {
		return nil
	}
	for i := range l.Versions {
		if l.Versions[i].Version == version {
			return &l.Versions[i]
		}
	}
	return nil
}

// Offer returns the newest version that this server may install, or nil.
func (s Status) Offer(own, channel string) *Version {
	if s.List == nil {
		return nil
	}
	var best *Version
	for i := range s.List.Versions {
		v := &s.List.Versions[i]
		if v.Channel != channel || !ValidVersion(v.Version) || Compare(v.Version, own) <= 0 || (v.From != "" && Compare(own, v.From) < 0) {
			continue
		}
		if !v.Critical && s.Share >= v.Share {
			continue // not yet this server's turn
		}
		if best == nil || Compare(v.Version, best.Version) > 0 {
			best = v
		}
	}
	return best
}

func (v *Version) packageFor(format string) (Package, error) {
	for _, p := range v.Packages {
		if p.Format == format && p.Arch == runtime.GOARCH {
			return p, nil
		}
	}
	return Package{}, fmt.Errorf("version %s has no %s package for %s", v.Version, format, runtime.GOARCH)
}

// download fetches a package and returns it only if size and checksum are
// those of the signed list. A file that is already there is checked the same.
func download(ctx context.Context, rel install.Release, own string, p Package, to string) error {
	if fits(to, p) == nil {
		return nil
	}
	res, err := get(ctx, rel, own, p.Path)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	tmp := to + ".part"
	defer os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(res.Body, p.Size+1))
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := fits(tmp, p); err != nil {
		return err
	}
	return os.Rename(tmp, to)
}

func fits(path string, p Package) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if n != p.Size || hex.EncodeToString(h.Sum(nil)) != p.SHA256 {
		return errors.New("the package differs from the signed list")
	}
	return nil
}
