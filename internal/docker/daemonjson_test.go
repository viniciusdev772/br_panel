package docker

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func parse(t *testing.T, b []byte) map[string]any {
	t.Helper()
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("json inválido: %v\n%s", err, b)
	}
	return m
}

func TestMergeDaemonConfigEmptyAddsEverything(t *testing.T) {
	w := WantedDaemonConfig(DaemonOpts{KeepGB: 5, Pool: netip.MustParsePrefix("10.200.0.0/16")})
	got, changes, err := MergeDaemonConfig(nil, w)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"builder", "default-address-pools", "default-ulimits", "live-restore", "log-driver", "log-opts"}
	if !reflect.DeepEqual(changes, want) {
		t.Errorf("changes = %v", changes)
	}
	m := parse(t, got)
	if m["live-restore"] != true || m["log-driver"] != "local" {
		t.Errorf("faltam chaves: %v", m)
	}
	pools := m["default-address-pools"].([]any)[0].(map[string]any)
	if pools["base"] != "10.200.0.0/16" || pools["size"].(float64) != 24 {
		t.Errorf("pool = %v", pools)
	}
}

func TestMergeDaemonConfigKeepsAdminKeysAndIsIdempotent(t *testing.T) {
	existing := []byte(`{"log-driver":"json-file","live-restore":false,"builder":{"gc":{"enabled":false},"other":1},"data-root":"/dados","big":12345678901234567890}`)
	got, changes, err := MergeDaemonConfig(existing, WantedDaemonConfig(DaemonOpts{KeepGB: 5}))
	if err != nil {
		t.Fatal(err)
	}
	m := parse(t, got)
	if m["live-restore"] != false || m["log-driver"] != "json-file" || m["data-root"] != "/dados" {
		t.Errorf("o painel não pode sobrescrever o admin: %v", m)
	}
	gc := m["builder"].(map[string]any)["gc"].(map[string]any)
	if gc["enabled"] != false {
		t.Errorf("builder.gc do admin foi trocado: %v", gc)
	}
	if gc["defaultKeepStorage"] != "5GB" {
		t.Errorf("a chave que faltava dentro de builder.gc deveria entrar: %v", gc)
	}
	if !strings.Contains(string(got), "12345678901234567890") {
		t.Errorf("número grande foi alterado: %s", got)
	}
	for _, c := range changes {
		if c == "live-restore" || c == "log-driver" {
			t.Errorf("mudança indevida: %v", changes)
		}
	}
	again, ch2, err := MergeDaemonConfig(got, WantedDaemonConfig(DaemonOpts{KeepGB: 5}))
	if err != nil || len(ch2) != 0 || string(again) != string(got) {
		t.Errorf("segunda passada deveria ser vazia: %v %v", ch2, err)
	}
}

func TestMergeDaemonConfigNothingToDoKeepsBytes(t *testing.T) {
	src := []byte("{  \"live-restore\": true, \"log-driver\": \"local\", \"log-opts\": {\"max-size\": \"1m\"},\n \"default-ulimits\": {\"nofile\": {}} }")
	got, changes, err := MergeDaemonConfig(src, WantedDaemonConfig(DaemonOpts{}))
	if err != nil || len(changes) != 0 || string(got) != string(src) {
		t.Errorf("arquivo completo não deve ser reescrito: %v %v %q", changes, err, got)
	}
}

func TestMergeDaemonConfigInvalidJSON(t *testing.T) {
	for _, bad := range []string{`{"a":`, `[]`, `{"a":1} {"b":2}`, `nope`} {
		if _, _, err := MergeDaemonConfig([]byte(bad), WantedDaemonConfig(DaemonOpts{})); err == nil {
			t.Errorf("%q deveria dar erro", bad)
		}
	}
}

func TestMergeDaemonConfigSkipsLogOptsForOtherDrivers(t *testing.T) {
	got, _, err := MergeDaemonConfig([]byte(`{"log-driver":"syslog"}`), WantedDaemonConfig(DaemonOpts{}))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := parse(t, got)["log-opts"]; ok {
		t.Error("log-opts do json-file não podem ir para o driver syslog")
	}
}

func TestMergeDaemonConfigMirrorOptIn(t *testing.T) {
	got, _, _ := MergeDaemonConfig(nil, WantedDaemonConfig(DaemonOpts{}))
	if _, ok := parse(t, got)["registry-mirrors"]; ok {
		t.Error("o espelho é opcional")
	}
	got, ch, _ := MergeDaemonConfig(nil, WantedDaemonConfig(DaemonOpts{Mirror: true}))
	if m := parse(t, got)["registry-mirrors"]; m == nil {
		t.Error("espelho pedido não entrou")
	}
	found := false
	for _, c := range ch {
		found = found || c == "registry-mirrors"
	}
	if !found {
		t.Errorf("changes = %v", ch)
	}
}

