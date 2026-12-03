package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// registerNetwork serves the routes about the server's network: listening ports, the state of the
// WireGuard tunnels (both read-only) and the firewall policy. The policy is numbers only: the
// agent renders the rules itself from fixed templates (node.FWPolicy) and refuses anything else.
func registerNetwork(mux *http.ServeMux, n node.Node) {
	post := func(path string, h func(r *http.Request) (any, error)) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			out, err := h(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
		})
	}
	post(node.PathPorts, func(r *http.Request) (any, error) {
		pl, ok := n.(node.PortLister)
		if !ok {
			return nil, errors.New("leitura de portas indisponível")
		}
		ports, err := pl.ListeningPorts(r.Context())
		if err != nil {
			return nil, err
		}
		return node.PortsReply{Ports: ports}, nil
	})
	post(node.PathWGStatus, func(r *http.Request) (any, error) {
		st, ok := n.(node.WGStatuser)
		if !ok {
			return nil, errors.New("estado da rede privada indisponível")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		return st.WGStatus(ctx)
	})
	post(node.PathFirewall, func(r *http.Request) (any, error) {
		var in node.FWPolicy
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields() // a field this agent does not know is not a rule it should guess at
		if err := dec.Decode(&in); err != nil {
			return nil, errors.New("pedido inválido")
		}
		if err := in.Validate(); err != nil {
			return nil, err
		}
		fw, ok := n.(node.Firewaller)
		if !ok {
			return nil, errors.New("este servidor não aplica firewall")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		rep, err := fw.Firewall(ctx, in)
		if err != nil {
			rep.Err = err.Error()
		}
		return rep, nil
	})
}
