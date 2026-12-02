package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type dockerRT struct {
	t     *testing.T
	posts []url.Values
	paths []string
}

func (r *dockerRT) RoundTrip(req *http.Request) (*http.Response, error) {
	r.paths = append(r.paths, req.Method+" "+req.URL.RequestURI())
	body := ""
	status := 200
	hdr := http.Header{}
	switch {
	case req.Method == "GET" && strings.HasPrefix(req.URL.Path, "/api/docker/containers"):
		body = `[{"id":"abc","name":"web","image":"nginx:1","state":"running","status":"Up","managed":false,"ports":[{"host_ip":"0.0.0.0","host_port":8080,"container_port":80,"proto":"tcp","public":true}]},` +
			`{"id":"def","name":"brp-loja-r1-0","image":"brpanel/loja:r1","state":"running","status":"Up","managed":true,"kind":"app","owner":"loja","ports":[]}]`
	case req.Method == "GET" && req.URL.Path == "/api/docker/images":
		body = `[{"id":"i1","tags":["brpanel/loja:r1"],"size":1048576,"created":1700000000,"containers":0,"protected":true}]`
	case req.Method == "GET" && req.URL.Path == "/api/docker/df":
		body = `{"images_bytes":2097152,"images":2,"volumes_bytes":0,"volumes":0,"build_cache_bytes":1024,"disk_free_bytes":1073741824,"disk_total_bytes":10737418240,"prune_mode":"weekly","prune_hours":168}`
	case req.Method == "POST" && req.URL.Path == "/docker/prune":
		_ = req.ParseForm()
		r.posts = append(r.posts, req.PostForm)
		status = http.StatusSeeOther
		hdr.Set("Location", "/docker?msg="+url.QueryEscape("Limpeza concluída: nada a limpar."))
	default:
		status = 404
	}
	return &http.Response{StatusCode: status, Header: hdr, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}

func runDocker(t *testing.T, rt http.RoundTripper, args ...string) (int, string, string) {
	t.Helper()
	var o, e bytes.Buffer
	code := RunWith(rt, args, strings.NewReader(""), &o, &e)
	return code, o.String(), e.String()
}

func TestDockerObjectCommands(t *testing.T) {
	rt := &dockerRT{t: t}
	code, out, errs := runDocker(t, rt, "docker", "ps")
	if code != 0 || !strings.Contains(out, "web") || !strings.Contains(out, "PÚBLICA") || !strings.Contains(out, "app loja") || !strings.Contains(out, "AVISO") {
		t.Errorf("docker ps: %d %q %q", code, out, errs)
	}
	if got := rt.paths[0]; !strings.Contains(got, "all=0") {
		t.Errorf("sem --all deve pedir só os que rodam: %s", got)
	}
	code, _, _ = runDocker(t, rt, "docker", "ps", "--all")
	if code != 0 || strings.Contains(rt.paths[1], "all=0") {
		t.Errorf("--all: %v", rt.paths)
	}
	code, out, _ = runDocker(t, rt, "docker", "images")
	if code != 0 || !strings.Contains(out, "versão de app") {
		t.Errorf("docker images: %d %q", code, out)
	}
	code, out, _ = runDocker(t, rt, "docker", "df")
	if code != 0 || !strings.Contains(out, "semanal") || !strings.Contains(out, "nunca") {
		t.Errorf("docker df: %d %q", code, out)
	}
}

func TestDockerPruneCommand(t *testing.T) {
	rt := &dockerRT{t: t}
	// Danger: needs --yes, and a scope.
	if code, _, errs := runDocker(t, rt, "docker", "prune", "--images"); code != 2 || !strings.Contains(errs, "--yes") {
		t.Errorf("sem --yes: %d %q", code, errs)
	}
	if code, _, errs := runDocker(t, rt, "docker", "prune", "--yes"); code != 2 || !strings.Contains(errs, "diga o que limpar") {
		t.Errorf("sem escopo: %d %q", code, errs)
	}
	if len(rt.posts) != 0 {
		t.Fatalf("nada deveria ter sido enviado: %v", rt.posts)
	}
	code, out, errs := runDocker(t, rt, "docker", "prune", "--images", "--cache", "--yes")
	if code != 0 || !strings.HasPrefix(out, "OK:") {
		t.Fatalf("prune: %d %q %q", code, out, errs)
	}
	if got := strings.Join(rt.posts[0]["scope"], ","); !strings.Contains(got, "images") || !strings.Contains(got, "cache") || rt.posts[0].Get("confirm") != "" {
		t.Errorf("form: %v", rt.posts[0])
	}
	runDocker(t, rt, "docker", "prune", "--volumes", "--yes")
	if last := rt.posts[len(rt.posts)-1]; last.Get("confirm") != "1" || strings.Join(last["scope"], ",") != "volumes" {
		t.Errorf("volumes: %v", last)
	}
}
