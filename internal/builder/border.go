package builder

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Denied are the networks that no build may reach. The units in
// packaging/systemd name the same ones (a test compares them), so that the
// border is there even if nothing of this file has run.
var Denied = []string{
	"127.0.0.0/8", "::1/128", "169.254.0.0/16", "fe80::/64", "224.0.0.0/4", "ff00::/8", // localhost, link-local, multicast
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "172.16.0.0/12", "192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "240.0.0.0/4",
	"168.63.129.16/32", // the inner service of one provider
	"::/96", "64:ff9b:1::/48", "2001::/32", "2002::/16", "fc00::/7", "fe80::/10", "fec0::/10",
}

// descriptions are addresses where clouds hand out secrets of the server. They
// stay closed even if a name server lies there.
var descriptions = []string{"169.254.169.254", "169.254.170.2", "168.63.129.16", "100.100.100.200", "fd00:ec2::254", "fd20:ce::254"}

const stubList = "/run/systemd/resolve/resolv.conf" // the servers behind the stub

// Tests use other names.
var (
	borderDir = "/run/nova-builder"
	slice     = "novabuild.slice"
)

func denied(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return slices.ContainsFunc(Denied, func(p string) bool { return netip.MustParsePrefix(p).Contains(a) })
}

func stub(a netip.Addr) bool {
	return a == netip.MustParseAddr("127.0.0.53") || a == netip.MustParseAddr("127.0.0.54")
}

// nameServers decides whom a build asks for names, and which of these
// addresses need an exception. Servers in the network are better than the stub
// on this machine: behind the address of the stub also answer all programs of
// this server that listen on every address, and systemd knows no ports.
func nameServers(configured, behind, own []netip.Addr) (use, allow []netip.Addr) {
	good := func(a netip.Addr) bool {
		return a.IsValid() && !a.IsLoopback() && !a.IsUnspecified() && a.Zone() == "" && !slices.Contains(own, a) && !slices.Contains(descriptions, a.String())
	}
	hasStub := slices.ContainsFunc(configured, stub)
	list := slices.Clone(configured)
	if hasStub {
		list = append(list, behind...)
	}
	for _, a := range list {
		if good(a) && !slices.Contains(use, a) && len(use) < 3 {
			use = append(use, a)
		}
	}
	if len(use) == 0 && hasStub {
		i := slices.IndexFunc(configured, stub)
		use = configured[i : i+1]
	}
	for _, a := range use {
		if denied(a) {
			allow = append(allow, a)
		}
	}
	return use, allow
}

func readResolv(file string) (servers []netip.Addr, rest []string) {
	b, _ := os.ReadFile(file)
	for l := range strings.Lines(string(b)) {
		f := strings.Fields(l)
		switch {
		case len(f) < 2:
		case f[0] == "nameserver":
			if a, err := netip.ParseAddr(f[1]); err == nil {
				servers = append(servers, a.Unmap())
			}
		case f[0] == "search" || f[0] == "domain":
			rest = append(rest, strings.Join(f, " "))
		}
	}
	return servers, rest
}

// own are the addresses of this machine.
func own() (out []netip.Addr, err error) {
	l, err := net.InterfaceAddrs()
	for _, x := range l {
		if p, err := netip.ParsePrefix(x.String()); err == nil {
			out = append(out, p.Addr().Unmap().WithZone(""))
		}
	}
	return out, err
}

// PrepareBorder runs with root rights before each build
// (nova-builder-border.service), because the addresses of a server and its
// name servers change. It takes nothing from anybody. The public addresses of
// this machine become closed as well, which no fixed list can do.
func PrepareBorder(ctx context.Context) error {
	if os.Getuid() != 0 {
		return errors.New("this needs root rights")
	}
	me, err := own()
	if err != nil {
		return err
	}
	configured, rest := readResolv("/etc/resolv.conf")
	behind, _ := readResolv(stubList)
	use, allow := nameServers(configured, behind, me)
	text := "# Written by NOVA for builds. See docs/decisions/releases.md.\n"
	for _, a := range use {
		text += "nameserver " + a.String() + "\n"
	}
	text += strings.Join(append(rest, ""), "\n")
	if err := os.MkdirAll(borderDir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(borderDir, ".new")
	if err := errors.Join(os.WriteFile(tmp, []byte(text), 0o644), os.Chmod(tmp, 0o644), os.Rename(tmp, filepath.Join(borderDir, "resolv.conf"))); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/systemctl", borderArgs(me, allow)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("the border was not set: %w: %s", err, out)
	}
	return nil
}

func borderArgs(me, allow []netip.Addr) []string {
	list := func(l []netip.Addr) (out []string) {
		for _, a := range l {
			if !a.IsLoopback() {
				out = append(out, a.String())
			}
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	// The stub is a loopback address and still needs its exception.
	except := list(allow)
	for _, a := range allow {
		if stub(a) {
			except = append(except, a.String())
		}
	}
	args := []string{"set-property", "--runtime", slice, "IPAddressAllow=", "IPAddressDeny="}
	if len(except) > 0 {
		args = append(args, "IPAddressAllow="+strings.Join(except, " "))
	}
	if deny := list(me); len(deny) > 0 {
		args = append(args, "IPAddressDeny="+strings.Join(deny, " "))
	}
	return args
}

// prove shows that the border holds, before anything foreign is there. systemd
// only writes a warning when a kernel cannot do what a unit asks for.
func (p *part) prove(ctx context.Context, b *box) error {
	if err := canWrite("/etc", "/usr", "/home", "/var/lib"); err != nil {
		return err
	}
	if p.Narrow {
		// Here the address is open for the way to the packages, and each step
		// is limited to one port. So a step has to prove it.
		return b.probe(ctx, p.Port)
	}
	me, err := own()
	if err != nil {
		return err
	}
	servers, _ := readResolv("/etc/resolv.conf")
	for _, a := range []string{"127.0.0.1", "::1", "10.0.0.1", "172.16.0.1", "192.168.0.1", "100.64.0.1", "169.254.169.254", "fd00:ec2::254"} {
		me = append(me, netip.MustParseAddr(a))
	}
	for _, a := range me {
		if slices.Contains(servers, a) {
			continue
		}
		if err := reach(a); err != nil {
			return err
		}
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(p.Port)), 300*time.Millisecond)
	if err == nil {
		c.Close()
		return errors.New("NOVA's own port can be reached")
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return errors.New("the address 127.0.0.1 can be reached")
	}
	return nil
}

// reach returns an error if a packet can be sent to an address. The kernel
// refuses it at once when the border holds. The port is the one for throwing
// away.
func reach(a netip.Addr) error {
	c, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(a, 9)))
	if err != nil {
		return nil //nolint:nilerr // there is no way to this address at all
	}
	defer c.Close()
	if _, err = c.Write([]byte{0}); errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) {
		return nil
	}
	return fmt.Errorf("the address %s can be reached", a)
}

func canWrite(dirs ...string) error {
	for _, d := range dirs {
		f, err := os.CreateTemp(d, ".nova-*")
		if err == nil {
			f.Close()
			os.Remove(f.Name())
			return fmt.Errorf("%s can be written", d)
		}
	}
	if _, err := os.ReadDir("/var/lib/nova"); !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, fs.ErrPermission) {
		return errors.New("NOVA's records can be seen")
	}
	if l, err := os.ReadDir("/home"); err == nil && len(l) > 0 {
		return errors.New("the homes can be seen")
	}
	return nil
}
