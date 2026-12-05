package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/githubapp"
	"github.com/viniciusdev772/br_panel/internal/secretbox"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/sysinfo"
)

// dockerRig is a Deployer wired to the fake daemon. Probes never touch the network: dial decides
// which addresses "answer", and they reach a real local listener.
type dockerRig struct {
	d   *Deployer
	st  *store.Store
	srv *dockertest.Server
	// answer decides whether an address (container IP:port or 127.0.0.1:hostport) accepts a
	// connection. Defaults to everything.
	answer atomic.Pointer[func(addr string) bool]
}

func newDockerRig(t *testing.T) *dockerRig {
	t.Helper()
	data := t.TempDir()
	st := openTestStore(t)
	box, err := secretbox.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st.UseKey(box)
	set := settings.Default()
	set.AppUser = ""
	set.UnitDir = filepath.Join(data, "units")
	set.NginxDir = filepath.Join(data, "nginx")
	set.AcmeRoot = filepath.Join(data, "acme")
	set.DockerDrainSeconds = "0"
	d := New(st, data, func() settings.Settings { return set }, func() *githubapp.Client { return nil })
	for _, p := range []string{"logs", "env"} {
		_ = os.MkdirAll(filepath.Join(data, p), 0o755)
	}
	srv := dockertest.New(t)
	srv.AddRemoteImage("nginx:alpine", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	d.Docker = func() *docker.Client { return srv.Client() }
	d.dk.every, d.dk.stable = 5*time.Millisecond, 30*time.Millisecond

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	r := &dockerRig{d: d, st: st, srv: srv}
	d.dk.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if f := r.answer.Load(); f != nil && !(*f)(addr) {
			return nil, errors.New("recusado")
		}
		var nd net.Dialer
		return nd.DialContext(ctx, "tcp", ln.Addr().String())
	}
	fakeBin(t, map[string]string{"nginx": "exit 0", "systemctl": "exit 0", "certbot": "exit 0"})
	return r
}

func (r *dockerRig) answerOnly(f func(addr string) bool) { r.answer.Store(&f) }

func (r *dockerRig) create(t *testing.T, a store.App) store.App {
	t.Helper()
	a.Runtime = store.RuntimeDocker
	if a.Docker.Source == "" {
		a.Docker.Source = "image"
	}
	if a.Docker.Image == "" {
		a.Docker.Image = "nginx:alpine"
	}
	if a.Docker.ContainerPort == 0 {
		a.Docker.ContainerPort = 80
	}
	if a.Docker.HealthTimeout == 0 {
		a.Docker.HealthTimeout = 3
	}
	if a.Docker.Stride == 0 {
		a.Docker.Stride = max(a.Replicas, 1)
	}
	if a.Replicas == 0 {
		a.Replicas = 1
	}
	if a.Branch == "" {
		a.Branch = "main"
	}
	if err := r.st.Create(a); err != nil {
		t.Fatal(err)
	}
	got, _ := r.st.Get(a.Name)
	return got
}

// deploy runs one full deploy the way start() does, without the goroutine.
func (r *dockerRig) deploy(t *testing.T, name string) (string, error) {
	t.Helper()
	a, ok := r.st.BeginDeploy(name)
	if !ok {
		t.Fatal("BeginDeploy recusado")
	}
	var log bytes.Buffer
	err := r.d.deploy(context.Background(), a, &log, startOpts{reason: "teste"})
	r.st.FinishDeploy(name, err == nil)
	return log.String(), err
}

func (r *dockerRig) names(t *testing.T) []string { t.Helper(); return r.srv.ContainerNames() }

func hasName(names []string, n string) bool {
	for _, x := range names {
		if x == n {
			return true
		}
	}
	return false
}

