package dialect

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // the protocol demands it
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// Passwords. None of the databases takes a placeholder where an account is
// made, and many write such statements into their log. So the password is
// never in a statement: what is sent is what the database would store, computed
// here. It consists of letters that need no quoting under any setting.

// password lets only signs through that every program and every database
// writes in the same way; for others PostgreSQL has rules of its own.
func password(s string) error {
	if len(s) < 8 || len(s) > 200 {
		return fault.Invalid("password", "A password needs between 8 and 200 signs.")
	}
	for i := range len(s) {
		if s[i] < ' ' || s[i] > '~' {
			return fault.Invalid("password", "Use only letters without accents, digits and the usual signs.")
		}
	}
	return nil
}

// scram is the verifier of PostgreSQL: SCRAM-SHA-256$4096:salt$stored:server.
func scram(password string, salt []byte) (string, error) {
	const rounds = 4096
	k, err := pbkdf2.Key(sha256.New, password, salt, rounds, 32)
	if err != nil {
		return "", err
	}
	mac := func(word string) []byte {
		h := hmac.New(sha256.New, k)
		h.Write([]byte(word))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac("Client Key"))
	b := base64.StdEncoding.EncodeToString
	return "SCRAM-SHA-256$" + strconv.Itoa(rounds) + ":" + b(salt) + "$" + b(stored[:]) + ":" + b(mac("Server Key")), nil
}

const cryptLetters = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// cachingSHA2 is what MySQL stores for caching_sha2_password: the well-known
// crypt with SHA-256 and 5000 rounds, with a salt of 20 signs.
func cachingSHA2(password, salt string) string {
	p, s := []byte(password), []byte(salt)
	n := len(p)
	h := sha256.New()
	h.Write(p)
	h.Write(s)
	h.Write(p)
	b := h.Sum(nil)

	h.Reset()
	h.Write(p)
	h.Write(s)
	for i := n; i > 0; i -= 32 {
		h.Write(b[:min(i, 32)])
	}
	for i := n; i > 0; i >>= 1 {
		if i&1 != 0 {
			h.Write(b)
		} else {
			h.Write(p)
		}
	}
	a := h.Sum(nil)

	long := func(sum []byte, n int) []byte {
		var out []byte
		for len(out) < n {
			out = append(out, sum[:min(32, n-len(out))]...)
		}
		return out
	}
	h.Reset()
	for range n {
		h.Write(p)
	}
	dp := long(h.Sum(nil), n)
	h.Reset()
	for range 16 + int(a[0]) {
		h.Write(s)
	}
	ds := long(h.Sum(nil), len(s))

	for i := range 5000 {
		h.Reset()
		if i&1 != 0 {
			h.Write(dp)
		} else {
			h.Write(a)
		}
		if i%3 != 0 {
			h.Write(ds)
		}
		if i%7 != 0 {
			h.Write(dp)
		}
		if i&1 != 0 {
			h.Write(a)
		} else {
			h.Write(dp)
		}
		a = h.Sum(nil)
	}
	var out strings.Builder
	put := func(x, y, z byte, n int) {
		w := uint(x)<<16 | uint(y)<<8 | uint(z)
		for range n {
			out.WriteByte(cryptLetters[w&0x3f])
			w >>= 6
		}
	}
	x, y, z := 0, 10, 20
	for range 10 {
		put(a[x], a[y], a[z], 4)
		x, y, z = z+1, x+1, y+1
	}
	put(0, a[31], a[30], 3)
	return "$A$005$" + salt + out.String()
}

// nativeHash is what MariaDB stores for mysql_native_password.
func nativeHash(password string) string {
	a := sha1.Sum([]byte(password)) //nolint:gosec // the protocol demands it
	b := sha1.Sum(a[:])             //nolint:gosec // the protocol demands it
	return "*" + strings.ToUpper(hex.EncodeToString(b[:]))
}

