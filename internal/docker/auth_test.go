package docker_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

func TestParseRef(t *testing.T) {
	cases := []struct {
		in                                 string
		host, repo, tag, digest, canonical string
		wantErr                            bool
	}{
		{in: "nginx", host: "docker.io", repo: "library/nginx", canonical: "docker.io/library/nginx"},
		{in: "nginx:1.27", host: "docker.io", repo: "library/nginx", tag: "1.27", canonical: "docker.io/library/nginx:1.27"},
		{in: "bitnami/redis:7", host: "docker.io", repo: "bitnami/redis", tag: "7", canonical: "docker.io/bitnami/redis:7"},
		{in: "docker.io/library/alpine:3.20", host: "docker.io", repo: "library/alpine", tag: "3.20", canonical: "docker.io/library/alpine:3.20"},
		{in: "index.docker.io/team/app", host: "docker.io", repo: "team/app", canonical: "docker.io/team/app"},
		{in: "ghcr.io/owner/app:v1", host: "ghcr.io", repo: "owner/app", tag: "v1", canonical: "ghcr.io/owner/app:v1"},
		{in: "registry.example.com:5000/a/b/c:t", host: "registry.example.com:5000", repo: "a/b/c", tag: "t", canonical: "registry.example.com:5000/a/b/c:t"},
		{in: "localhost/app", host: "localhost", repo: "app", canonical: "localhost/app"},
		{in: "localhost:5000/app:1", host: "localhost:5000", repo: "app", tag: "1", canonical: "localhost:5000/app:1"},
		{in: "GHCR.IO/owner/app", host: "ghcr.io", repo: "owner/app", canonical: "ghcr.io/owner/app"},
		{in: "app@sha256:" + strings.Repeat("a", 64), host: "docker.io", repo: "library/app", digest: "sha256:" + strings.Repeat("a", 64),
			canonical: "docker.io/library/app@sha256:" + strings.Repeat("a", 64)},
		{in: "ghcr.io/o/a:1@sha256:" + strings.Repeat("b", 64), host: "ghcr.io", repo: "o/a", tag: "1", digest: "sha256:" + strings.Repeat("b", 64),
			canonical: "ghcr.io/o/a:1@sha256:" + strings.Repeat("b", 64)},
		{in: "", wantErr: true},
		{in: "  ", wantErr: true},
		{in: "ghcr.io/", wantErr: true},
	}
	for _, c := range cases {
		r, err := docker.ParseRef(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("ParseRef(%q) should fail", c.in)
			}
			continue
		}
		if err != nil || r.Host != c.host || r.Repo != c.repo || r.Tag != c.tag || r.Digest != c.digest || r.String() != c.canonical {
			t.Errorf("ParseRef(%q) = %+v, %v (%s)", c.in, r, err, r.String())
		}
	}
}