func TestClassifyChanges(t *testing.T) {
	rel, res := ClassifyChanges([]string{"builder.gc", "default-address-pools", "live-restore", "log-driver", "log-opts", "registry-mirrors", "max-concurrent-downloads"})
	if !reflect.DeepEqual(rel, []string{"live-restore", "registry-mirrors", "max-concurrent-downloads"}) {
		t.Errorf("reload = %v", rel)
	}
	if !reflect.DeepEqual(res, []string{"builder.gc", "default-address-pools", "log-driver", "log-opts"}) {
		t.Errorf("restart = %v", res)
	}
}

func TestPickPool(t *testing.T) {
	p, ok := PickPool(nil)
	if !ok || p.String() != "10.200.0.0/16" {
		t.Fatalf("p = %v", p)
	}
	used := []netip.Prefix{
		netip.MustParsePrefix("10.200.5.0/24"), // inside the first candidate
		netip.MustParsePrefix("10.0.0.0/8"),    // a route for the whole 10/8 would block everything
	}
	if _, ok := PickPool(used); ok {
		t.Error("10.0.0.0/8 ocupa todos os candidatos")
	}
	p, ok = PickPool(used[:1])
	if !ok || p.String() != "10.201.0.0/16" {
		t.Errorf("deveria pular o bloco ocupado: %v", p)
	}
	// the default route and an unrelated /24 change nothing
	p, _ = PickPool([]netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("192.168.1.0/24")})
	if p.String() != "10.200.0.0/16" {
		t.Errorf("p = %v", p)
	}
	for _, c := range poolCandidates() {
		if !c.Addr().IsPrivate() {
			t.Errorf("faixa pública: %v", c)
		}
	}
}

func TestParseProcRoutes(t *testing.T) {
	text := "Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT\n" +
		"eth0\t00000000\t0100A8C0\t0003\t0\t0\t0\t00000000\t0\t0\t0\n" +
		"eth0\t0000A8C0\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n" +
		"docker0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0\n"
	got := ParseProcRoutes(text)
	if len(got) != 2 || got[0].String() != "192.168.0.0/16" || got[1].String() != "172.17.0.0/16" {
		t.Errorf("got = %v", got)
	}
}

func TestDaemonApplyBackupAndValidate(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	dockerd := filepath.Join(dir, "dockerd")
	script := "#!/bin/sh\necho \"dockerd $@\" >> " + calls + "\ncase \"$(cat ${2#--config-file=})\" in *ruim*) echo 'invalid' >&2; exit 1;; esac\n"
	if err := os.WriteFile(dockerd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "etc", "daemon.json")
	a := DaemonApply{Path: path, Dockerd: dockerd, Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }}

	if bk, err := a.Write(context.Background(), []byte(`{"a":1}`)); err != nil || bk != "" {
		t.Fatalf("primeira escrita: %q %v", bk, err)
	}
	bk, err := a.Write(context.Background(), []byte(`{"a":2}`))
	if err != nil || !strings.HasSuffix(bk, "daemon.json.brpanel-20260102-030405") {
		t.Fatalf("backup = %q %v", bk, err)
	}
	if b, _ := os.ReadFile(bk); string(b) != `{"a":1}` {
		t.Errorf("backup = %s", b)
	}
	if b, _ := os.ReadFile(path); string(b) != `{"a":2}` {
		t.Errorf("daemon.json = %s", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o644 {
		t.Errorf("modo = %v", fi.Mode())
	}
	// invalid config: nothing written
	if _, err := a.Write(context.Background(), []byte(`{"ruim":1}`)); err == nil {
		t.Fatal("configuração inválida deveria falhar")
	}
	if b, _ := os.ReadFile(path); string(b) != `{"a":2}` {
		t.Errorf("arquivo foi alterado apesar do erro: %s", b)
	}
	if _, err := os.Stat(path + ".brpanel-tmp"); err == nil {
		t.Error("sobrou arquivo temporário")
	}
	if c, _ := os.ReadFile(calls); !strings.Contains(string(c), "--validate --config-file=") {
		t.Errorf("calls = %s", c)
	}
}

// dockerd --validate only exists since Docker 23.0: an older daemon is told apart from a refusal.
func TestDaemonApplyOldDockerdWithoutValidate(t *testing.T) {
	dir := t.TempDir()
	dockerd := filepath.Join(dir, "dockerd")
	if err := os.WriteFile(dockerd, []byte("#!/bin/sh\necho 'unknown flag: --validate' >&2\nexit 125\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "daemon.json")
	_, err := DaemonApply{Path: path, Dockerd: dockerd}.Write(context.Background(), []byte(`{"a":1}`))
	if err == nil || !strings.Contains(err.Error(), "anterior ao 23") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("o arquivo foi gravado sem validação")
	}
}