// secret is the part of a statement that sets a password.
func (d *lang) secret(s string) (string, error) {
	if err := password(s); err != nil {
		return "", err
	}
	salt := make([]byte, 20)
	_, _ = rand.Read(salt)
	switch {
	case d.pg():
		v, err := scram(s, salt[:16])
		return "PASSWORD '" + v + "'", err
	case d.maria():
		return "IDENTIFIED VIA mysql_native_password USING '" + nativeHash(s) + "'", nil
	}
	for i := range salt {
		salt[i] = cryptLetters[salt[i]&0x3f]
	}
	return "IDENTIFIED WITH caching_sha2_password AS '" + cachingSHA2(s, string(salt)) + "'", nil
}

// covered hides the stored form of the password from readers too.
func covered(sql, secret string) Statement {
	word, _, _ := strings.Cut(secret, " '")
	return Statement{SQL: sql, Shown: strings.Replace(sql, secret, word+" '…'", 1)}
}

func (d *lang) noAccounts() error {
	if d.lite() {
		return fault.New(422, "DBS-NO-ACCOUNTS", "A SQLite file has no accounts.", "Who may open the file is decided by its rights.")
	}
	return nil
}

func (w Who) host() string {
	if w.Host == "" {
		return "%"
	}
	return w.Host
}

// who writes an account. MySQL takes names here as well as texts, and a name
// has only one way to be quoted.
func (d *lang) who(w Who) string {
	if d.pg() {
		return d.q(w.Name)
	}
	return d.q(w.Name) + "@" + d.q(w.host())
}

func (d *lang) account(w Who) error {
	if err := d.noAccounts(); err != nil {
		return err
	}
	if _, err := d.Quote(w.Name); err != nil {
		return err
	}
	if _, err := d.Quote(w.host()); err != nil {
		return err
	}
	if d.pg() && len(w.Name) > 63 {
		return fault.Invalid("name", "This name is too long for the database.")
	}
	return nil
}

// other refuses what would lock out the connection itself.
func (d *lang) other(w Who) error {
	if err := d.account(w); err != nil {
		return err
	}
	if d.me(w) {
		return fault.New(409, "DBS-OWN-ACCOUNT", "This connection uses the account itself, so it would lose its rights.", "Connect with another account first.")
	}
	return nil
}

func (d *lang) me(w Who) bool {
	if d.pg() {
		return w.Name == d.hello.User
	}
	return w.Name+"@"+w.host() == d.hello.User
}

func (d *lang) CreateAccount(w Who, password string) (Statement, error) {
	if err := d.account(w); err != nil {
		return Statement{}, err
	}
	switch {
	case d.pg() && (strings.HasPrefix(w.Name, "pg_") || w.Name == "public" || w.Name == "none"):
		return Statement{}, fault.Invalid("name", "This name belongs to the database.")
	case d.maria() && len(w.Name) > 128, d.my() && !d.maria() && len(w.Name) > 32:
		return Statement{}, fault.Invalid("name", "This name is too long for the database.")
	}
	s, err := d.secret(password)
	if err != nil {
		return Statement{}, err
	}
	if d.pg() {
		return covered("CREATE ROLE "+d.who(w)+" LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION "+s, s), nil
	}
	return covered("CREATE USER "+d.who(w)+" "+s, s), nil
}

func (d *lang) SetPassword(w Who, password string) (Statement, error) {
	if err := d.account(w); err != nil {
		return Statement{}, err
	}
	s, err := d.secret(password)
	if err != nil {
		return Statement{}, err
	}
	word := "ALTER USER "
	if d.pg() {
		word = "ALTER ROLE "
	}
	return covered(word+d.who(w)+" "+s, s), nil
}

