// nova-copies reads copies that NOVA made, without NOVA: from a folder with the
// objects of a target, for example a disk, or what any program for object
// storage or SFTP has fetched. It never writes to that folder.
//
// The format is described in docs/format-copies.md.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/nova-desktop/nova/internal/vault"
)

const usage = `Reads copies made by NOVA, without NOVA.

  nova-copies FOLDER                         lists all copies
  nova-copies FOLDER COPY [PART [PATH]]      lists parts, or files of a part
  nova-copies FOLDER COPY PART PATH > FILE   with -c: writes one file to the output
  nova-copies -x TO FOLDER COPY PART [PATH]  brings files back into the new folder TO
  nova-copies -t FOLDER COPY                 reads everything and reports damage

FOLDER contains the objects of the target: copies, index, keys, lists, packs.
COPY is an identity from the list, or "latest".
The twelve words are asked for, or read from the file named in NOVA_WORDS_FILE.
`

type options struct {
	test, cat bool
	to        string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	o, args, err := parse(os.Args[1:])
	if err == nil {
		err = run(ctx, o, args, os.Stdout, askSecret)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "nova-copies:", explain(err))
		os.Exit(1)
	}
}

func parse(args []string) (o options, rest []string, err error) {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "-t":
			o.test = true
		case "-c":
			o.cat = true
		case "-x":
			if len(args) < 2 {
				return o, nil, errors.New("-x needs the name of a new folder")
			}
			o.to, args = args[1], args[1:]
		default:
			return o, nil, errors.New("\n" + usage)
		}
		args = args[1:]
	}
	if n := len(args); n < 1 || n > 4 || o.test && n != 2 || o.cat && n != 4 || o.to != "" && n < 3 {
		return o, nil, errors.New("\n" + usage)
	}
	return o, args, nil
}

func explain(err error) string {
	switch {
	case errors.Is(err, vault.ErrWords):
		return "these twelve words do not belong together; check them for a mistake"
	case errors.Is(err, vault.ErrKey):
		return "these words or this password do not open the copies in this folder"
	case errors.Is(err, vault.ErrFormat):
		return "these copies were written by a newer version of NOVA; use a newer nova-copies"
	}
	return err.Error()
}

// folder is a target that only gives.
type folder string

var errReadOnly = errors.New("this program only reads")

func (f folder) Put(context.Context, string, []byte) error { return errReadOnly }
func (f folder) Delete(context.Context, string) error      { return errReadOnly }
func (f folder) path(name string) string                   { return filepath.Join(string(f), filepath.FromSlash(name)) }
func (f folder) Get(_ context.Context, name string, off, n int64) ([]byte, error) {
	if !filepath.IsLocal(filepath.FromSlash(name)) {
		return nil, vault.ErrDamaged
	}
	r, err := os.Open(f.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, vault.ErrAbsent
	}
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if n < 0 || n > vault.ObjectMax {
		n = vault.ObjectMax
	}
	return io.ReadAll(io.NewSectionReader(r, off, n))
}

func (f folder) List(ctx context.Context, prefix string, each func(vault.Object) error) error {
	err := filepath.WalkDir(f.path(prefix), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		i, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(string(f), p)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return each(vault.Object{Name: filepath.ToSlash(rel), Size: i.Size(), At: i.ModTime()})
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func askSecret(password bool) (s vault.Secret, err error) {
	var text string
	if p := os.Getenv("NOVA_WORDS_FILE"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			return s, err
		}
		text, s.Password, _ = strings.Cut(strings.TrimSpace(string(b)), "\n")
		s.Password = strings.TrimSpace(s.Password)
	} else {
		fmt.Fprint(os.Stderr, "Twelve words: ")
		if text, err = bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
			return s, err
		}
		if password {
			fmt.Fprint(os.Stderr, "Password: ")
			b, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
			if err != nil {
				return s, err
			}
			s.Password = string(b)
		}
	}
	x, err := vault.ParseWords(text)
	x.Password = s.Password
	return x, err
}

