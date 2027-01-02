package dsk

import (
	"bytes"
	"database/sql"
	"errors"
	"io"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// A background picture is no record that anybody would want in a backup, so it
// lies in the other database (DSK-10).
const pictureMax = 5 << 20

var pictureSteps = `CREATE TABLE dsk_picture (person TEXT PRIMARY KEY, id TEXT NOT NULL, type TEXT NOT NULL, data BLOB NOT NULL) STRICT`

type PictureOut struct {
	ID string `json:"id"`
}

// kindOfPicture looks at the content. SVG is missing, since it may contain
// programs.
func kindOfPicture(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

func (d *Desk) registerPicture() {
	k := d.k
	core.Stream(k, core.Action{Name: "desktop.picture.set", Feature: "DSK-10", Permission: core.SignedIn, Risk: core.Change, Quiet: true}, func(c *core.Ctx, _ struct{}, s *rpc.Stream) error {
		b, err := io.ReadAll(io.LimitReader(s.Reader(), pictureMax+1))
		if err != nil {
			return err
		}
		if len(b) > pictureMax {
			return fault.Spec("DSK-10-E1")
		}
		kind := kindOfPicture(b)
		if kind == "" {
			return fault.Invalid("picture", "Choose a picture of the kind PNG, JPEG or WebP.")
		}
		id := core.NewID()
		if _, err := k.Volatile.Exec(c, `INSERT OR REPLACE INTO dsk_picture VALUES (?,?,?,?)`, c.Person.ID, id, kind, b); err != nil {
			return err
		}
		return s.Send(PictureOut{id})
	})
	core.Stream(k, core.Action{Name: "desktop.picture", Feature: "DSK-10", Permission: core.SignedIn, Risk: core.View}, func(c *core.Ctx, _ PictureOut, s *rpc.Stream) error {
		var id, kind string
		var b []byte
		err := k.Volatile.Read().QueryRowContext(c, `SELECT id,type,data FROM dsk_picture WHERE person=?`, c.Person.ID).Scan(&id, &kind, &b)
		if errors.Is(err, sql.ErrNoRows) {
			return fault.NotFound()
		}
		if err != nil {
			return err
		}
		if err := s.Send(map[string]any{"name": "background", "size": len(b), "type": kind, "inline": true, "version": id, "full": len(b)}); err != nil {
			return err
		}
		_, err = s.Write(b)
		return err
	})
	core.Handle(k, core.Action{Name: "desktop.picture.remove", Feature: "DSK-10", Permission: core.SignedIn, Risk: core.Change, Quiet: true}, func(c *core.Ctx, _ struct{}) (struct{}, error) {
		_, err := k.Volatile.Exec(c, `DELETE FROM dsk_picture WHERE person=?`, c.Person.ID)
		return struct{}{}, err
	})
}
