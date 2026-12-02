package validate

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// MaxPublish is how many raw ports one docker app may publish.
const MaxPublish = 16

// Published is one raw TCP/UDP port mapping a docker app asked for: HOST on the server to
// CONTAINER inside the container. HostIP is always explicit: 127.0.0.1 (the default) or 0.0.0.0
// (the whole world, which Docker exposes without asking the firewall).
type Published struct {
	HostIP    string
	Host      int
	Container int
	Proto     string // tcp | udp
}

// String is the canonical spelling ParsePublish reads back: [0.0.0.0:]HOST:CONTAINER[/udp].
func (p Published) String() string {
	s := fmt.Sprintf("%d:%d", p.Host, p.Container)
	if p.HostIP == PublishPublicIP {
		s = PublishPublicIP + ":" + s
	}
	if p.Proto == "udp" {
		s += "/udp"
	}
	return s
}

// Public reports whether the port is bound to every interface.
func (p Published) Public() bool { return p.HostIP == PublishPublicIP }

const (
	// PublishLocalIP is the default bind address of a published port.
	PublishLocalIP = "127.0.0.1"
	// PublishPublicIP binds every IPv4 interface; it needs an explicit confirmation.
	PublishPublicIP = "0.0.0.0"
)

// publishNever are host ports no app may take: SSH and the web ports Nginx owns.
var publishNever = map[int]string{22: "do SSH do servidor", 80: "do Nginx (HTTP)", 443: "do Nginx (HTTPS)"}

// PublishOptions are the confirmations the admin gave for the riskier choices.
type PublishOptions struct {
	Public bool // allows 0.0.0.0
	Low    bool // allows host ports below 1024
}

// ParsePublish reads one mapping: [IP:]HOST:CONTAINER[/tcp|/udp], IP being 127.0.0.1 or 0.0.0.0.
func ParsePublish(s string, opt PublishOptions) (Published, error) {
	bad := func(why string) (Published, error) {
		return Published{}, fmt.Errorf("porta publicada %q inválida: %s (formato PORTA_DO_SERVIDOR:PORTA_DO_CONTÊINER[/udp], ex.: 2525:25 ou 0.0.0.0:3478:3478/udp)", s, why)
	}
	s = strings.TrimSpace(s)
	p := Published{HostIP: PublishLocalIP, Proto: "tcp"}
	body := s
	if b, proto, ok := strings.Cut(s, "/"); ok {
		body = b
		switch strings.ToLower(proto) {
		case "tcp", "udp":
			p.Proto = strings.ToLower(proto)
		default:
			return bad("o protocolo é tcp ou udp")
		}
	}
	parts := strings.Split(body, ":")
	if len(parts) == 3 {
		if parts[0] != PublishLocalIP && parts[0] != PublishPublicIP {
			return bad("o endereço é 127.0.0.1 ou 0.0.0.0")
		}
		p.HostIP, parts = parts[0], parts[1:]
	}
	if len(parts) != 2 {
		return bad("faltou a porta do contêiner")
	}
	var err1, err2 error
	p.Host, err1 = strconv.Atoi(parts[0])
	p.Container, err2 = strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || p.Host < 1 || p.Host > 65535 || p.Container < 1 || p.Container > 65535 {
		return bad("as portas vão de 1 a 65535")
	}
	if who, ok := publishNever[p.Host]; ok {
		return bad(fmt.Sprintf("a porta %d é %s", p.Host, who))
	}
	if p.Host < 1024 && !opt.Low {
		return bad("portas abaixo de 1024 pedem a confirmação \"portas baixas\"")
	}
	if p.Public() && !opt.Public {
		return bad("expor ao mundo (0.0.0.0) pede a confirmação: o Docker ignora o firewall (UFW) nas portas publicadas")
	}
	return p, nil
}

// PublishList parses a whole list and refuses repeats (the same server port and protocol twice,
// whatever the address) and more than MaxPublish entries.
func PublishList(lines []string, opt PublishOptions) ([]Published, error) {
	var out []Published
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		p, err := ParsePublish(l, opt)
		if err != nil {
			return nil, err
		}
		for _, o := range out {
			if o.Host == p.Host && o.Proto == p.Proto {
				return nil, fmt.Errorf("a porta %d/%s foi informada duas vezes", p.Host, p.Proto)
			}
		}
		out = append(out, p)
	}
	if len(out) > MaxPublish {
		return nil, fmt.Errorf("no máximo %d portas publicadas por app", MaxPublish)
	}
	return out, nil
}

// SplitPublish splits a textarea or a comma/space separated flag into entries.
func SplitPublish(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ' ' || r == '\t' })
}

var errPublishStrategy = errors.New("portas publicadas pedem a estratégia recreate (a porta fixa não pode ficar em dois contêineres ao mesmo tempo)")

// PublishWith checks what an app with published ports must also be: strategy recreate, one
// instance and no autoscale (a fixed host port cannot be shared by two containers).
func PublishWith(n int, strategy string, replicas int, autoscale bool) error {
	if n == 0 {
		return nil
	}
	if strategy != "recreate" {
		return errPublishStrategy
	}
	if replicas > 1 || autoscale {
		return errors.New("portas publicadas não funcionam com mais de uma instância nem com autoscale: use 1 instância")
	}
	return nil
}
