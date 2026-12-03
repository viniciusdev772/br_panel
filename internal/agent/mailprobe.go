package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// registerMailProbe serves PathMailProbe. The body names one of three fixed destinations; any
// other text, extra field or free host/port is refused before the node is asked to dial anything.
func registerMailProbe(mux *http.ServeMux, n node.Node) {
	mux.HandleFunc("POST "+node.PathMailProbe, func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
		var in node.MailProbeReq
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			http.Error(w, "pedido inválido", http.StatusForbidden)
			return
		}
		if err := in.Validate(); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		mp, ok := n.(node.MailProber)
		if !ok {
			http.Error(w, "teste de porta 25 indisponível", http.StatusForbidden)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		res, err := mp.MailProbe(ctx, in.Target)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(res)
	})
}
