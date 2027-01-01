package rights

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/user"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// webServers are the accounts under which web servers run, by distribution.
var webServers = []string{"www-data", "nginx", "apache", "http", "httpd", "caddy", "lighttpd", "_www"}

// Accounts lists the accounts of the server.
func Accounts() []accounts.Account {
	l, _ := accounts.Here().All()
	return l
}

func groups() (names []string, ids map[string]uint32) {
	ids = map[string]uint32{}
	b, _ := os.ReadFile("/etc/group")
	for line := range strings.Lines(string(b)) {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) < 3 || strings.HasPrefix(line, "#") {
			continue
		}
		if g, err := strconv.ParseUint(f[2], 10, 32); err == nil {
			if _, twice := ids[f[0]]; !twice {
				names = append(names, f[0])
				ids[f[0]] = uint32(g)
			}
		}
	}
	return names, ids
}

// Mine are the groups of this process: to these an owner may give files.
func Mine() []string {
	out := []string{}
	l, _ := os.Getgroups()
	for _, g := range append([]int{os.Getegid()}, l...) {
		if n := GroupOf(uint32(g)); !slices.Contains(out, n) { //nolint:gosec // from the system
			out = append(out, n)
		}
	}
	return out
}

func Owners() filapi.Owners {
	o := filapi.Owners{Accounts: []string{}, Groups: []string{}, Mine: Mine()}
	for _, a := range Accounts() {
		o.Accounts = append(o.Accounts, a.Name)
	}
	o.Groups, _ = groups()
	slices.Sort(o.Accounts)
	slices.Sort(o.Groups)
	return o
}

// ACL is one line of an extra access list.
type ACL struct {
	kind uint16
	perm uint16
	id   uint32
}

const (
	aclUserObj  = 0x01
	aclUser     = 0x02
	aclGroupObj = 0x04
	aclGroup    = 0x08
	aclMask     = 0x10
	aclOther    = 0x20
)

func lists(raw []byte) []ACL {
	if len(raw) < 4 || binary.LittleEndian.Uint32(raw) != 2 {
		return nil
	}
	var out []ACL
	for b := raw[4:]; len(b) >= 8; b = b[8:] {
		out = append(out, ACL{binary.LittleEndian.Uint16(b), binary.LittleEndian.Uint16(b[2:]), binary.LittleEndian.Uint32(b[4:])})
	}
	return out
}

func letters(p uint16) string {
	s := []byte("---")
	for i, c := range []byte("rwx") {
		if p&(4>>i) != 0 {
			s[i] = c
		}
	}
	return string(s)
}

// Lists returns the extra access lists of an item in words such as
// "user:www-data:r-x", and "default:…" for what will be made in a folder.
func Lists(d *safefs.Dir, n Name) []string {
	out := []string{}
	for i, attr := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		prefix := ""
		if i == 1 {
			prefix = "default:"
		}
		for _, a := range lists(attribute(d, n, attr)) {
			switch a.kind {
			case aclUser:
				out = append(out, prefix+"user:"+AccountOf(a.id)+":"+letters(a.perm))
			case aclGroup:
				out = append(out, prefix+"group:"+GroupOf(a.id)+":"+letters(a.perm))
			}
		}
	}
	return out
}

// who is an account with all its groups.
type who struct {
	name string
	uid  uint32
	gid  uint32
	gids []uint32
}

func lookup(name string) (who, bool) {
	u, err := user.Lookup(name)
	if err != nil {
		return who{}, false
	}
	num := func(s string) uint32 { n, _ := strconv.ParseUint(s, 10, 32); return uint32(n) }
	w := who{name: u.Username, uid: num(u.Uid), gid: num(u.Gid)}
	w.gids = []uint32{w.gid}
	if l, err := u.GroupIds(); err == nil {
		for _, g := range l {
			w.gids = append(w.gids, num(g))
		}
	}
	return w, true
}

