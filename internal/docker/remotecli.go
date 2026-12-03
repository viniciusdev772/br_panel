package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
)

// RemoteCLI runs the docker CLI (buildx, compose) on the machine of a remote daemon: the agent of
// that server does it, so the build context (the checkout) never crosses the tunnel. The panel
// installs one on the client of a server with UseRemoteCLI; without it a remote client refuses
// those operations with ErrRemoteCLI. The implementation lives where the transport is (deploy
// adapts node.Remote): this package knows neither.
type RemoteCLI interface {
	// Build is Client.Build there: spec.Dir is a path on that server.
	Build(ctx context.Context, log io.Writer, spec BuildSpec) error
	// Compose is ComposeRun there.
	Compose(ctx context.Context, log io.Writer, spec ComposeSpec) error
	// ComposeOut runs the read-only operation op ("config" or "ps") and returns what it printed
	// on standard output; the rest goes to log.
	ComposeOut(ctx context.Context, log io.Writer, spec ComposeSpec, op string) ([]byte, error)
	// Version answers `docker compose version --short` (what "compose") or the first line of
	// `docker buildx version` (what "buildx").
	Version(ctx context.Context, what string) (string, error)
}

// UseRemoteCLI makes Build, Compose* and the version probes of a remote client run on its server.
func (c *Client) UseRemoteCLI(r RemoteCLI) {
	c.rcliMu.Lock()
	c.rcli = r
	c.rcliMu.Unlock()
}

// remoteCLI returns the installed RemoteCLI of a remote client (nil for a local one or when none
// was installed).
func (c *Client) remoteCLI() RemoteCLI {
	if c.dial == nil {
		return nil
	}
	c.rcliMu.RLock()
	defer c.rcliMu.RUnlock()
	return c.rcli
}

// parseComposePS reads the output of `docker compose ps --format json` (an array, or one object
// per line in older releases).
func parseComposePS(raw []byte) ([]ComposePSEntry, error) {
	raw = bytes.TrimSpace(raw)
	var list []ComposePSEntry
	if len(raw) > 0 && raw[0] == '[' {
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("saída inválida de `docker compose ps`: %w", err)
		}
		return list, nil
	}
	for _, line := range bytes.Split(raw, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e ComposePSEntry
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("saída inválida de `docker compose ps`: %w", err)
		}
		list = append(list, e)
	}
	return list, nil
}
