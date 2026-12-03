// Package mailcheck diagnoses the e-mail setup of a domain served by a mail server on this panel
// (DNS, reverse DNS, SPF/DKIM/DMARC, TLS, MTA-STS, outbound port 25). It is a leaf: standard
// library only, with the resolver, the dialer and the outbound probe injected so tests need no
// network. Every item says in plain Portuguese what it means and what to do.
package mailcheck

import (
	"context"
	"crypto/x509"
	"net"
	"net/http"
	"time"
)

// State is the outcome of one check.
type State string

const (
	OK    State = "ok"
	Warn  State = "warn"
	Error State = "error"
	Skip  State = "skip" // not checked (and the item says why)
)

// Item is one line of the checklist.
type Item struct {
	ID       string `json:"id"`
	State    State  `json:"state"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`             // what we found, in simple words
	Fix      string `json:"fix,omitempty"`      // what to do (empty when ok)
	Optional bool   `json:"optional,omitempty"` // recommended, not required to deliver mail
	Link     string `json:"link,omitempty"`
}

// Report is the result of Check.
type Report struct {
	Domain   string    `json:"domain"`
	Host     string    `json:"host"`
	Items    []Item    `json:"items"`
	Provider *Provider `json:"provider,omitempty"` // VPS provider guessed from the reverse DNS
	Summary  Summary   `json:"summary"`
	At       time.Time `json:"at"`
}

// Summary counts the items by state; Ready is true when no required item is in error.
type Summary struct {
	OK    int  `json:"ok"`
	Warn  int  `json:"warn"`
	Error int  `json:"error"`
	Skip  int  `json:"skip"`
	Ready bool `json:"ready"`
}

// Record is one expected DNS record (the same shape the mail server's zone file produces).
// Name is the full name without the trailing dot; for MX/SRV the Value holds the data after the
// priority ("mail.example.com." or "0 1 993 mail.example.com.").
type Record struct {
	Type     string `json:"type"` // A AAAA MX TXT CNAME SRV
	Name     string `json:"name"`
	Value    string `json:"value"`
	Priority int    `json:"priority,omitempty"` // MX only
}

// Relay describes the smarthost used when the provider blocks outbound port 25.
type Relay struct {
	Host       string // smtp.example.net
	SPFInclude string // include:amazonses.com, without the "include:" prefix
}

// Input is everything Check needs. Resolver, Dialer, Outbound, HTTP and Now are for tests; a
// nil value picks the real thing.
type Input struct {
	Domain string // domain of the addresses (example.com)
	Host   string // server name (mail.example.com)
	IPv4   string // public IPv4 of the server
	IPv6   string // public IPv6, optional
	// Expected holds the records the panel told the user to create (DKIM, DMARC, MTA-STS...).
	Expected []Record
	Relay    *Relay
	// OpenRelay turns on the open-relay probe against the server's own port 25 (it never sends DATA).
	OpenRelay bool

	Resolver Resolver
	Dialer   Dialer
	// Outbound probes the outbound port 25 from the server that runs the app. Nil: direct dial
	// from this machine (right for the main server; remote servers pass the agent route).
	Outbound func(ctx context.Context, target string) (ProbeResult, error)
	HTTP     *http.Client
	Roots    *x509.CertPool // trusted roots for the TLS checks; nil = system pool
	Now      func() time.Time
}

// Resolver is the part of *net.Resolver used here (net.DefaultResolver satisfies it). LookupTXT
// returns one string per record, with the 255-byte pieces of a record already joined.
type Resolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupHost(ctx context.Context, host string) ([]string, error)
	LookupAddr(ctx context.Context, addr string) ([]string, error)
	LookupCNAME(ctx context.Context, host string) (string, error)
	LookupSRV(ctx context.Context, service, proto, name string) (string, []*net.SRV, error)
}

// Dialer is net.Dialer's DialContext.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

func (in *Input) defaults() {
	if in.Resolver == nil {
		in.Resolver = net.DefaultResolver
	}
	if in.Dialer == nil {
		in.Dialer = &net.Dialer{Timeout: 8 * time.Second}
	}
	if in.Now == nil {
		in.Now = time.Now
	}
	if in.HTTP == nil {
		in.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	if in.Outbound == nil {
		d := in.Dialer
		in.Outbound = func(ctx context.Context, target string) (ProbeResult, error) {
			return ProbeTarget(ctx, d, target)
		}
	}
}
