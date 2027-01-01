package broker

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// pastLog reads what a container has written in a period, oldest first: the
// engine has no other direction. each ends the reading with an error.
func (b *broker) pastLog(c context.Context, ref api.Ref, from, to int64, hide *scan.Hide, each func(logline.Raw) error) error {
	e, err := b.open(c, ref.Engine)
	if err != nil {
		return err
	}
	x, _, err := e.same(c, ref)
	if err != nil {
		return err
	}
	hide.Prints = append(hide.Prints, *secrets(x))
	q := url.Values{"timestamps": {"1"}, "stdout": {"1"}, "stderr": {"1"}, "tail": {"all"}}
	if from > 0 {
		q.Set("since", seconds(from))
	}
	if to > 0 {
		q.Set("until", seconds(to))
	}
	res, err := e.send(c, http.MethodGet, "/containers/"+ref.ID+"/logs", q)
	if err != nil {
		l := x.HostConfig.LogConfig
		var r *refusal
		if errors.As(err, &r) && r.status != http.StatusNotFound && l.Type != "json-file" && l.Type != "local" && l.Type != "journald" {
			return fault.Spec("CTR-07-E1").With("driver", l.Type).WithDetail(r.message)
		}
		return e.plainly(err)
	}
	defer res.Body.Close()
	d := &demux{r: bufio.NewReaderSize(res.Body, 256<<10), tty: x.Config.Tty}
	last, same := int64(0), 0
	for {
		l, err := d.next()
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if l.At == last {
			same++
		} else {
			last, same = l.At, 0
		}
		l.Pos = strconv.FormatInt(l.At, 10) + "." + strconv.Itoa(same)
		if err := each(l); err != nil {
			return err
		}
	}
}

func (b *broker) logSearch(c *ops.Call, in api.LogSearchIn, s *rpc.Stream) error {
	if in.Seconds < 1 || in.Seconds > 900 {
		return fault.Invalid("seconds", "Choose a shorter time.")
	}
	r, err := logapi.Reader(logapi.Target{Format: in.Format, Own: in.Own})
	if err != nil {
		return err
	}
	from := in.Query.From
	if in.After != "" {
		n, err := strconv.ParseInt(in.After, 10, 64)
		if err != nil || n < 0 {
			return fault.Invalid("after", "This place in the log is not known.")
		}
		from = max(from, n+1)
	}
	var x *scan.Search
	var f [2]*scan.Flow
	last, n, size := in.After, int64(0), int64(0)
	begin := func() error {
		// The secrets that the container itself was given are hidden too, and
		// they are known only now.
		if x, err = scan.New(in.Query, in.Hide.Redactor(), r, in.Source, time.Now().Add(time.Duration(in.Seconds)*time.Second), func(p scan.Part) error { return s.Send(p) }); err == nil {
			f = [2]*scan.Flow{x.Flow(), x.Flow()}
		}
		return err
	}
	err = b.pastLog(c, in.Ref, from, in.Query.To, &in.Hide, func(l logline.Raw) error {
		if x == nil {
			if err := begin(); err != nil {
				return err
			}
		}
		i := 0
		if l.Err {
			i = 1
		}
		f[i].Feed(l)
		if l.At > 0 {
			last = strconv.FormatInt(l.At, 10)
		}
		if n, size = n+1, size+int64(len(l.Text)+l.Cut); n >= 500 || size > 1<<20 {
			err := x.Step(c, n, size)
			n, size = 0, 0
			return err
		}
		return nil
	})
	if x == nil {
		if e := begin(); e != nil {
			return e
		}
	}
	f[0].End()
	f[1].End()
	if err == nil {
		err = x.Step(c, n, size)
	}
	return x.End(err, last)
}

func (b *broker) logAround(c *ops.Call, in api.LogAroundIn) (out logapi.AroundOut, err error) {
	out.Lines, out.At = []logline.Raw{}, -1
	at, err := strconv.ParseInt(strings.SplitN(in.Pos, ".", 2)[0], 10, 64)
	if err != nil || at < 0 || in.Before < 0 || in.Before > 100 || in.Behind < 0 || in.Behind > 100 {
		return out, fault.Invalid("before", "Choose 0 to 100 entries.")
	}
	ctx, cancel := context.WithTimeout(c, 30*time.Second)
	defer cancel()
	over := errors.New("over")
	for _, back := range []time.Duration{time.Minute, 24 * time.Hour, 0} {
		from := at - int64(back)
		if back == 0 {
			from = 0
		}
		in.Hide.Prints = in.Hide.Prints[:len(in.Hide.Prints):len(in.Hide.Prints)]
		hide := in.Hide
		var l []logline.Raw
		hit := -1
		err := b.pastLog(ctx, in.Ref, max(from, 0), 0, &hide, func(r logline.Raw) error {
			if l = append(l, r); hit < 0 && r.Pos == in.Pos {
				hit = len(l) - 1
			}
			if hit < 0 && len(l) > in.Before+1 {
				l = l[1:]
			} else if hit < 0 && r.At > at || hit >= 0 && len(l)-1-hit >= in.Behind {
				return over
			}
			return nil
		})
		if err != nil && !errors.Is(err, over) {
			return out, err
		}
		if hit < 0 {
			return out, fault.NotFound()
		}
		if hit >= in.Before || back == 0 {
			from := max(0, hit-in.Before)
			return logapi.AroundOut{Lines: append(out.Lines, scan.Clear(hide, l[from:])...), At: hit - from}, nil
		}
	}
	return out, fault.NotFound()
}