// may says what the kernel would allow, without asking as this account.
func (w who) may(st safefs.Info, acl []ACL) (perm uint32, why string) {
	if w.uid == 0 {
		return 7, "root"
	}
	if st.UID == w.uid {
		return st.Mode >> 6 & 7, "owner"
	}
	mask := uint32(7)
	for _, a := range acl {
		if a.kind == aclMask {
			mask = uint32(a.perm)
		}
	}
	found := false
	for _, a := range acl {
		switch {
		case a.kind == aclUser && a.id == w.uid:
			return uint32(a.perm) & mask, "list"
		case a.kind == aclGroup && slices.Contains(w.gids, a.id):
			perm |= uint32(a.perm) & mask
			found, why = true, "list"
		case a.kind == aclGroupObj && slices.Contains(w.gids, st.GID):
			perm |= uint32(a.perm) & mask
			found, why = true, "group"
		}
	}
	if found {
		return perm, why
	}
	if len(acl) == 0 && slices.Contains(w.gids, st.GID) {
		return st.Mode >> 3 & 7, "group"
	}
	return st.Mode & 7, "others"
}

// blocked finds the topmost folder on the way to d that the account may not
// enter.
func (w who) blocked(d *safefs.Dir) (at Name, owner uint32) {
	cur, err := d.Reopen()
	if err != nil {
		return "", 0
	}
	defer func() { cur.Close() }()
	var last safefs.Info
	for range 2000 {
		st, err := cur.Stat()
		if err != nil || st.Same(last) {
			break
		}
		if p, _ := w.may(st, lists(attribute(cur, ".", "system.posix_acl_access"))); p&1 == 0 {
			if n, err := cur.Path(); err == nil {
				at, owner = n, st.UID
			}
		}
		last = st
		up, err := cur.Up()
		if err != nil {
			break
		}
		cur.Close()
		cur = up
	}
	return at, owner
}

func octal(v uint32) string { return fmt.Sprintf("%04o", v) }

// advise finds the smallest change with which an account can read, or read
// and change, the items.
func advise(w who, st safefs.Info, perm uint32, why, purpose string, block Name, blocker, uid uint32, mine []string) filapi.Advice {
	a := filapi.Advice{Purpose: purpose, Account: w.name, Blocked: block, BlockedRaised: block != "" && uid != 0 && blocker != uid}
	need, needDir := uint32(4), uint32(5)
	if purpose == "write" {
		need, needDir = 6, 7
	}
	want := need
	if st.Kind == safefs.Folder {
		want = needDir
	}
	if perm&want == want {
		a.Already = block == ""
		return a
	}
	shift := uint32(3)
	switch why {
	case "owner":
		shift = 6
	case "group", "list": // the list, if any, is limited by the rights of the group
	default:
		g := GroupOf(w.gid)
		a.Group = g
		if old := GroupOf(st.GID); old != AccountOf(st.UID) && old != "root" {
			a.Instead = old
		}
		a.Raised = uid != 0 && !slices.Contains(mine, g)
	}
	a.File = &filapi.Bits{Mode: octal(need << shift), Mask: octal(need << shift)}
	dir := needDir << shift
	if purpose == "write" && shift == 3 {
		dir |= 0o2000 // new files stay usable for both sides
	}
	a.Folder = &filapi.Bits{Mode: octal(dir), Mask: octal(dir)}
	a.Raised = a.Raised || (uid != 0 && st.UID != uid)
	return a
}