// opened are the copies that one key opens.
type opened struct {
	r   *vault.Reader
	key string
}

func run(ctx context.Context, o options, args []string, out io.Writer, ask func(bool) (vault.Secret, error)) error {
	f := folder(args[0])
	readers, err := open(ctx, f, ask)
	if err != nil {
		return err
	}
	for _, x := range readers {
		defer x.r.Close()
	}
	ids, err := vault.Copies(ctx, f)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return errors.New("there are no copies in this folder")
	}
	find := func(id string) (*vault.Reader, vault.Copy, error) {
		err := vault.ErrDamaged
		for _, x := range readers {
			c, e := x.r.Copy(ctx, id)
			if e == nil {
				return x.r, c, nil
			}
			err = e
		}
		return nil, vault.Copy{}, fmt.Errorf("copy %s: %w", id, err)
	}
	if len(args) == 1 {
		for _, id := range ids {
			_, c, err := find(id)
			if err != nil {
				fmt.Fprintf(out, "%s  cannot be opened: %v\n", id, err)
				continue
			}
			fmt.Fprintf(out, "%s  %s  %s, %d parts, %s  %s\n", id, c.At.Local().Format("2006-01-02 15:04"), c.Name, len(c.Parts), size(c.Raw), c.Note)
		}
		return nil
	}
	id := args[1] //nolint:gosec // the length was checked before
	if id == "latest" {
		id = ids[len(ids)-1]
	}
	r, c, err := find(id)
	if err != nil {
		return err
	}
	if o.test {
		return check(ctx, r, c, out)
	}
	if len(args) == 2 {
		for i, p := range c.Parts {
			fmt.Fprintf(out, "%d  %s  %s  %d files, %s  %s\n", i+1, p.Kind, p.Name, p.Files, size(p.Bytes), p.Dir)
		}
		return nil
	}
	var part *vault.Part
	for i := range c.Parts {
		if args[2] == fmt.Sprint(i+1) || args[2] == c.Parts[i].Name { //nolint:gosec // the length was checked before
			part = &c.Parts[i]
			break
		}
	}
	if part == nil {
		return errors.New("this copy has no such part")
	}
	path := vault.Path("")
	if len(args) == 4 {
		path = vault.Path(strings.Trim(args[3], "/"))
	}
	switch {
	case o.to != "":
		return restore(ctx, r, part, path, o.to, out)
	case o.cat:
		x, ok, err := r.Find(ctx, part.List, path)
		if err != nil {
			return err
		}
		if !ok || x.Kind != "file" {
			return errors.New("this copy has no such file")
		}
		return r.File(ctx, x, out)
	}
	return r.Walk(ctx, part.List, path, func(x vault.File) (bool, error) {
		note := ""
		if x.Error != "" {
			note = "  not in the copy: " + x.Error
		} else if x.Changed {
			note = "  was changed while it was copied"
		}
		_, err := fmt.Fprintf(out, "%-6s %04o %12d  %s  %q%s\n", x.Kind, x.Mode, x.Size, time.Unix(0, x.MTime).Format("2006-01-02 15:04"), string(x.Path), note)
		return true, err
	})
}

