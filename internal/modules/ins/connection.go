package ins

import (
	"net"
	"os"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/diag"
	"github.com/nova-desktop/nova/internal/fault"
)

// Connection is what the page needs to write the tunnel command.
type Connection struct {
	Mode      string    `json:"mode"`
	Address   string    `json:"address"`   // as last seen by an SSH session, may be empty
	Addresses []string  `json:"addresses"` // of the network cards; behind a provider's network they are only inner ones
	HostName  string    `json:"hostName"`
	SSHPort   int       `json:"sshPort"`
	Port      int       `json:"port"`     // of NOVA inside the server
	Previews  int       `json:"previews"` // port of the previews, the same on both ends of the tunnel
	Account   string    `json:"account"`
	HostKeys  []HostKey `json:"hostKeys"`
}

type DoctorIn struct {
	Address string `json:"address,omitempty"`
}

type DoctorOut struct {
	Links  []diag.Link `json:"links"`
	First  string      `json:"first"`  // the broken link to repair first, or ""
	Broken int         `json:"broken"` // how many
}

func (m *Module) registerConnection() {
	act := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: core.SignedIn, Risk: core.View}
	}
	core.Handle(m.k, act("ins.connection.get", "INS-07"), func(c *core.Ctx, _ struct{}) (out Connection, err error) {
		out = Connection{Mode: m.iam.Server(c.Meta).Mode, SSHPort: 22, Port: diag.Port(), Previews: diag.PreviewPort(), Account: c.Person.Account, HostKeys: hostKeys(), Addresses: addresses()}
		out.HostName, _ = os.Hostname()
		out.Address, out.SSHPort = m.address(c)
		return out, nil
	})
	core.Handle(m.k, act("ins.doctor.run", "INS-12"), func(c *core.Ctx, in DoctorIn) (out DoctorOut, err error) {
		if utf8.RuneCountInString(in.Address) > 300 {
			return out, fault.Invalid("address", "Enter the address that you tried in the browser.")
		}
		_, port := m.address(c)
		out.Links = diag.Run(c, m.k.Dirs, port, in.Address)
		first, n := diag.First(out.Links)
		if out.Broken = n; first != nil {
			out.First = first.ID
		}
		return out, nil
	})
}

func (m *Module) address(c *core.Ctx) (string, int) {
	a, p := "", 22
	_ = m.k.DB().QueryRowContext(c, `SELECT address, ssh_port FROM ins_connection`).Scan(&a, &p)
	return a, p
}

func addresses() []string {
	out := []string{}
	list, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range list {
		if n, ok := a.(*net.IPNet); ok && n.IP.IsGlobalUnicast() && len(out) < 10 {
			out = append(out, n.IP.String())
		}
	}
	return out
}
