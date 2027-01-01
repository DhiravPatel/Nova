package edt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// PictureIn is a picture on the internet that a document wants to show. It is
// fetched only after the person has allowed it, and by this server: the page
// itself may not talk to others, and the computer of the person stays unknown.
type PictureIn struct {
	URL string `json:"url"`
}

type PictureOut struct {
	Type string `json:"type"`
	Data []byte `json:"data"`
}

const pictureMax = 5 << 20

// inside addresses are never asked: a document could otherwise reach services
// that trust this server. Tests allow their own.
var insideAllowed = false

func outside(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() && !a.IsLoopback() && !a.IsLinkLocalUnicast() &&
		!netip.MustParsePrefix("100.64.0.0/10").Contains(a) && !netip.MustParsePrefix("192.0.0.0/24").Contains(a) &&
		!netip.MustParsePrefix("198.18.0.0/15").Contains(a) && !netip.MustParsePrefix("64:ff9b::/96").Contains(a) && !netip.MustParsePrefix("2002::/16").Contains(a) &&
		!netip.MustParsePrefix("240.0.0.0/4").Contains(a) && !netip.MustParsePrefix("2001:db8::/32").Contains(a)
}

var errInside = errors.New("an address inside of the network")

func picture(ctx context.Context, in PictureIn) (PictureOut, error) {
	none := PictureOut{}
	check := func(u *url.URL) error {
		if u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || len(u.String()) > 4000 {
			return errInside
		}
		if p := u.Port(); p != "" && p != "80" && p != "443" && !insideAllowed {
			return errInside
		}
		return nil
	}
	u, err := url.Parse(in.URL)
	if err != nil || check(u) != nil {
		return none, fault.Invalid("url", "Only pictures with a public web address can be loaded.")
	}
	d := net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		// Checked after the name was looked up, so that a name cannot lead inside.
		a, err := netip.ParseAddrPort(address)
		if err != nil || !outside(a.Addr()) && !insideAllowed {
			return errInside
		}
		return nil
	}}
	c := http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true, ResponseHeaderTimeout: 10 * time.Second},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 4 {
				return errors.New("too many redirections")
			}
			return check(r.URL)
		}}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return none, fault.Invalid("url", "This address is not valid.")
	}
	r.Header.Set("User-Agent", "Mozilla/5.0 (compatible)")
	r.Header.Set("Accept", "image/*")
	bad := fault.New(502, "EDT-NO-PICTURE", "This picture could not be loaded.", "The rest of the document is complete.")
	a, err := c.Do(r)
	if err != nil {
		return none, bad.WithDetail(err.Error())
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		return none, bad.WithDetail(a.Status)
	}
	b, err := io.ReadAll(io.LimitReader(a.Body, pictureMax+1))
	if err != nil || len(b) > pictureMax {
		return none, bad.WithDetail("The picture is too large or did not arrive completely.")
	}
	t := pictureType(b)
	if t == "" {
		return none, bad.WithDetail("The address does not lead to a picture.")
	}
	return PictureOut{t, b}, nil
}

// pictureType looks at the content and not at what the other side claims.
func pictureType(b []byte) string {
	switch t := http.DetectContentType(b); t {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return t
	}
	if len(b) > 12 && string(b[4:12]) == "ftypavif" {
		return "image/avif"
	}
	// SVG is shown as a picture, where its scripts never run.
	if h := bytes.TrimSpace(b[:min(len(b), 1000)]); bytes.HasPrefix(h, []byte("<")) && strings.Contains(strings.ToLower(string(h)), "<svg") {
		return "image/svg+xml"
	}
	return ""
}
