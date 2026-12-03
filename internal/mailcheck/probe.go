package mailcheck

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"
)

// Probe targets. The set is closed on purpose: the agent route and the panel can only pick one of
// these names, never a free host or port, so the probe cannot be used to scan or to reach anything else.
const (
	TargetGmail   = "gmail"
	TargetOutlook = "outlook"
	TargetControl = "control587"
)

// Probe states.
const (
	ProbeOpen         = "open"
	ProbeBlocked      = "blocked"
	ProbeInconclusive = "inconclusive"
)

type probeDest struct{ host, port string }

var probeDests = map[string]probeDest{
	TargetGmail:   {"gmail-smtp-in.l.google.com", "25"},
	TargetOutlook: {"outlook-com.olc.protection.outlook.com", "25"},
	TargetControl: {"smtp.gmail.com", "587"},
}

// ProbeTargets lists the valid target names, in the order they are tried.
func ProbeTargets() []string { return []string{TargetGmail, TargetOutlook, TargetControl} }

// ValidTarget reports whether name is one of the fixed targets.
func ValidTarget(name string) bool { _, ok := probeDests[name]; return ok }

// ProbeResult is the answer of one outbound probe.
type ProbeResult struct {
	Target string `json:"target"`
	Host   string `json:"host"`
	Port   int    `json:"port"`
	State  string `json:"state"`
	Banner string `json:"banner,omitempty"` // the 220 greeting, trimmed
	Detail string `json:"detail,omitempty"`
	Millis int    `json:"millis"`
}

const probeTimeout = 6 * time.Second

// ProbeTarget opens a TCP connection from this machine to one fixed destination and reads the
// 220 greeting. It sends nothing. An unknown target is an error and nothing is dialed.
func ProbeTarget(ctx context.Context, d Dialer, target string) (ProbeResult, error) {
	dest, ok := probeDests[target]
	if !ok {
		return ProbeResult{}, fmt.Errorf("destino de teste desconhecido: %q", target)
	}
	res := ProbeResult{Target: target, Host: dest.host, State: ProbeInconclusive}
	fmt.Sscanf(dest.port, "%d", &res.Port)
	start := time.Now()
	defer func() { res.Millis = int(time.Since(start) / time.Millisecond) }()

	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp4", net.JoinHostPort(dest.host, dest.port))
	if err != nil {
		var dns *net.DNSError
		switch {
		case errors.As(err, &dns):
			res.Detail = "não foi possível resolver o nome do destino (DNS do servidor com problema?)"
		case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, context.DeadlineExceeded),
			errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
			res.State = ProbeBlocked
			res.Detail = "a conexão não foi aceita"
		default:
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				res.State = ProbeBlocked
				res.Detail = "a conexão ficou sem resposta (tempo esgotado)"
			} else {
				res.Detail = "erro de rede: " + err.Error()
			}
		}
		return res, nil
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(probeTimeout))
	line, err := bufio.NewReader(conn).ReadString('\n')
	line = strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(line, "220"):
		res.State = ProbeOpen
		if len(line) > 200 {
			line = line[:200]
		}
		res.Banner = line
	case err != nil && line == "":
		// TCP connected but nothing greeted us: typical of a filter that accepts and drops.
		res.State = ProbeBlocked
		res.Detail = "a conexão abriu, mas ninguém respondeu com a saudação do servidor de e-mail"
	default:
		res.Detail = "resposta inesperada do destino"
	}
	return res, nil
}
