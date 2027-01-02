package ctr

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// vaults plays BKP: it has one copy of one volume.
type vaults struct {
	m   *Module
	id  string
	ran []string
}

func (v *vaults) DatabaseCopies(_ context.Context, id string) ([]plans.DatabaseCopy, error) {
	if id == v.id {
		return []plans.DatabaseCopy{{Copy: "c1", At: core.Now(), Bytes: 7}}, nil
	}
	return nil, nil
}
func (v *vaults) LastDatabases(context.Context) (map[string]string, error) {
	return map[string]string{v.id: "2026-10-10T00:00:00Z"}, nil
}
func (v *vaults) OpenDatabase(_ context.Context, copyID, id string) (*plans.OpenedDatabase, error) {
	if id != v.id || copyID != "c1" {
		return nil, fault.NotFound()
	}
	return &plans.OpenedDatabase{Size: 7, Close: func() {}, Read: func(_ context.Context, w io.Writer) error { _, err := io.WriteString(w, "archive"); return err }}, nil
}
func (v *vaults) RunOne(c *core.Ctx, id string) (core.JobInfo, error) {
	if !slices.ContainsFunc((forBackups{v.m}).All(c), func(d plans.Database) bool { return d.ID == id }) {
		return core.JobInfo{}, fault.NotFound()
	}
	v.ran = append(v.ran, id)
	return core.JobInfo{ID: "j"}, nil
}

// CTR-18-T05, T11: a single volume takes part in the backups.
func TestCTR18_T11_BackupOfOneVolume(t *testing.T) {
	k, m, y := yardOf(t)
	files := vol("files", "p1")
	files.Users = []api.User{{Ref: ref("a", "web"), Running: true}}
	busy, rest, own, wiki, folder := vol("pg", "p1"), vol("oldpg", ""), vol("dbs", ""), vol("wiki_data", ""), vol("share", "")
	busy.Users = files.Users
	own.Database, wiki.Project, folder.Kind = "shop", "wiki", "folder"
	nameless := vol(strings.Repeat("a", 64), "")
	nameless.Nameless = true
	y.volumes = []api.Volume{files, busy, rest, own, wiki, folder, nameless, vol("void", "")}
	pg := looker.Seen{Kind: "postgresql", Files: 900, Names: []string{}}
	y.seen = map[string]looker.Seen{"pg": pg, "oldpg": pg, "void": {Empty: true, Sure: true, Names: []string{}}}
	var packed, unpacked []string
	var content bytes.Buffer
	ops.Stream(k.Broker, api.OpVolumePack, func(_ *ops.Call, in api.VolumeIn, st *rpc.Stream) error {
		defer y.lock()()
		packed = append(packed, in.Name)
		_ = st.Send(looker.Out{})
		_, err := io.WriteString(st, "archive")
		return err
	})
	ops.Stream(k.Broker, api.OpVolumeUnpack, func(_ *ops.Call, in api.VolumeUnpackIn, st *rpc.Stream) error {
		defer y.lock()()
		unpacked = append(unpacked, in.Name+" "+in.Project+in.Stack)
		if _, err := io.Copy(&content, st.Reader()); err != nil {
			return err
		}
		return st.Send(looker.Out{})
	})
	c := k.System(t.Context(), "test", "CTR-18")
	if err := m.recognise(c, api.Docker, []string{"pg", "oldpg", "void"}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Records.Exec(t.Context(), `INSERT INTO ctr_stack (id,engine,name,project,env,title,owner,folder,secret,version,seals,at,person) VALUES ('1','docker','wiki','','','','apps','','',1,'{}','','')`); err != nil {
		t.Fatal(err)
	}
	m.forgetVolumes()
	b := forBackups{m}
	names := func() (out []string) {
		for _, d := range b.All(t.Context()) {
			out = append(out, d.Name+" "+d.Project)
		}
		slices.Sort(out)
		return out
	}
	// Not those that DBS and the App store copy, a running database, a folder of
	// the server, one that is empty and one that nobody has named.
	if got := names(); !slices.Equal(got, []string{"files p1", "oldpg "}) {
		t.Fatal(got)
	}
	id := volumeID(VolumeRef{api.Docker, "files"})
	var w bytes.Buffer
	info, err := b.Dump(c, id, &w)
	if err != nil || w.String() != "archive" || info.Kind != "volume" || info.Project != "p1" {
		t.Fatal(w.String(), info, err)
	}
	unlock := y.lock()
	// What runs is copied first, and the copy does not stay.
	if len(packed) != 1 || !strings.HasPrefix(packed[0], "files-copying-") || !slices.Contains(y.drops, packed[0]) {
		t.Errorf("%v %v", packed, y.drops)
	}
	unlock()
	if _, err := b.Dump(c, volumeID(VolumeRef{api.Docker, "oldpg"}), io.Discard); err != nil || packed[1] != "oldpg" {
		t.Error(packed, err)
	}
	if _, err := b.Dump(c, volumeID(VolumeRef{api.Docker, "pg"}), io.Discard); err == nil {
		t.Error("the files of a running database were copied")
	}
	var left int
	if err := k.DB().QueryRow(`SELECT count(*) FROM ctr_snap`).Scan(&left); err != nil || left != 0 {
		t.Error(left, err)
	}

	v := &vaults{m: m, id: id}
	k.Provide("backups", v)
	o := k.As("Owner").Confirmed()
	var l volumesOut
	o.Do("volumes.list", EngineIn{api.Docker}, "", &l)
	if i := slices.IndexFunc(l.Volumes, func(v VolumeView) bool { return v.Name == "files" }); l.Volumes[i].Backup == "" {
		t.Errorf("%+v", l.Volumes[i])
	}
	var out volumeCopiesOut
	o.Do("volumes.copies", VolumeRef{api.Docker, "files"}, "", &out)
	if len(out.Copies) != 1 || out.Why != "" {
		t.Errorf("%+v", out)
	}
	for n, why := range map[string]string{"pg": "database", "dbs": "database", "wiki_data": "app", "share": "folder", "void": "empty", nameless.Name: "nameless"} {
		if o.Do("volumes.copies", VolumeRef{api.Docker, n}, "", &out); out.Why != why {
			t.Errorf("%s: %q", n, out.Why)
		}
	}
	o.Do("volumes.backup", VolumeRef{api.Docker, "files"}, "", nil)
	o.Refused("volumes.backup", VolumeRef{api.Docker, "pg"}, "", "CTR-VOLUME-NO-COPY")
	k.As("Viewer").Refused("volumes.backup", VolumeRef{api.Docker, "files"}, "", "NO-PERMISSION")
	if _, err := of(k, "Developer", "p2").Try("volumes.backup", VolumeRef{api.Docker, "files"}, ""); err == nil {
		t.Error("a volume of another project")
	}
	if len(v.ran) != 1 {
		t.Error(v.ran)
	}
	back := VolumeRestoreIn{VolumeRef{api.Docker, "files"}, "c1", "files-old"}
	good(t, start(k, o, "volumes.restore", back, ""))
	if len(unpacked) != 1 || unpacked[0] != "files-old p1" || content.String() != "archive" {
		t.Error(unpacked, content.String())
	}
	back.To = "files"
	o.Refused("volumes.restore", back, "", "INVALID")
	back.To, back.Copy = "files-old", "c2"
	o.Refused("volumes.restore", back, "", "NOT-FOUND")
}
