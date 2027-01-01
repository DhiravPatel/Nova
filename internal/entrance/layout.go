package entrance

import "path"

// Rules are what Check cannot know by itself.
type Rules struct {
	// OwnPorts of NOVA on this server; no target may lead there.
	OwnPorts []int
	// Folders below which sites may show files.
	Folders []string
	// Homes below which releases may lie (ReleasePath). Nil: not checked (Core).
	Homes []string
	// Certificates that exist. Nil: not checked (Core).
	Certificates map[string]bool
}

// Layout is where things are. System is the real one; tests choose their own.
type Layout struct {
	Root       string // /etc/nova-entrance
	Proof      string // ProofRoot
	GateSocket string
	DoorSocket string
	HTTP       int // 80
	HTTPS      int // 443
	// Version of the web server ("1.24.0", "2.6.2"), because the language differs.
	Version string
	// Modules that Apache has loaded; nil for the others.
	Modules []string
	// AdminSocket is Caddy's own control socket, written only if NOVA installed it.
	AdminSocket string
	// Global names the files that Caddy reads inside of its global block, only if
	// NOVA installed it: they hold what must not stand in the Caddyfile, because
	// whoever puts a link in a site's folder can read that one.
	Global string
	// Automatic: Caddy gets and renews the certificates of sites that have one by
	// itself, with their names; no file of a certificate is named. The helper sets
	// it when NOVA is removed.
	Automatic bool
	// Alone: no other sites use this web server. nginx before 1.25.1 can switch
	// HTTP/2 on only for all sites of a port together, so beside others NOVA leaves
	// that to them.
	Alone bool
	// NoIPv6: this server has no addresses of the newer family at all (nginx
	// does not start then with a line for them).
	NoIPv6 bool
	// Addresses for which present sites have lines of their own, with the port
	// ("192.0.2.7:443", "[2001:db8::1]:443"; see FoundSite.Listens). nginx and
	// Apache look only at sites with the same line for requests that arrive
	// there, so NOVA's sites need them, too.
	Addresses []string
	// Vault is the folder in Root with the certificates; "" is "certificates". The
	// helper gives it a name that nobody can guess: Caddy follows links in the
	// folders of sites, and would serve its own keys to whoever knows their path.
	Vault string
	// Listen are the ports for which Apache has no Listen line yet. A second
	// one for the same port would stop it from starting.
	Listen []int
}

// System is the real layout. The caller adds what it knows about the server.
func System(version string) Layout {
	return Layout{Root: Root, Proof: ProofRoot, GateSocket: GateSocket, DoorSocket: DoorSocket, HTTP: 80, HTTPS: 443, Version: version}
}

// Current is the folder of the state in force.
func (l Layout) Current() string { return path.Join(l.Root, "current") }

// Glob names the files that the web server includes.
func (l Layout) Glob(kind string) string {
	if kind == Caddy {
		return path.Join(l.Current(), "*.caddy")
	}
	return path.Join(l.Current(), "*.conf")
}

func (l Layout) vault() string {
	if l.Vault == "" {
		return "certificates"
	}
	return l.Vault
}

// Chain and Key of a certificate: Root/<Vault>/<id>/current/{chain,key}.pem.
// "current" is a link to the folder of the newest or chosen certificate.
func (l Layout) Chain(id string) string {
	return path.Join(l.Root, l.vault(), id, "current", "chain.pem")
}
func (l Layout) Key(id string) string {
	return path.Join(l.Root, l.vault(), id, "current", "key.pem")
}