// Plan looks at the items without changing them. look is false if only the
// present state is asked for.
func Plan(ctx context.Context, in filapi.RightsPlanIn) (*filapi.RightsPlan, error) {
	out := &filapi.RightsPlan{Keys: []Name{}, Access: []filapi.Access{}, Advice: []filapi.Advice{}, Mine: Mine()}
	uid := uint32(os.Getuid()) //nolint:gosec // from the system
	wish := in.RightsIn
	wish.Everybody = true
	var c *Change
	if wish.Owner != "" || wish.Group != "" || wish.File != nil || wish.Folder != nil {
		var err error
		if c, err = Check(wish); err != nil {
			return nil, err
		}
		out.Everybody = c.Everybody()
	} else if len(in.Paths) == 0 || len(in.Paths) > maxPaths {
		return nil, fault.Invalid("paths", "Choose 1 to 10,000 items.")
	}
	w := &Work{Ctx: ctx, homes: homes()}
	n := int64(0)
	var walk func(d *safefs.Dir, name, at Name, depth int) error
	walk = func(d *safefs.Dir, name, at Name, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		st, err := d.Lstat(name)
		if err != nil || st.Kind == safefs.Link {
			return nil //nolint:nilerr // the change will tell
		}
		if n++; n > maxItems {
			out.Partial = true
			return errStop
		}
		if st.UID != uid {
			out.Foreign++
		}
		if c != nil && len(out.Keys) < maxLeft {
			if _, _, mode := c.want(st); mode != st.Mode {
				if h, err := hold(d, name); err == nil {
					if w.key(d, name, h, mode) != nil {
						out.Keys = append(out.Keys, at)
					}
					h.close()
				}
			}
		}
		if st.Kind != safefs.Folder {
			out.Files++
			return nil
		}
		out.Folders++
		if !in.Inside || depth > 1500 {
			return nil
		}
		sub, err := d.Sub(name, true)
		if err != nil {
			return nil //nolint:nilerr // not readable, or another disk
		}
		defer sub.Close()
		if err := sub.Each(func(e safefs.Entry) error { return walk(sub, e.Name, at.Join(e.Name), depth+1) }); err != nil && (ctx.Err() != nil || errors.Is(err, errStop)) {
			return err
		}
		return nil
	}
	for i, p := range in.Paths {
		if err := p.CheckPath(); err != nil {
			return nil, err
		}
		if p == "/" {
			return nil, safefs.Fault(safefs.ErrProtected, p)
		}
		d, name, err := safefs.Locate(p)
		if err != nil {
			return nil, safefs.Fault(err, p.Base())
		}
		if i == 0 {
			if err := Stored(d); err != nil {
				d.Close()
				return nil, err
			}
			st, err := d.Lstat(name)
			if err != nil {
				d.Close()
				return nil, safefs.Fault(err, name)
			}
			access(out, in.Account, d, name, st, uid)
		}
		err = walk(d, name, p, 0)
		d.Close()
		if errors.Is(err, context.DeadlineExceeded) {
			out.Partial = true
			break
		}
		if err != nil && !errors.Is(err, errStop) {
			return nil, err
		}
	}
	return out, nil
}

func access(out *filapi.RightsPlan, more string, d *safefs.Dir, n Name, st safefs.Info, uid uint32) {
	acl := lists(attribute(d, n, "system.posix_acl_access"))
	ask := slices.Clone(webServers)
	if more != "" && !slices.Contains(ask, more) {
		ask = append([]string{more}, ask...)
	}
	for _, name := range ask {
		w, ok := lookup(name)
		if !ok {
			continue
		}
		p, why := w.may(st, acl)
		block, blocker := w.blocked(d)
		ok = block == ""
		out.Access = append(out.Access, filapi.Access{Account: name, Why: why, Read: ok && p&4 != 0, Change: ok && p&2 != 0, Run: ok && p&1 != 0, Blocked: block, Server: slices.Contains(webServers, name)})
		if w.uid != 0 && len(out.Advice) < 8 {
			out.Advice = append(out.Advice, advise(w, st, p, why, "read", block, blocker, uid, out.Mine), advise(w, st, p, why, "write", block, blocker, uid, out.Mine))
		}
	}
}

// attribute reads an extended attribute of an entry, never through a link.
func attribute(d *safefs.Dir, n Name, name string) []byte {
	p := attributePath(d, n)
	if p == "" {
		return nil
	}
	b := make([]byte, 4096)
	k, err := unix.Lgetxattr(p, name, b)
	if err != nil {
		return nil
	}
	return b[:k]
}
