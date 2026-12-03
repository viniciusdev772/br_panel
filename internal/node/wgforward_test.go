package node

import (
	"strings"
	"testing"
)

func TestWGRenderForward(t *testing.T) {
	c := WGConfig{Address: "10.77.0.1/24", ListenPort: 51820, Forward: true, Peers: []WGPeer{
		{PublicKey: key(1), AllowedIPs: []string{"10.77.0.2/32"}},
		{PublicKey: key(2), AllowedIPs: []string{"10.77.0.3/32"}},
	}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	full := c.Render("PRIV", true)
	// The rules only name the brpanel interface (%i) and sit in [Interface], before the peers.
	for _, want := range []string{
		"-i %i -o %i -j ACCEPT", "-i %i ! -o %i -j DROP", "net.ipv4.conf.%i.forwarding=1", "PostDown = ",
	} {
		if !strings.Contains(full, want) {
			t.Errorf("faltou %q em:\n%s", want, full)
		}
	}
	if strings.Index(full, "PostUp") > strings.Index(full, "[Peer]") {
		t.Error("PostUp precisa vir antes dos peers")
	}
	for _, bad := range []string{"ip_forward", "net.ipv4.conf.all", "net.ipv4.conf.default", "MASQUERADE", "-j ACCEPT\n\n"} {
		if strings.Contains(full, bad) {
			t.Errorf("a regra não pode conter %q", bad)
		}
	}
	// wg syncconf does not take PostUp, and a server without Forward has none.
	if strings.Contains(c.Render("PRIV", false), "PostUp") {
		t.Error("a forma do wg syncconf não leva PostUp")
	}
	c.Forward = false
	if strings.Contains(c.Render("PRIV", true), "PostUp") {
		t.Error("sem Forward não há PostUp")
	}
	// Changing only Forward needs a restart; changing only the peers does not.
	on := WGConfig{Address: "10.77.0.1/24", Forward: true}.Render("K", true)
	off := WGConfig{Address: "10.77.0.1/24"}.Render("K", true)
	if forwardState(on) == forwardState(off) {
		t.Error("ligar o encaminhamento tem de contar como mudança que exige reiniciar")
	}
	if forwardState(c.Render("K", true)) != forwardState(WGConfig{Address: "10.77.0.1/24", Peers: c.Peers[:1]}.Render("K", true)) {
		t.Error("só mudar os peers não pode exigir reiniciar")
	}
}
