package dom

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/names"
)

// authority is where certificates come from now.
type authority struct {
	names.Authority
	own     bool
	keyID   string
	keyMAC  string // id of the secret
	contact string
}

func (a authority) label() string {
	if !a.own {
		return "Let’s Encrypt"
	}
	if u, err := url.Parse(a.Directory); err == nil {
		return u.Hostname()
	}
	return a.Directory
}

type AuthorityView struct {
	Authority string `json:"authority"`
	Directory string `json:"directory,omitempty"`
	Root      string `json:"root,omitempty"`
	KeyID     string `json:"keyId,omitempty"`
	Contact   string `json:"contact"`
}

func (a authority) view() AuthorityView {
	if !a.own {
		return AuthorityView{Authority: "default", Contact: a.contact}
	}
	return AuthorityView{"own", a.Directory, a.Root, a.keyID, a.contact}
}

// stored is the row of one's own authority. contact counts for both.
func (m *Module) stored(ctx context.Context) (a authority, err error) {
	a.own = true
	err = m.k.DB().QueryRowContext(ctx, `SELECT directory, root, key_id, key_mac, contact FROM dom_authority`).Scan(&a.Directory, &a.Root, &a.keyID, &a.keyMAC, &a.contact)
	if nothing(err) {
		err = nil
	}
	return a, err
}

func (m *Module) authority(ctx context.Context) (authority, error) {
	a, err := m.stored(ctx)
	if err != nil {
		return a, err
	}
	if m.k.Settings.String(setAuthority) == "default" {
		return authority{Authority: names.Authority{Directory: m.standard}, contact: a.contact}, nil
	}
	return a, nil
}

// authorityAt finds the way to the authority that issued a certificate.
func (m *Module) authorityAt(ctx context.Context, directory string) (names.Authority, error) {
	if directory == m.standard {
		return names.Authority{Directory: directory}, nil
	}
	a, err := m.stored(ctx)
	if err == nil && a.Directory != directory {
		err = fault.NotFound()
	}
	return a.Authority, err
}

// authorityFits keeps the setting from choosing an authority of which nothing
// is known.
func (m *Module) authorityFits(v any) error {
	if v != "own" {
		return nil
	}
	a, err := m.stored(context.Background())
	if err != nil {
		return err
	}
	if a.Directory == "" {
		return errors.New("enter the address of the authority in the app Domains first")
	}
	return nil
}

type authorityIn struct {
	Authority string `json:"authority"`
	Directory string `json:"directory,omitempty"`
	Root      string `json:"root,omitempty"`
	KeyID     string `json:"keyId,omitempty"`
	KeyMAC    string `json:"keyMac,omitempty"`
	Contact   string `json:"contact"`
}

func (in *authorityIn) fits() error {
	in.Contact, in.Directory, in.Root, in.KeyID, in.KeyMAC = strings.TrimSpace(in.Contact), strings.TrimSpace(in.Directory), strings.TrimSpace(in.Root), strings.TrimSpace(in.KeyID), strings.TrimSpace(in.KeyMAC)
	if in.Contact != "" {
		a, err := mail.ParseAddress(in.Contact)
		if err != nil || a.Address != in.Contact || len(in.Contact) > 254 || strings.ContainsAny(in.Contact, ",?&%\"") {
			return fault.Invalid("contact", "Enter one mail address, or nothing.")
		}
	}
	switch in.Authority {
	case "default":
		return nil
	case "own":
	default:
		return fault.Invalid("authority", "Choose the free default or an own authority.")
	}
	u, err := url.Parse(in.Directory)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || len(in.Directory) > 1000 {
		return fault.Invalid("directory", "Enter the address of the directory of the authority, beginning with https://.")
	}
	if in.Root != "" {
		b, rest := pem.Decode([]byte(in.Root))
		if b == nil || b.Type != "CERTIFICATE" || len(strings.TrimSpace(string(rest))) > 0 || len(in.Root) > 32<<10 {
			return fault.Invalid("root", "Paste exactly one certificate in the PEM form.")
		}
		if x, err := x509.ParseCertificate(b.Bytes); err != nil || !x.IsCA {
			return fault.Invalid("root", "This is not the certificate of an authority.")
		}
	}
	if len(in.KeyID) > 500 || len(in.KeyMAC) > 1000 {
		return fault.Invalid("keyId", "This access data is too long.")
	}
	return nil
}

