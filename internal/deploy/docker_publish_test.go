package deploy

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/store"
)

func TestDockerPublishBindings(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "smtp", Port: 3100, Domain: "smtp.example.com", Docker: store.DockerSpec{
		Strategy: store.DockerStrategyRecreate,
		Publish: []store.PublishedPort{
			{Host: 2525, Container: 25},
			{Host: 3478, Container: 3478, Proto: "udp", HostIP: "0.0.0.0"},
		}}})
	log, err := r.deploy(t, "smtp")
	if err != nil {
		t.Fatalf("deploy: %v\n%s", err, log)
	}
	calls := r.srv.CallsTo("POST /containers/create")
	if len(calls) != 1 {
		t.Fatalf("%d creates", len(calls))
	}
	var body map[string]any
	if err := json.Unmarshal(calls[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(body["HostConfig"].(map[string]any)["PortBindings"])
	want := `{"25/tcp":[{"HostIp":"127.0.0.1","HostPort":"2525"}],"3478/udp":[{"HostIp":"0.0.0.0","HostPort":"3478"}],"80/tcp":[{"HostIp":"127.0.0.1","HostPort":"3100"}]}`
	if string(got) != want {
		t.Errorf("PortBindings = %s\nquero      %s", got, want)
	}
	exposed, _ := json.Marshal(body["ExposedPorts"])
	if !strings.Contains(string(exposed), `"3478/udp"`) {
		t.Errorf("ExposedPorts = %s", exposed)
	}
	if !strings.Contains(log, "aberta para o mundo") || !strings.Contains(log, "UFW") {
		t.Errorf("o log precisa avisar do UFW:\n%s", log)
	}
}

func TestPublishedPortConflicts(t *testing.T) {
	r := newDockerRig(t)
	r.create(t, store.App{Name: "one", Port: 3100, Docker: store.DockerSpec{Strategy: "recreate",
		Publish: []store.PublishedPort{{Host: 2525, Container: 25}}}})
	if err := r.st.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5444}); err != nil {
		t.Skipf("sem como criar banco de teste: %v", err)
	}
	mk := func(port int, pub ...store.PublishedPort) store.App {
		return store.App{Name: "two", Runtime: store.RuntimeDocker, Port: port, Replicas: 1, Docker: store.DockerSpec{Source: "image", Image: "x", Publish: pub}}
	}
	for _, tc := range []struct {
		name string
		app  store.App
		sub  string
	}{
		{"livre", mk(3200, store.PublishedPort{Host: 2526, Container: 25}), ""},
		{"mesma porta e protocolo de outro app", mk(3200, store.PublishedPort{Host: 2525, Container: 25}), `já é publicada pelo app "one"`},
		{"mesma porta em UDP é outra", mk(3200, store.PublishedPort{Host: 2525, Container: 25, Proto: "udp"}), ""},
		{"porta de banco", mk(3200, store.PublishedPort{Host: 5444, Container: 25}), `do banco "pg"`},
		{"faixa de outro app", mk(3200, store.PublishedPort{Host: 3100, Container: 25}), `usada pelo app "one"`},
		{"faixa do próprio app", mk(3200, store.PublishedPort{Host: 3200, Container: 25}), "próprio app"},
		{"app novo em cima da porta publicada", mk(2525), `publicada pelo app "one"`},
	} {
		msg := r.d.PortConflict(tc.app)
		if tc.sub == "" && msg != "" || tc.sub != "" && !strings.Contains(msg, tc.sub) {
			t.Errorf("%s: %q, quero %q", tc.name, msg, tc.sub)
		}
	}
}
