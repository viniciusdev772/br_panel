package docker

import (
	"context"
	"errors"
	"net"
	"testing"
)

// A client of a daemon on another server never runs the local CLI, and a dead tunnel is "unknown".
func TestRemoteClientRefusesCLIAndReportsNoDaemon(t *testing.T) {
	dial := func(context.Context) (net.Conn, error) { return nil, errors.New("sem túnel") }
	c := NewWithDialer("srv2", dial)
	if !c.Remote() || !c.SocketExists() {
		t.Fatal("cliente remoto")
	}
	if err := c.Build(context.Background(), nil, BuildSpec{}); err == nil {
		t.Fatal("Build sem validar")
	}
	if _, _, err := c.tempConfig(nil); !errors.Is(err, ErrRemoteCLI) {
		t.Fatalf("tempConfig: %v", err)
	}
	if _, err := c.Ping(context.Background()); !errors.Is(err, ErrNoDocker) {
		t.Fatalf("Ping sem túnel: %v", err)
	}
}
