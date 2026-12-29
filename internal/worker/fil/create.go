package fil

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// templates are ordinary files with blanks and contain no hidden behaviour.
var templates = map[string]string{
	"readme":    "# Project name\n\nWhat this is for, in one sentence.\n\n## Start\n\n```sh\n\n```\n\n## Settings\n\n| Name | Meaning |\n|---|---|\n|  |  |\n",
	"gitignore": "# Dependencies\nnode_modules/\n.venv/\nvendor/\n\n# Build results\ndist/\nbuild/\n\n# Settings with secrets\n.env\n.env.*\n!.env.example\n\n# Logs and system files\n*.log\n.DS_Store\n",
	"env":       "# Copy this file to .env and fill in the values.\n# .env itself does not belong into the version control.\n\nPORT=3000\nDATABASE_URL=\n",
}

func (s *Service) create(c *ops.Call, in filapi.CreateIn) (*filapi.Created, error) {
	if err := in.Folder.CheckPath(); err != nil {
		return nil, err
	}
	if err := in.Name.CheckRelative(); err != nil {
		return nil, err
	}
	var content []byte
	switch in.Kind {
	case "folder", "file":
		if in.Template != "" {
			return nil, fault.Invalid("template", "A template belongs to the kind template.")
		}
	case "template":
		t, ok := templates[in.Template]
		if !ok {
			return nil, fault.Invalid("template", "Choose one of the offered templates.")
		}
		content = []byte(t)
	default:
		return nil, fault.Invalid("kind", "Choose folder, file or template.")
	}
	d, err := s.openListed(in.Folder)
	if err != nil {
		return nil, err
	}
	defer func() { d.Close() }()
	at := in.Folder
	var first filapi.Item
	remember := func(d *safefs.Dir, n Name) {
		if first.Path != "" {
			return
		}
		if st, err := d.Lstat(n); err == nil {
			first = filapi.Item{Path: at.Join(n), Ident: st.Ident()}
		}
	}
	parts := strings.Split(string(in.Name), "/")
	for _, p := range parts[:len(parts)-1] {
		n := Name(p)
		if err := d.NewFolder(n); err == nil {
			remember(d, n)
		} else if !errors.Is(err, fs.ErrExist) {
			return nil, safefs.Fault(err, n)
		}
		// An existing link to a folder may be used, as in the listing.
		next, err := safefs.Open(at.Join(n))
		if err != nil {
			return nil, safefs.Fault(err, n)
		}
		d.Close()
		d, at = next, at.Join(n)
	}
	n := Name(parts[len(parts)-1])
	if own(n) {
		return nil, fault.Invalid("name", "Names of this form are used by NOVA itself. Choose another one.")
	}
	if in.Kind == "folder" {
		err = d.NewFolder(n)
	} else {
		_, err = d.NewFile(n, content)
	}
	if errors.Is(err, fs.ErrExist) {
		return nil, nameExists(d, n)
	}
	if err != nil {
		return nil, safefs.Fault(err, n)
	}
	remember(d, n)
	d.Sync()
	st, err := d.Stat()
	if err != nil {
		return nil, safefs.Fault(err, n)
	}
	e, err := s.look(d, at, st).entry(n)
	if err != nil {
		return nil, safefs.Fault(err, n)
	}
	return &filapi.Created{Path: at.Join(n), Kind: in.Kind, Hidden: n.Hidden(), Entry: e, First: first}, nil
}

// nameExists is FIL-03-E1 with the real name.
func nameExists(d *safefs.Dir, n Name) error {
	f := fault.Spec("FIL-03-E1").With("field", "name").With("name", n.Wire())
	kind := "an item"
	if st, err := d.Lstat(n); err == nil {
		f = f.With("kind", string(st.Kind))
		switch st.Kind {
		case safefs.Folder:
			kind = "a folder"
		case safefs.File:
			kind = "a file"
		case safefs.Link:
			kind = "a link"
		}
	}
	f.Message = fmt.Sprintf("There is already %s called \"%s\".", kind, n.Display())
	f.Next = "Open it, or choose another name."
	return f
}