// open finds all keys that the words open. Older copies may have another one.
func open(ctx context.Context, f folder, ask func(bool) (vault.Secret, error)) (out []opened, err error) {
	var objects [][]byte
	password := false
	if err := f.List(ctx, "keys", func(o vault.Object) error {
		b, err := f.Get(ctx, o.Name, 0, -1)
		if err != nil {
			return err
		}
		if need, err := vault.NeedsPassword(b); err == nil {
			password = password || need
			objects = append(objects, b)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if len(objects) == 0 {
		return nil, errors.New("this folder does not contain copies of NOVA: its folder keys is missing")
	}
	s, err := ask(password)
	if err != nil {
		return nil, err
	}
	for _, b := range objects {
		k, e := vault.OpenKeys(b, s)
		if e != nil {
			err = e
			continue
		}
		src := vault.Source{Store: f, Index: vault.NewMemory()}
		r, e := k.Read(src)
		if e != nil {
			return nil, e
		}
		r.Whole = true
		missing, e := r.Learn(ctx, src)
		if e != nil {
			return nil, e
		}
		if len(missing) > 0 { // of another key, or damaged
			if _, e := r.Repair(ctx, src); e != nil {
				return nil, e
			}
		}
		out = append(out, opened{r, k.ID()})
	}
	if len(out) == 0 {
		return nil, err
	}
	return out, nil
}

func check(ctx context.Context, r *vault.Reader, c vault.Copy, out io.Writer) error {
	files, bad := 0, 0
	for _, p := range c.Parts {
		err := r.Walk(ctx, p.List, "", func(x vault.File) (bool, error) {
			if x.Kind != "file" || x.Error != "" {
				return true, nil
			}
			files++
			if err := r.File(ctx, x, io.Discard); err != nil {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				bad++
				fmt.Fprintf(out, "%s: %q is %s\n", p.Name, string(x.Path), vault.Explain(err))
			}
			return true, nil
		})
		if err != nil {
			return fmt.Errorf("the list of %s: %w", p.Name, err)
		}
	}
	if bad > 0 {
		return fmt.Errorf("%d of %d files cannot be restored", bad, files)
	}
	fmt.Fprintf(out, "All %d files are in order.\n", files)
	return nil
}

// restore writes below a new folder only: os.Root lets no name and no link
// lead out of it. Links are made at the end.
func restore(ctx context.Context, r *vault.Reader, p *vault.Part, path vault.Path, to string, out io.Writer) error {
	if err := os.Mkdir(to, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(to)
	if err != nil {
		return err
	}
	defer root.Close()
	var links, folders []vault.File
	files, bad := 0, 0
	trouble := func(x vault.File, err error) {
		bad++
		fmt.Fprintf(out, "%q: %v\n", string(x.Path), err)
	}
	err = r.Walk(ctx, p.List, path, func(x vault.File) (bool, error) {
		name := string(x.Path)
		if name == "" {
			return true, nil
		}
		if x.Error != "" {
			trouble(x, errors.New("not in the copy: "+x.Error))
			return true, nil
		}
		if err := root.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			trouble(x, err)
			return true, nil
		}
		switch x.Kind {
		case "folder":
			if err := root.MkdirAll(name, 0o700); err != nil {
				trouble(x, err)
			} else {
				folders = append(folders, x)
			}
		case "link":
			links = append(links, x)
		case "file":
			files++
			if err := file(ctx, r, root, name, x); err != nil {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				trouble(x, err)
			}
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	for _, x := range links {
		if err := root.Symlink(string(x.Link), string(x.Path)); err != nil {
			trouble(x, err)
		}
	}
	for i := len(folders) - 1; i >= 0; i-- {
		x := folders[i]
		_ = root.Chtimes(string(x.Path), time.Time{}, time.Unix(0, x.MTime))
		_ = root.Chmod(string(x.Path), fs.FileMode(x.Mode&0o777))
	}
	if bad > 0 {
		return fmt.Errorf("%d things could not be brought back", bad)
	}
	fmt.Fprintf(out, "%d files are in %s.\n", files, to)
	return nil
}

func file(ctx context.Context, r *vault.Reader, root *os.Root, name string, x vault.File) error {
	w, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = errors.Join(r.File(ctx, x, w), w.Close())
	if err != nil {
		_ = root.Remove(name)
		return err
	}
	return errors.Join(root.Chtimes(name, time.Time{}, time.Unix(0, x.MTime)), root.Chmod(name, fs.FileMode(x.Mode&0o777)))
}

func size(n int64) string {
	u := []string{"bytes", "KB", "MB", "GB", "TB"}
	x, i := float64(n), 0
	for x >= 1000 && i < len(u)-1 {
		x, i = x/1000, i+1
	}
	if i == 0 {
		return fmt.Sprintf("%d bytes", n)
	}
	return fmt.Sprintf("%.1f %s", x, u[i])
}
