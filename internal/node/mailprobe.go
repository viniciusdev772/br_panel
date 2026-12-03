package node

import (
	"context"
	"errors"
	"net"

	"github.com/viniciusdev772/br_panel/internal/mailcheck"
)

// PathMailProbe measures, from the server itself, whether outbound port 25 is open. The request
// only names one of a closed set of destinations (mailcheck.ProbeTargets): the agent never takes a
// host or a port from the panel.
const PathMailProbe = "/v1/mail/probe"

// MailProbeReq is the body of PathMailProbe.
type MailProbeReq struct {
	Target string `json:"target"` // gmail | outlook | control587
}

// Validate refuses anything that is not one of the fixed targets.
func (r MailProbeReq) Validate() error {
	if !mailcheck.ValidTarget(r.Target) {
		return errors.New("destino de teste desconhecido")
	}
	return nil
}

// MailProber is implemented by the nodes that can probe outbound mail ports (Local and Remote).
type MailProber interface {
	MailProbe(ctx context.Context, target string) (mailcheck.ProbeResult, error)
}

// MailProbe implements MailProber with a direct dial from this machine.
func (Local) MailProbe(ctx context.Context, target string) (mailcheck.ProbeResult, error) {
	return mailcheck.ProbeTarget(ctx, &net.Dialer{}, target)
}

// MailProbe implements MailProber through the agent.
func (r *Remote) MailProbe(ctx context.Context, target string) (mailcheck.ProbeResult, error) {
	var rep mailcheck.ProbeResult
	err := r.call(ctx, PathMailProbe, MailProbeReq{Target: target}, &rep)
	return rep, err
}
