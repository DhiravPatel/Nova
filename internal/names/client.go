package names

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Client is how Core asks the part for names:
//
//	names.Client{Dial: rpc.Unix(names.Socket(k.Dirs))}
type Client struct{ Dial rpc.Dialer }

func (c Client) Self(ctx context.Context) (Self, error) {
	return do[Self](ctx, c, OpSelf, struct{}{})
}
func (c Client) Look(ctx context.Context, in LookIn) (Look, error) {
	return do[Look](ctx, c, OpLook, in)
}
func (c Client) Account(ctx context.Context, in AccountIn) (AccountOut, error) {
	return do[AccountOut](ctx, c, OpAccount, in)
}
func (c Client) Advice(ctx context.Context, in AdviceIn) (Advice, error) {
	return do[Advice](ctx, c, OpAdvice, in)
}
func (c Client) Probe(ctx context.Context, in ProbeIn) (ProbeOut, error) {
	return do[ProbeOut](ctx, c, OpProbe, in)
}
func (c Client) Cards(ctx context.Context) (Cards, error) {
	return do[Cards](ctx, c, OpCards, struct{}{})
}

// Order returns the last step, with Chain or Rehearsed. step hears of each one
// and may be nil. Ending the context gives the order up.
func (c Client) Order(ctx context.Context, in OrderIn, step func(OrderStep)) (OrderStep, error) {
	var last OrderStep
	call, err := open(ctx, c, OpOrder, in)
	if err != nil {
		return last, err
	}
	defer call.Close()
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return last, err
		}
		var s OrderStep
		if err := json.Unmarshal(f.Message, &s); err != nil {
			return last, err
		}
		if step != nil {
			step(s)
		}
		last = s
	}
	if last.Chain == "" && !last.Rehearsed {
		return last, fault.Unavailable("The part for names")
	}
	return last, nil
}

func open(ctx context.Context, c Client, op string, in any) (*rpc.Call, error) {
	p, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	call, err := rpc.Open(ctx, c.Dial, rpc.Request{Op: op, Params: p})
	if err != nil {
		return nil, fault.Unavailable("The part for names").WithDetail(err.Error())
	}
	return call, nil
}

func do[Out any](ctx context.Context, c Client, op string, in any) (Out, error) {
	var out Out
	call, err := open(ctx, c, op, in)
	if err != nil {
		return out, err
	}
	defer call.Close()
	b, err := call.Result()
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(b, &out)
}
