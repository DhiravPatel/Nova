// Package names is the part that speaks with name servers and certificate
// authorities, because Core has no contact with the network. It keeps nothing:
// Core sends the key of the account at the authority with each call. Private
// keys of certificates never pass through here (docs/decisions/domains.md).
package names

import (
	"path/filepath"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/paths"
)

func Socket(d paths.Dirs) string { return filepath.Join(d.Run, "names.sock") }

// ProofRoot is entrance.ProofRoot, and in development a folder of its own.
func ProofRoot(d paths.Dirs) string {
	if d.Dev {
		return filepath.Join(d.State, "entrance")
	}
	return entrance.ProofRoot
}

const (
	OpSelf    = "names.self"    // {} -> Self
	OpLook    = "names.look"    // LookIn -> Look
	OpAccount = "names.account" // AccountIn -> AccountOut
	OpOrder   = "names.order"   // stream: OrderIn -> OrderStep…
	OpAdvice  = "names.advice"  // AdviceIn -> Advice
	OpProbe   = "names.probe"   // ProbeIn -> ProbeOut
	OpCards   = "names.cards"   // {} -> Cards
)

// Cards are the network cards of this server. Core cannot see them itself,
// because it has no contact with the network.
type Cards struct {
	Cards []Card `json:"cards"`
}

type Card struct {
	Name string `json:"name"`
	Up   bool   `json:"up"`
	// Addresses without those that only count on the cable (fe80::).
	Addresses []string `json:"addresses"`
	// Kind: tailscale, wireguard, tunnel, containers or network.
	Kind string `json:"kind"`
	// Internet: the way of this server to the internet leads through it.
	Internet bool `json:"internet"`
	// Devices are neighbours that the server has seen there lately. Meshes and
	// tunnels name none.
	Devices []string `json:"devices"`
}

// Self are the public addresses of this server, as others see them.
type Self struct {
	V4 []string `json:"v4"`
	V6 []string `json:"v6"`
	// Behind: the address does not belong to a network card here (a cloud or a router translates it).
	Behind bool `json:"behind"`
}

type LookIn struct {
	Name string `json:"name"` // ASCII form
}

type Look struct {
	// Zone is the domain that holds the record. If nobody has registered the
	// domain, it is what stands above ("com"), and Real says Missing.
	Zone     string   `json:"zone"`
	Servers  []string `json:"servers"`  // responsible name servers
	Provider string   `json:"provider"` // known from their names; "" if not
	// Real are the answers of the responsible servers, World those of open ones.
	Real  []Answer `json:"real"`
	World []Answer `json:"world"`
	// Allowed are the authorities in the CAA record that counts; it
	// is empty if every authority is allowed.
	Allowed []CAA `json:"allowed"`
	// Shield names a protective service in front of the server (its address ranges).
	Shield string `json:"shield"`
}

type Answer struct {
	Server string   `json:"server"` // address or name of the one that was asked
	Where  string   `json:"where"`  // "Cloudflare", "Google"…, or "" for a responsible one
	V4     []string `json:"v4"`
	V6     []string `json:"v6"`
	Alias  string   `json:"alias,omitempty"`
	TTL    int      `json:"ttl"` // seconds until it is forgotten
	// Missing: the name does not exist. Some providers never say so and answer
	// that it has no address, so empty lists without Failed mean the same.
	Missing bool   `json:"missing"`
	Failed  string `json:"failed,omitempty"`
}

// Values of Answer.Failed.
const (
	FailedSilent  = "silent"  // no answer in time
	FailedServer  = "server"  // the server says that it cannot answer (SERVFAIL)
	FailedDNSSEC  = "dnssec"  // the signatures of the domain are wrong, so careful servers refuse it
	FailedRefused = "refused" // the server does not answer for this domain
	FailedOther   = "other"
)

type CAA struct {
	Name  string `json:"name"` // where the record is
	Tag   string `json:"tag"`
	Value string `json:"value"`
}

// Authority is where certificates come from.
type Authority struct {
	Directory string `json:"directory"` // https
	// Root is for an authority of one's own that the server does not know.
	Root string `json:"root,omitempty"`
}

