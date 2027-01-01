// Package upd holds actions of the closed list of the Privileged Helper
// (chapter 3.5 of the specification): "Exchange NOVA's version" and the
// reading half of "Repair files from the install record".
package upd

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/updater"
)

// Names of the operations.
const (
	OpFetch    = "nova.fetch"
	OpList     = "nova.list"
	OpExchange = "nova.exchange"
	OpVerify   = "nova.verify"
	OpRestart  = "nova.restart-part"
)

type FetchIn struct {
	What string `json:"what"` // versions, notices or all
}

// ListIn is a list that a person uploads, because the server cannot fetch it.
type ListIn struct {
	What    string `json:"what"` // versions or notices
	Content string `json:"content"`
}

type VerifyIn struct {
	Quick bool `json:"quick"` // only whether the files are there
}

type VerifyOut struct {
	Files   int      `json:"files"`
	Changed []string `json:"changed"`
}

// Register adds the operations.
func Register(r *ops.Registry) {
	d := paths.FromEnv()
	// The Updater fetches, in its own unit; the helper has no network.
	ops.Handle(r, OpFetch, func(c *ops.Call, in FetchIn) (struct{}, error) {
		if in.What != "all" && in.What != updater.Versions && in.What != updater.NoticesAsked {
			return struct{}{}, fault.Invalid("what", "Choose versions, notices or all.")
		}
		// A failure to fetch is part of the status and no error of the helper.
		if err := updater.StartCheck(c, in.What); err != nil {
			c.Log.Info("the lists were not fetched", "err", err)
		}
		return struct{}{}, nil
	})
	ops.Handle(r, OpList, func(_ *ops.Call, in ListIn) (struct{}, error) {
		if in.What != updater.Versions && in.What != updater.NoticesAsked {
			return struct{}{}, fault.Invalid("what", "This is neither a list of versions nor of warnings.")
		}
		rel, err := install.LoadRelease(d)
		if err != nil {
			return struct{}{}, err
		}
		if err := updater.Accept(d, rel, in.What, []byte(in.Content)); err != nil {
			return struct{}{}, fault.New(422, "UPD-LIST-REFUSED", "This list was not accepted: "+err.Error()+".", "Fetch the newest list from the project's page and upload it unchanged.")
		}
		return struct{}{}, nil
	})
	// The Updater checks signature, version and checksum itself, so a wrong
	// wish of Core cannot install anything that is not in the signed list.
	ops.Handle(r, OpExchange, func(c *ops.Call, in updater.Task) (struct{}, error) {
		if err := in.Check(); err != nil {
			return struct{}{}, err
		}
		st, err := updater.LoadState(d)
		if err != nil {
			return struct{}{}, err
		}
		if !st.Over() {
			return struct{}{}, fault.New(409, "BUSY", "NOVA is being updated right now.", "Wait until it is finished.")
		}
		return struct{}{}, updater.Start(c, d, in)
	})
	// "Start, stop, restart or reload a service", for four fixed services.
	ops.Handle(r, OpRestart, func(c *ops.Call, in RestartIn) (struct{}, error) {
		u, err := in.unit()
		if err != nil {
			return struct{}{}, err
		}
		_, err = install.Systemctl(c, "try-restart", u)
		return struct{}{}, err
	})
	ops.Handle(r, OpVerify, func(_ *ops.Call, in VerifyIn) (VerifyOut, error) {
		out := VerifyOut{Changed: []string{}}
		m, err := install.LoadManifest(d)
		if err != nil {
			return out, err
		}
		for _, f := range m.Files {
			out.Files++
			if !same(f, in.Quick) {
				out.Changed = append(out.Changed, f.Path)
			}
		}
		return out, nil
	})
}

// RestartIn names a part of NOVA that works on demand.
type RestartIn struct {
	Part string `json:"part"`
}

// onDemand are the only parts that may be started again on a wish of Core.
// Nothing is lost with them: their sockets stay open, and systemd starts them
// with the next question. Core, the front door and the helper itself are not
// among them; systemd starts those again when they end.
var onDemand = map[string]string{
	"broker": "nova-broker.service", "sender": "nova-sender.service", "data": "nova-data.service", "names": "nova-names.service",
}

func (in RestartIn) unit() (string, error) {
	u, ok := onDemand[in.Part]
	if !ok {
		return "", fault.Invalid("part", "Choose broker, sender, data or names.")
	}
	return u, nil
}

func same(f install.File, quick bool) bool {
	r, err := os.Open(f.Path)
	if err != nil {
		return false
	}
	defer r.Close()
	if quick {
		return true
	}
	h := sha256.New()
	_, err = io.Copy(h, r)
	return err == nil && hex.EncodeToString(h.Sum(nil)) == f.SHA256
}
