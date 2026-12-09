package deploy

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/agent"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestCloneShipsReadyImageAndDeleteLeavesOriginIntact(t *testing.T) {
	e := newMoveShipEnv(t, "amd64")

	wantID := e.local.AddImage("brpanel/loja:r1", dockertest.ImageSpec{Arch: "amd64", ExposedPorts: []string{"3000/tcp"}})
	orig := store.App{
		Name: "loja", Repo: "https://github.com/exemplo/nao-existe", Branch: "main",
		Port: 3100, Domain: "loja.example.com", AutoDeploy: true, Replicas: 1,
		MemoryMB: 512, CPUPercent: 100, Env: "APP_ENV=prod\n",
		Runtime: store.RuntimeDocker,
		Docker:  store.DockerSpec{Source: "dockerfile", ContainerPort: 3000, Stride: 1, HealthTimeout: 10},
	}
	if err := e.st.Create(orig); err != nil {
		t.Fatal(err)
	}
	rel, err := e.st.BeginRelease("loja", "deploy inicial", "abc1234", "v1", snapshotOf(orig))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.FinishRelease(rel.ID, store.ReleaseBuilding, "brpanel/loja:r1", wantID, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ActivateRelease("loja", rel.ID, 0, 1, 1); err != nil {
		t.Fatal(err)
	}
	e.st.FinishDeploy("loja", true)

	ctx := context.Background()
	clone, err := e.d.Clone(ctx, "loja", CloneSpec{Node: "srv2", Name: "loja-teste"})
	if err != nil {
		t.Fatalf("Clone: %v", err)
	}
	if clone.Name != "loja-teste" || clone.Node != "srv2" || clone.ClonedFrom != "loja" {
		t.Fatalf("clone inesperado: %+v", clone)
	}
	if clone.Domain != "" || clone.AutoDeploy {
		t.Fatalf("clone deveria nascer sem domínio e sem auto-deploy: domain=%q auto=%v", clone.Domain, clone.AutoDeploy)
	}
	if clone.Env != orig.Env || clone.MemoryMB != 512 || clone.Status != store.StatusDeployed {
		t.Fatalf("configuração não herdada: %+v", clone)
	}
	if len(e.remote.CallsTo("POST /images/load")) == 0 {
		t.Fatal("esperava envio via POST /images/load no destino")
	}
	// Destination should have brpanel/loja-teste:r1 with the exact same ID, and NOT a leftover brpanel/loja:r1 tag.
	gotID, _, err := e.remote.Client().ImageMeta(ctx, "brpanel/loja-teste:r1")
	if err != nil || gotID != wantID {
		t.Fatalf("imagem do clone no destino: id=%q err=%v, quero %q", gotID, err, wantID)
	}
	if ok, _ := e.remote.Client().ImageExists(ctx, "brpanel/loja:r1"); ok {
		t.Fatal("etiqueta temporária brpanel/loja:r1 deveria ter sido removida do destino")
	}

	// Deleting the clone removes its containers and shipped image on srv2, without touching orig on local.
	if err := e.d.Remove("loja-teste"); err != nil {
		t.Fatalf("Remove(clone): %v", err)
	}
	if ok, _ := e.remote.Client().ImageExists(ctx, "brpanel/loja-teste:r1"); ok {
		t.Fatal("imagem do clone deveria sumir ao apagar o clone")
	}
	if gotOrig, ok := e.st.Get("loja"); !ok || gotOrig.Domain != "loja.example.com" {
		t.Fatalf("origem foi alterada ao apagar clone: %+v %v", gotOrig, ok)
	}
	if ok, _ := e.local.Client().ImageExists(ctx, "brpanel/loja:r1"); !ok {
		t.Fatal("imagem da origem no servidor local não deveria ser tocada")
	}
}

