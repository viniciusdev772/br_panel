package deploy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// gate is what decides that a new container is ready to take traffic.
type gate struct {
	cport   int // port inside the container; 0 = a worker without a port
	path    string
	host    string
	any     bool // accept any status below 500
	hasHC   bool // the image (or spec) defines a healthcheck
	timeout time.Duration
	network string
	// srv probes on the machine that owns the container (an app on another server: the container
	// address exists only there); nil probes from this process. pubHost is where the published port
	// answers ("" = 127.0.0.1).
	srv     node.Prober
	pubHost string
}

// target is one container the gate looks at.
type target struct {
	id       string
	name     string
	hostPort int
	// restarts is the RestartCount the container already had before this operation (0 for one it
	// just created): a container kept from earlier, as compose keeps an unchanged service, may have
	// restarted days ago, which says nothing about now.
	restarts int
}

// gateFor builds the gate of an app. hasHealthcheck comes from the image.
func (d *Deployer) gateFor(a store.App, hasHealthcheck bool) gate {
	sp := a.Docker
	secs := sp.HealthTimeout
	if secs <= 0 {
		secs = d.Settings().DockerHealthTimeoutN()
	}
	host := sp.HealthHost
	if host == "" {
		host = a.Domain
	}
	if host == "" {
		host = "127.0.0.1"
	}
	g := gate{cport: sp.ContainerPort, path: sp.HealthPath, host: host, any: sp.HealthAny, hasHC: hasHealthcheck,
		timeout: time.Duration(secs) * time.Second, network: appNetwork(a.Name)}
	if a.Remote() {
		g.srv, g.pubHost = d.prober(a), cmp.Or(d.instanceHost(a), "127.0.0.1")
	}
	return g
}

func (d *Deployer) gateEvery() time.Duration {
	if d.dk.every > 0 {
		return d.dk.every
	}
	return time.Second
}

func (d *Deployer) stableFor() time.Duration {
	if d.dk.stable > 0 {
		return d.dk.stable
	}
	return 10 * time.Second
}

func (d *Deployer) dialer() func(ctx context.Context, network, addr string) (net.Conn, error) {
	if d.dk.dial != nil {
		return d.dk.dial
	}
	var nd net.Dialer
	return nd.DialContext
}

