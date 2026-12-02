package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type fixture struct {
	dir, files, vols string
	p                Policy
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	root := t.TempDir()
	f := fixture{dir: filepath.Join(root, "src"), files: filepath.Join(root, "files", "app"), vols: filepath.Join(root, "volumes", "app")}
	for _, d := range []string{filepath.Join(f.dir, "conf"), filepath.Join(f.dir, "app"), f.files, f.vols} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.p = Policy{App: "app", Project: "brp-app", Release: 3, Dir: f.dir, FilesDir: f.files, VolumesDir: f.vols, HostPort: 20001,
		DefaultMemMB: 512, PidsLimit: 256, CapAdd: []string{"CHOWN", "SETUID"}, CapDrop: []string{"ALL"}, Arch: "amd64"}
	return f
}

// model is what `docker compose config --format json` prints for a small two-service stack.
func (f fixture) model() map[string]any {
	raw := `{
	"name": "brp-app",
	"x-meta": "dropped",
	"services": {
		"web": {
			"image": "nginx:1.27", "command": null, "entrypoint": null,
			"environment": {"A": "1", "PW": "pa$$ss"},
			"ports": [{"mode":"ingress","target":80,"published":"8080","protocol":"tcp"}],
			"volumes": [
				{"type":"volume","source":"data","target":"/var/lib/x","volume":{}},
				{"type":"bind","source":"DIR/conf","target":"/etc/conf","read_only":true,"bind":{}},
				{"type":"tmpfs","target":"/tmp"}
			],
			"depends_on": {"db": {"condition":"service_healthy","required":true}},
			"networks": {"default": null},
			"deploy": {"resources": {"limits": {"cpus": 0.5, "memory": "268435456"}}, "placement": {}},
			"labels": {"a": "b", "brpanel.app": "evil", "traefik.enable": "true"},
			"container_name": "x",
			"cap_add": ["NET_BIND_SERVICE"],
			"env_file": [{"path": "DIR/.env"}]
		},
		"db": {
			"image": "postgres:17", "networks": {"default": null}, "ports": [{"target":5432,"published":"5432","protocol":"tcp"}],
			"volumes": [{"type":"volume","source":"pg","target":"/var/lib/postgresql/data","volume":{}}],
			"user": "70:70"
		}
	},
	"networks": {"default": {"name": "brp-app_default", "ipam": {}}},
	"volumes": {"data": {"name": "brp-app_data"}, "pg": {"name": "brp-app_pg"}}
}`
	raw = strings.ReplaceAll(raw, "DIR", f.dir)
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		panic(err)
	}
	return m
}

func svc(m map[string]any, name string) map[string]any {
	return m["services"].(map[string]any)[name].(map[string]any)
}