func TestDockerDeployImageApp(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "web", Port: 3100, Domain: "web.example.com", MemoryMB: 256, CPUPercent: 50,
		Env: "FOO=bar\nHOME=/nope", Docker: store.DockerSpec{Command: "nginx -g 'daemon off;'"}})
	log, err := r.deploy(t, "web")
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	if got := r.names(t); len(got) != 1 || got[0] != "brp-web-r1-0" {
		t.Fatalf("contêineres = %v", got)
	}
	rel, ok := r.st.ActiveRelease("web")
	if !ok || rel.Seq != 1 || rel.Image != "brpanel/web:r1" || rel.Status != store.ReleaseActive || rel.Owner != "0:0" {
		t.Fatalf("release = %+v", rel)
	}
	if rel.Snapshot.Env != "FOO=bar\nHOME=/nope" {
		t.Errorf("o snapshot guarda o env: %q", rel.Snapshot.Env)
	}
	a, _ := r.st.Get("web")
	if a.PortOff != 0 || a.ActiveN != 1 || a.ActiveRelease != rel.ID {
		t.Errorf("estado vivo = off %d n %d rel %d", a.PortOff, a.ActiveN, a.ActiveRelease)
	}

	// The create body carries the hardened defaults of 3.15.
	calls := r.srv.CallsTo("POST /containers/create")
	if len(calls) != 1 {
		t.Fatalf("%d creates", len(calls))
	}
	var body map[string]any
	if err := json.Unmarshal(calls[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	hc := body["HostConfig"].(map[string]any)
	want := func(got any, exp string, what string) {
		t.Helper()
		b, _ := json.Marshal(got)
		if string(b) != exp {
			t.Errorf("%s = %s, quero %s", what, b, exp)
		}
	}
	want(hc["CapDrop"], `["ALL"]`, "CapDrop")
	want(hc["CapAdd"], `["CHOWN","DAC_OVERRIDE","FOWNER","SETGID","SETUID","KILL","NET_BIND_SERVICE"]`, "CapAdd")
	want(hc["SecurityOpt"], `["no-new-privileges:true"]`, "SecurityOpt")
	want(hc["Init"], `true`, "Init")
	want(hc["PidsLimit"], `512`, "PidsLimit")
	want(hc["Memory"], strconv.Itoa(256<<20), "Memory")
	want(hc["MemorySwap"], strconv.Itoa(256<<20), "MemorySwap")
	want(hc["NanoCpus"], `500000000`, "NanoCpus")
	want(hc["RestartPolicy"], `{"Name":"unless-stopped"}`, "RestartPolicy")
	want(hc["PortBindings"], `{"80/tcp":[{"HostIp":"127.0.0.1","HostPort":"3100"}]}`, "PortBindings")
	want(hc["LogConfig"], `{"Config":{"max-file":"3","max-size":"10m"},"Type":"local"}`, "LogConfig")
	want(hc["NetworkMode"], `"brpanel-app-web"`, "NetworkMode")
	want(body["Cmd"], `["nginx","-g","daemon off;"]`, "Cmd")
	want(body["StopTimeout"], `30`, "StopTimeout")
	if _, privileged := hc["Privileged"]; privileged {
		t.Error("nunca privileged")
	}
	env := strings.Join(anyList(body["Env"]), "\n")
	for _, w := range []string{"FOO=bar", "PORT=80", "HOST=0.0.0.0"} {
		if !strings.Contains(env, w) {
			t.Errorf("faltou %s no env %q", w, env)
		}
	}
	// HOME of the app is the user's own variable; the panel adds none.
	if strings.Count(env, "HOME=") != 1 {
		t.Errorf("o painel não define HOME: %q", env)
	}
	labels := body["Labels"].(map[string]any)
	if labels["brpanel.managed"] != "1" || labels["brpanel.app"] != "web" || labels["brpanel.release"] != "1" || labels["brpanel.hostport"] != "3100" {
		t.Errorf("labels = %v", labels)
	}
	// The vhost points at the live block.
	vh, err := os.ReadFile(filepath.Join(r.d.Settings().NginxDir, "brpanel-web.conf"))
	if err != nil || !strings.Contains(string(vh), "127.0.0.1:3100") {
		t.Errorf("vhost: %v\n%s", err, vh)
	}
	if !strings.Contains(log, "versão v1 no ar") {
		t.Errorf("log sem o aviso final:\n%s", log)
	}
}

func anyList(v any) []string {
	l, _ := v.([]any)
	var out []string
	for _, x := range l {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

func TestDockerBlueGreenAlternatesBlocksAndRemovesOld(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "web", Port: 3110, Domain: "web.example.com"})
	wantPort := []int{3110, 3111, 3110}
	for i, port := range wantPort {
		log, err := r.deploy(t, "web")
		if err != nil {
			t.Fatalf("deploy %d: %v\n%s", i+1, err, log)
		}
		a, _ := r.st.Get("web")
		if a.InstancePort(0) != port {
			t.Fatalf("deploy %d: porta viva %d, quero %d", i+1, a.InstancePort(0), port)
		}
		// Only the new version is left; the old one drained.
		if got := r.names(t); len(got) != 1 || got[0] != "brp-web-r"+strconv.Itoa(i+1)+"-0" {
			t.Fatalf("deploy %d: contêineres = %v", i+1, got)
		}
		vh, _ := os.ReadFile(filepath.Join(r.d.Settings().NginxDir, "brpanel-web.conf"))
		if !strings.Contains(string(vh), "127.0.0.1:"+strconv.Itoa(port)) {
			t.Errorf("deploy %d: vhost sem a porta %d:\n%s", i+1, port, vh)
		}
	}
	rels := r.st.ListReleases("web", 0)
	if len(rels) != 3 || rels[0].Status != store.ReleaseActive || rels[1].Status != store.ReleaseRetired || rels[2].Status != store.ReleaseRetired {
		t.Errorf("releases = %+v", rels)
	}
	if got := r.srv.CallsTo("POST /images/create"); len(got) != 3 {
		t.Errorf("uma imagem de origem :image sempre baixa de novo: %d pulls", len(got))
	}
}

func TestDockerFailedGateKeepsTheOldVersionRunning(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "web", Port: 3120, Domain: "web.example.com"})
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	r.srv.AddRemoteImage("broken:1", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}, Cmd: []string{"sh", "-c", "echo explodiu; exit 3"}})
	a, _ := r.st.Get("web")
	a.Docker.Image = "broken:1"
	if err := r.st.UpdateConfig(a); err != nil {
		t.Fatal(err)
	}
	log, err := r.deploy(t, "web")
	if err == nil || !strings.Contains(err.Error(), "continua no ar") {
		t.Fatalf("err = %v\n%s", err, log)
	}
	if !strings.Contains(log, "explodiu") {
		t.Errorf("o log do deploy mostra a saída do contêiner que falhou:\n%s", log)
	}
	if got := r.names(t); len(got) != 1 || got[0] != "brp-web-r1-0" {
		t.Errorf("contêineres = %v (o candidato é removido e o antigo fica)", got)
	}
	rels := r.st.ListReleases("web", 0)
	if len(rels) != 2 || rels[0].Status != store.ReleaseFailed || rels[0].Error == "" || rels[1].Status != store.ReleaseActive {
		t.Errorf("releases = %+v", rels)
	}
	if live, _ := r.st.Get("web"); live.InstancePort(0) != 3120 {
		t.Errorf("o bloco vivo não muda: %d", live.InstancePort(0))
	}
}

