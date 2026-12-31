package wire

import (
	"bytes"
	"context"
	"crypto/rsa"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/db"
)

func viaFailure(m string) error { return &db.Failure{Class: db.FailVia, Message: m} }

// hostKeyError carries the key that the machine in between has shown.
type hostKeyError struct{ key string }

func (e *hostKeyError) Error() string { return "the key of the machine in between" }

func weak(k ssh.PublicKey) bool {
	c, ok := k.(ssh.CryptoPublicKey)
	if !ok {
		return false
	}
	n, ok := c.CryptoPublicKey().(*rsa.PublicKey)
	return ok && n.N.BitLen() < 2048
}

// through opens the connection to the machine in between. Without a known key
// nothing is sent there, not even the name of the account; the error then
// carries the key.
func through(ctx context.Context, v db.Via) (*ssh.Client, error) {
	if v.Port == 0 {
		v.Port = 22
	}
	if v.Host == "" || strings.ContainsAny(v.Host, " /@%,\\\r\n\t\x00") {
		return nil, viaFailure("this is not the name of a server")
	}
	if _, err := netip.ParseAddr(v.Host); err != nil && strings.Contains(v.Host, ":") || v.Port < 1 || v.Port > 65535 {
		return nil, viaFailure("the port has to be between 1 and 65535")
	}
	// Everything that the library calls insecure is left out.
	good := ssh.SupportedAlgorithms()
	conf := &ssh.ClientConfig{Config: ssh.Config{KeyExchanges: good.KeyExchanges, Ciphers: good.Ciphers, MACs: good.MACs}, User: "nova", HostKeyAlgorithms: good.HostKeys}
	var shown atomic.Pointer[hostKeyError]
	show := func(k ssh.PublicKey) error {
		if weak(k) {
			return errors.New("the key of this machine is too short")
		}
		e := &hostKeyError{key: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))}
		shown.Store(e)
		return e
	}
	if v.HostKey == "" {
		conf.HostKeyCallback = func(_ string, _ net.Addr, k ssh.PublicKey) error { return show(k) }
	} else {
		known, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(v.HostKey))
		if err != nil || len(bytes.TrimSpace(rest)) > 0 || weak(known) {
			return nil, &db.Failure{Class: db.FailHostKey, Message: "the known key cannot be read"}
		}
		// Only the kind of the known key is accepted, or the machine could
		// offer another one of its keys.
		conf.HostKeyAlgorithms = []string{known.Type()}
		if known.Type() == ssh.KeyAlgoRSA {
			conf.HostKeyAlgorithms = []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
		}
		want := known.Marshal()
		conf.HostKeyCallback = func(_ string, _ net.Addr, k ssh.PublicKey) error {
			if !bytes.Equal(k.Marshal(), want) {
				return show(k)
			}
			return nil
		}
		if conf.User = v.User; conf.User == "" {
			return nil, viaFailure("the name of the account is missing")
		}
		if conf.Auth, err = signIn(v); err != nil {
			return nil, err
		}
	}
	c, err := dialer().DialContext(ctx, "tcp", net.JoinHostPort(v.Host, strconv.Itoa(v.Port)))
	if err != nil {
		return nil, explainVia(err)
	}
	some, cancel := context.WithTimeout(ctx, dialTime)
	defer cancel()
	stop := context.AfterFunc(some, func() { c.Close() })
	conn, chans, reqs, err := ssh.NewClientConn(c, v.Host, conf)
	if !stop() && err == nil {
		err = some.Err()
	}
	if err != nil {
		c.Close()
		if e := shown.Load(); e != nil {
			return nil, e
		}
		if some.Err() != nil {
			err = some.Err()
		}
		return nil, explainVia(err)
	}
	client := ssh.NewClient(conn, chans, reqs)
	go keepAlive(client)
	return client, nil
}

// keepAlive notices a machine that has silently gone.
func keepAlive(c *ssh.Client) {
	gone := make(chan struct{})
	go func() { _ = c.Wait(); close(gone) }()
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-gone:
			return
		case <-t.C:
			late := time.AfterFunc(20*time.Second, func() { c.Close() })
			_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
			late.Stop()
			if err != nil {
				return
			}
		}
	}
}

func signIn(v db.Via) (l []ssh.AuthMethod, err error) {
	if v.Key != "" {
		k, err := ssh.ParsePrivateKey([]byte(v.Key))
		var locked *ssh.PassphraseMissingError
		if errors.As(err, &locked) {
			return nil, viaFailure("the private key is protected by a passphrase")
		}
		if err != nil {
			return nil, viaFailure("the private key cannot be read")
		}
		l = append(l, ssh.PublicKeys(k))
	}
	if pw := v.Password; pw != "" {
		l = append(l, ssh.Password(pw), ssh.KeyboardInteractive(func(_, _ string, q []string, echo []bool) ([]string, error) {
			a := make([]string, len(q))
			for i := range q {
				if echo[i] { // asks for something else, for example a code
					return nil, errors.New("unexpected question")
				}
				a[i] = pw
			}
			return a, nil
		}))
	}
	if len(l) == 0 {
		return nil, viaFailure("a password or a private key is missing")
	}
	return l, nil
}

func explainVia(err error) error {
	var no *ssh.AlgorithmNegotiationError
	f := reach(err)
	switch {
	case f != nil && f.Class == db.FailForbidden:
		return f
	case f != nil:
		return viaFailure(f.Message)
	case errors.As(err, &no) && no.What == "host key":
		return &db.Failure{Class: db.FailHostKey, Message: "the machine no longer has the known kind of key"}
	case errors.As(err, &no):
		return viaFailure("the machine offers only outdated encryption")
	case strings.Contains(err.Error(), "unable to authenticate"):
		return viaFailure("the machine refused the account or its password or key")
	}
	return viaFailure("no connection by SSH: " + short(err.Error()))
}