func (m *Module) setAuthority(c *core.Ctx, in authorityIn) (AuthorityView, error) {
	var out AuthorityView
	if err := in.fits(); err != nil {
		return out, err
	}
	old, err := m.stored(c)
	if err != nil {
		return out, err
	}
	c.Note("authority", in.Authority)
	if in.Authority == "default" {
		// The own one stays entered, so that going back is one step.
		if _, err := m.k.Records.Exec(c, `INSERT INTO dom_authority VALUES (1,'','','','',?) ON CONFLICT DO UPDATE SET contact=excluded.contact`, in.Contact); err != nil {
			return out, err
		}
	} else {
		if in.KeyID != "" && in.KeyMAC == "" && old.keyMAC == "" {
			return out, fault.Invalid("keyMac", "The key belongs to this identifier.")
		}
		s, err := m.secrets()
		if err != nil {
			return out, err
		}
		a := authority{Authority: names.Authority{Directory: in.Directory, Root: in.Root}, own: true, keyID: in.KeyID, contact: in.Contact}
		mac, secret := in.KeyMAC, ""
		if in.KeyID != "" {
			secret = old.keyMAC
			if mac == "" {
				// The stored key was given for another place. Sending it
				// elsewhere would hand it over.
				if old.Directory != in.Directory {
					return out, fault.Invalid("keyMac", "Enter the key again, because the address has changed.")
				}
				if mac, err = s.Kept(c, old.keyMAC); err != nil {
					return out, err
				}
			}
		}
		// It has to answer and accept us before anything depends on it.
		key, account, err := m.signUp(c, a, mac, "")
		if err != nil {
			return out, err
		}
		if in.KeyID != "" && in.KeyMAC != "" {
			if secret, err = s.Keep(c, c.Person.ID, old.keyMAC, "ACME_ACCOUNT_BINDING", "Access to the certificate authority "+a.label(), in.KeyMAC); err != nil {
				return out, err
			}
		}
		if err := m.keepAccount(c, a, key, account); err != nil {
			return out, err
		}
		if _, err := m.k.Records.Exec(c, `INSERT INTO dom_authority VALUES (1,?,?,?,?,?) ON CONFLICT DO UPDATE SET directory=excluded.directory, root=excluded.root, key_id=excluded.key_id, key_mac=excluded.key_mac, contact=excluded.contact`,
			a.Directory, a.Root, a.keyID, secret, a.contact); err != nil {
			return out, err
		}
		if in.KeyID == "" && old.keyMAC != "" {
			_ = s.Drop(c, old.keyMAC)
		}
		c.Note("directory", a.Directory)
	}
	person := ""
	if c.Person != nil {
		person = c.Person.ID
	}
	if _, err := m.k.Settings.Set(c, person, "", setAuthority, in.Authority); err != nil {
		return out, err
	}
	m.hurry()
	a, err := m.authority(c)
	return a.view(), err
}

// signUp makes an account at an authority. With a key it changes the contact,
// and the key that comes back may be another one: an account cannot lose its
// contact, so a new one takes its place. For that the binding is needed, too.
func (m *Module) signUp(ctx context.Context, a authority, mac, key string) (newKey, account string, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	in := names.AccountIn{Authority: a.Authority, Contact: a.contact, Key: key}
	if a.keyID != "" {
		in.KeyID, in.KeyMAC = a.keyID, mac
	}
	out, err := m.names.Account(ctx, in)
	return out.Key, out.Account, err
}

func (m *Module) keepAccount(ctx context.Context, a authority, key, account string) error {
	s, err := m.secrets()
	if err != nil {
		return err
	}
	var id string
	err = m.k.DB().QueryRowContext(ctx, `SELECT secret FROM dom_account WHERE directory=?`, a.Directory).Scan(&id)
	if err != nil && !nothing(err) {
		return err
	}
	if id, err = s.Keep(ctx, "", id, "ACME_ACCOUNT_KEY_"+strings.ToUpper(digest(a.Directory)[:6]), "Account of this server at the certificate authority "+a.label(), key); err != nil {
		return err
	}
	_, err = m.k.Records.Exec(ctx, `INSERT INTO dom_account VALUES (?,?,?,?,?) ON CONFLICT DO UPDATE SET secret=excluded.secret, account=excluded.account, contact=excluded.contact`, a.Directory, id, account, a.contact, core.Now())
	return err
}

// accountKey returns the key of the account, and makes an account if there is
// none yet.
func (m *Module) accountKey(ctx context.Context, a authority) (string, error) {
	s, err := m.secrets()
	if err != nil {
		return "", err
	}
	var id, contact, key string
	err = m.k.DB().QueryRowContext(ctx, `SELECT secret, contact FROM dom_account WHERE directory=?`, a.Directory).Scan(&id, &contact)
	if err != nil && !nothing(err) {
		return "", err
	}
	if err == nil {
		if key, err = s.Kept(ctx, id); err != nil {
			return "", err
		}
		if contact == a.contact {
			return key, nil
		}
	}
	mac := ""
	if a.keyID != "" {
		if mac, err = s.Kept(ctx, a.keyMAC); err != nil {
			return "", err
		}
	}
	changed, account, err := m.signUp(ctx, a, mac, key)
	if err != nil {
		if key != "" && ctx.Err() == nil {
			return key, nil // only the contact is old
		}
		return "", err
	}
	if changed == "" {
		changed = key
	}
	return changed, m.keepAccount(ctx, a, changed, account)
}

func (m *Module) forgetAccount(ctx context.Context, directory string) error {
	var id string
	err := m.k.DB().QueryRowContext(ctx, `SELECT secret FROM dom_account WHERE directory=?`, directory).Scan(&id)
	if nothing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := m.k.Records.Exec(ctx, `DELETE FROM dom_account WHERE directory=?`, directory); err != nil {
		return err
	}
	s, err := m.secrets()
	if err != nil {
		return err
	}
	return s.Drop(ctx, id)
}
