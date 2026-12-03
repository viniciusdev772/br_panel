package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// networkMTU is the MTU of every bridge network the panel creates on this server: the private
// network (WireGuard) carries 1420 bytes, and a container network with the default 1500 stalls on
// large packets that cross the tunnel (the symptom is a connection that works until a big
// response). The agent sets it itself, so no caller can forget it or choose another.
const networkMTU = "1420"

// forceNetworkMTU rewrites the body of networks/create with the MTU option.
func forceNetworkMTU(r *http.Request, body map[string]any) error {
	body["Options"] = map[string]any{"com.docker.network.driver.mtu": networkMTU}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	r.Body = http.NoBody
	r.Body = readCloser{bytes.NewReader(b)}
	r.ContentLength = int64(len(b))
	return nil
}

type readCloser struct{ *bytes.Reader }

func (readCloser) Close() error { return nil }

var (
	portKeyRe = regexp.MustCompile(`^[0-9]{1,5}/(tcp|udp)$`)
	hostPortR = regexp.MustCompile(`^[0-9]{1,5}$`)
)

// hostIPOK accepts the addresses a container port may be published on: loopback, every interface
// (the app's explicit public option) and the private network of the servers. Another address of
// the machine (a public IP of one interface, a docker bridge) is refused.
func hostIPOK(ip string) bool {
	switch ip {
	case "", "0.0.0.0", "127.0.0.1":
		return true
	}
	a, err := netip.ParseAddr(ip)
	return err == nil && node.WGNetwork.Contains(a)
}

// portBindingsOK judges HostConfig.PortBindings of containers/create.
func portBindingsOK(pb map[string]any) error {
	for key, v := range pb {
		if !portKeyRe.MatchString(key) {
			return fmt.Errorf("create: porta do contêiner inválida: %q", key)
		}
		list, _ := v.([]any)
		for _, e := range list {
			em, _ := e.(map[string]any)
			for k, val := range em {
				s, _ := val.(string)
				switch k {
				case "HostIp":
					if !hostIPOK(s) {
						return fmt.Errorf("create: o endereço %q não é permitido para publicar portas em outro servidor (use 127.0.0.1, 0.0.0.0 ou o da rede privada)", s)
					}
				case "HostPort":
					if !hostPortR.MatchString(s) || s == "0" || len(s) > 5 || (len(s) == 5 && s > "65535") {
						return fmt.Errorf("create: porta do servidor inválida: %q", s)
					}
				default:
					return fmt.Errorf("create: PortBindings.%s não é permitido", k)
				}
			}
		}
	}
	return nil
}

var imageIDRe = regexp.MustCompile(`^(sha256:)?[0-9a-f]{12,64}$`)

// danglingImage accepts an image named by its ID only when it has no tag (or only tags of the
// panel's brpanel/ namespace): the images the janitor removes are garbage nobody can run by name.
func (p *dockerProxy) danglingImage(ctx context.Context, id string) error {
	if !imageIDRe.MatchString(id) {
		return fmt.Errorf("a imagem %q não é do BR Panel", id)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/images/"+id+"/json", nil)
	resp, err := p.hc.Do(req)
	if err != nil {
		return fmt.Errorf("o agente não alcançou o Docker: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	var v struct {
		RepoTags []string `json:"RepoTags"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&v) != nil {
		return errors.New("não consegui consultar a imagem")
	}
	for _, t := range v.RepoTags {
		if t != "" && t != "<none>:<none>" && !strings.HasPrefix(t, "brpanel/") {
			return fmt.Errorf("a imagem %q tem a etiqueta %q: só imagens sem etiqueta saem por ID", id, t)
		}
	}
	return nil
}