// The published port accepts connections even when nothing listens inside (docker-proxy), so a
// probe that stops there would pass a dead app.
func TestDockerGateProbesTheContainerNotThePublishedPort(t *testing.T) {
	r := newDockerRig(t)
	r.answerOnly(func(addr string) bool { return strings.HasPrefix(addr, "127.0.0.1:") })
	r.create(t, store.App{Name: "web", Port: 3130, Domain: "web.example.com", Docker: store.DockerSpec{HealthTimeout: 1}})
	log, err := r.deploy(t, "web")
	if err == nil || !strings.Contains(err.Error(), "não ficou pronto") {
		t.Fatalf("err = %v\n%s", err, log)
	}
	if len(r.names(t)) != 0 {
		t.Errorf("sobrou contêiner: %v", r.names(t))
	}
}

func TestDockerHealthPathProbeUsesHTTPStatus(t *testing.T) {
	r := newDockerRig(t)
	ts := r.d
	a := store.App{Name: "web", Domain: "d.example.com", Docker: store.DockerSpec{ContainerPort: 80, HealthPath: "/up", HealthTimeout: 1}}
	g := ts.gateFor(a, false)
	if g.host != "d.example.com" || g.path != "/up" {
		t.Fatalf("gate = %+v", g)
	}
	// The local listener closes connections without answering HTTP: a path probe must fail.
	if ok, _ := ts.probeAddr(context.Background(), "172.20.0.2:80", g); ok {
		t.Error("uma conexão que não fala HTTP não pode passar no healthcheck por caminho")
	}
	g.path = ""
	if ok, _ := ts.probeAddr(context.Background(), "172.20.0.2:80", g); !ok {
		t.Error("sem caminho basta conectar")
	}
}

func TestDockerNoDomainPortAppIsForcedToRecreateAndRestoresOnFailure(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "web", Port: 3140}) // no domain
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	log, err := r.deploy(t, "web")
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	if a, _ := r.st.Get("web"); a.InstancePort(0) != 3140 {
		t.Errorf("sem domínio o bloco é sempre o 0, porta %d", a.InstancePort(0))
	}
	if !strings.Contains(log, "troca os contêineres no lugar") {
		t.Errorf("o log diz que foi recreate:\n%s", log)
	}
	r.srv.AddRemoteImage("broken:1", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}, Cmd: []string{"false"}})
	a, _ := r.st.Get("web")
	a.Docker.Image = "broken:1"
	_ = r.st.UpdateConfig(a)
	log, err = r.deploy(t, "web")
	if err == nil || !strings.Contains(err.Error(), "restaurada a versão v2") {
		t.Fatalf("err = %v\n%s", err, log)
	}
	live := r.names(t)
	if len(live) != 1 || !strings.HasPrefix(live[0], "brp-web-r2-") {
		t.Errorf("a versão anterior voltou: %v", live)
	}
	if rel, _ := r.st.ActiveRelease("web"); rel.Seq != 2 {
		t.Errorf("a release ativa continua a v2: %+v", rel)
	}
}

func TestDockerWorkerAppNeedsNoPortAndStaysStable(t *testing.T) {
	r := newDockerRig(t)
	r.srv.AddRemoteImage("worker:1", dockertest.ImageSpec{})
	a := store.App{Name: "job", Port: 3150, Docker: store.DockerSpec{Image: "worker:1", ContainerPort: 0}}
	a.Runtime, a.Replicas, a.Branch = store.RuntimeDocker, 1, "main"
	a.Docker.Source, a.Docker.Stride = "image", 1
	if err := r.st.Create(a); err != nil {
		t.Fatal(err)
	}
	if log, err := r.deploy(t, "job"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	body := r.srv.CallsTo("POST /containers/create")[0].Body
	if strings.Contains(string(body), "PortBindings") {
		t.Errorf("worker não publica porta: %s", body)
	}
	env := string(body)
	if strings.Contains(env, `"PORT=`) {
		t.Errorf("sem PORT para worker: %s", env)
	}
}

func TestDockerRetentionKeepsNAndRefcountsTags(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "web", Port: 3160, Domain: "web.example.com", Docker: store.DockerSpec{Keep: 2}})
	for i := 0; i < 4; i++ {
		if log, err := r.deploy(t, "web"); err != nil {
			t.Fatalf("deploy %d: %v\n%s", i+1, err, log)
		}
	}
	rels := r.st.ListReleases("web", 0)
	status := map[int]string{}
	for _, x := range rels {
		status[x.Seq] = x.Status
	}
	if status[4] != "active" || status[3] != "retired" || status[2] != "pruned" || status[1] != "pruned" {
		t.Errorf("status = %v", status)
	}
	tags := map[string]bool{}
	imgs, _ := r.srv.Client().ListImages(context.Background(), nil)
	for _, im := range imgs {
		for _, tg := range im.RepoTags {
			tags[tg] = true
		}
	}
	if !tags["brpanel/web:r4"] || !tags["brpanel/web:r3"] || tags["brpanel/web:r2"] || tags["brpanel/web:r1"] {
		t.Errorf("tags = %v", tags)
	}
	// A shared tag survives while any remaining row references it.
	if !r.st.ImageReferenced("brpanel/web:r4") || r.st.ImageReferenced("brpanel/web:r1") {
		t.Error("refcount de tags")
	}
}

