package web

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/ops"
)

// A certificate lies in <vault>/<id>/<fingerprint>/ with chain.pem and
// key.pem. Such a folder never changes; the link current chooses one. The key
// of a request waits in <vault>/<id>/request/ until the chain comes.

const (
	keepCertificates = 3
	mostNames        = 100
	mostChain        = 256 << 10
)

var (
	certID     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	certFolder = regexp.MustCompile(`^[0-9a-f]{32}$`)
	hostName   = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
)

func checkID(id string) error {
	if !certID.MatchString(id) {
		return fault.Invalid("id", "This is not the number of a certificate.")
	}
	return nil
}

func (h *helper) key(c *ops.Call, in api.KeyIn) (out api.KeyOut, err error) {
	if err := checkID(in.ID); err != nil {
		return out, err
	}
	if len(in.Names) == 0 || len(in.Names) > mostNames {
		return out, fault.Invalid("names", "Enter 1 to 100 names.")
	}
	full, numbers := []string(nil), []net.IP(nil)
	for i, n := range in.Names {
		if a, err := netip.ParseAddr(n); err == nil && a.String() == n && a.Zone() == "" && !a.Is4In6() && a.IsGlobalUnicast() && !a.IsPrivate() && !slices.Contains(in.Names[:i], n) {
			numbers = append(numbers, a.AsSlice()) // the bare address of NOVA (INS-09)
			continue
		}
		// What ends in a number is an address in an unusual form, such as 093.1.2.3 or 0x7f.1.
		if last := n[strings.LastIndex(n, ".")+1:]; len(n) > 253 || !hostName.MatchString(n) || last[0] >= '0' && last[0] <= '9' || slices.Contains(in.Names[:i], n) {
			return out, fault.Invalid("names", "One of the names is not a full name in small letters.").With("name", n)
		}
		full = append(full, n)
	}
	free, dir, gid, err := h.keeping(c, in.ID)
	if err != nil {
		return out, err
	}
	defer free()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return out, err
	}
	if out.Request, err = x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: full, IPAddresses: numbers}, key); err != nil {
		return out, err
	}
	b, err := keyPEM(key)
	if err != nil {
		return out, err
	}
	if err := folder(dir, mode(gid, 0o750, 0o700), gid); err != nil {
		return out, err
	}
	return out, h.whole(filepath.Join(dir, "request"), 0, map[string][]byte{"key.pem": b, "request.der": out.Request})
}

// keeping opens the folder of certificates for a change. dir is the one of id.
func (h *helper) keeping(ctx context.Context, id string) (free func(), dir string, gid int, err error) {
	if free, err = h.settled(ctx); err != nil {
		return nil, "", 0, err
	}
	vault := h.at(h.vault())
	_, srv, err := h.ready()
	if err == nil {
		if gid, err = h.group(ctx, srv); err == nil {
			err = folder(vault, mode(gid, 0o750, 0o700), gid)
		}
	}
	if err != nil {
		free()
		return nil, "", 0, err
	}
	return free, filepath.Join(vault, id), gid, nil
}

// whole puts a folder of files in place in one step.
func (h *helper) whole(dir string, gid int, files map[string][]byte) error {
	tmp := dir + ".new"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if err := folder(tmp, mode(gid, 0o750, 0o700), gid); err != nil {
		return err
	}
	for n, b := range files {
		if err := put(filepath.Join(tmp, n), b, mode(gid, 0o640, 0o600), gid); err != nil {
			return err
		}
	}
	if err := errors.Join(safety.SyncDir(tmp), os.RemoveAll(dir)); err != nil {
		return err
	}
	return errors.Join(os.Rename(tmp, dir), safety.SyncDir(filepath.Dir(dir)))
}

