package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/validate"
)

// autoKeyword in a domain field asks for the automatic address (name.a-b-c-d.sslip.io); the
// CLI sends it with --domain auto, the forms fill the address itself through a button.
const autoKeyword = "auto"

// publicIP is the server's public IPv4: the setting, else the interface address when it is
// public (most VPS). Behind NAT (AWS, Google Cloud, Oracle) the interface is private and the
// setting is the only source.
func (s *Server) publicIP() string {
	if ip := s.settings().PublicIP; ip != "" {
		return ip
	}
	if s.detectIP == nil {
		return ""
	}
	ip, err := s.detectIP()
	if err != nil || validate.PublicIPv4(ip) != nil {
		return ""
	}
	return ip
}

// autoBase is the part after the app name ("192-0-2-10.sslip.io"), empty when the IP is unknown.
func (s *Server) autoBase() string {
	ip := s.publicIP()
	if ip == "" {
		return ""
	}
	return strings.ReplaceAll(ip, ".", "-") + validate.AutoDomainSuffix
}

var errNoPublicIP = errors.New("não foi possível descobrir o IP público deste servidor para o endereço automático: informe-o em Configurações > IP público do servidor")

// expandAuto turns the "auto" keyword into the automatic address of label; anything else is
// returned as is.
func (s *Server) expandAuto(label, domain string) (string, error) {
	if domain != autoKeyword {
		return domain, nil
	}
	ip := s.publicIP()
	if ip == "" {
		return "", errNoPublicIP
	}
	return validate.AutoDomain(label, ip)
}

// expandAutoField rewrites a posted "auto" in field before the form is read.
func (s *Server) expandAutoField(r *http.Request, field, label string) error {
	v := strings.ToLower(strings.TrimSpace(r.PostFormValue(field))) // also parses the form
	if v != autoKeyword {
		return nil
	}
	d, err := s.expandAuto(label, v)
	if err != nil {
		return err
	}
	r.PostForm.Set(field, d)
	return nil
}