func TestAuthHeader(t *testing.T) {
	if (docker.Auth{}).Header() != "" || (docker.Auth{Server: "ghcr.io"}).Header() != "" {
		t.Fatal("an empty credential must yield no header")
	}
	decode := func(h string) map[string]string {
		b, err := base64.URLEncoding.DecodeString(h)
		if err != nil {
			t.Fatalf("header is not base64url: %v", err)
		}
		m := map[string]string{}
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := decode(docker.Auth{Server: "ghcr.io", Username: "me", Password: "pw+/="}.Header())
	if m["username"] != "me" || m["password"] != "pw+/=" || m["serveraddress"] != "ghcr.io" {
		t.Fatalf("header = %v", m)
	}
	for _, hub := range []string{"docker.io", "index.docker.io", "registry-1.docker.io", "https://index.docker.io/v1/"} {
		m := decode(docker.Auth{Server: hub, Username: "u", Password: "p"}.Header())
		if m["serveraddress"] != "https://index.docker.io/v1/" {
			t.Errorf("hub spelling %q -> %v", hub, m)
		}
	}
	m = decode(docker.Auth{Server: "ecr.example.com", IdentityToken: "tok"}.Header())
	if m["identitytoken"] != "tok" || m["password"] != "" {
		t.Fatalf("identity token header = %v", m)
	}
}

func TestAuthFor(t *testing.T) {
	regs := []docker.Registry{
		{Name: "hub", Server: "https://index.docker.io/v1/", Username: "hubuser", Password: "hubpw"},
		{Name: "gh", Server: "ghcr.io", Username: "ghuser", Password: "ghpw"},
		{Name: "priv", Server: "registry.example.com:5000", Username: "pu", Password: "pp"},
	}
	cases := []struct {
		ref  string
		want string // username, "" = no credential
	}{
		{"nginx", "hubuser"},
		{"library/nginx:1", "hubuser"},
		{"docker.io/team/app", "hubuser"},
		{"registry-1.docker.io/team/app", "hubuser"},
		{"ghcr.io/owner/app:v1", "ghuser"},
		{"GHCR.IO/owner/app", "ghuser"},
		{"registry.example.com:5000/a/b", "pu"},
		{"registry.example.com/a/b", ""},      // another port is another registry
		{"evil.ghcr.io.attacker.net/o/a", ""}, // a lookalike host never gets the credential
		{"ghcr.io.attacker.net/o/a", ""},
		{"quay.io/o/a", ""},
		{"", ""},
	}
	for _, c := range cases {
		a := docker.AuthFor(c.ref, regs)
		got := ""
		if a != nil {
			got = a.Username
		}
		if got != c.want {
			t.Errorf("AuthFor(%q) user = %q, want %q", c.ref, got, c.want)
		}
	}
	if docker.AuthFor("nginx", nil) != nil {
		t.Fatal("no registries, no credential")
	}
}

func TestPullSendsAuthOnlyWhenGiven(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddRemoteImage("ghcr.io/o/app:1", dockertest.ImageSpec{})
	srv.AddRemoteImage("alpine:3", dockertest.ImageSpec{})
	dk := srv.Client()
	ctx := context.Background()
	var log strings.Builder
	if err := dk.PullImage(ctx, "ghcr.io/o/app:1", &docker.Auth{Server: "ghcr.io", Username: "u", Password: "p"}, &log); err != nil {
		t.Fatal(err)
	}
	if err := dk.PullImage(ctx, "alpine:3", nil, nil); err != nil {
		t.Fatal(err)
	}
	calls := srv.CallsTo("POST /images/create")
	if len(calls) != 2 {
		t.Fatalf("calls = %d", len(calls))
	}
	if calls[0].Header.Get("X-Registry-Auth") == "" || calls[1].Header.Get("X-Registry-Auth") != "" {
		t.Fatalf("auth headers: %q / %q", calls[0].Header.Get("X-Registry-Auth"), calls[1].Header.Get("X-Registry-Auth"))
	}
	if calls[0].Query.Get("fromImage") != "ghcr.io/o/app" || calls[0].Query.Get("tag") != "1" {
		t.Fatalf("query = %v", calls[0].Query)
	}
	if calls[1].Query.Get("fromImage") != "docker.io/library/alpine" || calls[1].Query.Get("tag") != "3" {
		t.Fatalf("hub query = %v", calls[1].Query)
	}
	if !strings.Contains(log.String(), "Pull complete") || strings.Contains(log.String(), "Downloading") {
		t.Fatalf("progress log:\n%s", log.String())
	}
	if ok, _ := dk.ImageExists(ctx, "ghcr.io/o/app:1"); !ok {
		t.Fatal("pulled image not present")
	}
}

func TestPullVariants(t *testing.T) {
	srv := dockertest.New(t)
	digest := "sha256:" + strings.Repeat("c", 64)
	srv.AddRemoteImage("ghcr.io/o/app@"+digest, dockertest.ImageSpec{})
	srv.AddRemoteImage("untagged:latest", dockertest.ImageSpec{})
	dk := srv.Client()
	ctx := context.Background()
	if err := dk.PullImage(ctx, "ghcr.io/o/app@"+digest, nil, nil); err != nil {
		t.Fatal(err)
	}
	if q := srv.CallsTo("POST /images/create")[0].Query; q.Get("fromImage") != "ghcr.io/o/app@"+digest || q.Has("tag") {
		t.Fatalf("digest pull query = %v", q)
	}
	if err := dk.PullImage(ctx, "untagged", nil, nil); err != nil {
		t.Fatal(err)
	}
	if q := srv.CallsTo("POST /images/create")[1].Query; q.Get("tag") != "latest" {
		t.Fatalf("untagged pull must ask for latest: %v", q)
	}
}

func TestPullInBandErrors(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	ctx := context.Background()

	err := dk.PullImage(ctx, "private/nothing:1", nil, nil)
	var pe *docker.PullError
	if !errors.As(err, &pe) || !strings.Contains(pe.Message, "pull access denied") || pe.Ref != "private/nothing:1" {
		t.Fatalf("in-band error = %#v", err)
	}
	if docker.IsRateLimited(err) {
		t.Fatal("access denied is not a rate limit")
	}

	err = dk.PullImage(ctx, "ratelimited/app:1", nil, nil)
	if !errors.As(err, &pe) || !docker.IsRateLimited(err) {
		t.Fatalf("rate limit err = %v", err)
	}
	// the same condition as a plain HTTP 429 (abuse limit)
	srv.FailNext("POST /images/create", 429, "Too Many Requests")
	if err := dk.PullImage(ctx, "alpine:3", nil, nil); !docker.IsRateLimited(err) {
		t.Fatalf("429 err = %v", err)
	}
	if docker.IsRateLimited(nil) || docker.IsRateLimited(errors.New("other")) {
		t.Fatal("IsRateLimited false positives")
	}
}

func TestImageConfigHelpers(t *testing.T) {
	srv := dockertest.New(t)
	srv.AddImage("web:1", dockertest.ImageSpec{ExposedPorts: []string{"9000/udp", "8080/tcp", "443/tcp"}, Volumes: []string{"/data"},
		Healthcheck: []string{"CMD-SHELL", "true"}, User: "node"})
	srv.AddImage("plain:1", dockertest.ImageSpec{Healthcheck: []string{"NONE"}})
	dk := srv.Client()
	ctx := context.Background()
	i, err := dk.InspectImage(ctx, "web:1")
	if err != nil {
		t.Fatal(err)
	}
	if i.Config.FirstTCPPort() != 443 || !i.Config.HasHealthcheck() || i.Config.User != "node" || len(i.Config.Volumes) != 1 {
		t.Fatalf("config = %+v", i.Config)
	}
	p, _ := dk.InspectImage(ctx, "plain:1")
	if p.Config.FirstTCPPort() != 0 || p.Config.HasHealthcheck() {
		t.Fatalf("plain config = %+v", p.Config)
	}
}