type AccountIn struct {
	Authority
	Contact string `json:"contact"` // mail address or empty
	KeyID   string `json:"keyId,omitempty"`
	KeyMAC  string `json:"keyMac,omitempty"`
	Key     string `json:"key,omitempty"` // PEM of an existing one, to change the contact
}
type AccountOut struct {
	Key     string `json:"key"` // PEM; Core keeps it as a secret
	Account string `json:"account"`
	Terms   string `json:"terms"`
}

type OrderIn struct {
	Authority
	Key     string   `json:"key"`
	Names   []string `json:"names"`
	Request []byte   `json:"request"`
	// Replaces is the certificate (PEM) that this one follows.
	Replaces string `json:"replaces,omitempty"`
	// Rehearse stops after the proof and never asks for a certificate.
	Rehearse bool `json:"rehearse,omitempty"`
	// Expect are the public addresses of this server; it is looked first whether the names lead here.
	Expect []string `json:"expect"`
}

// OrderStep: "ready" (order made), "proof" (Name is being proven), "proven",
// "issuing", and at the end "done" with Chain, or Rehearsed.
type OrderStep struct {
	Step      string `json:"step"`
	Name      string `json:"name,omitempty"`
	Chain     string `json:"chain,omitempty"`
	Rehearsed bool   `json:"rehearsed,omitempty"`
}

// Faults of OpOrder and OpAccount. The data of NAMES-LIMIT has "again" (RFC
// 3339), that of NAMES-PROOF has "name", "cause" (closed, elsewhere, redirect,
// wrong, dns, unknown), "said" and, if the name leads elsewhere, "leads" (addresses).
// NAMES-FORBIDS has "name" and, if they are known, "records" ([]CAA) and "allowed" (the
// names under which this authority may be permitted). NAMES-REFUSED has "type"
// (the word of the authority, such as externalAccountRequired or
// accountDoesNotExist) and "said"; NAMES-AWAY has "said", and "again" if the
// authority named a time. "said" comes from outside: show it as text.
const (
	FaultProof   = "NAMES-PROOF"
	FaultLimit   = "NAMES-LIMIT"
	FaultForbids = "NAMES-FORBIDS"
	FaultRefused = "NAMES-REFUSED"
	FaultAway    = "NAMES-AWAY" // the authority does not answer
)

type AdviceIn struct {
	Authority
	Leaf string `json:"leaf"` // PEM
}

// Advice of the authority when to renew (RFC 9773). Known is false if it gives none.
type Advice struct {
	Known bool   `json:"known"`
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`
	Why   string `json:"why,omitempty"`
	Again string `json:"again"` // not to be asked before
}

// ProbeIn opens addresses of this server only: every Address must be of this
// machine, a container network or in Self.
type ProbeIn struct {
	Probes []Probe `json:"probes"`
}
type Probe struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	TLS     bool   `json:"tls"`
	Name    string `json:"name"` // Host and SNI
	Path    string `json:"path"` // "" only connects
}
type ProbeOut struct {
	Results []Probed `json:"results"` // in the order of the probes
}
type Probed struct {
	Open     bool   `json:"open"`
	Status   int    `json:"status"`
	Location string `json:"location,omitempty"`
	Body     string `json:"body,omitempty"` // the first 200 bytes
	SignIn   bool   `json:"signIn"`         // the answer asks for a sign-in (401 or a password field)
	// Certificate that was shown.
	Trusted bool     `json:"trusted"`
	Issuer  string   `json:"issuer,omitempty"`
	End     string   `json:"end,omitempty"`
	Names   []string `json:"names,omitempty"`
	TookMs  int64    `json:"tookMs"`
	Failed  string   `json:"failed,omitempty"`
}

// Values of Probed.Failed. Those that begin with "certificate" say why Trusted
// is false; status and body are there all the same.
const (
	ProbeForbidden = "forbidden" // the address is not of this server
	ProbeClosed    = "closed"    // nothing listens
	ProbeSilent    = "silent"    // no answer in time
	ProbeTLS       = "tls"       // no encrypted connection
	ProbeProtocol  = "protocol"  // something answers, but not HTTP
	ProbeExpired   = "certificate-expired"
	ProbeEarly     = "certificate-early" // not valid yet
	ProbeName      = "certificate-name"  // for another name
	ProbeIssuer    = "certificate-issuer"
)

// MaxProbes of one call.
const MaxProbes = 50