func TestCloneRefusals(t *testing.T) {
	e := newMoveShipEnv(t, "arm64") // mismatched arch for arch test
	wantID := e.local.AddImage("brpanel/loja:r1", dockertest.ImageSpec{Arch: "amd64", ExposedPorts: []string{"3000/tcp"}})

	mkApp := func(a store.App) {
		if err := e.st.Create(a); err != nil {
			t.Fatal(err)
		}
		if a.IsDocker() {
			rel, _ := e.st.BeginRelease(a.Name, "init", "", "", snapshotOf(a))
			_ = e.st.FinishRelease(rel.ID, store.ReleaseBuilding, "brpanel/"+a.Name+":r1", wantID, "")
			_ = e.st.ActivateRelease(a.Name, rel.ID, 0, 1, 1)
		}
	}

	mkApp(store.App{
		Name: "loja", Repo: "https://github.com/o/r", Branch: "main", Port: 3100, Domain: "loja.example.com",
		Runtime: store.RuntimeDocker, Docker: store.DockerSpec{Source: "dockerfile", ContainerPort: 3000, Stride: 1},
	})
	mkApp(store.App{
		Name: "pilha", Repo: "https://github.com/o/r", Branch: "main", Port: 3110,
		Runtime: store.RuntimeDocker, Docker: store.DockerSpec{Source: "compose"},
	})
	mkApp(store.App{
		Name: "comvol", Repo: "https://github.com/o/r", Branch: "main", Port: 3120,
		Runtime: store.RuntimeDocker, Docker: store.DockerSpec{Source: "image", Image: "nginx:1.27", ContainerPort: 80, Stride: 1},
	})
	if _, err := e.st.AddMount(store.Mount{App: "comvol", Name: "dados", Kind: store.MountVolume, Target: "/data"}); err != nil {
		t.Fatal(err)
	}
	mkApp(store.App{Name: "sysapp", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "node index.js", Port: 3130})

	ctx := context.Background()

	// Mismatched arch must return clear error mentioning apps deploy and NOT create the clone.
	if _, err := e.d.Clone(ctx, "loja", CloneSpec{Node: "srv2", Name: "loja-arm"}); err == nil || !strings.Contains(err.Error(), "apps deploy") {
		t.Fatalf("arquitetura incompatível deveria falhar sugerindo apps deploy, veio: %v", err)
	}
	if _, exists := e.st.Get("loja-arm"); exists {
		t.Fatal("clone com falha no envio não deveria ficar salvo no banco")
	}

	cases := []struct {
		name string
		src  string
		spec CloneSpec
	}{
		{"destino igual à origem", "loja", CloneSpec{Node: "", Name: "loja-2"}},
		{"nome inválido", "loja", CloneSpec{Node: "srv2", Name: "../ruim"}},
		{"nome já existe", "loja", CloneSpec{Node: "srv2", Name: "sysapp"}},
		{"app compose", "pilha", CloneSpec{Node: "srv2", Name: "pilha-2"}},
		{"app com volume", "comvol", CloneSpec{Node: "srv2", Name: "comvol-2"}},
		{"app systemd", "sysapp", CloneSpec{Node: "srv2", Name: "sysapp-2"}},
		{"servidor inexistente", "loja", CloneSpec{Node: "naoexiste", Name: "loja-x"}},
	}
	for _, tc := range cases {
		if _, err := e.d.Clone(ctx, tc.src, tc.spec); err == nil {
			t.Errorf("%s: deveria ter sido recusado", tc.name)
		}
	}
}

func TestTestClonePrivateProbeAndSnippetLimit(t *testing.T) {
	e := newMoveShipEnv(t, "amd64")

	// Start a fake private HTTP app on loopback and route the agent's ProbeDial to it.
	var gotHost, gotPath string
	appSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHost = r.Host
		gotPath = r.URL.Path
		w.Header().Set("Set-Cookie", "segredo=nao-vazar")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("saudavel:" + strings.Repeat("z", node.MaxProbeSnippet+500)))
	}))
	defer appSrv.Close()
	appAddr := strings.TrimPrefix(appSrv.URL, "http://")

	h := agent.Handler(node.Local{}, agent.Policy{
		Roots:        []string{t.TempDir()},
		DockerSocket: e.remote.Sock,
		ProbeDial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", appAddr)
		},
	})
	hs := httptest.NewServer(h)
	defer hs.Close()
	agentAddr := strings.TrimPrefix(hs.URL, "http://")
	rem := node.NewRemote("srv2", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", agentAddr)
	})
	e.d.Servers = func(name string) node.Node {
		if name == "srv2" {
			return rem
		}
		return nil
	}

	orig := store.App{
		Name: "loja", Port: 3100, Domain: "loja.example.com", Runtime: store.RuntimeDocker,
		Docker: store.DockerSpec{Source: "image", Image: "nginx:1.27", ContainerPort: 80, HealthPath: "/healthz"},
	}
	if err := e.st.Create(orig); err != nil {
		t.Fatal(err)
	}
	clone := store.App{
		Name: "loja-teste", Port: 3100, Node: "srv2", Edge: store.EdgeNode, ClonedFrom: "loja",
		Runtime: store.RuntimeDocker,
		Docker:  store.DockerSpec{Source: "image", Image: "nginx:1.27", ContainerPort: 80, HealthPath: "/healthz"},
	}
	if err := e.st.Create(clone); err != nil {
		t.Fatal(err)
	}

	res, err := e.d.TestClone(context.Background(), "loja-teste")
	if err != nil {
		t.Fatalf("TestClone: %v", err)
	}
	if !res.OK || res.Status != http.StatusOK || res.Path != "/healthz" {
		t.Fatalf("TestClone resultado inesperado: %+v", res)
	}
	if gotPath != "/healthz" || gotHost != "loja.example.com" {
		t.Fatalf("sondagem enviou path=%q host=%q, quero /healthz loja.example.com", gotPath, gotHost)
	}
	if len(res.Snippet) != node.MaxProbeSnippet || !strings.HasPrefix(res.Snippet, "saudavel:") || strings.Contains(res.Snippet, "nao-vazar") {
		t.Fatalf("snippet inesperado: len=%d", len(res.Snippet))
	}
}