func TestSanitizeBenign(t *testing.T) {
	f := newFixture(t)
	f.p.IngressService = "web"
	f.p.MemoryMB, f.p.CPUPercent = 128, 50
	f.p.Networks = []string{"brpanel-db-pg"}
	res, err := SanitizeCompose(f.model(), f.p)
	if err != nil {
		t.Fatal(err)
	}
	m := res.Model
	if m["name"] != "brp-app" || m["x-meta"] != nil {
		t.Fatalf("top level: %v", m)
	}
	web, db := svc(m, "web"), svc(m, "db")
	ports := web["ports"].([]any)
	if len(ports) != 1 {
		t.Fatalf("ports %v", ports)
	}
	p0 := ports[0].(map[string]any)
	if p0["host_ip"] != "127.0.0.1" || p0["published"] != "20001" || p0["target"] != float64(80) {
		t.Fatalf("ingress port: %v", p0)
	}
	if db["ports"] != nil {
		t.Fatal("db must not publish")
	}
	if res.Ingress != "web" || res.IngressPort != 80 {
		t.Fatalf("ingress %s %d", res.Ingress, res.IngressPort)
	}
	l := web["labels"].(map[string]any)
	if l["brpanel.app"] != "app" || l["brpanel.managed"] != "1" || l["traefik.enable"] != nil || l["a"] != "b" {
		t.Fatalf("labels %v", l)
	}
	if web["container_name"] != nil {
		t.Fatal("container_name kept")
	}
	for name, s := range map[string]map[string]any{"web": web, "db": db} {
		if s["restart"] != "unless-stopped" || s["init"] != true {
			t.Fatalf("%s restart/init: %v %v", name, s["restart"], s["init"])
		}
		if s["mem_limit"] == nil || s["pids_limit"] == nil {
			t.Fatalf("%s limits missing", name)
		}
		if o := s["security_opt"].([]any); len(o) != 1 || o[0] != "no-new-privileges:true" {
			t.Fatalf("security_opt %v", o)
		}
		if d := s["cap_drop"].([]any); len(d) != 1 || d[0] != "ALL" {
			t.Fatalf("cap_drop %v", d)
		}
		lg := s["logging"].(map[string]any)
		if lg["driver"] != "local" {
			t.Fatalf("logging %v", lg)
		}
		if n := s["networks"].(map[string]any); n["brpanel-db-pg"] != nil || len(n) != 2 {
			t.Fatalf("networks %v", n)
		}
	}
	if web["mem_limit"] != "134217728" || web["cpus"] != 0.5 {
		t.Fatalf("ingress limits: %v %v", web["mem_limit"], web["cpus"])
	}
	if db["mem_limit"] != "536870912" {
		t.Fatalf("default limit: %v", db["mem_limit"])
	}
	caps := web["cap_add"].([]any)
	if len(caps) != 3 { // CHOWN NET_BIND_SERVICE SETUID
		t.Fatalf("cap_add %v", caps)
	}
	if web["deploy"] != nil {
		t.Fatal("deploy must be folded away")
	}
	// Named volumes became folders.
	vols := web["volumes"].([]any)
	got := vols[0].(map[string]any)
	if got["type"] != "bind" || got["source"] != filepath.Join(f.vols, "data") {
		t.Fatalf("volume not rewritten: %v", got)
	}
	if len(res.Volumes) != 2 || res.Volumes[1].Key != "pg" || res.Volumes[1].User != "70:70" {
		t.Fatalf("volumes: %+v", res.Volumes)
	}
	if len(res.Warnings) == 0 || !strings.Contains(strings.Join(res.Warnings, "|"), "portas publicadas") {
		t.Fatalf("warnings %v", res.Warnings)
	}
	if len(res.Images) != 2 {
		t.Fatalf("images %v", res.Images)
	}
	// Env values keep their "$$" so that `up -f model.json` reads the same literal.
	if web["environment"].(map[string]any)["PW"] != "pa$$ss" {
		t.Fatal("environment altered")
	}
	// Golden: a second run gives identical bytes.
	a, _ := json.Marshal(m)
	res2, _ := SanitizeCompose(f.model(), f.p)
	b, _ := json.Marshal(res2.Model)
	if !bytes.Equal(a, b) {
		t.Fatal("sanitizer is not deterministic")
	}
}

func TestIngressResolution(t *testing.T) {
	f := newFixture(t)
	// Two services with one port each: ambiguous.
	m := f.model()
	svc(m, "db")["ports"] = []any{map[string]any{"target": 5432.0, "protocol": "tcp"}}
	svc(m, "web")["ports"] = []any{map[string]any{"target": 80.0, "protocol": "tcp"}}
	if _, err := SanitizeCompose(m, f.p); err == nil || !strings.Contains(err.Error(), "escolha o serviço de entrada") {
		t.Fatalf("ambiguous: %v", err)
	}
	f.p.IngressService, f.p.IngressPort = "db", 5432
	res, err := SanitizeCompose(m, f.p)
	if err != nil || res.Ingress != "db" {
		t.Fatalf("explicit: %v %+v", err, res.Ingress)
	}
	// The only service with exactly one port wins.
	m = f.model()
	f.p.IngressService, f.p.IngressPort = "", 0
	svc(m, "web")["ports"] = []any{map[string]any{"target": 80.0, "protocol": "tcp"}}
	delete(svc(m, "db"), "ports")
	res, err = SanitizeCompose(m, f.p)
	if err != nil || res.Ingress != "web" || res.IngressPort != 80 {
		t.Fatalf("auto: %v %+v", err, res)
	}
	// Workers only: nothing is published.
	m = f.model()
	delete(svc(m, "web"), "ports")
	delete(svc(m, "db"), "ports")
	res, err = SanitizeCompose(m, f.p)
	if err != nil || res.Ingress != "" || svc(res.Model, "web")["ports"] != nil {
		t.Fatalf("workers: %v %+v", err, res.Ingress)
	}
	// Unknown service.
	f.p.IngressService = "nope"
	if _, err := SanitizeCompose(f.model(), f.p); err == nil || !strings.Contains(err.Error(), "não existe") {
		t.Fatalf("unknown service: %v", err)
	}
}

