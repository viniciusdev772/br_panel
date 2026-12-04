package docker

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
	"time"
)

// The PID an agent reports for an exec is a PID of its own machine. When such an exec fails, the
// panel must not kill that number on its own server: it would be some unrelated process here,
// and a compromised agent could pick which one.
func TestRemoteExecNeverKillsALocalPID(t *testing.T) {
	victim := exec.Command("sleep", "30")
	if err := victim.Start(); err != nil {
		t.Skip("sem o programa sleep:", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- victim.Wait() }()
	defer func() { _ = victim.Process.Kill(); <-exited }()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /docker/_ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("API-Version", TargetAPI)
		fmt.Fprint(w, "OK")
	})
	mux.HandleFunc("POST /docker/v"+TargetAPI+"/containers/c1/exec", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"Id":"e1"}`)
	})
	mux.HandleFunc("POST /docker/v"+TargetAPI+"/exec/e1/start", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"falhou"}`, http.StatusInternalServerError)
	})
	mux.HandleFunc("GET /docker/v"+TargetAPI+"/exec/e1/json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"Running":true,"ExitCode":null,"Pid":%d}`, victim.Process.Pid)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	addr := ts.Listener.Addr().String()
	c := NewWithDialer("srv2", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	})

	if _, err := c.Exec(context.Background(), "c1", ExecSpec{Cmd: []string{"true"}}, nil, nil); err == nil {
		t.Fatal("o exec que falhou deveria dar erro")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, _ = c.Exec(ctx, "c1", ExecSpec{Cmd: []string{"true"}}, nil, nil)
	select {
	case err := <-exited:
		exited <- err // for the deferred cleanup
		t.Fatalf("um processo deste servidor foi morto pelo PID que o agente informou: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
}
