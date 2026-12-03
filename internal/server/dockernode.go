package server

import (
	"context"
	"net"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// remoteDocker returns the function that yields the Docker client of another server (docs/adr/0010,
// 0008): the Engine API crosses the agent's tunnel (node.DockerDialer), so the same docker.Client
// the panel uses for its own daemon drives containers there. One client per server is kept, so the
// negotiated API version survives between calls. The node is looked up at every dial, so a server
// that reconnects is used again without rebuilding anything.
func (s *Server) remoteDocker(dataDir string) func(name string) *docker.Client {
	pool := &docker.Pool{
		Opts: []docker.Option{docker.WithDataDir(dataDir)},
		Dialer: func(name string) func(ctx context.Context) (net.Conn, error) {
			if _, ok := s.store.GetNode(name); !ok {
				return nil
			}
			return func(ctx context.Context) (net.Conn, error) {
				dd, ok := s.serverNode(name).(node.DockerDialer)
				if !ok {
					return nil, node.ErrUnreachable
				}
				return dd.DialAgent(ctx)
			}
		},
	}
	return pool.Get
}
