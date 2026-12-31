package carry

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/vault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// remote is a folder on another server.
type remote struct {
	l    *line
	p    Place
	addr string
	conf *ssh.ClientConfig
	id   string // of the connections that may be used
}

// session is one connection that is signed in.
type session struct {
	*sftp.Client
	conn *ssh.Client
	dead chan struct{}
}

func (s *session) close() { s.conn.Close() }

// hostKey is all that a visit without a known key finds.
type hostKey struct {
	site
	key, print, address string
}

func (h *hostKey) close() {}

var errSeen = errors.New("the key was seen")

func (l *line) newSFTP(ctx context.Context, p Place, op string) (site, error) {
	if p.Port == 0 {
		p.Port = 22
	}
	if p.Host == "" || strings.ContainsAny(p.Host, " /@%\r\n\t") {
		return nil, fault.Invalid("host", "Enter the name of the server.")
	}
	if _, err := netip.ParseAddr(p.Host); err != nil && strings.Contains(p.Host, ":") {
		return nil, fault.Invalid("host", "Enter the name of the server without the port.")
	}
	if p.Port < 1 || p.Port > 65535 {
		return nil, fault.Invalid("port", "Enter a port between 1 and 65535.")
	}
	var err error
	if p.Prefix, err = folderOf(p.Prefix); err != nil {
		return nil, err
	}
	r := &remote{l: l, p: p, addr: net.JoinHostPort(p.Host, strconv.Itoa(p.Port))}
	if p.HostKey == "" {
		if op != OpLook {
			return nil, fault.Invalid("hostKey", "The key of the server is not known yet.")
		}
		return r.greet(ctx)
	}
	if err := r.prepare(); err != nil {
		return nil, err
	}
	return r, nil
}

// algorithms leaves out everything that the library calls insecure.
func algorithms() ssh.Config {
	a := ssh.SupportedAlgorithms()
	return ssh.Config{KeyExchanges: a.KeyExchanges, Ciphers: a.Ciphers, MACs: a.MACs}
}

// greet only asks for the key of the server.
func (r *remote) greet(ctx context.Context) (site, error) {
	h := &hostKey{address: r.addr}
	conf := &ssh.ClientConfig{Config: algorithms(), User: "nova", HostKeyAlgorithms: ssh.SupportedAlgorithms().HostKeys, HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
		if weak(k) {
			return oldSSH()
		}
		h.key, h.print = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))), ssh.FingerprintSHA256(k)
		return errSeen
	}}
	err := r.l.retry(ctx, func() error {
		_, err := r.connect(ctx, conf)
		if h.key != "" {
			return nil
		}
		if no := new(ssh.AlgorithmNegotiationError); errors.As(err, &no) {
			return oldSSH()
		}
		return speak(err)
	})
	if err != nil {
		return nil, err
	}
	return h, nil
}

func weak(k ssh.PublicKey) bool {
	c, ok := k.(ssh.CryptoPublicKey)
	if !ok {
		return false
	}
	n, ok := c.CryptoPublicKey().(*rsa.PublicKey)
	return ok && n.N.BitLen() < 2048
}

