package ins

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	dns "github.com/nova-desktop/nova/internal/names"
	"github.com/nova-desktop/nova/internal/seal"
)

// Certificates for a private network, where no public authority can look
// (INS-10). There are three sources: the network itself (Tailscale), a small
// authority of this server, whose certificate people install once, and a
// single self-made one.

const (
	rootLife = 10 * 365 * 24 * time.Hour
	leafLife = 90 * 24 * time.Hour
	selfLife = 397 * 24 * time.Hour // browsers accept no longer ones
	early    = 30 * 24 * time.Hour
)

// Root is the certificate that devices have to trust once.
type Root struct {
	PEM         string `json:"pem"`
	Fingerprint string `json:"fingerprint"`
	Ends        string `json:"ends"`
}

func (r *roads) box() (*seal.Box, error) {
	return seal.Load(r.m.k.Dirs.MasterKey(), "ins.private")
}

func (r *roads) unseal(b []byte, at string) ([]byte, error) {
	x, err := r.box()
	if err != nil {
		return nil, err
	}
	return x.Open(b, at)
}

func (r *roads) seal(b []byte, at string) ([]byte, error) {
	x, err := r.box()
	if err != nil {
		return nil, err
	}
	return x.Seal(b, at), nil
}

func fingerprint(der []byte) string { h := sha256.Sum256(der); return hex.EncodeToString(h[:]) }

func leafOf(chain string) (*x509.Certificate, error) {
	b, _ := pem.Decode([]byte(chain))
	if b == nil {
		return nil, errors.New("no certificate")
	}
	return x509.ParseCertificate(b.Bytes)
}

// root returns the certificate that the devices need now, if any.
func (r *roads) root(ctx context.Context) (*Root, error) {
	x := r.first(func(x *row) bool { return x.Mode == private && (x.open() || x.shown()) && x.Source != "network" })
	if x == nil {
		return nil, nil
	}
	chain := x.Chain
	if x.Source == "own" {
		if err := r.m.k.DB().QueryRowContext(ctx, `SELECT chain FROM ins_authority`).Scan(&chain); err != nil {
			return nil, err
		}
	}
	c, err := leafOf(chain)
	if err != nil {
		return nil, err
	}
	return &Root{PEM: chain, Fingerprint: fingerprint(c.Raw), Ends: core.FormatTime(c.NotAfter)}, nil
}

func serial() *big.Int {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails
	b[0] = b[0]&0x7f | 1
	return new(big.Int).SetBytes(b)
}

func encode(key *ecdsa.PrivateKey) ([]byte, error) {
	b, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}), nil
}

