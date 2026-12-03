package agent

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// dockerAgent serves the fake Engine through the agent's handler, over a real listener.
func dockerAgent(t *testing.T) (*dockertest.Server, *docker.Client, string) {
	t.Helper()
	fake := dockertest.New(t)
	fake.AddImage("nginx:alpine", dockertest.ImageSpec{ExposedPorts: []string{"80/tcp"}})
	ts := httptest.NewServer(Handler(node.Local{}, Policy{DockerSocket: fake.Sock}))
	t.Cleanup(ts.Close)
	addr := ts.Listener.Addr().String()
	dk := docker.NewWithDialer("srv2", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	})
	return fake, dk, addr
}

func managedSpec(name string) docker.ContainerSpec {
	return docker.ContainerSpec{
		Name: name, Image: "nginx:alpine", Labels: map[string]string{"brpanel.managed": "1", "brpanel.app": "loja"},
		Publish: []docker.PortBinding{{HostIP: "127.0.0.1", HostPort: 18080, ContainerPort: 80}},
		Restart: "unless-stopped", CapDrop: []string{"ALL"}, CapAdd: []string{"CHOWN"},
		SecurityOpt: []string{"no-new-privileges:true"}, Init: true,
	}
}

// What the panel does to a container goes through the proxy unchanged, the exec hijack included.
func TestDockerProxyServesThePanelsClient(t *testing.T) {
	_, dk, _ := dockerAgent(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := dk.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := dk.Info(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: "brpanel-app-loja", Labels: map[string]string{"brpanel.managed": "1"}}); err != nil {
		t.Fatalf("rede: %v", err)
	}
	spec := managedSpec("brp-loja-r1-0")
	spec.Network = "brpanel-app-loja"
	spec.Aliases = []string{"loja"}
	cr, err := dk.CreateContainer(ctx, spec)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := dk.StartContainer(ctx, cr.ID); err != nil {
		t.Fatal(err)
	}
	list, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {"brpanel.managed=1"}}})
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	var out bytes.Buffer
	res, err := dk.Exec(ctx, cr.ID, docker.ExecSpec{Cmd: []string{"cat"}, Stdin: strings.NewReader("oi")}, &out, nil)
	if err != nil || res.ExitCode != 0 || out.String() != "oi" {
		t.Fatalf("exec com stdin: %+v %v %q", res, err, out.String())
	}
	if err := dk.StopContainer(ctx, cr.ID, 1); err != nil {
		t.Fatal(err)
	}
	if err := dk.RemoveContainer(ctx, cr.ID, true, false); err != nil {
		t.Fatal(err)
	}
}