// store takes the chain for the last request. A chain that was stored before
// becomes the present one again, for which its first certificate is enough.
func (h *helper) store(c *ops.Call, in api.StoreIn) (out api.Stored, err error) {
	if err := checkID(in.ID); err != nil {
		return out, err
	}
	chain, err := parseChain([]byte(in.Chain))
	if err != nil {
		return out, err
	}
	free, dir, gid, err := h.keeping(c, in.ID)
	if err != nil {
		return out, err
	}
	defer free()
	if err := lasting(chain[0]); err != nil {
		return out, err
	}
	name := folderOf(chain[0])
	if exists(filepath.Join(dir, name, "key.pem")) {
		return stored(in.ID, chain[0]), h.choose(dir, name)
	}
	pemKey, err := small(filepath.Join(dir, "request", "key.pem"), 64<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return out, fault.New(409, "DOM-CERTIFICATE", "No request waits for this certificate.", "Ask for the certificate again.")
	}
	if err != nil {
		return out, err
	}
	der, err := small(filepath.Join(dir, "request", "request.der"), 64<<10)
	if err != nil {
		return out, err
	}
	asked, err := x509.ParseCertificateRequest(der)
	if err != nil {
		return out, err
	}
	key, err := parseKey(pemKey)
	if err != nil {
		return out, err
	}
	if err := fits(chain, key, namesOf(asked.DNSNames, asked.IPAddresses)); err != nil {
		return out, err
	}
	if err := h.whole(filepath.Join(dir, name), gid, map[string][]byte{"chain.pem": chainPEM(chain), "key.pem": pemKey}); err != nil {
		return out, err
	}
	if err := h.choose(dir, name); err != nil {
		return out, err
	}
	return stored(in.ID, chain[0]), os.RemoveAll(filepath.Join(dir, "request"))
}

// choose makes a stored certificate the present one and removes old ones,
// never one that a running web server or a return may need.
func (h *helper) choose(dir, name string) error {
	if err := link(filepath.Join(dir, "current"), name); err != nil {
		return err
	}
	n, err := h.note()
	if err != nil {
		return err
	}
	l, _ := os.ReadDir(dir)
	type old struct {
		name string
		at   time.Time
	}
	var o []old
	for _, e := range l {
		if i, err := e.Info(); err == nil && certFolder.MatchString(e.Name()) && e.Name() != name && e.Name() != n.Certificates[filepath.Base(dir)] {
			o = append(o, old{e.Name(), i.ModTime()})
		}
	}
	slices.SortFunc(o, func(a, b old) int { return b.at.Compare(a.at) })
	for i, e := range o {
		if i >= keepCertificates-1 {
			_ = os.RemoveAll(filepath.Join(dir, e.name))
		}
	}
	return nil
}

// take copies the certificate of a present site. The caller names the site;
// where the files are is read from the settings of the web server.
func (h *helper) take(c *ops.Call, in api.TakeIn) (out api.Stored, err error) {
	if err := checkID(in.ID); err != nil {
		return out, err
	}
	srv, ok := h.table[in.Kind]
	if !ok || in.Kind == entrance.Traefik {
		return out, fault.Invalid("kind", "NOVA cannot read certificates of this web server.")
	}
	if !hostName.MatchString(in.Name) {
		return out, fault.Invalid("name", "Enter a full name.")
	}
	found, err := h.lang.read(srv.kind, srv.first, calm{os.DirFS("/")})
	if err != nil {
		return out, err
	}
	// The same name has one entry for each port, and the open one has none.
	var chainFile, keyFile string
	there := false
	for _, f := range found {
		if f.File != in.File || !slices.Contains(f.Names, in.Name) {
			continue
		}
		if there = true; f.Certificate != "" {
			chainFile, keyFile = f.Certificate, f.Key
			break
		}
	}
	none := fault.New(404, "DOM-NO-CERTIFICATE", "This address has no certificate that NOVA could take over.", "Ask for a new certificate.")
	if !there {
		return out, none
	}
	if chainFile == "" && srv.kind == entrance.Caddy {
		chainFile, keyFile = h.caddyOwn(c, srv, in.Name)
	}
	if !filepath.IsAbs(chainFile) || !filepath.IsAbs(keyFile) {
		return out, none
	}
	b, err := small(chainFile, mostChain)
	if err != nil {
		return out, none.WithDetail(fault.From(err).Message)
	}
	pemKey, err := small(keyFile, 64<<10)
	if err != nil {
		return out, none.WithDetail(fault.From(err).Message)
	}
	chain, err := parseChain(b)
	if err != nil {
		return out, err
	}
	key, err := parseKey(pemKey)
	if err != nil {
		return out, err
	}
	if err := errors.Join(lasting(chain[0]), fits(chain, key, []string{in.Name})); err != nil {
		return out, err
	}
	free, dir, gid, err := h.keeping(c, in.ID)
	if err != nil {
		return out, err
	}
	defer free()
	if pemKey, err = keyPEM(key); err != nil { // the key alone, whatever else was in the file
		return out, err
	}
	name := folderOf(chain[0])
	if err := folder(dir, mode(gid, 0o750, 0o700), gid); err != nil {
		return out, err
	}
	if err := h.whole(filepath.Join(dir, name), gid, map[string][]byte{"chain.pem": chainPEM(chain), "key.pem": pemKey}); err != nil {
		return out, err
	}
	return stored(in.ID, chain[0]), h.choose(dir, name)
}

