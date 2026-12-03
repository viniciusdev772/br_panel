package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFirewallValidate(t *testing.T) {
	for name, p := range map[string]FWPolicy{
		"porta zero":       {Ports: []int{0}},
		"porta negativa":   {Ports: []int{-1}},
		"porta enorme":     {Ports: []int{70000}},
		"docker inválida":  {DockerPorts: []int{65536}},
		"udp inválida":     {WGPort: 99999},
		"udp negativa":     {WGPort: -5},
		"listas gigantes":  {Ports: make([]int, maxFWPorts+1)},
		"docker gigantes":  {DockerPorts: make([]int, maxFWPorts+1)},
		"porta sem número": {Ports: []int{1, 2, 0}},
	} {
		if err := p.Validate(); err == nil {
			t.Errorf("%s: aceita", name)
		}
	}
	if err := (FWPolicy{WGPort: 51820, Ports: []int{3001, 5432}, DockerPorts: []int{8080}}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestRenderNFTNeverClosesSSH(t *testing.T) {
	p := FWPolicy{WGPort: 51820, Ports: []int{5432, 3001, 3001, 22}, DockerPorts: []int{8080}}.Normalize()
	out := p.RenderNFT()
	lines := strings.Split(out, "\n")
	ssh := -1
	for i, l := range lines {
		l = strings.TrimSpace(l)
		if l == "tcp dport 22 accept" && ssh < 0 {
			ssh = i
		}
		if strings.Contains(l, "drop") {
			if ssh < 0 || ssh > i {
				t.Errorf("drop antes de liberar a 22: %q", l)
			}
			if !strings.HasPrefix(l, `iifname "brpanel"`) {
				t.Errorf("drop fora da interface brpanel: %q", l)
			}
		}
		if strings.HasPrefix(l, "policy") || strings.Contains(l, "policy drop") || strings.Contains(l, "policy reject") {
			t.Errorf("política restritiva: %q", l)
		}
	}
	if ssh < 0 {
		t.Fatal("sem regra para a 22")
	}
	for _, want := range []string{"udp dport 51820 accept", `iifname "brpanel" tcp dport { 22, 3001, 5432 } accept`, "{ 8080 } accept", "delete table inet brpanel", "policy accept"} {
		if !strings.Contains(out, want) {
			t.Errorf("faltou %q em:\n%s", want, out)
		}
	}
	// No ports at all: no empty set (a syntax error in nft).
	empty := FWPolicy{}.RenderNFT()
	if strings.Contains(empty, "{  }") || strings.Contains(empty, "{ }") || strings.Contains(empty, "tcp dport {") || strings.Contains(empty, "proto-dst {") {
		t.Errorf("conjunto vazio:\n%s", empty)
	}
}

func TestRenderIPTables(t *testing.T) {
	out := FWPolicy{WGPort: 51820, Ports: []int{3001}, DockerPorts: []int{8080}}.RenderIPTables()
	ssh := strings.Index(out, "--dport 22 -j ACCEPT")
	drop := strings.Index(out, "-A BRPANEL-IN -j DROP")
	ret := strings.Index(out, "-A BRPANEL-IN ! -i brpanel -j RETURN")
	if ssh < 0 || drop < 0 || ret < 0 || !(ssh < ret && ret < drop) {
		t.Errorf("ordem das regras:\n%s", out)
	}
	for _, want := range []string{"-p udp --dport 51820 -j ACCEPT", "-p tcp --dport 3001 -j ACCEPT", "--ctorigdstport 8080 -j RETURN", "COMMIT"} {
		if !strings.Contains(out, want) {
			t.Errorf("faltou %q", want)
		}
	}
}

func TestUFWCommands(t *testing.T) {
	cmds := UFWCommands(FWPolicy{WGPort: 51821, Ports: []int{22, 3001}}, FWPolicy{WGPort: 51820, Ports: []int{3001, 3002, 22}})
	var all []string
	for _, c := range cmds {
		all = append(all, strings.Join(c, " "))
	}
	text := strings.Join(all, "\n")
	for _, bad := range []string{"deny", "reject", "enable", "reset", "disable", "port 22 "} {
		if strings.Contains(text, bad) {
			t.Errorf("comando perigoso %q em:\n%s", bad, text)
		}
	}
	for _, want := range []string{
		"--force delete allow in on brpanel to any port 3002 proto tcp",
		"--force delete allow in to any port 51820 proto udp",
		"allow in on brpanel to any port 3001 proto tcp comment brpanel",
		"allow in to any port 51821 proto udp comment brpanel",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("faltou %q em:\n%s", want, text)
		}
	}
}

type fwRun struct {
	calls []string
	stdin map[string]string
	have  map[string]bool
	ufw   string
	fail  string
}

func (f *fwRun) run(_ context.Context, stdin, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	if f.stdin == nil {
		f.stdin = map[string]string{}
	}
	f.stdin[line] = stdin
	if f.fail != "" && strings.HasPrefix(line, f.fail) {
		return "", errors.New("recusado")
	}
	if line == "ufw status" {
		return f.ufw, nil
	}
	return "", nil
}

func (f *fwRun) look(n string) (string, error) {
	if f.have[n] {
		return "/usr/sbin/" + n, nil
	}
	return "", errors.New("não achei")
}

func TestFirewallApply(t *testing.T) {
	pol := FWPolicy{WGPort: 51820, Ports: []int{3001}}
	t.Run("nft e ufw ativo", func(t *testing.T) {
		f := &fwRun{have: map[string]bool{"nft": true, "ufw": true}, ufw: "Status: active\n"}
		dir := t.TempDir()
		rep, err := fwSetup{dir: dir, run: f.run, lookPath: f.look}.apply(context.Background(), pol)
		if err != nil || rep.Backend != "nft" || !rep.UFW {
			t.Fatalf("%+v %v", rep, err)
		}
		if f.calls[0] != "nft -c -f -" || f.calls[1] != "nft -f -" || !strings.Contains(f.stdin["nft -f -"], "table inet brpanel") {
			t.Errorf("chamadas: %v", f.calls)
		}
		if _, err := os.Stat(filepath.Join(dir, "brpanel.firewall.json")); err != nil {
			t.Error("o estado não foi guardado")
		}
		// A second call with a smaller policy deletes the stale ufw rule.
		f.calls = nil
		if _, err := (fwSetup{dir: dir, run: f.run, lookPath: f.look}).apply(context.Background(), FWPolicy{WGPort: 51820}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(f.calls, "\n"), "ufw --force delete allow in on brpanel to any port 3001 proto tcp") {
			t.Errorf("regra velha do ufw ficou: %v", f.calls)
		}
	})
	t.Run("ufw inativo não é tocado", func(t *testing.T) {
		f := &fwRun{have: map[string]bool{"nft": true, "ufw": true}, ufw: "Status: inactive\n"}
		rep, err := fwSetup{dir: t.TempDir(), run: f.run, lookPath: f.look}.apply(context.Background(), pol)
		if err != nil || rep.UFW {
			t.Fatalf("%+v %v", rep, err)
		}
		for _, c := range f.calls {
			if strings.HasPrefix(c, "ufw allow") {
				t.Errorf("mexeu no ufw inativo: %s", c)
			}
		}
	})
	t.Run("iptables", func(t *testing.T) {
		f := &fwRun{have: map[string]bool{"iptables": true, "iptables-restore": true}}
		rep, err := fwSetup{dir: t.TempDir(), run: f.run, lookPath: f.look}.apply(context.Background(), pol)
		if err != nil || rep.Backend != "iptables" {
			t.Fatalf("%+v %v", rep, err)
		}
		if !strings.Contains(f.stdin["iptables-restore --noflush -w"], "*filter") {
			t.Errorf("chamadas: %v", f.calls)
		}
	})
	t.Run("sem nft nem iptables só avisa", func(t *testing.T) {
		f := &fwRun{have: map[string]bool{}}
		rep, err := fwSetup{dir: t.TempDir(), run: f.run, lookPath: f.look}.apply(context.Background(), pol)
		if err != nil || rep.Backend != "none" || rep.Warning == "" || len(f.calls) != 0 {
			t.Fatalf("%+v %v %v", rep, err, f.calls)
		}
	})
	t.Run("nft recusa a verificação e nada é aplicado", func(t *testing.T) {
		f := &fwRun{have: map[string]bool{"nft": true}, fail: "nft -c"}
		if _, err := (fwSetup{dir: t.TempDir(), run: f.run, lookPath: f.look}).apply(context.Background(), pol); err == nil {
			t.Fatal("erro engolido")
		}
		for _, c := range f.calls {
			if c == "nft -f -" {
				t.Error("aplicou regras que o nft recusou")
			}
		}
	})
	t.Run("política inválida não chama nada", func(t *testing.T) {
		f := &fwRun{have: map[string]bool{"nft": true}}
		if _, err := (fwSetup{dir: t.TempDir(), run: f.run, lookPath: f.look}).apply(context.Background(), FWPolicy{Ports: []int{0}}); err == nil || len(f.calls) != 0 {
			t.Fatalf("%v %v", err, f.calls)
		}
	})
}

func TestParseWGStatus(t *testing.T) {
	k1, k2 := key(1), key(2)
	hs := k1 + "\t1700000000\n" + k2 + "\t0\n" + "lixo\t5\n" + "PrivateKey=abc\n\n" + k1 + "\tx\n"
	tr := k1 + "\t10\t20\nlixo\t1\t2\n" + k2 + "\tabc\t7\n"
	st := ParseWGStatus(hs, tr)
	if !st.Up || len(st.Peers) != 2 {
		t.Fatalf("%+v", st)
	}
	if st.Peers[0].Handshake.Unix() != 1700000000 || st.Peers[0].RxBytes != 10 || st.Peers[0].TxBytes != 20 {
		t.Errorf("par 1: %+v", st.Peers[0])
	}
	if !st.Peers[1].Handshake.IsZero() || st.Peers[1].TxBytes != 7 {
		t.Errorf("par 2: %+v", st.Peers[1])
	}
}

func TestWGStatusNoInterface(t *testing.T) {
	run := func(context.Context, string, string, ...string) (string, error) {
		return "", errors.New("wg show: exit 1: Unable to access interface: No such device")
	}
	st, err := wgStatus(context.Background(), run, func(string) (string, error) { return "wg", nil })
	if err != nil || st.Up {
		t.Fatalf("%+v %v", st, err)
	}
	st, err = wgStatus(context.Background(), run, func(string) (string, error) { return "", errors.New("x") })
	if err != nil || st.Up {
		t.Fatalf("sem wg: %+v %v", st, err)
	}
}