// DropAccount takes the rights first: PostgreSQL keeps an account that still
// has some. DROP OWNED would also remove the tables of the account, so the
// first statement refuses as long as there are any (class FailReference); they
// are handed over before. All statements belong into one step.
func (d *lang) DropAccount(w Who) ([]Statement, error) {
	if err := d.other(w); err != nil {
		return nil, err
	}
	if d.pg() {
		if strings.Contains(w.Name, "$nova$") {
			return nil, fault.Invalid("name", "NOVA cannot remove an account with this name.")
		}
		return []Statement{plain("DO $nova$ BEGIN IF EXISTS (SELECT 1 FROM pg_catalog.pg_shdepend s JOIN pg_catalog.pg_roles r ON r.oid = s.refobjid WHERE s.refclassid = 'pg_catalog.pg_authid'::regclass AND s.deptype = 'o' AND r.rolname = " + d.literal(w.Name) +
			") THEN RAISE EXCEPTION 'the account owns objects' USING ERRCODE = 'foreign_key_violation'; END IF; END $nova$"),
			plain("DROP OWNED BY " + d.who(w)), plain("DROP ROLE " + d.who(w))}, nil
	}
	return []Statement{plain("DROP USER " + d.who(w))}, nil
}

func (d *lang) Handover(from, to Who) ([]Statement, error) {
	if err := d.account(from); err != nil {
		return nil, err
	}
	if err := d.account(to); err != nil {
		return nil, err
	}
	if d.my() {
		return nil, fault.New(422, "DBS-NO-OWNERS", "Tables have no owner in MySQL and MariaDB.", "Views and functions of this account have to be made again by another one.")
	}
	if from == to {
		return nil, fault.Invalid("to", "Choose another account.")
	}
	return []Statement{plain("REASSIGN OWNED BY " + d.who(from) + " TO " + d.who(to))}, nil
}

func (d *lang) Lock(w Who, locked bool) (Statement, error) {
	if err := d.other(w); err != nil {
		return Statement{}, err
	}
	if d.pg() {
		word := " LOGIN"
		if locked {
			word = " NOLOGIN"
		}
		return plain("ALTER ROLE " + d.who(w) + word), nil
	}
	word := " ACCOUNT UNLOCK"
	if locked {
		word = " ACCOUNT LOCK"
	}
	return plain("ALTER USER " + d.who(w) + word), nil
}

func (d *lang) Until(w Who, at time.Time) (Statement, error) {
	if err := d.other(w); err != nil {
		return Statement{}, err
	}
	if d.my() {
		return Statement{}, fault.New(422, "DBS-NO-UNTIL", "MySQL and MariaDB cannot end an account at a certain time.", "Lock the account when the time has come.")
	}
	end := "infinity"
	if !at.IsZero() {
		end = at.UTC().Format("2006-01-02 15:04:05+00")
	}
	return plain("ALTER ROLE " + d.who(w) + " VALID UNTIL '" + end + "'"), nil
}

func (d *lang) Accounts(ctx context.Context, r Runner) ([]Account, error) {
	switch {
	case d.pg():
		return d.pgAccounts(ctx, r)
	case d.my():
		return d.myAccounts(ctx, r)
	}
	return []Account{}, nil
}

func (d *lang) Grants(ctx context.Context, r Runner, w Who, g Grant) (Rights, error) {
	x := Rights{Statements: []Statement{}, Owners: []string{}, Open: []string{}}
	if err := d.account(w); err != nil {
		return x, err
	}
	if g.Kind != "app" && g.Kind != "read" && g.Kind != "own" {
		return x, fault.Invalid("kind", "Choose application, read-only or own.")
	}
	if g.Database == "" {
		g.Database = d.hello.Database
	}
	if _, err := d.Quote(g.Database); err != nil {
		return x, err
	}
	for _, s := range g.Schemas {
		if _, err := d.Quote(s); err != nil {
			return x, err
		}
	}
	for _, t := range g.Tables {
		if _, err := d.Named(t); err != nil {
			return x, err
		}
	}
	if len(g.Tables) > 0 && (g.Future || g.Kind == "own") {
		return x, fault.Invalid("tables", "Single tables cannot be combined with later tables or with an own area.")
	}
	if d.pg() {
		return x, d.pgGrants(ctx, r, w, g, &x)
	}
	return x, d.myGrants(ctx, r, w, g, &x)
}
