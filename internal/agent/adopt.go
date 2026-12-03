package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// Adopt is Join for a server that already runs a BR Panel: the apps travel with the invitation,
// and the panel records them as running here. If the panel finds conflicts (names, domains) it
// refuses before spending the invitation, and the error lists them.
func Adopt(ctx context.Context, dir, panel, pin, token string, hello node.Hello, apps []cluster.AdoptApp) (Config, error) {
	return AdoptAll(ctx, dir, panel, pin, token, hello, cluster.AdoptBundle{Apps: apps})
}

// AdoptAll is Adopt for everything the old panel manages (apps, databases, registries, backup
// destinations).
func AdoptAll(ctx context.Context, dir, panel, pin, token string, hello node.Hello, b cluster.AdoptBundle) (Config, error) {
	return enroll(ctx, dir, panel, pin, "/adopt", func(csr []byte) any {
		return cluster.AdoptRequest{JoinRequest: cluster.JoinRequest{Token: strings.TrimSpace(token), CSR: csr, Hello: hello}, AdoptBundle: b}
	})
}

// AdoptCheck asks the main panel whether it would accept the bundle, without spending the
// invitation or changing anything, and returns the folders the main panel uses. It is the first
// half of an adoption: the old server checks its own layout against the answer before it sends
// the real request.
func AdoptCheck(ctx context.Context, panel, pin, token string, hello node.Hello, b cluster.AdoptBundle) (cluster.AdoptPlan, error) {
	var plan cluster.AdoptPlan
	body, err := json.Marshal(cluster.AdoptRequest{JoinRequest: cluster.JoinRequest{Token: strings.TrimSpace(token), Hello: hello}, AdoptBundle: b, DryRun: true})
	if err != nil {
		return plan, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: pinned(pin)}}
	defer hc.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+panel+"/adopt", bytes.NewReader(body))
	if err != nil {
		return plan, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return plan, fmt.Errorf("falando com o painel principal: %w", err)
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return plan, errors.New(strings.TrimSpace(string(msg)))
	}
	if err := json.Unmarshal(msg, &plan); err != nil || len(plan.Roots) < 2 {
		return plan, errors.New("resposta inesperada do painel principal")
	}
	return plan, nil
}
