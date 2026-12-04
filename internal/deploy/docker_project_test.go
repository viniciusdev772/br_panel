package deploy

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// onNetwork lists the container names on a network of the fake daemon.
func onNetwork(t *testing.T, r *dockerRig, network string) map[string]bool {
	t.Helper()
	n, err := r.srv.Client().InspectNetwork(context.Background(), network)
	out := map[string]bool{}
	if err != nil {
		return out
	}
	for _, c := range n.Containers {
		out[c.Name] = true
	}
	return out
}

// The container services of a project share its network, each under its own name (EasyPanel-like:
// http://api:80 from the other services); moving a service in or out takes effect at once.
func TestProjectNetwork(t *testing.T) {
	r := newDockerRig(t)
	if err := r.st.CreateProject(store.Project{Name: "loja"}); err != nil {
		t.Fatal(err)
	}
	r.create(t, store.App{Name: "api", Port: 3700, Project: "loja"})
	r.create(t, store.App{Name: "web", Port: 3710})
	for _, n := range []string{"api", "web"} {
		if log, err := r.deploy(t, n); err != nil {
			t.Fatalf("%s: %v\n%s", n, err, log)
		}
	}
	net := onNetwork(t, r, "brpanel-proj-loja")
	if len(net) != 1 {
		t.Fatalf("na rede do projeto: %v (só o api)", net)
	}
	// The alias is the service's name.
	for _, c := range r.srv.CallsTo("POST /networks/brpanel-proj-loja/connect") {
		if !strings.Contains(string(c.Body), `"api"`) {
			t.Errorf("conexão sem o nome do serviço: %s", c.Body)
		}
	}

	// web joins the project: on the network without a new deploy.
	if err := r.st.SetAppProject("web", "loja"); err != nil {
		t.Fatal(err)
	}
	r.d.SyncProjectNetwork("web", "", io.Discard)
	if net = onNetwork(t, r, "brpanel-proj-loja"); len(net) != 2 {
		t.Fatalf("depois de mover o web: %v", net)
	}

	// api leaves it: off the network; nothing else changes.
	if err := r.st.SetAppProject("api", ""); err != nil {
		t.Fatal(err)
	}
	r.d.SyncProjectNetwork("api", "loja", io.Discard)
	if net = onNetwork(t, r, "brpanel-proj-loja"); len(net) != 1 {
		t.Fatalf("depois de tirar o api: %v", net)
	}

	// An app without a project, on another server or a compose stack has no project network.
	for _, a := range []store.App{{Runtime: store.RuntimeDocker}, {Project: "x", Runtime: store.RuntimeDocker, Node: "srv2"},
		{Project: "x", Runtime: store.RuntimeDocker, Docker: store.DockerSpec{Source: "compose"}}, {Project: "x"}} {
		if n := projectNetworkFor(a); n != "" {
			t.Errorf("%+v ganhou a rede %s", a, n)
		}
	}
}
