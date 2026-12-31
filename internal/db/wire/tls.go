package wire

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/db"
)

// seen remembers how a server has shown itself.
type seen struct {
	mu      sync.Mutex
	version uint16
	at      time.Time
	err     error
	offer   *x509.Certificate // that a person may accept
}

// config is nil for a connection without encryption.
func (s *seen) config(a db.Address) (*tls.Config, error) {
	if a.TLS == db.Plain || a.TLS == "" {
		return nil, nil
	}
	c := &tls.Config{ServerName: a.Host, MinVersion: tls.VersionTLS12,
		InsecureSkipVerify: true} //nolint:gosec // VerifyConnection does it
	var own []*x509.Certificate
	switch a.TLS {
	case db.Encrypted:
	case db.Verified:
		var err error
		if own, err = parse(a.CA); err != nil {
			return nil, err
		}
	default:
		return nil, &db.Failure{Class: db.FailOther, Message: "this way of encryption is not known"}
	}
	c.VerifyConnection = func(st tls.ConnectionState) error {
		var err error
		var offer *x509.Certificate
		if a.TLS == db.Verified {
			offer, err = verify(st.PeerCertificates, a.Host, own)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.version, s.at, s.err, s.offer = st.Version, time.Now(), err, offer
		return err
	}
	return c, nil
}

func parse(text string) (l []*x509.Certificate, err error) {
	for rest := []byte(text); len(bytes.TrimSpace(rest)) > 0; {
		var b *pem.Block
		if b, rest = pem.Decode(rest); b == nil || b.Type != "CERTIFICATE" {
			return nil, &db.Failure{Class: db.FailTLS, Message: "the given certificate is not in the form PEM"}
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, &db.Failure{Class: db.FailTLS, Message: "the given certificate cannot be read"}
		}
		l = append(l, c)
	}
	return l, nil
}

// verify accepts a chain that leads to a known issuer and belongs to the name,
// or exactly the certificate that a person has accepted: databases make their
// own at the first start, without any name in it. offer is what would have to
// be accepted.
func verify(chain []*x509.Certificate, host string, own []*x509.Certificate) (offer *x509.Certificate, err error) {
	if len(chain) == 0 {
		return nil, errors.New("the server showed no certificate")
	}
	leaf := chain[0]
	now := time.Now()
	for _, c := range own {
		if c.Equal(leaf) && now.After(c.NotBefore) && now.Before(c.NotAfter) {
			return nil, nil
		}
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		roots = x509.NewCertPool()
	}
	for _, c := range own {
		roots.AddCert(c)
	}
	between := x509.NewCertPool()
	for _, c := range chain[1:] {
		between.AddCert(c)
	}
	o := x509.VerifyOptions{Roots: roots, Intermediates: between, DNSName: strings.Trim(host, "[]")}
	if _, err = leaf.Verify(o); err == nil {
		return nil, nil
	}
	if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
		return nil, err // accepting it would not help
	}
	o.DNSName = ""
	if _, other := leaf.Verify(o); other == nil {
		return nil, err // a known issuer, but meant for another name
	}
	// The issuer, if the server showed it and accepting it would be enough.
	if last := chain[len(chain)-1]; len(chain) > 1 && last.IsCA {
		roots.AddCert(last)
		o.DNSName = strings.Trim(host, "[]")
		if _, other := leaf.Verify(o); other == nil {
			return last, err
		}
	}
	return leaf, err
}

func (s *seen) state() (version string, at time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.version == 0 {
		return "", s.at, nil
	}
	return tls.VersionName(s.version), s.at, s.err
}

// unknown is the certificate that a person may accept, and its fingerprint.
func (s *seen) unknown() (text, print string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.offer == nil {
		return "", ""
	}
	sum := sha256.Sum256(s.offer.Raw)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, len(sum))
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.offer.Raw})), strings.Join(parts, ":")
}
