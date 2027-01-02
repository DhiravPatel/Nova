package broker

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/compose"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Whole volumes as archives, for the copies and exports of the App store
// (APP-02 to APP-04). As with all looking into volumes, only NOVA's own
// program in a container without a network sees the files.

// busyTool keeps the tool alive during work that takes longer than its
// patience.
func (e *engine) busyTool(ctx context.Context, id string) (stop func()) {
	beat, stop := context.WithCancel(ctx)
	go func() {
		t := time.NewTicker(looker.Idle / 3)
		defer t.Stop()
		for {
			select {
			case <-beat.Done():
				return
			case <-t.C:
				_, _ = e.work(beat, id, "list", looker.In{Path: "/", Size: 1}, nil, nil)
			}
		}
	}()
	return stop
}

// volumePack refuses a volume that a running container uses: the archive would
// hold many moments instead of one.
func (b *broker) volumePack(c *ops.Call, in api.VolumeIn, s *rpc.Stream) error {
	if err := checkVolume("name", in.Name); err != nil {
		return err
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return err
	}
	v, err := e.volumeRow(c, in.Name)
	if err != nil {
		return err
	}
	if k, _ := v.kind(); k != "local" {
		return fault.New(422, "CTR-VOLUME-KIND", "NOVA cannot copy a volume of this kind.", "Use a program inside the container that uses it.")
	}
	crew, err := e.crew(c, false)
	if err != nil {
		return err
	}
	for _, u := range usersOf(crew, in.Name, in.Engine) {
		if u.Running {
			return fault.New(409, "CTR-VOLUME-RUNNING", "“"+u.Name+"” can change files while they are copied.", "Stop it first.").With("container", u.Name)
		}
	}
	ctx, cancel := context.WithTimeout(c, volumeCopyLimit)
	defer cancel()
	id, err := e.tool(ctx, "", "", []toolMount{{in.Name, "/v", false}})
	if err != nil {
		return e.plainly(err)
	}
	defer func() { _ = e.endTool(context.WithoutCancel(c), id) }()
	defer e.busyTool(ctx, id)()
	out, err := e.work(ctx, id, "pack", looker.In{}, nil, func(o looker.Out, r io.Reader) error {
		if err := s.Send(o); err != nil {
			return err
		}
		_, err := io.Copy(s, r)
		return err
	})
	if err != nil {
		return e.plainly(err)
	}
	return fileFault(out)
}

func (b *broker) volumeUnpack(c *ops.Call, in api.VolumeUnpackIn, s *rpc.Stream) (err error) {
	if err := checkVolume("name", in.Name); err != nil {
		return err
	}
	alone := in.Stack == "" && in.Key == ""
	if strings.HasPrefix(in.Name, ownThings) || !alone && (!compose.NameRule.MatchString(in.Stack) || !networkRule.MatchString(in.Key)) {
		return fault.Invalid("name", "This volume cannot be made.")
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return err
	}
	l := map[string]string{}
	if !alone {
		l[composeProject], l[composeVolume] = in.Stack, in.Key
	}
	if in.Project != "" {
		l[api.LabelProject] = in.Project
	}
	if err := e.newVolume(c, in.Name, nil, l); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = e.drop(context.WithoutCancel(c), "/volumes/"+in.Name, nil)
		}
	}()
	ctx, cancel := context.WithTimeout(c, volumeCopyLimit)
	defer cancel()
	id, err := e.tool(ctx, "", "", []toolMount{{in.Name, "/v", true}})
	if err != nil {
		return e.plainly(err)
	}
	ended := false
	end := func() {
		if !ended {
			ended = true
			_ = e.endTool(context.WithoutCancel(c), id)
		}
	}
	defer end() // before the volume is dropped, which it holds
	defer e.busyTool(ctx, id)()
	out, err := e.work(ctx, id, "unpack", looker.In{}, s.Reader(), nil)
	if err == nil {
		err = fileFault(out)
	}
	if err != nil {
		return e.plainly(err)
	}
	end()
	return s.Send(out)
}