func certPEM(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// authority loads the own authority, or makes one that fits the name. It can
// only sign for that name and for private addresses, so somebody who steals it
// cannot pretend to be a bank on the devices that trust it.
func (r *roads) authority(c *core.Ctx, name string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	if name == "" {
		name = "nova.internal"
	}
	var chain string
	var sealed []byte
	err := r.m.k.DB().QueryRowContext(c, `SELECT chain, key FROM ins_authority`).Scan(&chain, &sealed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	if err == nil {
		x, err := leafOf(chain)
		if err != nil {
			return nil, nil, err
		}
		if r.now().Before(x.NotAfter.Add(-selfLife)) && (slices.Contains(x.PermittedDNSDomains, name) || name == "nova.internal") {
			b, err := r.unseal(sealed, "authority")
			if err != nil {
				return nil, nil, err
			}
			p, err := tls.X509KeyPair([]byte(chain), b)
			if err != nil {
				return nil, nil, err
			}
			return x, p.PrivateKey.(*ecdsa.PrivateKey), nil
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	now := r.now()
	t := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: "NOVA on " + r.m.iam.Server(c.Meta).Name, Organization: []string{"NOVA private authority"}},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(rootLife), IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign,
		PermittedDNSDomainsCritical: true, PermittedDNSDomains: []string{name},
	}
	for _, p := range nets(nearNets) {
		t.PermittedIPRanges = append(t.PermittedIPRanges, &net.IPNet{IP: p.Addr().AsSlice(), Mask: net.CIDRMask(p.Bits(), p.Addr().BitLen())})
	}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	if err != nil {
		return nil, nil, err
	}
	b, err := encode(key)
	if err != nil {
		return nil, nil, err
	}
	if b, err = r.seal(b, "authority"); err != nil {
		return nil, nil, err
	}
	if _, err := r.m.k.Records.Exec(c, `INSERT INTO ins_authority VALUES (1,?,?) ON CONFLICT (id) DO UPDATE SET chain=excluded.chain, key=excluded.key`, certPEM(der), b); err != nil {
		return nil, nil, err
	}
	x, err := x509.ParseCertificate(der)
	return x, key, err
}

// issue gives a private profile its certificate for the present hosts.
func (r *roads) issue(c *core.Ctx, x *row) error {
	var chain string
	var key []byte
	var err error
	if x.Source == "network" {
		if chain, key, err = r.mesh.pair(c, x.Hosts[0]); err != nil {
			return err
		}
	} else if chain, key, err = r.make(c, x); err != nil {
		return err
	}
	leaf, err := leafOf(chain)
	if err != nil {
		return err
	}
	if x.key, err = r.seal(key, x.ID); err != nil {
		return err
	}
	x.Chain, x.Fingerprint, x.Ends = chain, fingerprint(leaf.Raw), core.FormatTime(leaf.NotAfter)
	return nil
}

func (r *roads) make(c *core.Ctx, x *row) (string, []byte, error) {
	now, life := r.now(), leafLife
	if x.Source == "self" {
		life = selfLife
	}
	t := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: x.Hosts[0]}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(life),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	for _, h := range x.Hosts {
		if a, err := netip.ParseAddr(h); err == nil {
			t.IPAddresses = append(t.IPAddresses, a.AsSlice())
		} else {
			t.DNSNames = append(t.DNSNames, h)
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", nil, err
	}
	parent, signer := t, key
	if x.Source == "own" {
		if parent, signer, err = r.authority(c, x.Name); err != nil {
			return "", nil, err
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, t, parent, key.Public(), signer)
	if err != nil {
		return "", nil, err
	}
	b, err := encode(key)
	return certPEM(der), b, err
}

// watch follows the card of the active private way: its number, its state and
// the certificate.
func (r *roads) watch(c *core.Ctx, x *row) {
	now := r.now()
	l, err := r.cards(c)
	if err != nil {
		return
	}
	var f *fault.Fault
	var card dns.Card
	if i := slices.IndexFunc(l, func(n dns.Card) bool { return n.Name == x.Card }); i < 0 {
		f = unfit(dns.Card{Name: x.Card})
	} else {
		card = l[i]
		f = unfit(card)
	}
	was := *x
	x.Problem = f
	if f != nil {
		if r.downAt.IsZero() {
			r.downAt = now
		}
		if now.Sub(r.downAt) >= downPause && !x.Told {
			x.Told = true
			body := f.Next
			if f.Code == "INS-10-E1" {
				body = "NOVA waits for it and answers again by itself. The SSH tunnel works as before."
			}
			r.tellOwners(c, "ins.down", dsk.Warning, strings.TrimSuffix(f.Message, "."), body)
		}
	} else {
		r.downAt = time.Time{}
		if x.Told {
			x.Told = false
			r.settle(c, "ins.down")
		}
		hosts := hostsOf(x, card)
		late := core.ParseTime(x.Ends).Sub(now) < early
		// A network gives a new certificate itself when the time has come.
		if moved := !slices.Equal(hosts, x.Hosts); moved || late && now.Sub(r.self) > time.Hour {
			r.self = now
			x.Hosts, x.Origin = hosts, origin(hosts[0], x.Port)
			if err := r.issue(c, x); err != nil {
				r.m.k.Log.Warn("the certificate for the private network could not be made", "err", err)
				*x = was
				return
			}
			if moved {
				r.changed(c, &was, x)
				r.tellOwners(c, "ins.address", dsk.Warning, "The private address of this server has changed", "NOVA is now at "+x.Origin+".")
			}
			if x.Source == "self" {
				r.tellOwners(c, "ins.trust", dsk.Warning, "NOVA has a new self-made certificate", "Trust it once on your devices. You find it in the settings under Connection.")
			}
		}
	}
	if (was.Problem == nil) == (x.Problem == nil) && was.Told == x.Told && was.Origin == x.Origin && was.Chain == x.Chain {
		return
	}
	if err := r.save(c, *x); err != nil {
		r.m.k.Log.Warn("the connection could not be stored", "err", err)
	}
}

// ---- Tailscale

const tailscaleSocket = "/run/tailscale/tailscaled.sock"

// mesh speaks with the program of Tailscale on this server, over its own
// interface for programs of the machine. Nothing leaves the server here.
type mesh struct{ socket string }

func (t mesh) ask(ctx context.Context, path string, most int64) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", t.socket)
	}}
	defer tr.CloseIdleConnections()
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://local-tailscaled.sock"+path, nil)
	if err != nil {
		return nil, 0, err
	}
	a, err := (&http.Client{Transport: tr}).Do(q)
	if err != nil {
		return nil, 0, err
	}
	defer a.Body.Close()
	b, err := io.ReadAll(io.LimitReader(a.Body, most))
	return b, a.StatusCode, err
}

