package agent

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

// Ports are published on loopback, on every interface (the explicit public option) or on the
// private network of the servers; any other address of the machine is refused.
func TestPortBindingsPolicy(t *testing.T) {
	good := []string{"127.0.0.1", "0.0.0.0", "", "10.77.0.2", "10.77.0.254"}
	bad := []string{"203.0.113.5", "192.168.1.10", "10.78.0.2", "::", "::1", "172.17.0.1", "localhost", "127.0.0.1\n0.0.0.0"}
	for _, ip := range good {
		pb := map[string]any{"9000/udp": []any{map[string]any{"HostIp": ip, "HostPort": "9000"}}}
		if err := portBindingsOK(pb); err != nil {
			t.Errorf("%q deveria passar: %v", ip, err)
		}
	}
	for _, ip := range bad {
		pb := map[string]any{"9000/tcp": []any{map[string]any{"HostIp": ip, "HostPort": "9000"}}}
		if portBindingsOK(pb) == nil {
			t.Errorf("%q deveria ser recusado", ip)
		}
	}
	for name, pb := range map[string]map[string]any{
		"porta 0":                 {"80/tcp": []any{map[string]any{"HostIp": "127.0.0.1", "HostPort": "0"}}},
		"porta enorme":            {"80/tcp": []any{map[string]any{"HostIp": "127.0.0.1", "HostPort": "70000"}}},
		"porta com texto":         {"80/tcp": []any{map[string]any{"HostIp": "127.0.0.1", "HostPort": "80-90"}}},
		"porta do contêiner ruim": {"80": []any{map[string]any{"HostIp": "127.0.0.1", "HostPort": "80"}}},
		"protocolo ruim":          {"80/sctp": []any{map[string]any{"HostIp": "127.0.0.1", "HostPort": "80"}}},
		"campo extra":             {"80/tcp": []any{map[string]any{"HostIp": "127.0.0.1", "HostPort": "80", "X": "1"}}},
	} {
		if portBindingsOK(pb) == nil {
			t.Errorf("%s deveria ser recusado", name)
		}
	}
}

// Every network the panel creates on this server gets the private network's MTU, set by the agent
// and not by the caller; a caller that sends its own options is refused.
func TestDockerProxyForcesTheNetworkMTU(t *testing.T) {
	fake, dk, addr := dockerAgent(t)
	ctx := context.Background()
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: "brpanel-app-loja", Labels: map[string]string{"brpanel.managed": "1"}}); err != nil {
		t.Fatal(err)
	}
	calls := fake.CallsTo("POST /networks/create")
	if len(calls) != 1 || !strings.Contains(string(calls[0].Body), `"com.docker.network.driver.mtu":"1420"`) {
		t.Fatalf("a rede deve ser criada com MTU 1420: %v", calls)
	}
	body := `{"Name":"brpanel-x","Options":{"com.docker.network.driver.mtu":"9000","com.docker.network.bridge.name":"docker0"}}`
	resp, err := http.Post("http://"+addr+"/docker/v1.44/networks/create", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("Options do chamador: HTTP %d, queria 403", resp.StatusCode)
	}
}

// The janitor may delete dangling images by ID, never an image somebody tagged and never by force.
func TestDockerProxyImageDeletionByID(t *testing.T) {
	fake, _, addr := dockerAgent(t)
	tagged := fake.AddImage("postgres:16", dockertest.ImageSpec{})
	mine := fake.AddImage("brpanel/web:r9", dockertest.ImageSpec{})
	del := func(path string) int {
		req, _ := http.NewRequest(http.MethodDelete, "http://"+addr+"/docker/v1.44/images/"+path, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	id := func(s string) string { return strings.TrimPrefix(s, "sha256:") }
	if c := del(id(tagged)); c != http.StatusForbidden {
		t.Errorf("imagem com etiqueta de outro, por ID: HTTP %d, queria 403", c)
	}
	if c := del(id(mine) + "?force=true"); c != http.StatusForbidden {
		t.Errorf("remoção à força: HTTP %d, queria 403", c)
	}
	if c := del("postgres:16"); c != http.StatusForbidden {
		t.Errorf("por etiqueta de outro: HTTP %d, queria 403", c)
	}
	if c := del("../etc"); c == http.StatusOK {
		t.Errorf("caminho inválido: HTTP %d", c)
	}
	if c := del(id(mine)); c != http.StatusOK {
		t.Errorf("imagem só com etiqueta do painel, por ID: HTTP %d", c)
	}
}