// caddyOwn finds the newest certificate that Caddy got for a name by itself.
func (h *helper) caddyOwn(ctx context.Context, srv server, name string) (chain, key string) {
	u, err := h.sys.Unit(ctx, srv.unit)
	if err != nil {
		return "", ""
	}
	l, _ := filepath.Glob(filepath.Join(homeOf(u.Account), ".local/share/caddy/certificates/*", name, name+".crt"))
	var at time.Time
	for _, p := range l {
		if st, err := os.Stat(p); err == nil && st.ModTime().After(at) {
			at, chain, key = st.ModTime(), p, strings.TrimSuffix(p, ".crt")+".key"
		}
	}
	return chain, key
}

type forgetIn struct {
	ID string `json:"id"`
}

func (h *helper) forget(c *ops.Call, in forgetIn) (out struct{}, err error) {
	if err := checkID(in.ID); err != nil {
		return out, err
	}
	free, err := h.settled(c)
	if err != nil {
		return out, err
	}
	defer free()
	s, err := h.state()
	if err != nil {
		return out, err
	}
	for _, x := range s.Sites {
		if x.Certificate == in.ID {
			return out, fault.New(409, "DOM-IN-USE", "This certificate is in use.", "Remove it from its address first.").With("site", x.ID)
		}
	}
	return out, os.RemoveAll(h.at(h.vault(), in.ID))
}

// state is the one in force, or an empty one.
func (h *helper) state() (s entrance.State, err error) {
	b, err := small(h.at("current", stateFile), entrance.MaxState*2)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// inForce is the chosen folder of each certificate.
func (h *helper) inForce() (map[string]string, error) {
	out := map[string]string{}
	vault := h.vault()
	l, err := os.ReadDir(h.at(vault))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range l {
		t, err := os.Readlink(h.at(vault, e.Name(), "current"))
		if err == nil && certID.MatchString(e.Name()) && certFolder.MatchString(t) && exists(h.at(vault, e.Name(), t, "key.pem")) {
			out[e.Name()] = t
		}
	}
	return out, nil
}

func (h *helper) certificates() (map[string]bool, error) {
	l, err := h.inForce()
	out := map[string]bool{}
	for id := range l {
		out[id] = true
	}
	return out, err
}

// regroup gives the certificates to the group of another web server.
func (h *helper) regroup(gid int) error {
	top := h.at(h.vault())
	if !exists(top) {
		return nil
	}
	return filepath.WalkDir(top, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() && e.Name() == "request" {
			return fs.SkipDir
		}
		if os.Getuid() == 0 {
			err = os.Lchown(p, 0, gid) //nolint:gosec // nobody without rights can change this tree
		}
		switch {
		case e.IsDir():
			return errors.Join(err, os.Chmod(p, mode(gid, 0o750, 0o700))) //nolint:gosec // nobody without rights can change this tree
		case e.Type().IsRegular():
			return errors.Join(err, os.Chmod(p, mode(gid, 0o640, 0o600))) //nolint:gosec // nobody without rights can change this tree
		}
		return err
	})
}

// ---- What a certificate must be ------------------------------------------------

func unfit(why string) *fault.Fault {
	return fault.New(422, "DOM-CERTIFICATE", "This certificate cannot be used: "+why+".", "Ask for a new one.")
}