func (r *remote) prepare() error {
	pinned, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(r.p.HostKey))
	if err != nil || len(bytes.TrimSpace(rest)) > 0 || weak(pinned) {
		return fault.Invalid("hostKey", "This is not a key of a server.")
	}
	if r.p.User == "" || strings.ContainsAny(r.p.User, "\r\n\x00") {
		return fault.Invalid("user", "Enter the name of the account on the other server.")
	}
	// Only the kind of the known key is accepted, or the server could offer
	// another one of its keys.
	kinds := []string{pinned.Type()}
	if pinned.Type() == ssh.KeyAlgoRSA {
		kinds = []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	want := pinned.Marshal()
	r.conf = &ssh.ClientConfig{Config: algorithms(), User: r.p.User, HostKeyAlgorithms: kinds, HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
		if !bytes.Equal(k.Marshal(), want) {
			return changedKey().With("fingerprint", ssh.FingerprintSHA256(k))
		}
		return nil
	}}
	if r.p.PrivateKey != "" {
		k, err := ssh.ParsePrivateKey([]byte(r.p.PrivateKey))
		var locked *ssh.PassphraseMissingError
		if errors.As(err, &locked) {
			return fault.Invalid("privateKey", "This key is protected by a passphrase. Use one without, made only for the copies.")
		}
		if err != nil {
			return fault.Invalid("privateKey", "This is not a private key.")
		}
		r.conf.Auth = append(r.conf.Auth, ssh.PublicKeys(k))
	}
	if pw := r.p.Password; pw != "" {
		r.conf.Auth = append(r.conf.Auth, ssh.Password(pw), ssh.KeyboardInteractive(func(_, _ string, q []string, echo []bool) ([]string, error) {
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
	if len(r.conf.Auth) == 0 {
		return fault.Invalid("password", "Enter a password or a private key.")
	}
	b, err := json.Marshal(r.p) //nolint:gosec // it goes sealed into the store or only into a checksum
	sum := sha256.Sum256(b)
	r.id = hex.EncodeToString(sum[:])
	return err
}

func changedKey() *fault.Fault {
	return fault.New(409, "BKP-HOST-KEY", "The other server shows another key than before, so nothing was sent.", "Ask whoever runs it whether the key was changed. If so, set up the target again.")
}

func oldSSH() *fault.Fault {
	return fault.New(502, "BKP-OLD-SSH", "The other server offers only outdated encryption.", "Update the SSH service there.")
}

// speak puts errors of a connection into words.
func speak(err error) error {
	var no *ssh.AlgorithmNegotiationError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &no) && no.What == "host key":
		return changedKey() // the known kind of key is gone
	case errors.As(err, &no):
		return oldSSH()
	case strings.Contains(err.Error(), "unable to authenticate"):
		return login()
	}
	return explain(err)
}

func (r *remote) connect(ctx context.Context, conf *ssh.ClientConfig) (*ssh.Client, error) {
	c, err := r.l.dial(ctx, r.addr, r.p.OwnNetwork)
	if err != nil {
		return nil, err
	}
	some, cancel := context.WithTimeout(ctx, greetTime)
	defer cancel()
	stop := context.AfterFunc(some, func() { c.Close() })
	conn, chans, reqs, err := ssh.NewClientConn(c, r.addr, conf)
	if !stop() && err == nil {
		err = some.Err()
	}
	if err != nil {
		c.Close()
		if some.Err() != nil {
			return nil, some.Err()
		}
		return nil, err
	}
	return ssh.NewClient(conn, chans, reqs), nil
}

func (r *remote) session(ctx context.Context) (*session, error) {
	r.l.mu.Lock()
	for l := r.l.idle[r.id]; len(l) > 0; l = r.l.idle[r.id] {
		s := l[len(l)-1]
		r.l.drop(r.id, s)
		select {
		case <-s.dead:
			continue
		default:
		}
		r.l.mu.Unlock()
		return s, nil
	}
	r.l.mu.Unlock()
	c, err := r.connect(ctx, r.conf)
	if err != nil {
		return nil, speak(err)
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	f, err := sftp.NewClient(c, sftp.UseConcurrentWrites(true))
	if err != nil {
		c.Close()
		if gone(err) {
			return nil, explain(err)
		}
		return nil, fault.New(502, "BKP-NO-SFTP", "The other server allows no transfer of files by SFTP.", "Permit SFTP for this account there.")
	}
	s := &session{f, c, make(chan struct{})}
	go func() { _ = c.Wait(); close(s.dead) }()
	return s, nil
}

// drop takes a session out of the idle ones. The caller holds the lock.
func (l *line) drop(id string, s *session) bool {
	for i, x := range l.idle[id] {
		if x == s {
			l.idle[id] = append(l.idle[id][:i:i], l.idle[id][i+1:]...)
			if len(l.idle[id]) == 0 {
				delete(l.idle, id)
			}
			return true
		}
	}
	return false
}

// keep holds a session for the next object.
func (l *line) keep(id string, s *session) {
	l.mu.Lock()
	l.idle[id] = append(l.idle[id], s)
	l.mu.Unlock()
	time.AfterFunc(idleTime, func() {
		l.mu.Lock()
		// It may have been used since, and is then closed a little early.
		mine := l.drop(id, s)
		l.mu.Unlock()
		if mine {
			s.close()
		}
	})
}

// gone tells whether the connection was lost.
func gone(err error) bool {
	var n net.Error
	return errors.Is(err, sftp.ErrSSHFxConnectionLost) || errors.Is(err, sftp.ErrSSHFxNoConnection) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) || errors.As(err, &n)
}

// with runs fn in a session, again in a new one if the connection is lost.
func (r *remote) with(ctx context.Context, fn func(*session) error) error {
	return r.l.retry(ctx, func() error {
		s, err := r.session(ctx)
		if err != nil {
			return err
		}
		stop := context.AfterFunc(ctx, s.close)
		err = fn(s)
		if !stop() || err != nil && gone(err) {
			s.close()
			if err != nil {
				return unreachable(err)
			}
			return nil
		}
		r.l.keep(r.id, s)
		return refusedBySFTP(err)
	})
}

func refusedBySFTP(err error) error {
	var st *sftp.StatusError
	if errors.As(err, &st) {
		return refused(fmt.Sprintf("SFTP.%d", st.Code), int(st.Code))
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		return refused("SFTP", 0)
	}
	return explain(err)
}

func (r *remote) at(name string) string {
	if r.p.Prefix == "" {
		return name
	}
	return r.p.Prefix + "/" + name
}

func (r *remote) Put(ctx context.Context, name string, data []byte) error {
	to := r.at(name)
	return r.with(ctx, func(s *session) error {
		// The name appears only when the content is complete.
		part := path.Join(path.Dir(to), string(safefs.TempName()))
		flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
		f, err := s.OpenFile(part, flags)
		if errors.Is(err, fs.ErrNotExist) {
			if err = s.MkdirAll(path.Dir(to)); err == nil {
				f, err = s.OpenFile(part, flags)
			}
		}
		if err == nil {
			_, err = f.ReadFrom(bytes.NewReader(data))
			if _, ok := s.HasExtension("fsync@openssh.com"); ok && err == nil {
				err = f.Sync()
			}
			err = errors.Join(err, f.Close())
			if err == nil {
				err = s.finish(part, to, int64(len(data)))
			}
			if err != nil && !gone(err) {
				_ = s.Remove(part)
			}
		}
		switch {
		case err == nil || gone(err):
			return err
		case errors.Is(err, fs.ErrPermission):
			return noWrite()
		}
		// The protocol has no word for a full disk.
		if free, _, e := s.space(r.root()); e == nil && free < int64(len(data))+1<<20 {
			return full()
		}
		return err
	})
}

// space needs the whole path, because some servers take a short one from
// somewhere else.
func (s *session) space(dir string) (free, total int64, err error) {
	dir, err = s.RealPath(dir)
	if err != nil {
		return 0, 0, err
	}
	v, err := s.StatVFS(dir)
	if err != nil {
		return 0, 0, err
	}
	return int64(v.Bavail * v.Frsize), int64(v.Blocks * v.Frsize), nil
}

func (s *session) finish(part, to string, size int64) error {
	st, err := s.Stat(part)
	if err != nil {
		return err
	}
	if st.Size() != size {
		return fault.New(502, "BKP-INCOMPLETE", "The target did not take the whole content, so nothing was stored.", "NOVA tries again by itself.").With("again", true)
	}
	if _, ok := s.HasExtension("posix-rename@openssh.com"); ok {
		return s.PosixRename(part, to)
	}
	// The plain way does not replace. What has this name has the same content.
	err = s.Rename(part, to)
	if err != nil && !gone(err) {
		if old, e := s.Stat(to); e == nil && old.Size() == size {
			return s.Remove(part)
		} else if e == nil && s.Remove(to) == nil {
			return s.Rename(part, to)
		}
	}
	return err
}

func (r *remote) root() string {
	if r.p.Prefix == "" {
		return "."
	}
	return r.p.Prefix
}

func (r *remote) Get(ctx context.Context, name string, off, n int64) (out []byte, err error) {
	err = r.with(ctx, func(s *session) error {
		f, err := s.Open(r.at(name))
		if err == nil {
			defer f.Close()
			var st fs.FileInfo
			if st, err = f.Stat(); err == nil {
				size := max(0, st.Size()-off)
				if n >= 0 {
					size = min(size, n)
				}
				if size > vault.ObjectMax {
					return tooLarge()
				}
				out = make([]byte, size)
				if size == 0 {
					return nil
				}
				var k int
				k, err = f.ReadAt(out, off)
				if int64(k) == size {
					return nil
				}
				if errors.Is(err, io.EOF) && !errors.Is(err, sftp.ErrSSHFxConnectionLost) {
					return damaged() // shorter than it says
				}
			}
		}
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return vault.ErrAbsent
		case errors.Is(err, fs.ErrPermission):
			return noRead()
		}
		return err
	})
	return out, err
}

