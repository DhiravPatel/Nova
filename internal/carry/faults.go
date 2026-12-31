package carry

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/url"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/vault"
)

// The two errors of vault.Store as they travel between the parts.
var (
	absent = fault.New(404, "BKP-ABSENT", "This part of the copy is not at the target.", "Check the copies of this target.")
	kept   = fault.New(409, "BKP-KEPT", "The target does not allow deleting.", "Let the rules of the storage delete old copies, or use an access that may delete.")
)

func unreachable(err error) *fault.Fault {
	return fault.New(502, "BKP-UNREACHABLE", "The target cannot be reached.", "NOVA tries again by itself. Check the address if it stays.").With("again", true).WithDetail(short(err.Error()))
}

func full() *fault.Fault {
	return fault.New(507, "BKP-FULL", "The target is full.", "Make room there, or keep fewer copies.")
}

func noWrite() *fault.Fault {
	return fault.New(403, "BKP-NO-WRITE", "This access may not write at the target.", "Give the access the right to write there.")
}

func noRead() *fault.Fault {
	return fault.New(403, "BKP-NO-READ", "This access may not read or list at the target.", "Give the access the right to read and list there. Without it nothing can be restored.")
}

func damaged() *fault.Fault {
	return fault.New(502, "BKP-DAMAGED", "The target gives back something else than was stored there.", "Check the health of the target, or use another one.")
}

func login() *fault.Fault {
	return fault.New(403, "BKP-LOGIN", "The target refuses the access data.", "Check the name, the key and the password.")
}

func again(err error) bool {
	var f *fault.Fault
	return errors.As(err, &f) && f.Data["again"] == true
}

// explain puts an error of the network into words. Everything that is a
// sentence already, or that the vault knows, stays as it is.
func explain(err error) error {
	var f *fault.Fault
	if err == nil || errors.As(err, &f) || errors.Is(err, vault.ErrAbsent) || errors.Is(err, vault.ErrKept) || errors.Is(err, context.Canceled) {
		return err
	}
	if sender.IsInside(err) {
		return fault.New(422, "BKP-INSIDE", "This address leads to the server itself or into its private network.", "Use another server. For one in the own network, choose that at the target.")
	}
	// The error of the web client repeats the address.
	if u := new(url.Error); errors.As(err, &u) {
		err = u.Err
	}
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var plain tls.RecordHeaderError
	var n net.Error
	switch {
	case errors.As(err, &dns) && dns.IsNotFound:
		return fault.New(502, "BKP-NAME", "The name of the target does not exist.", "Check the address.")
	case errors.As(err, &cert):
		return fault.New(502, "BKP-CERTIFICATE", "The target has no valid certificate, so nothing was sent.", "Check the address, or have the certificate renewed there.").WithDetail(short(cert.Err.Error()))
	case errors.As(err, &plain):
		return fault.New(502, "BKP-NO-TLS", "The target does not answer with encryption, so nothing was sent.", "Check the address and the port.")
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &n) && n.Timeout():
		return fault.New(504, "BKP-TIMEOUT", "The target does not answer.", "NOVA tries again by itself. Check the address and the firewall if it stays.").With("again", true)
	}
	return unreachable(err)
}

func short(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return strings.TrimSpace(s)
}
