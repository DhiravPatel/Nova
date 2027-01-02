package ctr

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/edt"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// "docker login" and "podman login" leave the password readable in a file
// (CTR-17-T03). NOVA finds those of the person's own account, with the rights
// of this account, and takes them over. The browser gets names, no passwords.

var signInFiles = []string{".docker/config.json", ".config/containers/auth.json"}

const signInMax = 256 << 10

// SignIn is an access in such a file.
type SignIn struct {
	File string `json:"file"`
	// Entry is the key in the file, such as https://index.docker.io/v1/.
	Entry   string `json:"entry"`
	Address string `json:"address"`
	User    string `json:"user"`
}

type signInsOut struct {
	Found []SignIn `json:"found"`
}

type signInFile struct {
	edt.File
	all, auths map[string]json.RawMessage
}

// signInFile reads one of the files. nil if it is not there or says nothing.
func (m *Module) signInFile(c *core.Ctx, name string) (*signInFile, error) {
	l, err := core.Call[[]filapi.Place](c, c.Worker(), "fil.places", struct{}{})
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(l, func(p filapi.Place) bool { return p.Kind == "home" })
	if i < 0 {
		return nil, nil
	}
	f, err := core.Call[edt.File](c, c.Worker(), "edit.open", edt.OpenIn{Path: l[i].Path.Join(safefs.Name(name)), Limit: signInMax})
	if err != nil {
		if s := fault.From(err).Status; s == 404 || s == 403 {
			return nil, nil
		}
		return nil, err
	}
	out := &signInFile{File: f}
	if f.Text == nil || json.Unmarshal([]byte(*f.Text), &out.all) != nil || json.Unmarshal(out.all["auths"], &out.auths) != nil {
		return nil, nil //nolint:nilerr // another program's file with another form
	}
	return out, nil
}

// passwordOf reads an entry. Those that lie in a store of the system have none.
func (f *signInFile) passwordOf(entry string) (user, password string, ok bool) {
	var x struct {
		Auth string `json:"auth"`
	}
	if json.Unmarshal(f.auths[entry], &x) != nil {
		return "", "", false
	}
	b, err := base64.StdEncoding.DecodeString(x.Auth)
	if err != nil {
		return "", "", false
	}
	user, password, ok = strings.Cut(strings.TrimRight(string(b), "\x00"), ":")
	return user, password, ok && user != "" && password != ""
}

func (m *Module) signIns(c *core.Ctx, _ struct{}) (out signInsOut, err error) {
	out.Found = []SignIn{}
	if c.Person == nil || c.Person.Account == "" {
		return out, nil
	}
	for _, name := range signInFiles {
		f, err := m.signInFile(c, name)
		if err != nil {
			return out, err
		}
		if f == nil {
			continue
		}
		for entry := range f.auths {
			if user, _, ok := f.passwordOf(entry); ok && addressRule.MatchString(addressOf(entry)) {
				out.Found = append(out.Found, SignIn{File: name, Entry: entry, Address: addressOf(entry), User: user})
			}
		}
	}
	slices.SortFunc(out.Found, func(a, b SignIn) int { return strings.Compare(a.Address+a.File+a.Entry, b.Address+b.File+b.Entry) })
	return out, nil
}

type SignInTake struct {
	Engine  string `json:"engine"`
	File    string `json:"file"`
	Entry   string `json:"entry"`
	Project string `json:"project,omitempty"`
	// Forget takes the password out of the file as soon as NOVA has it.
	Forget bool `json:"forget,omitempty"`
}

func (i SignInTake) Object() core.Object {
	return core.Object{Kind: "registry", ID: addressOf(i.Entry), Name: addressOf(i.Entry), Project: i.Project}
}

type SignInTaken struct {
	Registry
	// Forgotten: the password is no longer in the file.
	Forgotten bool `json:"forgotten"`
}

func (m *Module) signInTake(c *core.Ctx, in SignInTake) (out SignInTaken, err error) {
	if !slices.Contains(signInFiles, in.File) {
		return out, fault.NotFound()
	}
	f, err := m.signInFile(c, in.File)
	if err != nil {
		return out, err
	}
	if f == nil {
		return out, fault.NotFound()
	}
	user, password, ok := f.passwordOf(in.Entry)
	if !ok {
		return out, fault.NotFound()
	}
	if out.Registry, err = m.registryConnect(c, RegistryIn{Engine: in.Engine, Address: in.Entry, User: user, Password: password, Project: in.Project}); err != nil || !in.Forget {
		return out, err
	}
	if err := m.signOut(c, f, in.Entry); err != nil {
		// NOVA has the access, so this is no failure of the whole.
		m.k.Log.Warn("a password stays in a file", "file", in.File, "err", fault.From(err).Code)
		return out, nil
	}
	out.Forgotten = true
	c.Note("file", in.File)
	return out, nil
}

// signOut writes the file without one entry. Everything else in it stays, also
// what NOVA does not know.
func (m *Module) signOut(c *core.Ctx, f *signInFile, entry string) error {
	delete(f.auths, entry)
	b, err := json.Marshal(f.auths)
	if err != nil {
		return err
	}
	if f.all["auths"] = b; len(f.auths) == 0 {
		delete(f.all, "auths")
	}
	text, err := json.MarshalIndent(f.all, "", "\t")
	if err != nil {
		return err
	}
	call, err := core.Open(c, c.Worker(), "edit.save", edt.SaveIn{Path: f.Path, Base: f.Version, Form: f.Form, Size: int64(len(text)), Limit: signInMax})
	if err != nil {
		return err
	}
	defer call.Close()
	if _, err = call.Write(text); err == nil {
		err = call.CloseSend()
	}
	if _, e := call.Recv(); e != nil {
		return errors.Join(e, err)
	}
	return err
}
