package agent

import (
	"crypto/tls"
	"net"
)

func tlsClient(c net.Conn, cfg *tls.Config) *tls.Conn { return tls.Client(c, cfg) }