func (r *remote) List(ctx context.Context, prefix string, each func(vault.Object) error) error {
	// A second try must not name objects twice, so the list is complete first.
	var all []vault.Object
	err := r.with(ctx, func(s *session) error {
		all = nil
		var walk func(dir string) error
		walk = func(dir string) error {
			l, err := s.ReadDirContext(ctx, path.Join(r.root(), dir))
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return nil
			case errors.Is(err, fs.ErrPermission):
				return noRead()
			case err != nil:
				return err
			}
			for _, e := range l {
				name := path.Join(dir, e.Name())
				switch {
				case strings.HasPrefix(e.Name(), safefs.TempPrefix):
					// Left by a cut connection. The clocks may differ.
					if e.Mode().IsRegular() && time.Since(e.ModTime()) > 48*time.Hour {
						_ = s.Remove(path.Join(r.root(), name))
					}
				case e.IsDir():
					if leads(name, prefix) {
						if err := walk(name); err != nil {
							return err
						}
					}
				case e.Mode().IsRegular() && strings.HasPrefix(name, prefix):
					all = append(all, vault.Object{Name: name, Size: e.Size(), At: e.ModTime().UTC()})
				}
			}
			return nil
		}
		return walk(start(prefix))
	})
	if err != nil {
		return err
	}
	for _, o := range all {
		if err := each(o); err != nil {
			return err
		}
	}
	return nil
}

