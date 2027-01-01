package companion

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

const mostAnswer = 64 << 20

type client struct {
	http    *http.Client
	address string
	token   string
	agent   string
}

func newMark() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

func newClient(address, ca, token, version string) (*client, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if ca != "" {
		b, err := os.ReadFile(ca)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(b) {
			return nil, fmt.Errorf("%s holds no certificate", ca)
		}
		t.TLSClientConfig.RootCAs = pool
	}
	return &client{address: address, token: token, agent: "nova-companion/" + version,
		// A token is never carried to another address.
		http: &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *client) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	q, err := http.NewRequestWithContext(ctx, method, c.address+path, body)
	if err != nil {
		return nil, err
	}
	q.Header.Set("User-Agent", c.agent)
	if c.token != "" {
		q.Header.Set("Authorization", "Bearer "+c.token)
	} else {
		// Before the sign-in the same door as for a browser.
		q.Header.Set("Origin", c.address)
		q.Header.Set("X-Nova", "1")
	}
	return q, nil
}

// do sends a request and turns everything that is no answer into a fault.
func (c *client) do(q *http.Request) (*http.Response, error) {
	p, err := c.http.Do(q)
	if err != nil {
		if q.Context().Err() != nil {
			return nil, q.Context().Err()
		}
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err // without the address, which can hold an input
		}
		f := fault.New(0, "NO-ANSWER", "The server does not answer.", "Check the address and your connection. Behind an SSH tunnel, open the tunnel first.")
		var unknown x509.UnknownAuthorityError
		if errors.As(err, &unknown) {
			f = fault.New(0, "NO-ANSWER", "The certificate of the server is not known here.", "If the server has its own certificate authority, sign in again with --ca and its file.")
		}
		return nil, f.WithDetail(err.Error())
	}
	if p.StatusCode < 300 {
		return p, nil
	}
	defer p.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(p.Body, 1<<20))
	var e struct {
		Error *fault.Fault `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error != nil && e.Error.Code != "" {
		e.Error.Status = p.StatusCode
		return nil, e.Error
	}
	return nil, fault.New(502, "NO-NOVA", fmt.Sprintf("Something answers at this address, but it is not NOVA (HTTP %d).", p.StatusCode), "Check the address: "+c.address)
}

// wish sends one wish. With a mark it can be repeated safely, so a broken
// connection is tried again (API-05).
func (c *client) wish(ctx context.Context, action string, input any, confirm *string, mark string, out any) error {
	raw, err := c.raw(ctx, action, input, confirm, mark)
	if err != nil || out == nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (c *client) raw(ctx context.Context, action string, input any, confirm *string, mark string) (json.RawMessage, error) {
	body := map[string]any{}
	if input != nil {
		body["input"] = input
	}
	if confirm != nil {
		body["confirm"] = map[string]string{"object": *confirm}
	}
	if mark != "" {
		body["idem"] = mark
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	for try := 1; ; try++ {
		out, err := c.once(ctx, action, b)
		f := (*fault.Fault)(nil)
		if err == nil || !errors.As(err, &f) || try == 4 {
			return out, err
		}
		var wait time.Duration
		switch {
		case f.Code == "NO-ANSWER" && strings.Contains(f.Detail, "refused"):
			return nil, err // nobody is there
		case f.Code == "NO-ANSWER":
			wait = time.Duration(try) * 300 * time.Millisecond
		case f.Status == 429 || f.Code == "API-BUSY":
			n, _ := f.Data["wait"].(float64)
			if n > 10 {
				return nil, err
			}
			wait = time.Duration(max(n, 1)) * time.Second
		default:
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}

func (c *client) once(ctx context.Context, action string, body []byte) (json.RawMessage, error) {
	q, err := c.request(ctx, http.MethodPost, "/api/v1/wish/"+url.PathEscape(action), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	q.Header.Set("Content-Type", "application/json")
	p, err := c.do(q)
	if err != nil {
		return nil, err
	}
	defer p.Body.Close()
	b, err := io.ReadAll(io.LimitReader(p.Body, mostAnswer+1))
	if err != nil {
		return nil, fault.New(0, "NO-ANSWER", "The connection broke before the answer was complete.", "Try again.").WithDetail(err.Error())
	}
	if len(b) > mostAnswer {
		return nil, errors.New("the answer is larger than 64 MB")
	}
	var a struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, fault.New(502, "NO-NOVA", "Something answers at this address, but it is not NOVA.", "Check the address: "+c.address)
	}
	return a.Data, nil
}

func inputQuery(input any) (string, error) {
	b, err := json.Marshal(input)
	return "?input=" + url.QueryEscape(string(b)), err
}

// down copies a file of the server.
func (c *client) down(ctx context.Context, action string, input any, to io.Writer) error {
	in, err := inputQuery(input)
	if err != nil {
		return err
	}
	q, err := c.request(ctx, http.MethodGet, "/api/v1/down/"+url.PathEscape(action)+in, nil)
	if err != nil {
		return err
	}
	p, err := c.do(q)
	if err != nil {
		return err
	}
	defer p.Body.Close()
	if _, err := io.Copy(to, p.Body); err != nil {
		return fault.New(0, "NO-ANSWER", "The file is not complete.", "Try again.").WithDetail(err.Error())
	}
	return nil
}

// up sends a file. The answer has one message in each line.
func (c *client) up(ctx context.Context, action string, input any, from io.Reader, mark string) (json.RawMessage, error) {
	in, err := inputQuery(input)
	if err != nil {
		return nil, err
	}
	q, err := c.request(ctx, http.MethodPost, "/api/v1/up/"+url.PathEscape(action)+in, from)
	if err != nil {
		return nil, err
	}
	q.Header.Set("Content-Type", "application/octet-stream")
	q.Header.Set("X-Nova-Idem", mark)
	p, err := c.do(q)
	if err != nil {
		return nil, err
	}
	defer p.Body.Close()
	last := json.RawMessage("null")
	d := json.NewDecoder(io.LimitReader(p.Body, mostAnswer))
	for {
		var m struct {
			Data  json.RawMessage `json:"data"`
			Error *fault.Fault    `json:"error"`
		}
		err := d.Decode(&m)
		if errors.Is(err, io.EOF) {
			return last, nil
		}
		if err != nil {
			return nil, err
		}
		if m.Error != nil {
			return nil, m.Error
		}
		last = m.Data
	}
}