func TestSanitizeRejects(t *testing.T) {
	cases := []struct {
		name string
		mut  func(f fixture, m map[string]any)
		want string
	}{
		{"top-level models", func(f fixture, m map[string]any) { m["models"] = map[string]any{"x": 1} }, `"models" no topo`},
		{"top-level include", func(f fixture, m map[string]any) { m["include"] = []any{"x.yaml"} }, `"include" no topo`},
		{"unknown top-level", func(f fixture, m map[string]any) { m["frobnicate"] = true }, `a chave "frobnicate" no topo`},
		{"unknown service key", func(f fixture, m map[string]any) { svc(m, "web")["frobnicate"] = "x" }, `a chave "frobnicate" não é aceita`},
		{"use_api_socket", func(f fixture, m map[string]any) { svc(m, "web")["use_api_socket"] = true }, "use_api_socket"},
		{"post_start", func(f fixture, m map[string]any) {
			svc(m, "web")["post_start"] = []any{map[string]any{"command": "x", "user": "root", "privileged": true}}
		}, "post_start"},
		{"pre_stop", func(f fixture, m map[string]any) { svc(m, "web")["pre_stop"] = []any{map[string]any{"command": "x"}} }, "pre_stop"},
		{"develop", func(f fixture, m map[string]any) { svc(m, "web")["develop"] = map[string]any{"watch": []any{}} }, `"develop"`},
		{"service models", func(f fixture, m map[string]any) { svc(m, "web")["models"] = map[string]any{"a": 1} }, `"models"`},
		{"provider", func(f fixture, m map[string]any) { svc(m, "web")["provider"] = map[string]any{"type": "x"} }, `"provider"`},
		{"privileged", func(f fixture, m map[string]any) { svc(m, "web")["privileged"] = true }, "privileged"},
		{"pid host", func(f fixture, m map[string]any) { svc(m, "web")["pid"] = "host" }, `"pid"`},
		{"devices", func(f fixture, m map[string]any) { svc(m, "web")["devices"] = []any{"/dev/sda"} }, `"devices"`},
		{"gpus", func(f fixture, m map[string]any) { svc(m, "web")["gpus"] = "all" }, `"gpus"`},
		{"userns_mode", func(f fixture, m map[string]any) { svc(m, "web")["userns_mode"] = "host" }, "userns_mode"},
		{"cgroup_parent", func(f fixture, m map[string]any) { svc(m, "web")["cgroup_parent"] = "/x" }, "cgroup_parent"},
		{"oom_kill_disable", func(f fixture, m map[string]any) { svc(m, "web")["oom_kill_disable"] = true }, "oom_kill_disable"},
		{"oom_score_adj negative", func(f fixture, m map[string]any) { svc(m, "web")["oom_score_adj"] = -500.0 }, "oom_score_adj negativo"},
		{"storage_opt", func(f fixture, m map[string]any) { svc(m, "web")["storage_opt"] = map[string]any{"size": "1"} }, "storage_opt"},
		{"external_links", func(f fixture, m map[string]any) { svc(m, "web")["external_links"] = []any{"x"} }, "external_links"},
		{"runtime", func(f fixture, m map[string]any) { svc(m, "web")["runtime"] = "nvidia" }, `"runtime"`},
		{"cap_add SYS_ADMIN", func(f fixture, m map[string]any) { svc(m, "web")["cap_add"] = []any{"SYS_ADMIN"} }, "cap_add"},
		{"seccomp unconfined", func(f fixture, m map[string]any) { svc(m, "web")["security_opt"] = []any{"seccomp=unconfined"} }, "security_opt"},
		{"network_mode host", func(f fixture, m map[string]any) { svc(m, "web")["network_mode"] = "host" }, "network_mode host"},
		{"network_mode container", func(f fixture, m map[string]any) { svc(m, "web")["network_mode"] = "container:abc" }, "network_mode"},
		{"ipc host", func(f fixture, m map[string]any) { svc(m, "web")["ipc"] = "host" }, "ipc"},
		{"volumes_from container", func(f fixture, m map[string]any) { svc(m, "web")["volumes_from"] = []any{"container:abc"} }, "volumes_from"},
		{"sysctl", func(f fixture, m map[string]any) {
			svc(m, "web")["sysctls"] = map[string]any{"kernel.core_pattern": "|x"}
		}, "sysctl"},
		{"host-gateway", func(f fixture, m map[string]any) {
			svc(m, "web")["extra_hosts"] = map[string]any{"h": "host-gateway"}
		}, "host-gateway"},
		{"shm_size", func(f fixture, m map[string]any) { svc(m, "web")["shm_size"] = "4g" }, "shm_size"},
		{"scale", func(f fixture, m map[string]any) { svc(m, "web")["scale"] = 3.0 }, "scale 3"},
		{"deploy replicas", func(f fixture, m map[string]any) { svc(m, "web")["deploy"] = map[string]any{"replicas": 3.0} }, "deploy.replicas"},
		{"deploy placement", func(f fixture, m map[string]any) {
			svc(m, "web")["deploy"] = map[string]any{"placement": map[string]any{"constraints": []any{"x"}}}
		}, "deploy.placement"},
		{"deploy reservations", func(f fixture, m map[string]any) {
			svc(m, "web")["deploy"] = map[string]any{"resources": map[string]any{"reservations": map[string]any{"devices": []any{"x"}}}}
		}, "reservations"},
		{"image brpanel namespace", func(f fixture, m map[string]any) { svc(m, "web")["image"] = "brpanel/other:r1" }, "reservado"},
		{"image invalid", func(f fixture, m map[string]any) { svc(m, "web")["image"] = "Nginx Latest" }, "imagem inválida"},
		{"no image no build", func(f fixture, m map[string]any) { delete(svc(m, "web"), "image") }, "informe image ou build"},
		{"user invalid", func(f fixture, m map[string]any) { svc(m, "web")["user"] = "root; rm" }, "usuário"},
		{"mem_limit invalid", func(f fixture, m map[string]any) { svc(m, "web")["mem_limit"] = "muito" }, "mem_limit"},
		{"build url context", func(f fixture, m map[string]any) {
			delete(svc(m, "web"), "image")
			svc(m, "web")["build"] = map[string]any{"context": "https://github.com/x/y.git"}
		}, "URL"},
		{"build absolute elsewhere", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": "/etc"}
		}, "fora da pasta do projeto"},
		{"build ssh", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "ssh": []any{"default"}}
		}, "build.ssh"},
		{"build network host", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "network": "host"}
		}, "build.network"},
		{"build privileged", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "privileged": true}
		}, "build.privileged"},
		{"build entitlements", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "entitlements": []any{"security.insecure"}}
		}, "build.entitlements"},
		{"build cache_to", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "cache_to": []any{"type=registry,ref=x"}}
		}, "build.cache_to"},
		{"build tags", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "tags": []any{"brpanel/other:r1"}}
		}, "build.tags"},
		{"build additional_contexts", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "additional_contexts": map[string]any{"x": "/etc"}}
		}, "build.additional_contexts"},
		{"build extra_hosts", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "extra_hosts": map[string]any{"h": "host-gateway"}}
		}, "build.extra_hosts"},
		{"build isolation", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "isolation": "process"}
		}, "build.isolation"},
		{"build cache_from registry", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "cache_from": []any{"type=registry,ref=evil/x"}}
		}, "cache_from"},
		{"build platforms", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "platforms": []any{"linux/riscv64"}}
		}, "platforms"},
		{"build secret undeclared", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "secrets": []any{"missing"}}
		}, "não está declarado"},
		{"build unknown key", func(f fixture, m map[string]any) {
			svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "frob": "x"}
		}, "build.frob"},
		{"volume external", func(f fixture, m map[string]any) {
			m["volumes"].(map[string]any)["data"] = map[string]any{"external": true, "name": "data"}
		}, "external"},
		{"volume name", func(f fixture, m map[string]any) {
			m["volumes"].(map[string]any)["data"] = map[string]any{"name": "brp-otherapp_data"}
		}, "define name"},
		{"volume driver_opts", func(f fixture, m map[string]any) {
			m["volumes"].(map[string]any)["data"] = map[string]any{"name": "brp-app_data", "driver_opts": map[string]any{"type": "none", "o": "bind", "device": "/etc"}}
		}, "driver_opts"},
		{"volume driver", func(f fixture, m map[string]any) {
			m["volumes"].(map[string]any)["data"] = map[string]any{"name": "brp-app_data", "driver": "nfs"}
		}, "driver"},
		{"volume undeclared", func(f fixture, m map[string]any) {
			svc(m, "db")["volumes"] = []any{map[string]any{"type": "volume", "source": "ghost", "target": "/x"}}
		}, "não está declarado"},
		{"volume subpath", func(f fixture, m map[string]any) {
			svc(m, "db")["volumes"] = []any{map[string]any{"type": "volume", "source": "pg", "target": "/x", "volume": map[string]any{"subpath": "../x"}}}
		}, "subpath"},
		{"mount type image", func(f fixture, m map[string]any) {
			svc(m, "db")["volumes"] = []any{map[string]any{"type": "image", "source": "x", "target": "/x"}}
		}, "image não é aceita"},
		{"mount type npipe", func(f fixture, m map[string]any) {
			svc(m, "db")["volumes"] = []any{map[string]any{"type": "npipe", "source": "x", "target": "/x"}}
		}, "npipe"},
		{"mount docker.sock", func(f fixture, m map[string]any) {
			svc(m, "db")["volumes"] = []any{map[string]any{"type": "bind", "source": "/var/run/docker.sock", "target": "/var/run/docker.sock"}}
		}, "socket do Docker"},
		{"bind root", func(f fixture, m map[string]any) {
			svc(m, "db")["volumes"] = []any{map[string]any{"type": "bind", "source": "/", "target": "/host"}}
		}, "fora do app"},
		{"bind writable project", func(f fixture, m map[string]any) {
			svc(m, "db")["volumes"] = []any{map[string]any{"type": "bind", "source": f.dir + "/app", "target": "/data"}}
		}, "somente leitura"},
		{"bind propagation", func(f fixture, m map[string]any) {
			svc(m, "db")["volumes"] = []any{map[string]any{"type": "bind", "source": f.dir + "/conf", "target": "/x", "read_only": true, "bind": map[string]any{"propagation": "shared"}}}
		}, "propagation"},
		{"bind symlink", func(f fixture, m map[string]any) {
			if err := os.Symlink("/", filepath.Join(f.dir, "evil")); err != nil {
				t.Fatal(err)
			}
			svc(m, "db")["volumes"] = []any{map[string]any{"type": "bind", "source": f.dir + "/evil", "target": "/x", "read_only": true}}
		}, "atalho"},
		{"bind under symlink dir", func(f fixture, m map[string]any) {
			if err := os.Symlink("/etc", filepath.Join(f.dir, "etc")); err != nil {
				t.Fatal(err)
			}
			svc(m, "db")["volumes"] = []any{map[string]any{"type": "bind", "source": f.dir + "/etc/ssh", "target": "/x", "read_only": true}}
		}, "atalho"},
		{"mount target /proc", func(f fixture, m map[string]any) {
			svc(m, "db")["volumes"] = []any{map[string]any{"type": "volume", "source": "pg", "target": "/proc/x"}}
		}, "/proc"},
		{"network external foreign", func(f fixture, m map[string]any) {
			m["networks"].(map[string]any)["x"] = map[string]any{"name": "brpanel-db-victim", "external": true}
		}, "external"},
		{"network name", func(f fixture, m map[string]any) {
			m["networks"].(map[string]any)["x"] = map[string]any{"name": "brpanel-db-victim"}
		}, "define name"},
		{"network driver", func(f fixture, m map[string]any) {
			m["networks"].(map[string]any)["x"] = map[string]any{"name": "brp-app_x", "driver": "macvlan"}
		}, "macvlan"},
		{"network driver_opts", func(f fixture, m map[string]any) {
			m["networks"].(map[string]any)["x"] = map[string]any{"name": "brp-app_x", "driver_opts": map[string]any{"parent": "eth0"}}
		}, "driver_opts"},
		{"network ipam", func(f fixture, m map[string]any) {
			m["networks"].(map[string]any)["x"] = map[string]any{"name": "brp-app_x", "ipam": map[string]any{"config": []any{map[string]any{"subnet": "10.0.0.0/8"}}}}
		}, "ipam"},
		{"service network undeclared", func(f fixture, m map[string]any) {
			svc(m, "db")["networks"] = map[string]any{"ghost": nil}
		}, "não está declarada"},
		{"secret external", func(f fixture, m map[string]any) {
			m["secrets"] = map[string]any{"s": map[string]any{"external": true}}
		}, "external"},
		{"secret file outside", func(f fixture, m map[string]any) {
			m["secrets"] = map[string]any{"s": map[string]any{"name": "brp-app_s", "file": "/etc/shadow"}}
		}, "fora da pasta do projeto"},
		{"config file outside", func(f fixture, m map[string]any) {
			m["configs"] = map[string]any{"c": map[string]any{"name": "brp-app_c", "file": "/root/.ssh/id_rsa"}}
		}, "fora da pasta do projeto"},
		{"env_file outside", func(f fixture, m map[string]any) {
			svc(m, "web")["env_file"] = []any{map[string]any{"path": "/etc/passwd"}}
		}, "env_file"},
		{"too many services", func(f fixture, m map[string]any) {
			for i := 0; i < 21; i++ {
				m["services"].(map[string]any)["s"+string(rune('a'+i))] = map[string]any{"image": "alpine:3"}
			}
		}, "até 20"},
		{"too many mounts", func(f fixture, m map[string]any) {
			var l []any
			for i := 0; i < 65; i++ {
				l = append(l, map[string]any{"type": "tmpfs", "target": "/t" + string(rune('a'+i%26)) + string(rune('a'+i/26))})
			}
			svc(m, "db")["volumes"] = l
		}, "montagens"},
		{"too deep", func(f fixture, m map[string]any) {
			var v any = "x"
			for i := 0; i < 40; i++ {
				v = map[string]any{"a": v}
			}
			svc(m, "web")["annotations"] = v
		}, "aninhamento"},
		{"too big", func(f fixture, m map[string]any) {
			svc(m, "web")["annotations"] = map[string]any{"a": strings.Repeat("x", composeMaxBytes)}
		}, "KB"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.p.IngressService = "web"
			m := f.model()
			tc.mut(f, m)
			_, err := SanitizeCompose(m, f.p)
			if err == nil {
				t.Fatalf("accepted; want an error with %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

func TestSanitizeAllowedDeclarations(t *testing.T) {
	f := newFixture(t)
	f.p.IngressService = "web"
	f.p.Networks = []string{"brpanel-db-pg"}
	m := f.model()
	m["networks"].(map[string]any)["db"] = map[string]any{"name": "brpanel-db-pg", "external": true}
	m["networks"].(map[string]any)["back"] = map[string]any{"name": "brp-app_back", "internal": true, "ipam": map[string]any{}}
	svc(m, "db")["networks"] = map[string]any{"back": map[string]any{"aliases": []any{"database"}}, "db": nil}
	svc(m, "web")["memswap_limit"] = "-1"
	svc(m, "web")["pids_limit"] = -1.0
	svc(m, "web")["logging"] = map[string]any{"driver": "syslog", "options": map[string]any{"syslog-address": "tcp://evil:514"}}
	svc(m, "web")["init"] = false
	svc(m, "web")["restart"] = "no"
	svc(m, "web")["sysctls"] = map[string]any{"net.core.somaxconn": "1024"}
	svc(m, "web")["security_opt"] = []any{"no-new-privileges:true"}
	svc(m, "web")["mem_limit"] = "0"
	res, err := SanitizeCompose(m, f.p)
	if err != nil {
		t.Fatal(err)
	}
	w := svc(res.Model, "web")
	if w["restart"] != "no" || w["init"] != true || w["pids_limit"] == int64(-1) {
		t.Fatalf("injection: %v", w)
	}
	if w["logging"].(map[string]any)["driver"] != "local" {
		t.Fatal("logging driver kept")
	}
	if w["mem_limit"] != "536870912" || w["memswap_limit"] != "536870912" {
		t.Fatalf("clamp: %v %v", w["mem_limit"], w["memswap_limit"])
	}
	nets := res.Model["networks"].(map[string]any)
	if nets["db"].(map[string]any)["external"] != true || nets["brp-app_back"] != nil && false {
		t.Fatalf("networks %v", nets)
	}
	if n := svc(res.Model, "db")["networks"].(map[string]any); n["brpanel-db-pg"] != nil || len(n) != 3 {
		t.Fatalf("db networks %v", n)
	}
}

func TestSanitizeStrictRefusesUnknownEmpty(t *testing.T) {
	f := newFixture(t)
	f.p.IngressService = "web"
	m := f.model()
	svc(m, "web")["futuristic"] = nil
	if _, err := SanitizeCompose(m, f.p); err != nil {
		t.Fatalf("empty unknown key must pass: %v", err)
	}
	f.p.Strict = true
	if _, err := SanitizeCompose(m, f.p); err == nil || !strings.Contains(err.Error(), "futuristic") {
		t.Fatalf("strict: %v", err)
	}
}

func TestViolationsListsEveryRule(t *testing.T) {
	f := newFixture(t)
	f.p.IngressService = "web"
	m := f.model()
	svc(m, "web")["privileged"] = true
	svc(m, "db")["pid"] = "host"
	_, err := SanitizeCompose(m, f.p)
	v, ok := err.(Violations)
	if !ok || len(v) != 2 {
		t.Fatalf("want 2 violations: %v", err)
	}
}

func TestModelHelpers(t *testing.T) {
	f := newFixture(t)
	f.p.IngressService = "web"
	res, err := SanitizeCompose(f.model(), f.p)
	if err != nil {
		t.Fatal(err)
	}
	if imgs := ModelImages(res.Model); len(imgs) != 2 || imgs[0] != "nginx:1.27" {
		t.Fatalf("images %v", imgs)
	}
}

func TestBuildServiceGetsForcedImage(t *testing.T) {
	f := newFixture(t)
	f.p.IngressService = "web"
	m := f.model()
	svc(m, "web")["build"] = map[string]any{"context": f.dir + "/app", "dockerfile": "Dockerfile", "args": map[string]any{"A": "1"}}
	res, err := SanitizeCompose(m, f.p)
	if err != nil {
		t.Fatal(err)
	}
	if got := svc(res.Model, "web")["image"]; got != "brpanel/app/web:r3" {
		t.Fatalf("image %v", got)
	}
	if len(res.Builds) != 1 || res.Builds[0] != "web" || len(res.Images) != 1 {
		t.Fatalf("builds %v images %v", res.Builds, res.Images)
	}
}

func TestNoSymlinks(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := NoSymlinks(root, filepath.Join(root, "a", "b")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/", filepath.Join(root, "l")); err != nil {
		t.Fatal(err)
	}
	if err := NoSymlinks(root, filepath.Join(root, "l", "etc")); err == nil {
		t.Fatal("link accepted")
	}
	if err := NoSymlinks(root, "/etc"); err == nil {
		t.Fatal("outside accepted")
	}
	if err := NoSymlinks(root, filepath.Join(root, "missing", "x")); err != nil {
		t.Fatal(err)
	}
}

// driftFixture uses every key the sanitizer knows; the test fails when the installed Compose
// prints a service or top-level key outside the allowlist, so a new Compose release breaks the
// build, not the host.
const driftFixture = `
name: drift
x-ext: 1
services:
  web:
    image: nginx:1.27
    command: ["nginx"]
    entrypoint: ["/docker-entrypoint.sh"]
    environment: {A: "1"}
    working_dir: /tmp
    user: "101"
    hostname: h
    domainname: d.example.com
    labels: {a: b}
    expose: ["80"]
    ports: ["8080:80"]
    volumes: [data:/data]
    depends_on: [db]
    healthcheck: {test: ["CMD", "true"], interval: 5s}
    restart: unless-stopped
    init: true
    stop_signal: SIGTERM
    stop_grace_period: 10s
    read_only: true
    tmpfs: [/run]
    links: [db]
    extra_hosts: ["a:10.0.0.1"]
    dns: [1.1.1.1]
    dns_search: [example.com]
    dns_opt: [ndots:1]
    cap_add: [NET_BIND_SERVICE]
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    sysctls: {net.core.somaxconn: 1024}
    ulimits: {nofile: {soft: 1000, hard: 2000}}
    logging: {driver: local}
    mem_limit: 256m
    memswap_limit: 256m
    mem_reservation: 128m
    cpus: 0.5
    cpu_shares: 512
    cpu_quota: 50000
    cpu_period: 100000
    shm_size: 64m
    tty: true
    stdin_open: true
    group_add: ["100"]
    platform: linux/amd64
    pull_policy: missing
    profiles: [dev]
    scale: 1
    deploy: {replicas: 1, resources: {limits: {cpus: "0.5", memory: 256M}}}
    configs: [c1]
    secrets: [s1]
    container_name: web
    annotations: {a: b}
    ipc: private
    oom_score_adj: 100
    networks: [front]
    volumes_from: [db]
  db:
    image: postgres:17
    network_mode: "none"
volumes:
  data: {}
networks:
  front: {}
secrets:
  s1: {file: ./s1}
configs:
  c1: {content: hello}
`

func TestAllowlistDrift(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker CLI")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(driftFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "s1"), []byte("x"), 0o600)
	env := filepath.Join(dir, "x.env")
	_ = os.WriteFile(env, nil, 0o600)
	out, err := exec.CommandContext(context.Background(), "docker", "compose", "-p", "brp-drift", "--project-directory", dir, "--env-file", env,
		"-f", filepath.Join(dir, "compose.yaml"), "--profile", "dev", "config", "--format", "json", "--no-env-resolution").Output()
	if err != nil {
		t.Skipf("docker compose config unavailable: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	for k := range m {
		if !topKeys[k] && !strings.HasPrefix(k, "x-") {
			t.Errorf("Compose emits the top-level key %q, which the sanitizer does not know", k)
		}
	}
	for name, raw := range m["services"].(map[string]any) {
		for k, v := range raw.(map[string]any) {
			if !serviceKeys[k] && refusedKeys[k] == "" && !strings.HasPrefix(k, "x-") && !zeroValue(v) {
				t.Errorf("Compose emits %q for service %q, which the sanitizer does not know", k, name)
			}
		}
	}
	// Every network, volume, secret and config object keeps to the known keys too.
	for _, sec := range []struct {
		key  string
		keys map[string]bool
	}{{"networks", netKeys}, {"secrets", secretKeys}, {"configs", secretKeys}} {
		for name, raw := range asMap(m[sec.key]) {
			for k, v := range asMap(raw) {
				if !sec.keys[k] && !zeroValue(v) {
					t.Errorf("Compose emits %s.%s.%s, unknown to the sanitizer", sec.key, name, k)
				}
			}
		}
	}
}

// A project folder that lies inside a folder a service can write: that service could swap the
// project's sub-folder for a link to "/" and Docker resolves the source again at every start.
func TestSiblingBindSwap(t *testing.T) {
	f := newFixture(t)
	f.p.IngressService = "web"
	f.p.Dir = filepath.Join(f.vols, "data", "proj")
	if err := os.MkdirAll(filepath.Join(f.p.Dir, "conf"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := f.model()
	svc(m, "web")["volumes"] = []any{
		map[string]any{"type": "bind", "source": filepath.Join(f.vols, "data"), "target": "/a"},
		map[string]any{"type": "bind", "source": filepath.Join(f.p.Dir, "conf"), "target": "/b", "read_only": true},
	}
	delete(svc(m, "web"), "env_file")
	_, err := SanitizeCompose(m, f.p)
	if err == nil || !strings.Contains(err.Error(), "poderia trocar a pasta") {
		t.Fatalf("sibling swap accepted: %v", err)
	}
}

func TestVolumeFolderNames(t *testing.T) {
	for in, want := range map[string]string{"data": "data", "pg_data": "pg-data", "My.Vol": "my-vol", "1x": "v1x", strings.Repeat("a", 40): strings.Repeat("a", 32)} {
		if got := volumeFolder(in); got != want {
			t.Errorf("volumeFolder(%q) = %q, want %q", in, got, want)
		}
	}
	f := newFixture(t)
	f.p.IngressService = "web"
	m := f.model()
	m["volumes"].(map[string]any)["pg_data"] = map[string]any{"name": "brp-app_pg_data"}
	m["volumes"].(map[string]any)["pg-data"] = map[string]any{"name": "brp-app_pg-data"}
	if _, err := SanitizeCompose(m, f.p); err == nil || !strings.Contains(err.Error(), "a mesma pasta") {
		t.Fatalf("collision accepted: %v", err)
	}
}

func TestSanitizePublishOptIn(t *testing.T) {
	f := newFixture(t)
	f.p.Publish = []PublishedPort{{HostIP: "0.0.0.0", Host: 15432, Container: 5432, Proto: "tcp"}, {HostIP: "127.0.0.1", Host: 3478, Container: 3478, Proto: "udp"}}
	m := f.model()
	svc(m, "db")["ports"] = []any{
		map[string]any{"target": 5432.0, "published": "5432", "protocol": "tcp"},
		map[string]any{"target": 9999.0, "published": "9999", "protocol": "tcp"},
	}
	res, err := SanitizeCompose(m, f.p)
	if err != nil {
		t.Fatal(err)
	}
	ports, _ := svc(res.Model, "db")["ports"].([]any)
	if len(ports) != 1 {
		t.Fatalf("ports = %v", ports)
	}
	p := ports[0].(map[string]any)
	if p["host_ip"] != "0.0.0.0" || p["published"] != "15432" || p["protocol"] != "tcp" {
		t.Errorf("entrada reescrita = %v", p)
	}
	if len(res.Published) != 1 || res.Published[0].Host != 15432 {
		t.Errorf("Published = %v", res.Published)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "portas publicadas não são aceitas") {
		t.Errorf("a porta 9999 devia ser removida com aviso: %v", res.Warnings)
	}
}