// name is what the mesh calls this server, and whether it gives certificates.
func (t mesh) name(ctx context.Context) (string, bool) {
	b, code, err := t.ask(ctx, "/localapi/v0/status?peers=false", 4<<20)
	if err != nil || code != http.StatusOK {
		return "", false
	}
	var s struct {
		BackendState string
		CertDomains  []string
		Self         struct{ DNSName string }
	}
	if json.Unmarshal(b, &s) != nil || s.BackendState != "Running" {
		return "", false
	}
	n := strings.ToLower(strings.TrimSuffix(s.Self.DNSName, "."))
	if !hostish.MatchString(n) {
		return "", false
	}
	return n, slices.Contains(s.CertDomains, n)
}

// pair has the mesh give the certificate and its key.
func (t mesh) pair(ctx context.Context, name string) (string, []byte, error) {
	no := func(why string) (string, []byte, error) {
		return "", nil, fault.New(409, "INS-NO-ISSUER", "Tailscale gave no certificate for “"+name+"”.", "Allow the account nova-core to get certificates (TS_PERMIT_CERT_UID=nova-core in the settings of tailscaled), or choose an own authority.").WithDetail(why)
	}
	b, code, err := t.ask(ctx, "/localapi/v0/cert/"+url.PathEscape(name)+"?type=pair", 1<<20)
	if err != nil {
		return no(err.Error())
	}
	if code != http.StatusOK {
		return no("status " + strconv.Itoa(code))
	}
	var chain strings.Builder
	var key []byte
	for {
		var p *pem.Block
		if p, b = pem.Decode(b); p == nil {
			break
		}
		if p.Type == "CERTIFICATE" {
			_ = pem.Encode(&chain, p)
		} else if strings.HasSuffix(p.Type, "PRIVATE KEY") {
			key = pem.EncodeToMemory(p)
		}
	}
	c, err := tls.X509KeyPair([]byte(chain.String()), key)
	if err != nil {
		return no("the answer is no certificate with its key")
	}
	if err := c.Leaf.VerifyHostname(name); err != nil {
		return no(err.Error())
	}
	return chain.String(), key, nil
}

// ---- Who is connected by SSH

func sshPeers(port int) []netip.Addr {
	var out []netip.Addr
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		h, err := os.Open(f)
		if err != nil {
			continue
		}
		for _, a := range peersIn(io.LimitReader(h, 8<<20), port) {
			if !slices.Contains(out, a) && len(out) < 20 {
				out = append(out, a)
			}
		}
		h.Close()
	}
	return out
}

// peersIn reads the table of the kernel: number, here, there, state (01 is
// established), all in hexadecimal digits.
func peersIn(r io.Reader, port int) (out []netip.Addr) {
	s := bufio.NewScanner(r)
	here := fmt.Sprintf(":%04X", port)
	for s.Scan() {
		l := strings.Fields(s.Text())
		if len(l) < 4 || l[3] != "01" || !strings.HasSuffix(l[1], here) {
			continue
		}
		t, _, _ := strings.Cut(l[2], ":")
		b, err := hex.DecodeString(t)
		if err != nil || len(b) != 4 && len(b) != 16 {
			continue
		}
		for i := 0; i < len(b); i += 4 { // words in the order of the machine
			b[i], b[i+1], b[i+2], b[i+3] = b[i+3], b[i+2], b[i+1], b[i]
		}
		if a, ok := netip.AddrFromSlice(b); ok && !a.Unmap().IsLoopback() {
			out = append(out, a.Unmap())
		}
	}
	return out
}
