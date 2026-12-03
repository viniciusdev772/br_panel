package server

import (
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/docker"
)

// dockerLiveRestore is the "live-restore" action of POST /docker/daemon (field on=1|0): it sets the
// key in daemon.json (validated by dockerd and backed up before writing, like "apply") and reloads
// the Engine, which picks live-restore up without stopping a container.
func (s *Server) dockerLiveRestore(ctx context.Context, w http.ResponseWriter, r *http.Request, fail func(string)) {
	var on bool
	switch r.PostFormValue("on") {
	case "1", "on", "true":
		on = true
	case "0", "off", "false":
	default:
		fail("Diga se o live-restore fica ligado (on=1) ou desligado (on=0).")
		return
	}
	d := s.daemonApply(io.Discard)
	cur, err := d.Read()
	if err != nil {
		fail("Não consegui ler o daemon.json: " + err.Error())
		return
	}
	merged, changed, err := docker.SetLiveRestore(cur, on)
	if err != nil {
		fail(err.Error())
		return
	}
	state := map[bool]string{true: "ligado", false: "desligado"}[on]
	if !changed {
		dockerDone(w, r, "config", "O live-restore já está "+state+".")
		return
	}
	var logb strings.Builder
	d.Log = &logb
	if _, err := d.Write(ctx, merged); err != nil {
		fail(err.Error())
		return
	}
	msg := "live-restore " + state + "."
	if err := s.dk.reload(ctx, io.Discard); err != nil {
		msg += " Aviso: não consegui recarregar o Docker (" + err.Error() + "); vale na próxima vez que ele reiniciar."
	} else if on {
		msg += " Reiniciar o Docker não derruba mais os contêineres."
	}
	s.store.AddEvent("docker", "docker", "live-restore "+state+" pelo painel")
	dockerDone(w, r, "config", msg)
}
