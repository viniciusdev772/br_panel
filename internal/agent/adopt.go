package agent

import (
	"context"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/cluster"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// Adopt is Join for a server that already runs a BR Panel: the apps travel with the invitation,
// and the panel records them as running here. If the panel finds conflicts (names, domains) it
// refuses before spending the invitation, and the error lists them.
func Adopt(ctx context.Context, dir, panel, pin, token string, hello node.Hello, apps []cluster.AdoptApp) (Config, error) {
	return enroll(ctx, dir, panel, pin, "/adopt", func(csr []byte) any {
		return cluster.AdoptRequest{JoinRequest: cluster.JoinRequest{Token: strings.TrimSpace(token), CSR: csr, Hello: hello}, Apps: apps}
	})
}
