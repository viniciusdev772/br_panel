package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/cli"
	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestDockerObjectRoutesNeedSessionAndCSRF(t *testing.T) {
	_, h, c, fake, _ := dockerTestServer(t)
	for _, path := range []string{"/docker/prune", "/docker/containers/abc/remove", "/docker/containers/abc/stop", "/docker/containers/abc/start",
		"/docker/images/abc/remove", "/docker/volumes/v/remove", "/docker/networks/n/remove"} {
		if w := do(h, "POST", path, url.Values{}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d %s", path, w.Code, w.Header().Get("Location"))
		}
		if w := do(h, "POST", path, url.Values{}, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", path, w.Code)
		}
		if w := do(h, "GET", path, nil, c); w.Code == http.StatusOK || w.Code == http.StatusSeeOther {
			t.Errorf("GET %s não pode executar nada: %d", path, w.Code)
		}
	}
	for _, path := range []string{"/api/docker/containers", "/api/docker/images", "/api/docker/volumes", "/api/docker/networks", "/api/docker/df", "/api/docker/exposure"} {
		if w := do(h, "GET", path, nil); w.Code != http.StatusSeeOther {
			t.Errorf("GET %s sem sessão: %d", path, w.Code)
		}
		if w := do(h, "GET", path, nil, c); w.Code != http.StatusOK {
			t.Errorf("GET %s com sessão: %d %s", path, w.Code, w.Body.String())
		}
	}
	for _, call := range fake.Calls() {
		if call.Method == "DELETE" || call.Method == "POST" && strings.Contains(call.Path, "/prune") {
			t.Errorf("algo foi apagado sem permissão: %s %s", call.Method, call.Path)
		}
	}
	// Only the whitelisted kinds and actions exist.
	csrf := csrfOf(t, h, "/docker", c)
	for _, path := range []string{"/docker/secrets/x/remove", "/docker/containers/x/explode", "/docker/images/x/stop"} {
		if w := do(h, "POST", path, url.Values{"csrf": {csrf}}, c); w.Code != http.StatusNotFound {
			t.Errorf("%s = %d, quero 404", path, w.Code)
		}
	}
}

func TestDockerPageHasTheManagementTabs(t *testing.T) {
	_, h, c, _, _ := dockerTestServer(t)
	body := do(h, "GET", "/docker", nil, c).Body.String()
	for _, want := range []string{"Contêineres", "Imagens", "Volumes", "Redes", "Limpeza", "Limpar agora", "dk-exposure"} {
		if !strings.Contains(body, want) {
			t.Errorf("/docker sem %q", want)
		}
	}
}