// parseChain reads certificates in PEM, the own one first, each one signed by
// the next.
func parseChain(b []byte) (l []*x509.Certificate, err error) {
	if len(b) > mostChain {
		return nil, unfit("it is too long")
	}
	for {
		var p *pem.Block
		if p, b = pem.Decode(b); p == nil {
			break
		}
		if p.Type != "CERTIFICATE" { // some keep the key in the same file
			continue
		}
		c, err := x509.ParseCertificate(p.Bytes)
		if err != nil || len(l) == 10 {
			return nil, unfit("the chain cannot be read")
		}
		l = append(l, c)
	}
	if len(l) == 0 {
		return nil, unfit("there is none")
	}
	for i := range l[1:] {
		if l[i].CheckSignatureFrom(l[i+1]) != nil {
			return nil, unfit("the chain is not in order")
		}
	}
	if l[0].IsCA {
		return nil, unfit("the first one belongs to an authority")
	}
	return l, nil
}

func lasting(c *x509.Certificate) error {
	now := time.Now()
	if now.After(c.NotAfter) {
		return unfit("it has expired").With("end", c.NotAfter.UTC().Format(time.RFC3339))
	}
	if now.Before(c.NotBefore.Add(-5 * time.Minute)) { // clocks differ a little
		return unfit("it is not valid yet").With("start", c.NotBefore.UTC().Format(time.RFC3339))
	}
	return nil
}

func fits(chain []*x509.Certificate, key crypto.Signer, names []string) error {
	pub, ok := key.Public().(interface{ Equal(crypto.PublicKey) bool })
	if !ok || !pub.Equal(chain[0].PublicKey) {
		return unfit("it belongs to another key")
	}
	for _, n := range names {
		if chain[0].VerifyHostname(n) != nil {
			return unfit("it is not for "+n).With("name", n)
		}
	}
	return nil
}

func parseKey(b []byte) (crypto.Signer, error) {
	for {
		var p *pem.Block
		if p, b = pem.Decode(b); p == nil {
			return nil, unfit("its key cannot be read")
		}
		var k any
		var err error
		switch p.Type {
		case "PRIVATE KEY":
			k, err = x509.ParsePKCS8PrivateKey(p.Bytes)
		case "EC PRIVATE KEY":
			k, err = x509.ParseECPrivateKey(p.Bytes)
		case "RSA PRIVATE KEY":
			k, err = x509.ParsePKCS1PrivateKey(p.Bytes)
		default: // parameters, or the certificate in the same file
			continue
		}
		if s, ok := k.(crypto.Signer); ok && err == nil {
			return s, nil
		}
		return nil, unfit("its key cannot be read")
	}
}

func keyPEM(k crypto.Signer) ([]byte, error) {
	b, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}), nil
}

func onePEM(c *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
}

func chainPEM(l []*x509.Certificate) []byte {
	var b bytes.Buffer
	for _, c := range l {
		b.Write(onePEM(c))
	}
	return b.Bytes()
}

func folderOf(c *x509.Certificate) string {
	s := sha256.Sum256(c.Raw)
	return hex.EncodeToString(s[:16])
}

// namesOf joins names and bare addresses.
func namesOf(names []string, numbers []net.IP) []string {
	out := append([]string{}, names...)
	for _, n := range numbers {
		if a, ok := netip.AddrFromSlice(n); ok {
			out = append(out, a.Unmap().String())
		}
	}
	return out
}

func stored(id string, c *x509.Certificate) api.Stored {
	s := sha256.Sum256(c.Raw)
	issuer := c.Issuer.CommonName
	if len(c.Issuer.Organization) > 0 {
		issuer = strings.TrimSpace(c.Issuer.Organization[0] + " " + issuer)
	}
	names := namesOf(c.DNSNames, c.IPAddresses)
	return api.Stored{ID: id, Names: names, Issuer: issuer, Start: c.NotBefore.UTC().Format(time.RFC3339), End: c.NotAfter.UTC().Format(time.RFC3339), Fingerprint: hex.EncodeToString(s[:]), Leaf: string(onePEM(c))}
}
