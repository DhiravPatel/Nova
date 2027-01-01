package sec

import (
	"bufio"
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/session"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

func here() *system {
	sys := accounts.Here()
	return &system{
		root: "/", sys: sys, run: child, now: time.Now,
		big: func(ctx context.Context, argv ...string) (string, error) {
			return outside.Run(ctx, 40*time.Second, outside.As{}, argv...)
		},
		again:     func(ctx context.Context, u string) error { return act(ctx, "RestartUnit", u) },
		load:      func(ctx context.Context, u string) error { return act(ctx, "StartUnit", u) },
		reload:    func(ctx context.Context, u string) error { return act(ctx, "ReloadUnit", u) },
		active:    active,
		links:     links,
		listeners: ports.Scan,
		peers:     peers,
		signedIn:  signedIn,
		full:      func(ctx context.Context) (map[string][]string, error) { return session.FullControl(ctx, sys) },
	}
}

func act(ctx context.Context, method, unit string) error {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return err
	}
	defer b.Close()
	_ = b.ResetFailed(ctx, unit)
	res, err := b.Act(ctx, method, unit)
	if err == nil && res != "done" {
		err = fmt.Errorf("%s: %s", unit, res)
	}
	return err
}

func active(ctx context.Context, names ...string) ([]string, error) {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	var out []string
	for _, n := range names {
		if u, err := b.Get(ctx, n, false); err == nil && u.Active == "active" {
			out = append(out, n)
		}
	}
	return out, nil
}

// links lists the network cards with their addresses, and which of them lead
// to the internet.
func links() ([]fw.Link, error) {
	l, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	outer := outerCards()
	var out []fw.Link
	for _, i := range l {
		if i.Flags&net.FlagUp == 0 {
			continue
		}
		x := fw.Link{Name: i.Name, Outer: slices.Contains(outer, i.Name), Nets: []netip.Prefix{}}
		a, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, n := range a {
			if p, err := netip.ParsePrefix(n.String()); err == nil {
				x.Nets = append(x.Nets, p)
			}
		}
		out = append(out, x)
	}
	return out, nil
}

// outerCards reads the cards of the default ways of both families.
func outerCards() (out []string) {
	if f, err := os.Open("/proc/net/route"); err == nil {
		s := bufio.NewScanner(f)
		for s.Scan() {
			if w := strings.Fields(s.Text()); len(w) > 7 && w[1] == "00000000" && w[7] == "00000000" {
				out = append(out, w[0])
			}
		}
		f.Close()
	}
	if f, err := os.Open("/proc/net/ipv6_route"); err == nil {
		s := bufio.NewScanner(f)
		for s.Scan() {
			w := strings.Fields(s.Text())
			if len(w) > 9 && strings.Trim(w[0], "0") == "" && w[1] == "00" && w[9] != "lo" {
				out = append(out, w[9])
			}
		}
		f.Close()
	}
	return out
}

// peers reads the other ends of open connections to some ports of the server.
func peers(want []int) ([]netip.Addr, error) {
	out := []netip.Addr{}
	for _, name := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(name)
		if err != nil {
			if name == "/proc/net/tcp" {
				return nil, err
			}
			continue // no newer family
		}
		s := bufio.NewScanner(f)
		for s.Scan() {
			w := strings.Fields(s.Text())
			if len(w) < 4 || w[3] != "01" {
				continue
			}
			_, p, _ := strings.Cut(w[1], ":")
			n, err := strconv.ParseUint(p, 16, 16)
			if err != nil || !slices.Contains(want, int(n)) {
				continue
			}
			a, _, _ := strings.Cut(w[2], ":")
			if x, ok := hexAddr(a); ok && !x.IsLoopback() && !slices.Contains(out, x) {
				out = append(out, x)
			}
		}
		f.Close()
	}
	return out, nil
}

// hexAddr reads an address as /proc writes it: words of 32 bits in the order
// of this machine.
func hexAddr(s string) (netip.Addr, bool) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b)%4 != 0 {
		return netip.Addr{}, false
	}
	for i := 0; i < len(b); i += 4 {
		b[i], b[i+1], b[i+2], b[i+3] = b[i+3], b[i+2], b[i+1], b[i]
	}
	a, ok := netip.AddrFromSlice(b)
	return a.Unmap(), ok
}

// signedIn asks systemd for the origins of open sessions.
func signedIn() ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := dbus.ConnectSystemBus(dbus.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	defer c.Close()
	const login = "org.freedesktop.login1"
	var l []struct {
		ID   string
		UID  uint32
		User string
		Seat string
		Path dbus.ObjectPath
	}
	if err := c.Object(login, "/org/freedesktop/login1").CallWithContext(ctx, login+".Manager.ListSessions", 0).Store(&l); err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, s := range l {
		var v dbus.Variant
		if c.Object(login, s.Path).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, login+".Session", "RemoteHost").Store(&v) != nil {
			continue // it has just ended
		}
		t, _ := v.Value().(string)
		if a, err := netip.ParseAddr(t); err == nil {
			out = append(out, a.Unmap())
		}
	}
	return out, nil
}
