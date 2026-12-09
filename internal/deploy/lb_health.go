package deploy

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

const (
	// LBHealthInterval is how often the panel probes every DNS load-balanced member.
	LBHealthInterval = 30 * time.Second
	// lbProbeTimeout caps each member's HTTPS health check (TCP dial + TLS + HTTP headers).
	lbProbeTimeout = 5 * time.Second
	// lbFailThreshold is the number of consecutive failures before a member's A record is removed.
	lbFailThreshold = 3
	// lbOKThreshold is the number of consecutive successes before an unhealthy member returns to DNS.
	lbOKThreshold = 2
	// lbDNSUpdateTimeout caps DNS API calls triggered by health transitions.
	lbDNSUpdateTimeout = 30 * time.Second
)

// RunLBHealth periodically checks every DNS load-balanced member until ctx is cancelled,
// following the same pattern as autoscale.Run.
func (d *Deployer) RunLBHealth(ctx context.Context) {
	interval := d.lb.interval
	if interval <= 0 {
		interval = LBHealthInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.CheckLBOnce(ctx)
		}
	}
}

func (d *Deployer) lbNow() time.Time {
	if d.lb.now != nil {
		return d.lb.now()
	}
	return time.Now()
}

// CheckLBOnce probes every member of every LB group once, updates in-memory health state,
// reconciles DNS on transitions (never leaving a domain without A records), and emits events
// via Store.AddEventT so configured notification channels receive alerts.
func (d *Deployer) CheckLBOnce(ctx context.Context) {
	now := d.lbNow()
	for _, g := range d.Store.ListLBGroups() {
		if ctx.Err() != nil {
			return
		}
		d.checkLBGroup(ctx, g, now)
	}
}

type lbTransition struct {
	app    string
	node   string
	toDown bool
	fails  int
	errMsg string
}

func (d *Deployer) checkLBGroup(ctx context.Context, g store.LBGroup, now time.Time) {
	if len(g.Members) == 0 {
		return
	}

	type probeOut struct {
		member store.LBMember
		node   string
		err    error
	}
	results := make([]probeOut, 0, len(g.Members))
	for _, m := range g.Members {
		a, ok := d.Store.Get(m.App)
		if !ok {
			results = append(results, probeOut{member: m, err: errors.New("aplicação não encontrada")})
			continue
		}
		ip, err := d.nodePublicIP(a.Node)
		if err != nil {
			results = append(results, probeOut{member: m, node: a.Node, err: errors.New("sem IP público conhecido")})
			continue
		}
		path := a.Docker.HealthPath
		if path == "" {
			path = "/"
		} else if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		err = d.probeLB(ctx, g.Domain, ip, path, a.Docker.HealthAny)
		results = append(results, probeOut{member: m, node: a.Node, err: err})
	}

	var transitions []lbTransition
	d.lb.mu.Lock()
	if d.lb.members == nil {
		d.lb.members = map[string]*lbMemberHealth{}
	}
	if d.lb.allDown == nil {
		d.lb.allDown = map[string]bool{}
	}
	for _, r := range results {
		h, ok := d.lb.members[r.member.App]
		if !ok {
			h = &lbMemberHealth{healthy: true}
			d.lb.members[r.member.App] = h
		}
		h.lastCheck = now
		if r.err == nil {
			h.consecFails = 0
			h.consecOK++
			h.lastError = ""
			if !h.healthy && h.consecOK >= lbOKThreshold {
				h.healthy = true
				transitions = append(transitions, lbTransition{app: r.member.App, node: r.node, toDown: false})
			}
			continue
		}
		h.consecOK = 0
		h.consecFails++
		h.lastError = sanitizeProbeError(r.err)
		if h.healthy && h.consecFails >= lbFailThreshold {
			h.healthy = false
			transitions = append(transitions, lbTransition{
				app:    r.member.App,
				node:   r.node,
				toDown: true,
				fails:  h.consecFails,
				errMsg: h.lastError,
			})
		}
	}
	wasAllDown := d.lb.allDown[g.Domain]
	d.lb.mu.Unlock()

	healthyIPs := d.healthyLBIPs(g)
	if len(healthyIPs) == 0 {
		// Safety rule: NEVER remove the last healthy A record. Leave DNS untouched and emit alert.
		d.lb.mu.Lock()
		d.lb.allDown[g.Domain] = true
		d.lb.mu.Unlock()
		if !wasAllDown {
			d.Store.AddEventT(store.TopicUnhealthy, "error", "lb", g.Domain,
				fmt.Sprintf("Balanceamento de %s: todos os %d membros falharam na verificação de saúde; o DNS foi mantido sem alterações para não deixar o domínio sem registro A", g.Domain, len(g.Members)))
		}
		return
	}

	if len(transitions) == 0 && !wasAllDown {
		return
	}

	d.lb.mu.Lock()
	d.lb.allDown[g.Domain] = false
	d.lb.mu.Unlock()

	dctx, cancel := context.WithTimeout(ctx, lbDNSUpdateTimeout)
	defer cancel()
	_ = d.syncLBDNS(dctx, io.Discard, g.Domain)

	for _, tr := range transitions {
		if tr.toDown {
			d.Store.AddEventT(store.TopicUnhealthy, "warn", "lb", g.Domain,
				fmt.Sprintf("Balanceamento de %s: membro %s (%s) falhou %d vezes seguidas (%s) e foi retirado do DNS", g.Domain, tr.app, tr.node, tr.fails, tr.errMsg))
		} else {
			d.Store.AddEventT(store.TopicUnhealthy, "info", "lb", g.Domain,
				fmt.Sprintf("Balanceamento de %s: membro %s (%s) voltou a responder e foi devolvido ao DNS", g.Domain, tr.app, tr.node))
		}
	}
}

func (d *Deployer) probeLB(ctx context.Context, domain, ip, path string, anyStatus bool) error {
	if d.lb.probe != nil {
		return d.lb.probe(ctx, domain, ip, path, anyStatus)
	}
	return d.probeLBHTTPS(ctx, domain, ip, path, anyStatus)
}

// probeLBHTTPS performs GET https://<domain><path> directly against ip:443 with SNI and Host set
// to domain, verifying the TLS certificate normally. Response bodies and headers are discarded so
// no secret from the app is ever stored in memory or events.
func (d *Deployer) probeLBHTTPS(ctx context.Context, domain, ip, path string, anyStatus bool) error {
	pctx, cancel := context.WithTimeout(ctx, lbProbeTimeout)
	defer cancel()

	port := d.lb.probePort
	if port == "" {
		port = "443"
	}
	targetAddr := net.JoinHostPort(ip, port)
	dialer := &net.Dialer{Timeout: lbProbeTimeout}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp", targetAddr)
		},
		TLSClientConfig: &tls.Config{
			ServerName: domain,
			MinVersion: tls.VersionTLS12,
			RootCAs:    d.lb.rootCAs,
		},
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   lbProbeTimeout,
		ResponseHeaderTimeout: lbProbeTimeout,
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		Timeout:   lbProbeTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, "https://"+domain+path, nil)
	if err != nil {
		return err
	}
	req.Host = domain

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	// Drain a small bounded amount and close; never retain body content.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	if anyStatus {
		if resp.StatusCode >= 100 && resp.StatusCode < 500 {
			return nil
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return nil
	}
	return fmt.Errorf("HTTP %d", resp.StatusCode)
}

func sanitizeProbeError(err error) string {
	s := strings.TrimSpace(err.Error())
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