func TestDockerScaleUpDownRefusesAboveStrideAndDuringDeploy(t *testing.T) {
	r := newDockerRig(t)
	a := r.create(t, store.App{Name: "web", Port: 3170, Domain: "web.example.com", Replicas: 1, Docker: store.DockerSpec{Stride: 3}})
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	ctx := context.Background()
	if err := r.d.Scale(ctx, a, 3, &bytes.Buffer{}); err != nil {
		t.Fatalf("subir: %v", err)
	}
	cur, _ := r.st.Get("web")
	if cur.ActiveN != 3 || cur.Replicas != 3 {
		t.Errorf("depois de subir: n=%d replicas=%d", cur.ActiveN, cur.Replicas)
	}
	if got := r.names(t); len(got) != 3 {
		t.Errorf("contêineres = %v", got)
	}
	vh, _ := os.ReadFile(filepath.Join(r.d.Settings().NginxDir, "brpanel-web.conf"))
	if !strings.Contains(string(vh), "127.0.0.1:3172") {
		t.Errorf("o vhost lista as 3 instâncias:\n%s", vh)
	}
	if err := r.d.Scale(ctx, cur, 1, &bytes.Buffer{}); err != nil {
		t.Fatalf("descer: %v", err)
	}
	if got := r.names(t); len(got) != 1 || got[0] != "brp-web-r1-0" {
		t.Errorf("depois de descer: %v", got)
	}
	if err := r.d.Scale(ctx, cur, 4, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "reserva") {
		t.Errorf("acima da reserva: %v", err)
	}
	if _, ok := r.st.BeginDeploy("web"); !ok {
		t.Fatal("BeginDeploy")
	}
	if err := r.d.Scale(ctx, cur, 2, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "deploy está em andamento") {
		t.Errorf("durante um deploy: %v", err)
	}
}

func TestDockerStrideGrowthFallsBackToRecreateOnce(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "web", Port: 3180, Domain: "web.example.com", Replicas: 1, Docker: store.DockerSpec{Stride: 1}})
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	a, _ := r.st.Get("web")
	a.Replicas, a.Docker.Stride = 2, 2 // grown: Slots 4 now, live block [3180]
	if err := r.st.UpdateConfig(a); err != nil {
		t.Fatal(err)
	}
	// With n=2 neither candidate (0: 3180-3181 touches the live 3180; 2: 3182-3183 fits) ... the
	// block at offset 2 is free, so it is still blue/green.
	log, err := r.deploy(t, "web")
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	cur, _ := r.st.Get("web")
	if cur.PortOff != 2 || cur.ActiveN != 2 {
		t.Errorf("bloco = off %d n %d", cur.PortOff, cur.ActiveN)
	}
	// Next deploy: off 0 is free again [3180,3181] vs live [3182,3183].
	if _, err := r.deploy(t, "web"); err != nil {
		t.Fatal(err)
	}
	if cur, _ = r.st.Get("web"); cur.PortOff != 0 {
		t.Errorf("voltou ao bloco 0: %d", cur.PortOff)
	}
}

func TestDockerRestartControlAndRemove(t *testing.T) {
	r := newDockerRig(t)
	r.srv.AddRemoteImage("echoer:1", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}, Cmd: []string{"sh", "-c", "echo oi; sleep 9"}})
	a := r.create(t, store.App{Name: "web", Port: 3190, Domain: "web.example.com", Replicas: 2, Docker: store.DockerSpec{Image: "echoer:1"}})
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	a, _ = r.st.Get("web")
	if st := r.d.Status(a); st.State != "active" {
		t.Fatalf("status = %+v", st)
	}
	if err := r.d.Restart(a); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if got := r.srv.CallsTo("POST /containers/"); len(got) == 0 {
		t.Error("sem chamadas")
	}
	restarts := 0
	for _, c := range r.srv.CallsTo("POST /containers/") {
		if strings.HasSuffix(c.Path, "/restart") {
			restarts++
		}
	}
	if restarts != 2 {
		t.Errorf("%d reinícios, quero 2 (uma instância por vez)", restarts)
	}
	if out, err := r.d.Control(a, "stop"); err != nil {
		t.Fatalf("stop: %v %s", err, out)
	}
	r.d.invalidateList()
	if st := r.d.State(a); st != "inactive" {
		t.Errorf("parado = %q", st)
	}
	if _, err := r.d.Control(a, "start"); err != nil {
		t.Fatal(err)
	}
	r.d.invalidateList()
	if st := r.d.State(a); st != "active" {
		t.Errorf("iniciado = %q", st)
	}
	logs := r.d.Logs(a, 20)
	if logs == "" {
		t.Error("logs vazios")
	}
	if err := r.d.Remove("web"); err != nil {
		t.Fatal(err)
	}
	if got := r.names(t); len(got) != 0 {
		t.Errorf("sobrou: %v", got)
	}
	imgs, _ := r.srv.Client().ListImages(context.Background(), map[string][]string{"reference": {"brpanel/*"}})
	if len(imgs) != 0 {
		t.Errorf("imagens brpanel/ restantes: %v", imgs)
	}
	if nets, _ := r.srv.Client().ListNetworks(context.Background(), map[string][]string{"label": {"brpanel.managed=1"}}); len(nets) != 0 {
		t.Errorf("redes restantes: %v", nets)
	}
	if _, ok := r.st.Get("web"); ok {
		t.Error("o app foi removido")
	}
}

