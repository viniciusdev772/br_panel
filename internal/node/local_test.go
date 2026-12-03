package node

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var _ Node = Local{}

func TestLocalFiles(t *testing.T) {
	var n Node = Local{}
	p := filepath.Join(t.TempDir(), "a", "b", "unit.service")
	if n.Exists(p) {
		t.Fatal("não deveria existir ainda")
	}
	if err := n.WriteFile(p, []byte("[Unit]\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil || st.Mode().Perm() != 0o640 || !n.Exists(p) {
		t.Fatalf("arquivo: %v %v", st, err)
	}
	if err := n.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := n.Remove(p); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("remover de novo deveria dizer que não existe: %v", err)
	}
}

func TestLocalListening(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	if !(Local{}).Listening(context.Background(), "", port, 2*time.Second) {
		t.Fatal("deveria ver a porta aberta")
	}
	l.Close()
	if (Local{}).Listening(context.Background(), "", port, 600*time.Millisecond) {
		t.Fatal("porta fechada não deveria responder")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if (Local{}).Listening(ctx, "", port, time.Minute) {
		t.Fatal("contexto cancelado deveria parar a espera")
	}
}

func TestLocalName(t *testing.T) {
	if (Local{}).Name() != LocalName {
		t.Fatal("nome do servidor local")
	}
}