// waitReady waits until every target passes the gate, or the timeout/ctx ends. The targets are
// checked in parallel.
func (d *Deployer) waitReady(ctx context.Context, dk *docker.Client, ts []target, g gate, log io.Writer) error {
	var wg sync.WaitGroup
	errs := make([]error, len(ts))
	for i, t := range ts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = d.waitOne(ctx, dk, t, g, log)
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// waitOne polls one container every second (gateEvery): it must keep running, not restart, pass
// its healthcheck when it has one and, for apps with a port, answer on the CONTAINER's address:
// docker-proxy accepts connections on the published port even when nothing listens inside, so
// a probe of 127.0.0.1:<hostport> alone would be a false positive.
func (d *Deployer) waitOne(ctx context.Context, dk *docker.Client, t target, g gate, log io.Writer) error {
	deadline := time.Now().Add(g.timeout)
	successes := 0
	last := "ainda iniciando"
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := dk.InspectContainer(ctx, t.id)
		switch {
		case err != nil && docker.IsNotFound(err):
			return fmt.Errorf("%s: o contêiner sumiu durante a verificação", t.name)
		case err != nil:
			last = err.Error()
		case info.State.Restarting || info.RestartCount > t.restarts:
			return fmt.Errorf("%s: reiniciando em loop (%d reinícios): veja os logs abaixo", t.name, info.RestartCount-t.restarts)
		case !info.State.Running:
			return fmt.Errorf("%s: o contêiner parou (código de saída %d%s)", t.name, info.State.ExitCode, oomNote(info))
		default:
			ready, why := d.checkRunning(ctx, info, t, g)
			if ready {
				successes++
			} else {
				successes, last = 0, why
			}
			need := 1
			if g.cport > 0 {
				need = 2 // two probes in a row: a port that opens for a moment while the app boots is not ready
			}
			if successes >= need {
				if g.cport > 0 {
					// The mapping itself: the published port must reach the same app.
					if ok, why := d.probeAddr(ctx, net.JoinHostPort(cmp.Or(g.pubHost, "127.0.0.1"), strconv.Itoa(t.hostPort)), g); !ok {
						successes, last = 0, "porta publicada "+strconv.Itoa(t.hostPort)+": "+why
					} else {
						return nil
					}
				} else {
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s: não ficou pronto em %s (%s)", t.name, g.timeout.Round(time.Second), last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d.gateEvery()):
		}
	}
}

func oomNote(info docker.ContainerInfo) string {
	if info.State.OOMKilled {
		return ", morto por falta de memória: aumente o limite"
	}
	return ""
}

// checkRunning judges one inspect of a running container.
func (d *Deployer) checkRunning(ctx context.Context, info docker.ContainerInfo, t target, g gate) (bool, string) {
	if g.hasHC {
		switch h := info.State.Health; {
		case h == nil || h.Status == "starting":
			return false, "aguardando o healthcheck da imagem"
		case h.Status == "unhealthy":
			return false, "healthcheck da imagem: unhealthy"
		}
	}
	if g.cport == 0 {
		// A worker has nothing to connect to: running and stable for a while is all there is.
		if up := time.Since(info.State.Started()); up < d.stableFor() {
			return false, "aguardando " + d.stableFor().String() + " estável"
		}
		return true, ""
	}
	ip := info.IP(g.network)
	if ip == "" {
		return false, "o contêiner ainda não tem endereço na rede " + g.network
	}
	return d.probeAddr(ctx, net.JoinHostPort(ip, strconv.Itoa(g.cport)), g)
}

// probeAddr connects to addr (TCP) or requests the health path (HTTP, 3 s, redirects not followed).
func (d *Deployer) probeAddr(ctx context.Context, addr string, g gate) (bool, string) {
	if g.srv != nil {
		return g.srv.ProbeHTTP(ctx, node.ProbeReq{Addr: addr, Path: g.path, Host: g.host, Any: g.any})
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if g.path == "" {
		c, err := d.dialer()(pctx, "tcp", addr)
		if err != nil {
			return false, "sem resposta em " + addr
		}
		_ = c.Close()
		return true, ""
	}
	cl := &http.Client{
		Timeout:       3 * time.Second,
		Transport:     &http.Transport{DialContext: d.dialer(), DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, "http://"+addr+g.path, nil)
	if err != nil {
		return false, err.Error()
	}
	req.Host = g.host
	resp, err := cl.Do(req)
	if err != nil {
		return false, "sem resposta em " + addr + g.path
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	ok := resp.StatusCode >= 200 && resp.StatusCode < 400
	if g.any {
		ok = resp.StatusCode < 500
	}
	if !ok {
		return false, fmt.Sprintf("%s respondeu %d", g.path, resp.StatusCode)
	}
	return true, ""
}

// watchStable is the post-deploy check: it only warns when a container restarted shortly after
// the switch.
func (d *Deployer) watchStable(ctx context.Context, dk *docker.Client, ts []target, log io.Writer) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(d.stableFor()):
	}
	for _, t := range ts {
		if info, err := dk.InspectContainer(ctx, t.id); err == nil && (info.RestartCount > 0 || info.State.Restarting) {
			fmt.Fprintf(log, "AVISO: %s reiniciou logo depois do deploy (%d vezes); veja os logs.\n", t.name, info.RestartCount)
		}
	}
}

// containerTail returns the last n lines of a container's output, for the deploy log.
func containerTail(ctx context.Context, dk *docker.Client, id string, n int) string {
	lines, err := dk.Logs(ctx, id, docker.LogOpts{Tail: n})
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString("  | " + l.Text + "\n")
	}
	return b.String()
}
