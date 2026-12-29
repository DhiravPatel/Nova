package keep

import (
	"context"
	"errors"
	"net"
	"time"
)

// Dial opens a request to a keeper.
func Dial(ctx context.Context, sock string, r Request) (*Conn, error) {
	d := net.Dialer{Timeout: 3 * time.Second}
	c, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return nil, err
	}
	k := NewConn(c)
	if err := k.WriteJSON(r); err != nil {
		c.Close()
		return nil, err
	}
	return k, nil
}

// Ask sends a request with one answer.
func Ask(ctx context.Context, sock string, r Request) (Info, error) {
	c, err := Dial(ctx, sock, r)
	if err != nil {
		return Info{}, err
	}
	defer c.Close()
	_ = c.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var m Message
	if err := c.ReadJSON(&m); err != nil {
		return Info{}, err
	}
	if m.Info == nil {
		return Info{}, errors.New("keeper: " + m.Error)
	}
	return *m.Info, nil
}