func TestPromoteCloneTransfersDomainAndLeavesOriginRunning(t *testing.T) {
	e := newMoveShipEnv(t, "amd64")

	// Start a healthy HTTP server for the clone's private probe.
	healthy := true
	appSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !healthy {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer appSrv.Close()
	appAddr := strings.TrimPrefix(appSrv.URL, "http://")

	fe := &fakeEdgeNode{name: "srv2", status: node.NginxStatus{Nginx: true, Certbot: true}, certMade: true}
	h := agent.Handler(fe, agent.Policy{
		Roots:        []string{t.TempDir()},
		DockerSocket: e.remote.Sock,
		ProbeDial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", appAddr)
		},
	})
	hs := httptest.NewServer(h)
	defer hs.Close()
	agentAddr := strings.TrimPrefix(hs.URL, "http://")
	rem := node.NewRemote("srv2", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", agentAddr)
	})
	e.d.Servers = func(name string) node.Node {
		if name == "srv2" {
			return rem
		}
		return nil
	}

	var dnsCalls [][2]string
	e.d.EnsureDNS = func(_ context.Context, domain, ip string) (string, error) {
		dnsCalls = append(dnsCalls, [2]string{domain, ip})
		return "atualizado", nil
	}

	// Origin on local with domain + extra domain.
	wantID := e.local.AddImage("brpanel/loja:r1", dockertest.ImageSpec{Arch: "amd64", ExposedPorts: []string{"3000/tcp"}})
	orig := store.App{
		Name: "loja", Repo: "https://github.com/o/r", Branch: "main",
		Port: 3100, Domain: "loja.example.com", Replicas: 1,
		Runtime: store.RuntimeDocker,
		Docker:  store.DockerSpec{Source: "dockerfile", ContainerPort: 3000, Stride: 1, HealthTimeout: 10},
	}
	if err := e.st.Create(orig); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetWeb("loja", store.Web{
		Domains: []store.WebDomain{{Name: "www.loja.example.com", To: "loja.example.com", Permanent: true}},
	}); err != nil {
		t.Fatal(err)
	}
	rel, err := e.st.BeginRelease("loja", "init", "", "", snapshotOf(orig))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.FinishRelease(rel.ID, store.ReleaseBuilding, "brpanel/loja:r1", wantID, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.st.ActivateRelease("loja", rel.ID, 0, 1, 1); err != nil {
		t.Fatal(err)
	}
	e.st.FinishDeploy("loja", true)

	// Publish origin's panel vhost so we verify it is removed after promotion.
	if err := e.d.publishSite(context.Background(), io.Discard, orig); err != nil {
		t.Fatalf("publishSite(orig): %v", err)
	}
	dnsCalls = nil

	// Clone to srv2 and mark clone Edge = node so PromoteClone publishes on srv2 + updates DNS to 192.0.2.20.
	ctx := context.Background()
	clone, err := e.d.Clone(ctx, "loja", CloneSpec{Node: "srv2", Name: "loja-novo"})
	if err != nil {
		t.Fatalf("Clone: %v", err)
	}
	clone.Edge = store.EdgeNode
	if err := e.st.UpdateConfig(clone); err != nil {
		t.Fatal(err)
	}

	// Promoting a non-clone must fail.
	if err := e.d.PromoteClone(ctx, "loja"); err == nil {
		t.Fatal("promover app que não é clone deveria falhar")
	}

	// Promoting while clone is unhealthy must fail and leave origin untouched.
	healthy = false
	if err := e.d.PromoteClone(ctx, "loja-novo"); err == nil {
		t.Fatal("promover clone doente deveria falhar")
	}
	if gotOrig, _ := e.st.Get("loja"); gotOrig.Domain != "loja.example.com" {
		t.Fatalf("origem não deveria mudar em promoção recusada: %+v", gotOrig)
	}
	if !e.d.nginx().Published("loja") {
		t.Fatal("vhost da origem deveria permanecer intacto após falha")
	}

	// Now healthy: promote succeeds!
	healthy = true
	if err := e.d.PromoteClone(ctx, "loja-novo"); err != nil {
		t.Fatalf("PromoteClone: %v", err)
	}
	gotOrig, ok := e.st.Get("loja")
	if !ok || gotOrig.Domain != "" || len(gotOrig.Web.Domains) != 0 {
		t.Fatalf("origem deveria continuar existindo sem domínio: %+v %v", gotOrig, ok)
	}
	gotClone, _ := e.st.Get("loja-novo")
	if gotClone.Domain != "loja.example.com" || len(gotClone.Web.Domains) != 1 || gotClone.Web.Domains[0].Name != "www.loja.example.com" {
		t.Fatalf("clone deveria ter recebido domínio e extras: %+v", gotClone)
	}
	if e.d.nginx().Published("loja") {
		t.Fatal("vhost antigo da origem no painel deveria ter sido removido")
	}
	if len(fe.applied) == 0 || fe.applied[0].Domain != "loja.example.com" {
		t.Fatalf("esperava vhost aplicado em srv2: %+v", fe.applied)
	}
	if len(dnsCalls) != 2 || dnsCalls[0] != [2]string{"loja.example.com", "192.0.2.20"} || dnsCalls[1] != [2]string{"www.loja.example.com", "192.0.2.20"} {
		t.Fatalf("DNS na promoção = %v", dnsCalls)
	}
}