func TestDockerStatusWithoutDaemonIsUnknownNotEmpty(t *testing.T) {
	r := newDockerRig(t)
	a := r.create(t, store.App{Name: "web", Port: 3200, Domain: "web.example.com"})
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	r.d.Docker = func() *docker.Client { return docker.New(filepath.Join(t.TempDir(), "nope.sock")) }
	r.d.invalidateList()
	a, _ = r.st.Get("web")
	st := r.d.Status(a)
	if st.State != "unknown" || st.Info.SubState != "Docker parado" {
		t.Errorf("status = %+v", st)
	}
}

func TestDockerReconcileRecreatesMissingAndRemovesOrphans(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "web", Port: 3210, Domain: "web.example.com", Replicas: 2})
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	ctx := context.Background()
	dk := r.srv.Client()
	// One instance vanished, an old release left a container, an app that no longer exists left one.
	if err := dk.RemoveContainer(ctx, "brp-web-r1-1", true, false); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, app, rel string }{{"brp-web-r0-0", "web", "0"}, {"brp-ghost-r1-0", "ghost", "1"}} {
		id, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: c.name, Image: "brpanel/web:r1",
			Labels: map[string]string{labelManaged: "1", labelKind: "app", labelApp: c.app, labelRelease: c.rel, labelInstance: "0"}})
		if err != nil {
			t.Fatal(err)
		}
		_ = dk.StartContainer(ctx, id.ID)
	}
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: "brpanel-app-ghost", Labels: map[string]string{labelManaged: "1", labelKind: "net", labelApp: "ghost"}}); err != nil {
		t.Fatal(err)
	}
	r.d.ReconcileOnce(ctx)
	got := r.names(t)
	if len(got) != 2 || !hasName(got, "brp-web-r1-0") || !hasName(got, "brp-web-r1-1") {
		t.Errorf("depois do reconcile: %v", got)
	}
	if _, err := dk.InspectNetwork(ctx, "brpanel-app-ghost"); err == nil {
		t.Error("a rede de um app que não existe é removida")
	}

	// A daemon that does not answer is "unknown": nothing is judged, nothing removed.
	r.d.Docker = func() *docker.Client { return docker.New(filepath.Join(t.TempDir(), "nope.sock")) }
	r.d.ReconcileOnce(ctx)
	if got := r.names(t); len(got) != 2 {
		t.Errorf("daemon fora do ar não muda nada: %v", got)
	}
}

func TestDockerReconcileLeavesNotDeployedAppsAndStoppedContainersAlone(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "web", Port: 3220, Domain: "web.example.com"})
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	a, _ := r.st.Get("web")
	if _, err := r.d.Control(a, "stop"); err != nil {
		t.Fatal(err)
	}
	r.d.ReconcileOnce(context.Background())
	r.d.invalidateList()
	if st := r.d.State(a); st != "inactive" {
		t.Errorf("um app parado pelo usuário continua parado: %s", st)
	}
}

func TestDockerSiteForUsesTheLiveBlock(t *testing.T) {
	a := store.App{Name: "web", Domain: "d.example.com", Port: 3300, Replicas: 2, PortOff: 2, ActiveN: 2, Runtime: store.RuntimeDocker,
		Docker: store.DockerSpec{Source: "image", Stride: 2}}
	s := siteFor(a)
	if len(s.Upstreams) != 2 || s.Upstreams[0] != "127.0.0.1:3302" || s.Upstreams[1] != "127.0.0.1:3303" {
		t.Errorf("upstreams = %v", s.Upstreams)
	}
}

func TestDockerImageFailuresAreTranslated(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "web", Port: 3230, Docker: store.DockerSpec{Image: "ratelimited/app:1"}})
	_, err := r.deploy(t, "web")
	if err == nil || !strings.Contains(err.Error(), "limite de downloads do Docker Hub") {
		t.Errorf("err = %v", err)
	}
	// With the daemon gone the message tells where to install Docker.
	r.d.Docker = func() *docker.Client { return docker.New(filepath.Join(t.TempDir(), "nope.sock")) }
	r.st.FinishDeploy("web", false)
	_, err = r.deploy(t, "web")
	if err == nil || !strings.Contains(err.Error(), "O Docker não está instalado") {
		t.Errorf("err = %v", err)
	}
}