// start is the folder in which all names with this beginning lie, and leads
// tells whether a folder can contain some.
func start(prefix string) string {
	if i := strings.LastIndexByte(prefix, '/'); i >= 0 {
		return prefix[:i]
	}
	return ""
}

func leads(dir, prefix string) bool {
	return plain(dir) && (strings.HasPrefix(dir+"/", prefix) || strings.HasPrefix(prefix, dir+"/"))
}

func (r *remote) Delete(ctx context.Context, name string) error {
	return r.with(ctx, func(s *session) error {
		err := s.Remove(r.at(name))
		if err == nil || gone(err) {
			return err
		}
		switch _, e := s.Lstat(r.at(name)); {
		case errors.Is(e, fs.ErrNotExist):
			return nil
		case e != nil && gone(e):
			return e
		}
		return vault.ErrKept
	})
}

func (r *remote) erase(ctx context.Context, name string) error { return r.Delete(ctx, name) }

func (r *remote) about(ctx context.Context, l *Look) error {
	k, _, _, _, _ := ssh.ParseAuthorizedKey([]byte(r.p.HostKey))
	l.HostKey, l.Fingerprint = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))), ssh.FingerprintSHA256(k)
	l.Address = r.addr
	return r.with(ctx, func(s *session) error {
		free, total, err := s.space(r.root())
		if err == nil {
			l.Free, l.Total = free, total
		} else if gone(err) {
			return err
		}
		return nil // many servers do not tell
	})
}

// The sessions belong to the line and are used again.
func (r *remote) close() {}
