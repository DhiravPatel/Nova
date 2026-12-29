//go:build !linux

package ports

import (
	"bytes"
	"context"
	"net/netip"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

// On other systems NOVA only runs for development. The fields of lsof -F are
// made for programs, and it shows the programs of the present account.
func look() ([]Entry, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-FpcuLnt").Output()
	if err != nil && len(b) == 0 {
		return []Entry{}, nil // nothing listens
	}
	var list []Listener
	var who []Entry
	var cur Entry
	six := false
	for l := range bytes.Lines(b) {
		l = bytes.TrimSpace(l)
		if len(l) < 2 {
			continue
		}
		v := string(l[1:])
		switch l[0] {
		case 'p':
			id, _ := strconv.Atoi(v)
			cur = Entry{ID: id, Start: 1, Certain: true, Unit: procs.Unit{ID: "session", Kind: "session"}}
		case 'c':
			cur.Program = v
		case 'u':
			n, _ := strconv.ParseUint(v, 10, 32)
			cur.UID = uint32(n)
		case 'L':
			cur.Account = v
		case 't':
			six = v == "IPv6"
		case 'n':
			i := strings.LastIndexByte(v, ':')
			port, err := strconv.Atoi(v[i+1:])
			if err != nil {
				continue
			}
			h := strings.Trim(v[:max(i, 0)], "[]")
			a, err := netip.ParseAddr(h)
			if err != nil {
				if a = netip.IPv4Unspecified(); six {
					a = netip.IPv6Unspecified()
				}
			}
			list = append(list, Listener{Address: a, Port: port, UID: cur.UID, Inode: uint64(cur.ID), Only6: six && !a.IsUnspecified()})
			who = append(who, cur)
		}
	}
	n := -1
	return group(list, nil, func(Listener) Entry { n++; return who[n] }), nil
}

func Scan() ([]Entry, error) { return look() }

func Table() ([]Listener, error) {
	l, err := look()
	if err != nil {
		return nil, err
	}
	var out []Listener
	for _, e := range l {
		for _, a := range e.Addresses {
			out = append(out, Listener{Address: netip.MustParseAddr(a), Port: e.Port, UID: e.UID, Inode: uint64(e.ID), Only6: e.Only6})
		}
	}
	return out, nil
}

func Leaving(int) bool { return false }