func TestDockerPullFailureWithImagePresentContinues(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "web", Port: 3240, Domain: "web.example.com"})
	if log, err := r.deploy(t, "web"); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	r.srv.FailNext("POST /images/create", 500, "registry fora do ar")
	log, err := r.deploy(t, "web")
	if err != nil {
		t.Fatalf("uma falha do registro não pode impedir o redeploy: %v\n%s", err, log)
	}
	if !strings.Contains(log, "usando a imagem que já está no servidor") {
		t.Errorf("log:\n%s", log)
	}
}

// ---- mounts ----

func TestPrepareDockerMounts(t *testing.T) {
	r := newDockerRig(t)
	a := r.create(t, store.App{Name: "web", Port: 3250})
	bind := t.TempDir()
	if _, err := r.st.AddMount(store.Mount{App: "web", Name: "dados", Kind: store.MountVolume, Target: "/var/lib/dados"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.AddMount(store.Mount{App: "web", Name: "conf", Kind: store.MountFile, Target: "/etc/nginx/conf.d/default.conf", Content: "server {}"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.AddMount(store.Mount{App: "web", Name: "ext", Kind: store.MountBind, Source: bind, Target: "/ext"}); err != nil {
		t.Fatal(err)
	}
	owner := strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid())
	m, err := r.d.prepareDockerMounts(context.Background(), a, owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Mounts) != 3 {
		t.Fatalf("mounts = %+v", m.Mounts)
	}
	byTarget := map[string]docker.Mount{}
	for _, mo := range m.Mounts {
		byTarget[mo.Target] = mo
	}
	if !byTarget["/etc/nginx/conf.d/default.conf"].ReadOnly || byTarget["/var/lib/dados"].ReadOnly {
		t.Errorf("só o arquivo é somente leitura: %+v", byTarget)
	}
	if byTarget["/var/lib/dados"].Source != r.d.Paths.VolumeDir("web", "dados") {
		t.Errorf("fonte do volume: %+v", byTarget["/var/lib/dados"])
	}
	// The container-side targets are never created on the host.
	for _, p := range []string{"/var/lib/dados", "/etc/nginx/conf.d/default.conf", "/ext"} {
		if p == "/etc/nginx/conf.d/default.conf" {
			continue // may exist on a dev box with nginx; the point is we did not touch it
		}
		if p == "/var/lib/dados" || p == "/ext" {
			if _, err := os.Stat(p); err == nil {
				t.Errorf("%s foi criado no host", p)
			}
		}
	}
	got := map[string]string{}
	for _, e := range m.Env {
		got[e[0]] = e[1]
	}
	if got["VOLUME_DADOS"] != "/var/lib/dados" {
		t.Errorf("VOLUME_ aponta para o destino no contêiner: %v", got)
	}
}

func TestPrepareDockerMountsRefusesDangerousSources(t *testing.T) {
	r := newDockerRig(t)
	a := r.create(t, store.App{Name: "web", Port: 3260})
	for _, tc := range []struct{ name, source, target string }{
		{"socket", "/var/run/docker.sock", "/run/docker.sock"},
		{"etc", "/etc", "/host-etc"},
		{"dados", r.d.DataDir, "/dados"},
	} {
		st := openTestStore(t)
		_ = st
		id, err := r.st.AddMount(store.Mount{App: "web", Name: tc.name, Kind: store.MountBind, Source: tc.source, Target: tc.target})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.d.prepareDockerMounts(context.Background(), a, "0:0"); err == nil {
			t.Errorf("%s: a origem %q deveria ser recusada", tc.name, tc.source)
		}
		_ = r.st.DeleteMount("web", id)
	}
	if _, err := r.st.AddMount(store.Mount{App: "web", Name: "rel", Kind: store.MountVolume, Target: "relativo"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.d.prepareDockerMounts(context.Background(), a, "0:0"); err == nil {
		t.Error("destino relativo recusado")
	}
}

func TestResolveOwner(t *testing.T) {
	r := newDockerRig(t)
	r.srv.Users = map[string][2]int{"node": {1000, 1001}, "www-data": {33, 33}}
	r.srv.AddImage("app:1", dockertest.ImageSpec{User: "node"})
	dk := r.srv.Client()
	ctx := context.Background()
	var log bytes.Buffer
	for _, tc := range []struct {
		name         string
		appUser, img string
		want         string
	}{
		{"numérico do app", "1234:5678", "node", "1234:5678"},
		{"numérico da imagem", "", "70:70", "70:70"},
		{"por nome", "", "node", "1000:1001"},
		{"nome com grupo numérico", "", "node:50", "1000:50"},
		{"sem usuário", "", "", "0:0"},
		{"usuário desconhecido", "", "ghost", "0:0"},
		{"nome hostil", "", "-x", "0:0"},
	} {
		a := store.App{Name: "web", Docker: store.DockerSpec{User: tc.appUser}}
		if got := r.d.resolveOwner(ctx, dk, a, "app:1", tc.img, &log); got != tc.want {
			t.Errorf("%s: %q, quero %q", tc.name, got, tc.want)
		}
	}
	// The throw-away containers are gone and never had a network or capabilities.
	if names := r.srv.ContainerNames(); len(names) != 0 {
		t.Errorf("sobraram contêineres: %v", names)
	}
	for _, c := range r.srv.CallsTo("POST /containers/create") {
		if !strings.Contains(string(c.Body), `"NetworkMode":"none"`) || !strings.Contains(string(c.Body), `"CapDrop":["ALL"]`) {
			t.Errorf("contêiner descartável sem isolamento: %s", c.Body)
		}
	}
}

func TestVolumeOwnershipUsesNumericIDs(t *testing.T) {
	r := newDockerRig(t)
	a := r.create(t, store.App{Name: "web", Port: 3270})
	if _, err := r.st.AddMount(store.Mount{App: "web", Name: "dados", Kind: store.MountVolume, Target: "/data"}); err != nil {
		t.Fatal(err)
	}
	uid, gid := os.Getuid(), os.Getgid()
	if uid == 0 {
		uid, gid = 0, 0 // as root any id works, keep the check meaningful but trivial
	}
	if _, err := r.d.prepareDockerMounts(context.Background(), a, strconv.Itoa(uid)+":"+strconv.Itoa(gid)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.d.Paths.VolumeDir("web", "dados")); err != nil {
		t.Error(err)
	}
}

func TestCapsFor(t *testing.T) {
	for _, tc := range []struct {
		spec      store.DockerSpec
		add, drop string
	}{
		{store.DockerSpec{}, "CHOWN DAC_OVERRIDE FOWNER SETGID SETUID KILL NET_BIND_SERVICE", "ALL"},
		{store.DockerSpec{Hardening: "strict"}, "", "ALL"},
		{store.DockerSpec{Hardening: "strict", CapAdd: []string{"CAP_NET_RAW"}}, "NET_RAW", "ALL"},
		{store.DockerSpec{Hardening: "permissive"}, "", ""},
		{store.DockerSpec{CapAdd: []string{"KILL", "SYS_NICE"}}, "CHOWN DAC_OVERRIDE FOWNER SETGID SETUID KILL NET_BIND_SERVICE SYS_NICE", "ALL"},
	} {
		add, drop, err := capsFor(tc.spec)
		if err != nil || strings.Join(add, " ") != tc.add || strings.Join(drop, " ") != tc.drop {
			t.Errorf("%+v: add=%v drop=%v err=%v", tc.spec, add, drop, err)
		}
	}
	if _, _, err := capsFor(store.DockerSpec{CapAdd: []string{"SYS_ADMIN"}}); err == nil {
		t.Error("SYS_ADMIN nunca")
	}
}

func TestContainerSpecReadOnlyAddsTmpfs(t *testing.T) {
	r := newDockerRig(t)
	a := store.App{Name: "web", Docker: store.DockerSpec{ReadOnly: true, ContainerPort: 80, PidsLimit: 100, StopTimeout: 5}}
	spec, err := r.d.containerSpec(a, artifact{Image: "x"}, store.Release{Seq: 7}, 1, 3301, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !spec.ReadOnly || spec.Tmpfs["/tmp"] == "" || *spec.PidsLimit != 100 || *spec.StopTimeout != 5 || spec.Name != "brp-web-r7-1" {
		t.Errorf("spec = %+v", spec)
	}
	if len(spec.Publish) != 1 || spec.Publish[0].HostIP != "127.0.0.1" || spec.Publish[0].HostPort != 3301 {
		t.Errorf("publish = %+v", spec.Publish)
	}
}

// An emulator template asks for /dev/kvm and a bigger /dev/shm; a device outside the allow-list (a
// row edited by hand in the database) stops the deploy instead of reaching the kernel.
func TestContainerSpecEmulatorFields(t *testing.T) {
	r := newDockerRig(t)
	a := store.App{Name: "android", Docker: store.DockerSpec{ContainerPort: 6080, Devices: []string{"/dev/kvm"}, ShmMB: 1024}}
	spec, err := r.d.containerSpec(a, artifact{Image: "x"}, store.Release{Seq: 1}, 0, 3400, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Devices) != 1 || spec.Devices[0] != "/dev/kvm" || spec.ShmSize != 1<<30 || !spec.Init {
		t.Errorf("spec = %+v", spec)
	}
	if spec.GroupAdd != nil {
		t.Errorf("sem /dev/kvm no servidor não há grupo: %v", spec.GroupAdd)
	}
	// With /dev/kvm owned by a kvm group (4242), the container user joins it instead of chown+sudo.
	oldDev := sysinfo.DevRoot
	t.Cleanup(func() { sysinfo.DevRoot = oldDev })
	sysinfo.DevRoot = t.TempDir()
	kvm := filepath.Join(sysinfo.DevRoot, "kvm")
	if err := os.WriteFile(kvm, nil, 0o660); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(kvm, -1, 4242); err != nil {
		t.Skip("mudar o grupo precisa de root:", err)
	}
	spec, _ = r.d.containerSpec(a, artifact{Image: "x"}, store.Release{Seq: 1}, 0, 3400, nil, nil)
	if len(spec.GroupAdd) != 1 || spec.GroupAdd[0] != "4242" {
		t.Errorf("grupo do kvm: %v", spec.GroupAdd)
	}
	plain, _ := r.d.containerSpec(store.App{Name: "web"}, artifact{Image: "x"}, store.Release{Seq: 1}, 0, 3401, nil, nil)
	if plain.GroupAdd != nil {
		t.Errorf("app sem /dev/kvm ganhou grupo: %v", plain.GroupAdd)
	}
	if !plain.Init || plain.Devices != nil || plain.ShmSize != 0 {
		t.Errorf("app comum mudou: %+v", plain)
	}
	for _, bad := range []store.DockerSpec{{Devices: []string{"/dev/sda"}}, {Devices: []string{"/dev/kvm/../sda"}}, {ShmMB: 1 << 20}} {
		if _, err := r.d.containerSpec(store.App{Name: "x", Docker: bad}, artifact{Image: "x"}, store.Release{Seq: 1}, 0, 3402, nil, nil); err == nil {
			t.Errorf("%+v devia ser recusado", bad)
		}
	}
}

func TestDockerEnvResolution(t *testing.T) {
	a := store.App{Env: "A=1\nPORT=9999", Docker: store.DockerSpec{ContainerPort: 8080}}
	env, err := dockerEnv(a, dbContext{}, [][2]string{{"VOLUME_X", "/data"}})
	if err != nil {
		t.Fatal(err)
	}
	joined := "\n" + strings.Join(env, "\n") + "\n"
	for _, w := range []string{"\nA=1\n", "\nPORT=8080\n", "\nHOST=0.0.0.0\n", "\nVOLUME_X=/data\n"} {
		if !strings.Contains(joined, w) {
			t.Errorf("faltou %q em %q", w, joined)
		}
	}
	if strings.Contains(joined, "\nHOME=") {
		t.Error("sem HOME")
	}
	// The panel's PORT comes after the user's, so it wins in the daemon (last assignment).
	if strings.LastIndex(joined, "PORT=8080") < strings.LastIndex(joined, "PORT=9999") {
		t.Error("PORT do painel vem por último")
	}
	// HOST set by the app wins (dockurr/windows reads it as the computer name).
	a.Env = "HOST=windows"
	env, _ = dockerEnv(a, dbContext{}, nil)
	if joined = strings.Join(env, "\n"); !strings.Contains(joined, "HOST=windows") || strings.Contains(joined, "HOST=0.0.0.0") {
		t.Errorf("HOST da app: %q", joined)
	}
}

func TestBuildFailsForSourcesNotYetSupported(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "web", Port: 3280, Repo: "https://github.com/o/r", Docker: store.DockerSpec{Source: "dockerfile"}})
	_, err := r.deploy(t, "web")
	if err == nil {
		t.Fatal("origem ainda não disponível")
	}
}

// A compose stack whose one-shot service finished with 0 is running, not stopped.
func TestComposeStateIgnoresFinishedOneShot(t *testing.T) {
	r := newDockerRig(t)
	a := store.App{Name: "pilha", Branch: "main", Port: 3290, Runtime: store.RuntimeDocker,
		Docker: store.DockerSpec{Source: "compose", ComposeInline: "services: {}", Strategy: store.DockerStrategyRecreate}}
	if err := r.st.Create(a); err != nil {
		t.Fatal(err)
	}
	rel, _ := r.st.BeginRelease("pilha", "deploy", "", "", store.ReleaseSnapshot{})
	_ = r.st.FinishRelease(rel.ID, store.ReleaseRetired, "", "", "")
	if err := r.st.ActivateRelease("pilha", rel.ID, 0, 1, 1); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	dk := r.srv.Client()
	r.srv.AddImage("svc:1", dockertest.ImageSpec{})
	for _, name := range []string{"brp-pilha-web-1", "brp-pilha-migrate-1"} {
		c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: name, Image: "svc:1",
			Labels: map[string]string{labelManaged: "1", labelKind: "app", labelApp: "pilha", composeLabelProj: composeProject("pilha")}})
		if err != nil {
			t.Fatal(err)
		}
		_ = dk.StartContainer(ctx, c.ID)
	}
	r.srv.Crash("brp-pilha-migrate-1", 0)
	if st := (dockerBackend{r.d}).state(a); st != "active" {
		t.Fatalf("state = %q, want active", st)
	}
}

// A container kept from earlier (compose keeps unchanged services) may carry restarts from long
// ago: only the ones on top of what it had when the operation started mean a crash loop.
func TestGateCountsOnlyNewRestarts(t *testing.T) {
	r := newDockerRig(t)
	ctx := context.Background()
	dk := r.srv.Client()
	r.srv.AddImage("gate:1", dockertest.ImageSpec{})
	c, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: "antigo", Image: "gate:1",
		Labels: map[string]string{labelManaged: "1", labelKind: "app", labelApp: "web"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	r.srv.SetRestarts("antigo", 2)
	g := gate{timeout: time.Second}
	if err := r.d.waitReady(ctx, dk, []target{{id: c.ID, name: "antigo", restarts: 2}}, g, io.Discard); err != nil {
		t.Fatalf("restarts anteriores reprovaram o contêiner: %v", err)
	}
	if err := r.d.waitReady(ctx, dk, []target{{id: c.ID, name: "antigo"}}, g, io.Discard); err == nil {
		t.Fatal("restarts novos deveriam reprovar")
	}
}
