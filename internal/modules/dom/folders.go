package dom

import (
	"context"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// A Caddy that was here before NOVA follows links in the folders that it shows,
// also to its private keys. So it shows only folders into which nobody but root
// can put a link. The helper decides that at each exchange; here is seen to it
// that an exchange happens when the answer has changed.

// watchFolders looks at the folders of all routes and corrects the web server
// if one has to be closed or can be opened again.
func (m *Module) watchFolders(ctx context.Context) error {
	c := m.k.System(ctx, "domains.settle", "DOM-02")
	e, err := m.entrance(c, false)
	if err != nil || e == nil || e.Kind != entrance.Caddy || e.Installed {
		return err
	}
	seen := map[string]bool{}
	for _, r := range m.list() {
		if r.State == off {
			continue
		}
		for _, q := range r.Routes {
			if q.Target.Kind == folder {
				seen[q.Target.Folder] = true
			}
		}
	}
	changed := false
	for f := range seen {
		out, err := core.Call[entry.FolderOut](c, c.Helper(), entry.OpProbe, entry.FolderIn{Folder: f})
		why := out.Open
		if fault.From(err) != nil && fault.From(err).Status == 404 {
			why = "missing" // somebody could make it
		} else if err != nil {
			return err
		}
		m.mu.RLock()
		_, was := m.shut[f]
		m.mu.RUnlock()
		changed = changed || was != (why != "")
	}
	if !changed {
		return nil
	}
	m.mu.Lock()
	m.content = "" // the state is the same, but what the helper makes of it is not
	m.mu.Unlock()
	return m.exchange(c, func(*draft) error { return nil })
}

// closed remembers what the helper did not show, and tells people of what is
// new.
func (m *Module) closed(c *core.Ctx, d *draft, l []entry.Closed) {
	shut := map[string]Shut{}
	for _, x := range l {
		shut[x.Folder] = Shut{x.Where, x.Why}
	}
	m.mu.Lock()
	before := m.shut
	m.shut = shut
	m.mu.Unlock()
	for _, x := range l {
		r := d.all[x.Site]
		if _, known := before[x.Folder]; known || r == nil {
			continue
		}
		m.tell(context.WithoutCancel(c), "", dsk.Note{Cause: "dom-folder:" + r.ID, Severity: "warning", Title: "“" + shown(r.name()) + "” no longer shows a folder",
			Body: "Others than root can change “" + x.Where + "”, or it leads elsewhere. This Caddy follows links, so its private keys could become public. It is shown again once that is corrected.", Object: r.object()})
	}
}
