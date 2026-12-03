package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Docker on another server (docs/adr/0008, 0010). The screen "Servidores" shows whether the
// server has an Engine and, when it has not, offers to install it through the agent.

const dockerInstallTimeout = 20 * time.Minute

// serverDockerState is the answer of GET /api/v1/servers/{name}/docker.
type serverDockerState struct {
	Contact bool   `json:"contact"`           // the agent answers right now
	Present bool   `json:"present"`           // an Engine answers on that server
	Version string `json:"version,omitempty"` // the Engine's version
	Error   string `json:"error,omitempty"`   // why it is unknown (an error on the Engine, not its absence)
}

// handleAPIServerDocker reports whether the server called name runs Docker. Read only.
func (s *Server) handleAPIServerDocker(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, ok := s.store.GetNode(name); !ok || validate.Name(name) != nil {
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "Servidor não encontrado."})
		return
	}
	h := s.currentHub()
	if h == nil || !h.Online(name) {
		writeJSON(w, serverDockerState{})
		return
	}
	out := serverDockerState{Contact: true}
	dk := s.dep.DockerFor(store.App{Node: name})
	if dk == nil {
		writeJSON(w, serverDockerState{})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if _, err := dk.Ping(ctx); err != nil {
		if !errors.Is(err, docker.ErrNoDocker) {
			out.Error = "O Docker deste servidor respondeu com erro: " + err.Error()
		}
		writeJSON(w, out)
		return
	}
	out.Present = true
	if v, err := dk.Version(ctx); err == nil {
		out.Version = v.Version
	}
	writeJSON(w, out)
}

// handleServerDockerInstall installs Docker Engine on the server called name (POST
// /servers/{name}/docker-install). Failures before the stream starts are JSON {error} with a 4xx
// status; once it started the answer is plain text and its last line is "[ok] …" or "[erro] …".
func (s *Server) handleServerDockerInstall(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	bad := func(code int, m string) { writeJSONStatus(w, code, map[string]any{"ok": false, "error": m}) }
	if _, ok := s.store.GetNode(name); !ok || validate.Name(name) != nil {
		bad(http.StatusNotFound, "Servidor não encontrado.")
		return
	}
	if h := s.currentHub(); h == nil || !h.Online(name) {
		bad(http.StatusConflict, "O servidor "+name+" está sem contato. Instale o Docker quando ele voltar.")
		return
	}
	// Two clicks (or two tabs) must not run the installer twice at once.
	if _, busy := s.dockerInstalling.LoadOrStore(name, struct{}{}); busy {
		bad(http.StatusConflict, "Já há uma instalação do Docker em andamento neste servidor. Espere ela terminar.")
		return
	}
	defer s.dockerInstalling.Delete(name)

	// Detached from the request: a closed tab must not cut the installer halfway.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), dockerInstallTimeout)
	defer cancel()
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(dockerInstallTimeout + 10*time.Second))
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	out := &flushWriter{w: w, rc: rc}
	fmt.Fprintf(out, "==> Instalando o Docker em %s\n", name)
	if err := s.dep.InstallDockerOn(ctx, name, out); err != nil {
		s.store.AddEvent("docker", name, "Falha ao instalar o Docker no servidor "+name)
		fmt.Fprintf(w, "\n[erro] %s\n", err)
		_ = rc.Flush()
		return
	}
	s.store.AddEvent("docker", name, "Docker instalado no servidor "+name)
	fmt.Fprintf(w, "\n[ok] Docker pronto no servidor %s.\n", name)
	_ = rc.Flush()
}
