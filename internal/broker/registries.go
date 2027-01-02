package broker

import (
	"archive/tar"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
)

// Access to registries (CTR-17). A login comes from Core with one wish, goes
// to the engine with one request, and is kept nowhere: the engine forgets it
// after the transfer, and no file of settings is written.

type (
	tarHeader = tar.Header
	loginKey  struct{}
)

const tarFile = tar.TypeReg

func digits(n int) string { return strconv.Itoa(n) }

var registryRule = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,250}[a-z0-9])?(?::[0-9]{1,5})?$`)

func checkLogin(l api.Login) error {
	switch {
	case !registryRule.MatchString(l.Registry):
		return fault.Invalid("registry", "Enter an address such as ghcr.io or registry.example.com:5000.")
	case l.User == "" || len(l.User) > 500 || !printable(l.User):
		return fault.Invalid("user", "Enter the name for this registry.")
	case l.Password == "" || len(l.Password) > 16<<10 || !printable(l.Password):
		return fault.Invalid("password", "Enter the token for this registry.")
	}
	return nil
}

// serverOf is the address under which the engine knows a registry.
func serverOf(reg string) string {
	if reg == "docker.io" {
		return "https://index.docker.io/v1/"
	}
	return reg
}

func loginBody(l api.Login) []byte {
	b, _ := json.Marshal(map[string]string{"username": l.User, "password": l.Password, "serveraddress": serverOf(l.Registry)})
	return b
}

// withLogin gives the requests of a context access to a registry. A login for
// another registry than that of the image is a mistake that would hand the
// password to strangers.
func withLogin(ctx context.Context, l *api.Login, image string) (context.Context, error) {
	if l == nil {
		return ctx, nil
	}
	if err := checkLogin(*l); err != nil {
		return ctx, err
	}
	if reg, _ := guard.ImageName(image); reg != l.Registry {
		return ctx, fault.Invalid("login", "This access belongs to another registry.")
	}
	return context.WithValue(ctx, loginKey{}, base64.URLEncoding.EncodeToString(loginBody(*l))), nil
}

// loginOf is used by carry, which puts it into the head of the request.
func loginOf(ctx context.Context) string { s, _ := ctx.Value(loginKey{}).(string); return s }

func (b *broker) login(c *ops.Call, in api.LoginIn) (out nothing, err error) {
	if err := checkLogin(in.Login); err != nil {
		return out, err
	}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	err = e.ask(c, http.MethodPost, "/auth", nil, loginBody(in.Login), nil)
	var r *refusal
	if !errors.As(err, &r) {
		return out, e.plainly(err)
	}
	words := withoutSecrets(r.message, []string{in.Password})
	f := registryFault(in.Registry+"/x", words)
	if r.status == http.StatusUnauthorized || f.Code == "CTR-PULL-DENIED" || strings.Contains(strings.ToLower(words), "incorrect username") {
		f = fault.Spec("CTR-17-E1").WithStatus(422).With("registry", in.Registry).WithDetail(short(words))
		f.Next = "The token needs the right to read packages. Check that it has not ended, and that the name belongs to it."
	}
	return out, f
}

func hiderOf(values map[string]string) *redact.Redactor {
	p := redact.NewPrints()
	for n, v := range values {
		addSecret(p, n, v)
	}
	return redact.New(nil, *p)
}

// ---- What a build may ask for ----------------------------------------------------------

// BuildKit asks over the line of release_trace.go. For a build of people it
// gets the chosen secrets, by name and only for the step that asks, and access
// to the registries of the images it begins with. Both stay in memory.
const (
	askSecret = "/moby.buildkit.secrets.v1.Secrets/GetSecret" //nolint:gosec // the name of a method
	askAccess = "/moby.filesync.v1.Auth/Credentials"
)

func (m *buildMore) offers() []string {
	if m == nil {
		return nil
	}
	return []string{askSecret, askAccess}
}

// answer handles one question. handled is false for all others.
func (m *buildMore) answer(w http.ResponseWriter, r *http.Request) (handled bool) {
	if m == nil || r.URL.Path != askSecret && r.URL.Path != askAccess {
		return false
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	h := w.Header()
	h.Set("Content-Type", "application/grpc")
	h.Set("Trailer", "Grpc-Status")
	word := ""
	if len(b) >= 5 {
		l, err := fields(b[5:])
		if err == nil {
			for _, f := range l {
				if f.no == 1 && word == "" {
					word = string(f.bytes)
				}
			}
		}
	}
	var out []byte
	put := func(n byte, v string) {
		out = append(out, n<<3|2)
		out = binary.AppendUvarint(out, uint64(len(v)))
		out = append(out, v...)
	}
	if r.URL.Path == askSecret {
		v, ok := m.secrets[word]
		if !ok {
			h.Set("Grpc-Status", "5") // not found
			return true
		}
		put(1, v)
	} else {
		if word == "registry-1.docker.io" || word == "https://index.docker.io/v1/" || word == "index.docker.io" {
			word = "docker.io"
		}
		for _, l := range m.logins {
			if l.Registry == word {
				put(1, l.User)
				put(2, l.Password)
			}
		}
	}
	head := make([]byte, 5)
	binary.BigEndian.PutUint32(head[1:], uint32(len(out)))
	_, _ = w.Write(append(head, out...))
	h.Set("Grpc-Status", "0")
	return true
}