func TestDockerAPIListsAreWhitelistedDTOs(t *testing.T) {
	_, h, c, fake, _ := dockerTestServer(t)
	dk := fake.Client()
	fake.AddImage("app:1", dockertest.ImageSpec{Cmd: []string{"sleep", "99"}})
	ctr, err := dk.CreateContainer(context.Background(), docker.ContainerSpec{Name: "meu-app", Image: "app:1",
		Env:     []string{"SENHA=valor-secreto-123"},
		Cmd:     []string{"sleep", "99", "--token=cmd-secreto"},
		Labels:  map[string]string{"segredo": "rotulo-secreto"},
		Publish: []docker.PortBinding{{HostIP: "127.0.0.1", HostPort: 18080, ContainerPort: 80}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := dk.StartContainer(context.Background(), ctr.ID); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/docker/containers", "/api/docker/images", "/api/docker/volumes", "/api/docker/networks", "/api/docker/df", "/api/docker/exposure"} {
		body := do(h, "GET", path, nil, c).Body.String()
		for _, secret := range []string{"valor-secreto-123", "cmd-secreto", "rotulo-secreto", "\"env\"", "\"cmd\"", "\"command\"", "\"labels\""} {
			if strings.Contains(body, secret) {
				t.Errorf("%s vaza %q: %s", path, secret, body)
			}
		}
	}
	var l []cli.DockerContainer
	if err := json.Unmarshal(do(h, "GET", "/api/docker/containers", nil, c).Body.Bytes(), &l); err != nil || len(l) != 1 {
		t.Fatalf("containers: %v %v", err, l)
	}
	if l[0].Name != "meu-app" || l[0].Managed || len(l[0].Ports) != 1 || l[0].Ports[0].Public || l[0].Ports[0].HostPort != 18080 {
		t.Errorf("dto: %+v", l[0])
	}
}

// The DTO types themselves carry no field that could hold a container's environment or labels.
func TestDockerDTOsHaveNoSecretFields(t *testing.T) {
	banned := []string{"env", "cmd", "command", "label", "entrypoint", "mount", "secret", "password"}
	for _, v := range []any{cli.DockerContainer{}, cli.DockerImage{}, cli.DockerVolume{}, cli.DockerNetwork{}, cli.DockerDF{}, cli.DockerExposed{}, cli.DockerExposure{}, cli.DockerPort{}} {
		rt := reflect.TypeOf(v)
		for i := 0; i < rt.NumField(); i++ {
			name := strings.ToLower(rt.Field(i).Name + " " + rt.Field(i).Tag.Get("json"))
			for _, b := range banned {
				if strings.Contains(name, b) {
					t.Errorf("%s.%s parece guardar %s", rt.Name(), rt.Field(i).Name, b)
				}
			}
		}
	}
}

func objectResult(t *testing.T, h http.Handler, c *http.Cookie, path string, csrf string, extra url.Values) string {
	t.Helper()
	form := url.Values{"csrf": {csrf}}
	for k, v := range extra {
		form[k] = v
	}
	w := do(h, "POST", path, form, c)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
	loc, _ := url.Parse(w.Header().Get("Location"))
	return loc.Query().Get("msg")
}

func TestDockerObjectActionsRefusePanelObjects(t *testing.T) {
	s, h, c, fake, _ := dockerTestServer(t)
	ctx := context.Background()
	dk := fake.Client()
	fake.AddImage("app:1", dockertest.ImageSpec{Cmd: []string{"echo", "oi"}})
	mk := func(name string, labels map[string]string) string {
		ct, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: name, Image: "app:1", Labels: labels})
		if err != nil {
			t.Fatal(err)
		}
		if err := dk.StartContainer(ctx, ct.ID); err != nil {
			t.Fatal(err)
		}
		_, _ = dk.WaitContainer(ctx, ct.ID, "")
		return ct.ID
	}
	own := mk("brp-loja-r1-0", map[string]string{"brpanel.managed": "1", "brpanel.kind": "app", "brpanel.app": "loja"})
	free := mk("de-fora", nil)
	csrf := csrfOf(t, h, "/docker", c)

	if msg := objectResult(t, h, c, "/docker/containers/"+own+"/remove", csrf, nil); !strings.HasPrefix(msg, "Falha") || !strings.Contains(msg, "pertence") {
		t.Errorf("contêiner do painel: %q", msg)
	}
	if msg := objectResult(t, h, c, "/docker/containers/"+own+"/start", csrf, nil); !strings.HasPrefix(msg, "Falha") {
		t.Errorf("start de contêiner do painel: %q", msg)
	}
	if names := fake.ContainerNames(); len(names) != 2 {
		t.Fatalf("o contêiner do painel foi mexido: %v", names)
	}
	if msg := objectResult(t, h, c, "/docker/containers/"+free+"/remove", csrf, nil); strings.HasPrefix(msg, "Falha") {
		t.Errorf("contêiner de fora: %q", msg)
	}
	if names := fake.ContainerNames(); len(names) != 1 || names[0] != "brp-loja-r1-0" {
		t.Errorf("sobrou %v", names)
	}

	// Images: a release image is refused, another goes.
	fake.AddImage("brpanel/loja:r1", dockertest.ImageSpec{})
	fake.AddImage("outra:1", dockertest.ImageSpec{})
	imgs, _ := dk.ListImages(ctx, nil)
	var releaseID, otherID string
	for _, i := range imgs {
		for _, tag := range i.RepoTags {
			switch tag {
			case "brpanel/loja:r1":
				releaseID = shortID(i.ID)
			case "outra:1":
				otherID = shortID(i.ID)
			}
		}
	}
	if msg := objectResult(t, h, c, "/docker/images/"+releaseID+"/remove", csrf, nil); !strings.HasPrefix(msg, "Falha") || !strings.Contains(msg, "versão de app") {
		t.Errorf("imagem de release: %q", msg)
	}
	if msg := objectResult(t, h, c, "/docker/images/"+otherID+"/remove", csrf, nil); strings.HasPrefix(msg, "Falha") {
		t.Errorf("imagem comum: %q", msg)
	}
	tags := ""
	imgs, _ = dk.ListImages(ctx, nil)
	for _, i := range imgs {
		tags += strings.Join(i.RepoTags, ",") + ";"
	}
	if !strings.Contains(tags, "brpanel/loja:r1") || strings.Contains(tags, "outra:1") {
		t.Errorf("imagens depois: %s", tags)
	}

	// An image a kept release needs without a brpanel/ tag (here the upstream image of an image
	// app; compose models work the same way) is protected like the prune protects it.
	if err := s.store.Create(store.App{Name: "vitrine", Runtime: store.RuntimeDocker, Replicas: 1, Port: 3400,
		Docker: store.DockerSpec{Source: "image", Image: "upstream:1", ContainerPort: 80, Stride: 1}}); err != nil {
		t.Fatal(err)
	}
	fake.AddImage("upstream:1", dockertest.ImageSpec{})
	var upID string
	imgs, _ = dk.ListImages(ctx, nil)
	for _, i := range imgs {
		if len(i.RepoTags) > 0 && i.RepoTags[0] == "upstream:1" {
			upID = shortID(i.ID)
		}
	}
	var listed []cli.DockerImage
	if err := json.Unmarshal(do(h, "GET", "/api/docker/images", nil, c).Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	for _, i := range listed {
		if i.ID == upID && !i.Protected {
			t.Error("a imagem de uma versão guardada deveria vir protegida na API")
		}
	}
	if msg := objectResult(t, h, c, "/docker/images/"+upID+"/remove", csrf, nil); !strings.HasPrefix(msg, "Falha") || !strings.Contains(msg, "versão guardada") {
		t.Errorf("imagem usada por uma versão: %q", msg)
	}
	if ok, _ := dk.ImageExists(ctx, "upstream:1"); !ok {
		t.Error("a imagem protegida foi apagada")
	}

	// Volumes and networks.
	_, _ = dk.CreateVolume(ctx, "dados-app", map[string]string{"brpanel.app": "loja"})
	_, _ = dk.CreateVolume(ctx, "solto", nil)
	if msg := objectResult(t, h, c, "/docker/volumes/dados-app/remove", csrf, nil); !strings.HasPrefix(msg, "Falha") {
		t.Errorf("volume do painel: %q", msg)
	}
	if msg := objectResult(t, h, c, "/docker/volumes/solto/remove", csrf, nil); strings.HasPrefix(msg, "Falha") {
		t.Errorf("volume solto: %q", msg)
	}
	vols, _ := dk.ListVolumes(ctx, nil)
	if len(vols) != 1 || vols[0].Name != "dados-app" {
		t.Errorf("volumes: %+v", vols)
	}
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: "brpanel-app-loja", Labels: map[string]string{"brpanel.managed": "1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: "minha-rede"}); err != nil {
		t.Fatal(err)
	}
	for _, c2 := range []struct {
		name string
		bad  bool
	}{{"brpanel-app-loja", true}, {"bridge", true}, {"minha-rede", false}} {
		msg := objectResult(t, h, c, "/docker/networks/"+c2.name+"/remove", csrf, nil)
		if strings.HasPrefix(msg, "Falha") != c2.bad {
			t.Errorf("rede %s: %q", c2.name, msg)
		}
	}
	if _, err := dk.InspectNetwork(ctx, "minha-rede"); !docker.IsNotFound(err) {
		t.Error("minha-rede deveria ter sido removida")
	}
	if _, err := dk.InspectNetwork(ctx, "brpanel-app-loja"); err != nil {
		t.Error("a rede do painel foi removida")
	}
}

func TestDockerPruneScopesCallExactlyTheIntendedFilters(t *testing.T) {
	_, h, c, fake, _ := dockerTestServer(t)
	csrf := csrfOf(t, h, "/docker", c)
	paths := func() string {
		var out []string
		for _, call := range fake.Calls() {
			if call.Method != "GET" || strings.HasPrefix(call.Path, "/containers/json") || call.Path == "/images/json" || call.Path == "/volumes" {
				out = append(out, call.Method+" "+call.Path+" "+call.Query.Get("filters"))
			}
		}
		return strings.Join(out, "\n")
	}
	_ = paths

	// nothing chosen / invalid scope
	if msg := objectResult(t, h, c, "/docker/prune", csrf, nil); !strings.HasPrefix(msg, "Falha") {
		t.Errorf("sem escopo: %q", msg)
	}
	if msg := objectResult(t, h, c, "/docker/prune", csrf, url.Values{"scope": {"tudo-mesmo"}}); !strings.HasPrefix(msg, "Falha") {
		t.Errorf("escopo inválido: %q", msg)
	}
	// volumes need the confirmation
	if msg := objectResult(t, h, c, "/docker/prune", csrf, url.Values{"scope": {"volumes"}}); !strings.HasPrefix(msg, "Falha") {
		t.Errorf("volumes sem confirmar: %q", msg)
	}
	if n := len(fake.CallsTo("GET /volumes")); n != 0 {
		t.Errorf("volumes consultados sem confirmação: %d", n)
	}

	// cache only: one build/prune and no image/container/volume call
	if msg := objectResult(t, h, c, "/docker/prune", csrf, url.Values{"scope": {"cache"}}); !strings.Contains(msg, "cache de build") {
		t.Errorf("cache: %q", msg)
	}
	if len(fake.CallsTo("POST /build/prune")) != 1 || len(fake.CallsTo("GET /images/json")) != 0 || len(fake.CallsTo("GET /containers/json")) != 0 {
		t.Errorf("escopo cache chamou mais que o devido: %d", len(fake.Calls()))
	}

	// images (dangling): the list asks for dangling images, nothing else is removed
	fake.AddImage("brpanel/loja:r1", dockertest.ImageSpec{})
	objectResult(t, h, c, "/docker/prune", csrf, url.Values{"scope": {"images"}})
	calls := fake.CallsTo("GET /images/json")
	if len(calls) != 1 || !strings.Contains(calls[0].Query.Get("filters"), "dangling") {
		t.Errorf("filtro de imagens: %+v", calls)
	}
	if got := fake.CallsTo("DELETE /images"); len(got) != 0 {
		t.Errorf("imagem removida no escopo images: %d", len(got))
	}

	// all-images: the release image still survives
	fake.AddImage("sobrando:9", dockertest.ImageSpec{})
	objectResult(t, h, c, "/docker/prune", csrf, url.Values{"scope": {"all-images"}})
	imgs, _ := fake.Client().ListImages(context.Background(), nil)
	var tags []string
	for _, i := range imgs {
		tags = append(tags, i.RepoTags...)
	}
	if strings.Join(tags, ",") != "brpanel/loja:r1" {
		t.Errorf("sobraram %v, quero só brpanel/loja:r1", tags)
	}

	// volumes with confirmation: panel volumes stay
	_, _ = fake.Client().CreateVolume(context.Background(), "dono", map[string]string{"brpanel.app": "loja"})
	_, _ = fake.Client().CreateVolume(context.Background(), "livre", nil)
	if msg := objectResult(t, h, c, "/docker/prune", csrf, url.Values{"scope": {"volumes"}, "confirm": {"1"}}); !strings.Contains(msg, "1 volume") {
		t.Errorf("volumes: %q", msg)
	}
	vols, _ := fake.Client().ListVolumes(context.Background(), nil)
	if len(vols) != 1 || vols[0].Name != "dono" {
		t.Errorf("volumes depois: %+v", vols)
	}
}

func TestDockerPruneRefusesDuringDeploy(t *testing.T) {
	s, h, c, fake, _ := dockerTestServer(t)
	csrf := csrfOf(t, h, "/docker", c)
	release := s.dep.HoldRunForTest("loja")
	defer release()
	msg := objectResult(t, h, c, "/docker/prune", csrf, url.Values{"scope": {"images"}})
	if !strings.HasPrefix(msg, "Aguarde") {
		t.Errorf("durante o deploy: %q", msg)
	}
	if len(fake.CallsTo("GET /images/json")) != 0 {
		t.Error("consultou imagens com deploy rodando")
	}
}

func TestDockerExposureFlagsPublicPortsIncludingForeignContainers(t *testing.T) {
	s, h, c, fake, _ := dockerTestServer(t)
	s.dk.ufw = func(context.Context) string { return "ativo" }
	ctx := context.Background()
	dk := fake.Client()
	fake.AddImage("app:1", dockertest.ImageSpec{Cmd: []string{"sleep", "99"}})
	run := func(name string, labels map[string]string, pub docker.PortBinding) {
		ct, err := dk.CreateContainer(ctx, docker.ContainerSpec{Name: name, Image: "app:1", Labels: labels, Publish: []docker.PortBinding{pub}})
		if err != nil {
			t.Fatal(err)
		}
		if err := dk.StartContainer(ctx, ct.ID); err != nil {
			t.Fatal(err)
		}
	}
	run("local", nil, docker.PortBinding{HostIP: "127.0.0.1", HostPort: 18081, ContainerPort: 80})
	run("de-fora", nil, docker.PortBinding{HostIP: "0.0.0.0", Public: true, HostPort: 18082, ContainerPort: 80})
	run("brpaneldb-cache", map[string]string{"brpanel.managed": "1", "brpanel.kind": "db", "brpanel.db": "cache"},
		docker.PortBinding{HostIP: "0.0.0.0", Public: true, HostPort: 18083, ContainerPort: 6379})
	var ex cli.DockerExposure
	if err := json.Unmarshal(do(h, "GET", "/api/docker/exposure", nil, c).Body.Bytes(), &ex); err != nil {
		t.Fatal(err)
	}
	if len(ex.Ports) != 2 || ex.UFW != "ativo" {
		t.Fatalf("exposure: %+v", ex)
	}
	byName := map[string]cli.DockerExposed{}
	for _, p := range ex.Ports {
		byName[p.Container] = p
	}
	if byName["de-fora"].Source != "outro" || byName["brpaneldb-cache"].Source != "painel" || byName["brpaneldb-cache"].Owner != "cache" {
		t.Errorf("fontes: %+v", byName)
	}
	if _, ok := byName["local"]; ok {
		t.Error("porta em 127.0.0.1 não é exposição")
	}
	if !strings.Contains(ex.Warning, "UFW") || !strings.Contains(ex.Warning, "ignora") {
		t.Errorf("aviso: %q", ex.Warning)
	}
	// Nothing public: no warning.
	_ = dk.StopContainer(ctx, "de-fora", 1)
	_ = dk.StopContainer(ctx, "brpaneldb-cache", 1)
	if err := json.Unmarshal(do(h, "GET", "/api/docker/exposure", nil, c).Body.Bytes(), &ex); err != nil || len(ex.Ports) != 0 || ex.Warning != "" {
		t.Errorf("sem exposição: %+v %v", ex, err)
	}
}

func TestDockerDFIsCachedUntilRefresh(t *testing.T) {
	s, h, c, fake, _ := dockerTestServer(t)
	shared := fake.Client() // the real factory also hands out one client, which owns the cache
	s.dep.Docker = func() *docker.Client { return shared }
	for i := 0; i < 3; i++ {
		if w := do(h, "GET", "/api/docker/df", nil, c); w.Code != http.StatusOK {
			t.Fatalf("df: %d", w.Code)
		}
	}
	if n := len(fake.CallsTo("GET /system/df")); n != 1 {
		t.Fatalf("/system/df chamado %d vezes, quero 1 (cache)", n)
	}
	do(h, "GET", "/api/docker/df?refresh=1", nil, c)
	if n := len(fake.CallsTo("GET /system/df")); n != 2 {
		t.Fatalf("refresh deveria medir de novo: %d", n)
	}
	// The cached page views never call it: the volumes list only reads the cache.
	do(h, "GET", "/api/docker/volumes", nil, c)
	if n := len(fake.CallsTo("GET /system/df")); n != 2 {
		t.Errorf("a lista de volumes não pode medir o disco: %d", n)
	}
}

func TestDockerObjectAPIsAnswer503WithoutDocker(t *testing.T) {
	s, h, c, _, _ := dockerTestServer(t)
	s.dep.Docker = docker.Factory(func() string { return filepath.Join(t.TempDir(), "nao-existe.sock") })
	for _, path := range []string{"/api/docker/containers", "/api/docker/images", "/api/docker/volumes", "/api/docker/networks", "/api/docker/df", "/api/docker/exposure"} {
		w := do(h, "GET", path, nil, c)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "error") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
}