// Anything the panel does not do, and anything that would turn a container into root on the host,
// is refused by the agent before it reaches the daemon.
func TestDockerProxyRefusesWhatThePanelNeverAsks(t *testing.T) {
	fake, dk, addr := dockerAgent(t)
	ctx := context.Background()
	// A container somebody else created on this server.
	foreign, err := fake.Client().CreateContainer(ctx, docker.ContainerSpec{Name: "database-de-outro", Image: "nginx:alpine"})
	if err != nil {
		t.Fatal(err)
	}
	_ = dk
	// One of the panel's: exec is allowed on it, privileged exec never.
	mine, err := fake.Client().CreateContainer(ctx, docker.ContainerSpec{Name: "brpanel-web", Image: "nginx:alpine", Labels: map[string]string{"brpanel.managed": "1"}})
	if err != nil {
		t.Fatal(err)
	}

	ok := `{"Image":"nginx:alpine","Labels":{"brpanel.managed":"1"},"HostConfig":{}}`
	with := func(hc string) string {
		return `{"Image":"nginx:alpine","Labels":{"brpanel.managed":"1"},"HostConfig":` + hc + `}`
	}
	cases := []struct {
		name, method, path, body string
	}{
		{"bind do /", "POST", "/containers/create", with(`{"Binds":["/:/host"]}`)},
		{"mount bind do /", "POST", "/containers/create", with(`{"Mounts":[{"Type":"bind","Source":"/","Target":"/host"}]}`)},
		{"socket do docker", "POST", "/containers/create", with(`{"Mounts":[{"Type":"bind","Source":"/var/run/docker.sock","Target":"/var/run/docker.sock"}]}`)},
		{"volume de outro serviço", "POST", "/containers/create", with(`{"Mounts":[{"Type":"volume","Source":"postgres_data","Target":"/x"}]}`)},
		{"volume anônimo", "POST", "/containers/create", with(`{"Mounts":[{"Type":"volume","Source":"","Target":"/x"}]}`)},
		{"privilegiado", "POST", "/containers/create", with(`{"Privileged":true}`)},
		{"pid do host", "POST", "/containers/create", with(`{"PidMode":"host"}`)},
		{"rede do host", "POST", "/containers/create", with(`{"NetworkMode":"host"}`)},
		{"dispositivos", "POST", "/containers/create", with(`{"Devices":[{"PathOnHost":"/dev/sda","PathInContainer":"/dev/sda"}]}`)},
		{"seccomp desligado", "POST", "/containers/create", with(`{"SecurityOpt":["seccomp=unconfined"]}`)},
		{"SYS_ADMIN", "POST", "/containers/create", with(`{"CapAdd":["SYS_ADMIN"]}`)},
		{"sysctls", "POST", "/containers/create", with(`{"Sysctls":{"kernel.core_pattern":"|/x"}}`)},
		{"volumes-from", "POST", "/containers/create", with(`{"VolumesFrom":["database-de-outro"]}`)},
		{"runtime", "POST", "/containers/create", with(`{"Runtime":"runc"}`)},
		{"sem rótulo do painel", "POST", "/containers/create", `{"Image":"nginx:alpine","HostConfig":{}}`},
		{"campo desconhecido", "POST", "/containers/create", `{"Image":"nginx:alpine","Labels":{"brpanel.managed":"1"},"Volumes":{"/x":{}}}`},
		{"imagem do painel de outro", "POST", "/containers/create", `{"Image":"brpanel/../x:r1","Labels":{"brpanel.managed":"1"}}`},
		{"bind de porta com campo extra", "POST", "/containers/create", with(`{"PortBindings":{"80/tcp":[{"HostIp":"127.0.0.1","HostPort":"1","X":"y"}]}}`)},
		{"build", "POST", "/build?remote=http://x", ""},
		{"commit", "POST", "/commit?container=" + foreign.ID, "{}"},
		{"load de imagem", "POST", "/images/load", ""},
		{"plugins", "GET", "/plugins", ""},
		{"swarm", "POST", "/swarm/init", "{}"},
		{"secrets", "GET", "/secrets", ""},
		{"importar imagem de URL", "POST", "/images/create?fromSrc=http://x/y.tar", ""},
		{"baixar com parâmetro extra", "POST", "/images/create?fromImage=nginx&changes=CMD", ""},
		{"caminho codificado", "GET", "/containers/%2e%2e/info", ""},
		{"contêiner de outro: remover", "DELETE", "/containers/" + foreign.ID + "?force=1", ""},
		{"contêiner de outro: parar", "POST", "/containers/database-de-outro/stop", ""},
		{"contêiner de outro: exec", "POST", "/containers/" + foreign.ID + "/exec", `{"Cmd":["id"]}`},
		// The daemon reads field names in any case and merges a repeated object into the first one.
		{"HostConfig repetido", "POST", "/containers/create", `{"Image":"nginx:alpine","Labels":{"brpanel.managed":"1"},"HostConfig":{"Privileged":true},"HostConfig":{}}`},
		{"campo repetido em outra caixa", "POST", "/containers/create", `{"Image":"nginx:alpine","Labels":{"brpanel.managed":"1"},"HostConfig":{},"hostconfig":{"Privileged":true}}`},
		{"endpoint em rede de outro", "POST", "/containers/create", `{"Image":"nginx:alpine","Labels":{"brpanel.managed":"1"},"HostConfig":{"NetworkMode":"brpanel-web"},"NetworkingConfig":{"EndpointsConfig":{"rede-de-outro":{}}}}`},
		{"endpoint com IP fixo", "POST", "/containers/create", `{"Image":"nginx:alpine","Labels":{"brpanel.managed":"1"},"HostConfig":{"NetworkMode":"brpanel-web"},"NetworkingConfig":{"EndpointsConfig":{"brpanel-web":{"IPAMConfig":{"IPv4Address":"10.0.0.9"}}}}}`},
		{"exec privilegiado", "POST", "/containers/" + mine.ID + "/exec", `{"Cmd":["id"],"Privileged":true}`},
		{"exec privilegiado em minúsculas", "POST", "/containers/" + mine.ID + "/exec", `{"Cmd":["id"],"privileged":true}`},
		{"contêiner de outro: logs", "GET", "/containers/" + foreign.ID + "/logs?stdout=1", ""},
		{"rede que não é do painel", "POST", "/networks/create", `{"Name":"bridge2"}`},
		{"rede com driver host", "POST", "/networks/create", `{"Name":"brpanel-x","Driver":"host"}`},
		{"apagar rede de outro", "DELETE", "/networks/bridge", ""},
		{"volume com opções", "POST", "/volumes/create", `{"Name":"brpanel-v","DriverOpts":{"type":"none","o":"bind","device":"/"}}`},
		{"apagar imagem de outro", "DELETE", "/images/postgres:16", ""},
		{"etiquetar por cima de imagem de outro", "POST", "/images/brpanel/app:r1/tag?repo=postgres&tag=16", ""},
		{"apagar volume de outro", "DELETE", "/volumes/dados-de-outro", ""},
		{"método errado", "PUT", "/containers/create", ok},
	}
	for _, c := range cases {
		req, _ := http.NewRequest(c.method, "http://"+addr+"/docker/v1.44"+c.path, strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		if strings.Contains(c.path, "%2e") { // keep the encoded form on the wire
			req.URL.RawPath = "/docker/v1.44" + c.path
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		msg, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: HTTP %d, queria 403 (%s)", c.name, resp.StatusCode, strings.TrimSpace(string(msg)))
		}
	}
	if names := fake.ContainerNames(); len(names) != 2 || !slices.Contains(names, "database-de-outro") || !slices.Contains(names, "brpanel-web") {
		t.Errorf("a recusa não pode deixar nada para trás, e o contêiner de outro continua: %v", names)
	}
	for _, call := range fake.Calls() {
		if call.Path == "/containers/create" {
			continue // the foreign one, made directly on the fake
		}
		if strings.HasPrefix(call.Path, "/build") || strings.HasPrefix(call.Path, "/commit") || strings.HasPrefix(call.Path, "/plugins") {
			t.Errorf("chegou ao daemon: %s %s", call.Method, call.Path)
		}
	}
}

// The probe is only for private addresses: the agent is not a port scanner.
func TestDockerProbeOnlyPrivateAddresses(t *testing.T) {
	_, _, addr := dockerAgent(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	post := func(body string) int {
		resp, err := http.Post("http://"+addr+node.PathDockerProbe, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := post(`{"addr":"` + ln.Addr().String() + `"}`); c != 200 {
		t.Errorf("loopback: %d", c)
	}
	for _, bad := range []string{
		`{"addr":"8.8.8.8:53"}`, `{"addr":"example.com:80"}`, `{"addr":"127.0.0.1:0"}`,
		`{"addr":"127.0.0.1:80","path":"/x\r\nHost: y"}`, `{"addr":"127.0.0.1:80","path":"/","host":"a b"}`,
		`{"addr":"169.254.169.254:80"}`,
	} {
		if c := post(bad); c != http.StatusForbidden {
			t.Errorf("%s: %d, queria 403", bad, c)
		}
	}
}
