package sec

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/ops"
)

// The guard in front of the identity service of a provider (SEC-17).
//
// It only looks at connections that leave for one fixed address, which is not
// a way in for anybody. Therefore it needs no safety timer: whatever it says,
// nobody can be shut out of the server by it. root and the sender of NOVA
// always get through, because agents of the provider run as root.
//
// The address also answers other questions at some providers, for example for
// names. Only the two doors of the identity service are guarded.

const senderAccount = "nova-sender"

func identityTable(mode string, uids []int, containers bool) string {
	l := []string{}
	for _, u := range uids {
		l = append(l, strconv.Itoa(u))
	}
	own, through := "accept", "accept"
	if mode == secapi.IdentityGuard {
		own = "meta skuid @allowed accept\n\t\treject with tcp reset"
		if !containers {
			through = "reject with tcp reset"
		}
	}
	return `table inet nova_cloud {
	set allowed { typeof meta skuid; elements = { ` + strings.Join(l, ", ") + ` } }
	set accounts { typeof meta skuid; size 4096; flags dynamic,timeout; timeout 90d; }
	set inner { type ipv4_addr; size 4096; flags dynamic,timeout; timeout 90d; }
	chain own {
		ct state new update @accounts { meta skuid }
		` + own + `
	}
	chain foreign {
		ct state new update @inner { ip saddr }
		` + through + `
	}
	chain out {
		type filter hook output priority -10; policy accept;
		ip daddr 169.254.169.254 tcp dport { 80, 443 } jump own
		ip6 daddr fd00:ec2::254 tcp dport { 80, 443 } jump own
	}
	chain through {
		type filter hook forward priority -10; policy accept;
		ip daddr 169.254.169.254 tcp dport { 80, 443 } jump foreign
		ip6 daddr fd00:ec2::254 tcp dport { 80, 443 } jump foreign
	}
}
`
}

func (h *helper) identity(c *ops.Call, _ struct{}) (secapi.Identity, error) { return h.identityNow(c) }

func (h *helper) identityNow(ctx context.Context) (out secapi.Identity, err error) {
	out.Seen, out.Inner = []string{}, []netip.Addr{}
	nft := h.nft()
	if out.Usable = nft != ""; !out.Usable {
		return out, nil
	}
	bad := func(s string, err error) error {
		return fault.New(500, "SEC-IDENTITY-UNREAD", "The guard of the cloud identity could not be read.", "Look at the details.").WithDetail(said(s, err))
	}
	s, err := h.run(ctx, "", nft, "-j", "list", "tables")
	if err != nil {
		return out, bad(s, err)
	}
	var l struct {
		Nftables []struct {
			Table *struct {
				Family string `json:"family"`
				Name   string `json:"name"`
			} `json:"table"`
			Set *struct {
				Name string `json:"name"`
				Elem []any  `json:"elem"`
			} `json:"set"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal([]byte(s), &l); err != nil {
		return out, bad("", err)
	}
	for _, x := range l.Nftables {
		out.Present = out.Present || x.Table != nil && x.Table.Family == "inet" && x.Table.Name == secapi.IdentityTable
	}
	if !out.Present {
		return out, nil
	}
	if s, err = h.run(ctx, "", nft, "-j", "list", "table", "inet", secapi.IdentityTable); err != nil {
		return out, bad(s, err)
	}
	l.Nftables = nil
	if err := json.Unmarshal([]byte(s), &l); err != nil {
		return out, bad("", err)
	}
	all, err := h.sys.All()
	if err != nil {
		return out, err
	}
	for _, x := range l.Nftables {
		if x.Set == nil || x.Set.Name == "allowed" {
			continue
		}
		for _, e := range x.Set.Elem {
			if o, ok := e.(map[string]any); ok {
				if y, ok := o["elem"].(map[string]any); ok {
					e = y["val"]
				}
			}
			word := fmt.Sprint(e)
			if f, ok := e.(float64); ok {
				word = strconv.Itoa(int(f))
			}
			if x.Set.Name == "inner" {
				if a, err := netip.ParseAddr(word); err == nil {
					out.Inner = append(out.Inner, a)
				}
				continue
			}
			if i := slices.IndexFunc(all, func(a accounts.Account) bool { return a.Name == word || strconv.Itoa(a.UID) == word }); i >= 0 {
				word = all[i].Name
			}
			if !slices.Contains(out.Seen, word) {
				out.Seen = append(out.Seen, word)
			}
		}
	}
	slices.Sort(out.Seen)
	return out, nil
}

func (h *helper) identitySet(c *ops.Call, in secapi.IdentitySet) (out secapi.Identity, err error) {
	if !slices.Contains([]string{secapi.IdentityOff, secapi.IdentityWatch, secapi.IdentityGuard}, in.Mode) {
		return out, fault.Invalid("mode", "Choose nobody, chosen accounts or all.")
	}
	if len(in.Accounts) > 200 {
		return out, fault.Invalid("accounts", "These are too many accounts.")
	}
	if in.Mode != secapi.IdentityGuard && (len(in.Accounts) > 0 || in.Containers) {
		return out, fault.Invalid("accounts", "Accounts can only be chosen if the others are kept away.")
	}
	all, err := h.sys.All()
	if err != nil {
		return out, err
	}
	uids := []int{0}
	for _, n := range append(slices.Clone(in.Accounts), senderAccount) {
		i := slices.IndexFunc(all, func(a accounts.Account) bool { return a.Name == n })
		if i < 0 {
			if n == senderAccount && !slices.Contains(in.Accounts, n) {
				continue
			}
			return out, fault.Invalid("accounts", "One of the accounts does not exist on the server.")
		}
		if !slices.Contains(uids, all[i].UID) {
			uids = append(uids, all[i].UID)
		}
	}
	nft := h.nft()
	if nft == "" {
		return out, errNoNft()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	text := "table inet nova_cloud { }\ndelete table inet nova_cloud\n"
	if in.Mode != secapi.IdentityOff {
		text += identityTable(in.Mode, uids, in.Containers)
	}
	// nft takes the whole text or nothing of it.
	if s, err := h.run(c, text, nft, "-f", "-"); err != nil {
		return out, fault.New(500, "SEC-IDENTITY-FAILED", "The kernel did not take over the guard of the cloud identity.", "Nothing was changed. Look at the details.").WithDetail(said(s, err))
	}
	c.Log.Info("guard of the cloud identity set", "mode", in.Mode, "accounts", in.Accounts, "containers", in.Containers, "person", c.Claims.Person)
	return h.identityNow(c)
}
