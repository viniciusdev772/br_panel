package cluster

import (
	"crypto/x509"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"time"
)

// PathRenew is the route an agent calls to get a new client certificate.
const PathRenew = "/renew"

// RenewRequest carries the certificate request of a key the agent just generated.
type RenewRequest struct {
	CSR []byte `json:"csr"` // DER
}

// RenewReply is the new certificate (DER, signed by the panel's CA).
type RenewReply struct {
	Cert []byte `json:"cert"`
}

// RenewDue reports whether a client certificate is past two thirds of its validity, the moment the
// agent asks for a new one (a year-long certificate is renewed after about eight months).
func RenewDue(c *x509.Certificate, now time.Time) bool {
	life := c.NotAfter.Sub(c.NotBefore)
	return !now.Before(c.NotBefore.Add(life * 2 / 3))
}

// handleRenew signs a new certificate for an agent that proves itself with its current one. Only a
// verified, still-registered client certificate gets here; the server name always comes from the
// database, never from the request. The fingerprint swap is atomic: two renewals racing cannot both win.
func (h *Hub) handleRenew(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 || len(r.TLS.VerifiedChains) == 0 {
		http.Error(w, "Agente sem certificado.", http.StatusUnauthorized)
		return
	}
	oldFP := Fingerprint(r.TLS.PeerCertificates[0].Raw)
	name, ok := h.Reg.Known(oldFP)
	if !ok {
		http.Error(w, "Servidor removido do painel.", http.StatusForbidden)
		return
	}
	var req RenewRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, "Pedido inválido.", http.StatusBadRequest)
		return
	}
	cert, err := h.ID.SignAgentFor(name, req.CSR, h.CertLife)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.Reg.Renewed(name, oldFP, Fingerprint(cert)); err != nil {
		http.Error(w, "Não foi possível renovar o certificado.", http.StatusConflict)
		return
	}
	log.Printf("servidor %q renovou o certificado", name)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(RenewReply{Cert: cert})
}
