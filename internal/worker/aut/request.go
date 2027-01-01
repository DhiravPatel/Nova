package aut

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var place = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// Send is the program of a scheduled request. It runs like every other work,
// as the account of the owner and under a keeper. Secrets stand in headers
// and text as ${NAME} and are filled in here, so they are in no file.
func Send(ctx context.Context, text string, get func(string) (string, bool), out io.Writer) error {
	var r Request
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		return err
	}
	if err := r.Check(); err != nil {
		return err
	}
	var missing []string
	fill := func(s string) string {
		return place.ReplaceAllStringFunc(s, func(x string) string {
			n := x[2 : len(x)-1]
			v, ok := get(n)
			if !ok {
				missing = append(missing, n)
			}
			return v
		})
	}
	body := fill(r.Body)
	// An address is shown in messages, so no secret is put into it.
	q, err := http.NewRequestWithContext(ctx, r.Method, r.URL, strings.NewReader(body))
	if err != nil {
		return err
	}
	q.Header.Set("User-Agent", "NOVA")
	for n, v := range r.Headers {
		if v = fill(v); strings.EqualFold(n, "Host") {
			q.Host = v
		} else {
			q.Header.Set(n, v)
		}
	}
	if len(missing) > 0 {
		return errors.New("these variables are missing: " + strings.Join(missing, ", "))
	}
	first := q.URL
	c := &http.Client{CheckRedirect: func(n *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("the address leads from one to the next without an end")
		}
		// The library keeps own headers for another server, and they may
		// carry a secret.
		if !same(first, n.URL) && (len(r.Headers) > 0 || body != "") {
			return errors.New("the address leads to another server (" + n.URL.Host + "), and the headers are not sent there")
		}
		return nil
	}}
	began := time.Now()
	a, err := c.Do(q)
	if err != nil {
		return err
	}
	defer a.Body.Close()
	const most = 64 << 10
	b, err := io.ReadAll(io.LimitReader(a.Body, most+1))
	fmt.Fprintf(out, "%s %s\n%s after %d ms\n", r.Method, r.URL, a.Status, time.Since(began).Milliseconds())
	if len(b) > most {
		b = b[:most]
		defer fmt.Fprintln(out, "(only the first 64 KB are shown)")
	}
	if s := strings.ToValidUTF8(string(b), ""); len(s) > 0 && utf8.Valid(b[:min(len(b), 64)]) {
		fmt.Fprintln(out, s)
	}
	if err != nil {
		return err
	}
	if a.StatusCode >= 400 {
		return errors.New("the server answered with an error: " + a.Status)
	}
	return nil
}

func same(a, b *url.URL) bool {
	return a.Host == b.Host && (a.Scheme == b.Scheme || b.Scheme == "https")
}

// RunRequest is `nova scheduled-request`.
func RunRequest(ctx context.Context) error {
	return Send(ctx, os.Getenv("NOVA_REQUEST"), os.LookupEnv, os.Stdout)
}
