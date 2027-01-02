package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/modules/app/shelf"
	"github.com/nova-desktop/nova/internal/updater"
	"github.com/nova-desktop/nova/internal/worker/run/cal"
)

// outside refuses folders of the project, so that a key can never be
// committed by mistake.
func outside(path string) error {
	p, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	for d := p; ; d = filepath.Dir(d) {
		if b, err := os.ReadFile(filepath.Join(d, "go.mod")); err == nil && strings.Contains(string(b), "module "+module) {
			return errors.New("keys never lie in the folder of the project; name another place")
		}
		if d == filepath.Dir(d) {
			return nil
		}
	}
}

// keygen creates the two pairs of keys. The secret halves belong on devices
// that no build machine reaches; see docs/operations/release-keys.md.
func keygen(args []string) error {
	f := flag.NewFlagSet("keygen", flag.ExitOnError)
	out := f.String("out", "", "folder outside of the project")
	_ = f.Parse(args)
	if *out == "" {
		return errors.New("name a folder with -out")
	}
	if err := errors.Join(outside(*out), os.MkdirAll(*out, 0o700)); err != nil {
		return err
	}
	for _, name := range []string{"versions", "notices"} {
		pub, key, err := ed25519.GenerateKey(nil)
		if err != nil {
			return err
		}
		sec, err := os.OpenFile(filepath.Join(*out, name+".key"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(sec, base64.StdEncoding.EncodeToString(key.Seed()))
		if err := errors.Join(err, sec.Sync(), sec.Close()); err != nil {
			return err
		}
		p := base64.StdEncoding.EncodeToString(pub)
		if err := os.WriteFile(filepath.Join(*out, name+".pub"), []byte(p+"\n"), 0o644); err != nil {
			return err
		}
		fmt.Printf("%s: %s\n", name, p)
	}
	return nil
}

// sign turns a draft into a signed list. For versions it fills in size and
// checksum of every package from the folder with the packages.
func sign(args []string) error {
	f := flag.NewFlagSet("sign", flag.ExitOnError)
	kind := f.String("kind", "", "versions, notices, calendar or store")
	key := f.String("key", "", "file with the secret key")
	in := f.String("in", "", "draft; for the store, the folder with list.json and entries")
	out := f.String("out", "", "signed list")
	dir := f.String("packages", "", "folder with the packages named in the draft")
	days := f.Int("days", 30, "days until the list expires")
	_ = f.Parse(args)
	if err := outside(*key); err != nil {
		return err
	}
	b, err := os.ReadFile(*key)
	if err != nil {
		return err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("this is no secret key")
	}
	var draft []byte
	if *kind != "store" {
		if draft, err = os.ReadFile(*in); err != nil {
			return err
		}
	}
	now := time.Now().UTC().Truncate(time.Second)
	head := func(h *updater.Head) {
		h.Created, h.Expires = now, now.AddDate(0, 0, *days)
		if h.Serial == 0 {
			h.Serial = now.Unix()
		}
	}
	var k string
	var payload []byte
	switch *kind {
	case "versions":
		k = updater.KindVersions
		var l updater.List
		if err := strict(draft, &l); err != nil {
			return err
		}
		head(&l.Head)
		if err := fill(&l, *dir); err != nil {
			return err
		}
		payload, err = json.Marshal(l)
	case "notices":
		k = updater.KindNotices
		var n updater.Notices
		if err := strict(draft, &n); err != nil {
			return err
		}
		head(&n.Head)
		payload, err = json.Marshal(n)
	case "calendar": // of the languages, with the key of the notices
		k = updater.KindCalendar
		var c cal.Calendar
		if err := strict(draft, &c); err != nil {
			return err
		}
		if err := c.Check(); err != nil {
			return err
		}
		payload, err = json.Marshal(c)
	case "store": // of the App store, with the key of the notices
		k = updater.KindStore
		l, err := shelf.Read(os.DirFS(*in)) // checks it too
		if err != nil {
			return err
		}
		if payload, err = json.Marshal(l); err != nil {
			return err
		}
	default:
		return errors.New("-kind is versions, notices, calendar or store")
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "This will be signed:\n%s\n", payload)
	b, err = json.Marshal(updater.Sign(k, payload, ed25519.NewKeyFromSeed(seed)))
	if err != nil {
		return err
	}
	return os.WriteFile(*out, append(b, '\n'), 0o644)
}

func strict(b []byte, v any) error {
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

func fill(l *updater.List, dir string) error {
	for i := range l.Versions {
		v := &l.Versions[i]
		if !updater.ValidVersion(v.Version) {
			return fmt.Errorf("%q is not a version", v.Version)
		}
		if v.Channel == "" || v.Date.IsZero() || v.Share == 0 {
			return fmt.Errorf("version %s needs channel, date and share", v.Version)
		}
		if len(v.Packages) > 0 {
			continue // from an earlier list
		}
		for _, arch := range []string{"amd64", "arm64"} {
			for _, format := range []string{"deb", "rpm"} {
				name := fmt.Sprintf("nova-desktop_%s_%s.%s", v.Version, arch, format)
				st, err := os.Stat(filepath.Join(dir, name))
				if errors.Is(err, os.ErrNotExist) {
					fmt.Fprintln(os.Stderr, "note: missing", name)
					continue
				}
				if err != nil {
					return err
				}
				sum, err := checksum(filepath.Join(dir, name))
				if err != nil {
					return err
				}
				v.Packages = append(v.Packages, updater.Package{Format: format, Arch: arch, Path: format + "/pool/" + name, Size: st.Size(), SHA256: sum})
			}
		}
		if len(v.Packages) == 0 {
			return fmt.Errorf("version %s has no packages in %q", v.Version, dir)
		}
	}
	return nil
}
