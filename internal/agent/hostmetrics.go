package agent

import (
	"errors"
	"net/http"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// maxHostSamples bounds what the agent returns (a machine with hundreds of mounts or interfaces
// cannot make the answer grow without limit).
const maxHostSamples = 2000

// registerHostMetrics serves node.PathHostMetrics: read-only, takes no input (a body is never
// looked at, so nothing in the request can steer what is read) and returns the fixed host set.
func registerHostMetrics(mux *http.ServeMux, n node.Node) {
	jsonRoute(mux, node.PathHostMetrics, func(r *http.Request) (any, error) {
		hs, ok := n.(node.HostSampler)
		if !ok {
			return nil, errors.New("leitura de métricas indisponível")
		}
		samples, err := hs.HostMetrics(r.Context())
		if err != nil {
			return nil, err
		}
		if len(samples) > maxHostSamples {
			samples = samples[:maxHostSamples]
		}
		return node.HostMetricsReply{Samples: samples}, nil
	})
}
