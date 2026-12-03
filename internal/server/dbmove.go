package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Mover um banco para outro servidor (docs/adr/0010). A lógica está em dbengine.Manager.Move; aqui
// só se valida o pedido e se ligam as apps: as que usam o banco são paradas durante a cópia e
// publicadas de novo no fim, para que ${{banco.VAR}} aponte para o servidor novo.

// handleDBMove is POST /databases/{name}/move with the field "node" ("local" = this server).
func (s *Server) handleDBMove(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	to := strings.TrimSpace(r.PostFormValue("node"))
	back := "/databases/" + d.Name + "?msg="
	if to == "" || (to != node.LocalName && validate.Name(to) != nil) {
		http.Redirect(w, r, back+url.QueryEscape("Falha: servidor inválido."), http.StatusSeeOther)
		return
	}
	if err := s.dbm.Move(d.Name, to, s.dbMoveHooks(d.Name)); err != nil {
		http.Redirect(w, r, back+url.QueryEscape("Falha: "+err.Error()), http.StatusSeeOther)
		return
	}
	msg := "Mudança de servidor iniciada: o banco é criado no servidor novo, as apps que o usam são paradas durante a cópia e publicadas de novo no fim. O banco antigo só é apagado depois de tudo dar certo. Acompanhe no log."
	http.Redirect(w, r, back+url.QueryEscape(msg), http.StatusSeeOther)
}

// dbMoveHooks stops the running apps that reference the database and redeploys them afterwards.
func (s *Server) dbMoveHooks(db string) dbengine.MoveHooks {
	var stopped []store.App
	return dbengine.MoveHooks{
		Quiesce: func(ctx context.Context, log io.Writer) (func(), error) {
			stopped = nil
			resume := func() {
				for _, a := range stopped {
					if out, err := s.dep.Control(a, "start"); err != nil {
						fmt.Fprintf(log, "AVISO: não consegui ligar %s de volta: %s\n", a.Name, strings.TrimSpace(out))
					}
				}
			}
			for _, name := range s.appsUsing(db) {
				a, ok := s.store.Get(name)
				if !ok {
					continue
				}
				if st := s.dep.State(a); st != "active" && st != "activating" {
					fmt.Fprintf(log, "AVISO: %s não está rodando; faça novo deploy dela depois (as variáveis do banco mudam)\n", name)
					continue
				}
				fmt.Fprintf(log, "parando %s\n", name)
				if out, err := s.dep.Control(a, "stop"); err != nil {
					resume()
					return nil, fmt.Errorf("%s: %s", name, strings.TrimSpace(out))
				}
				stopped = append(stopped, a)
			}
			return resume, nil
		},
		Switched: func(ctx context.Context, log io.Writer) error {
			for _, a := range stopped {
				fmt.Fprintf(log, "publicando %s de novo com o endereço novo\n", a.Name)
				s.dep.Start(a.Name, "banco "+db+" mudou de servidor")
			}
			for _, a := range stopped {
				if err := s.waitDeploy(ctx, a.Name); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

// waitDeploy waits for the deploy of an app to end and fails when it did not succeed.
func (s *Server) waitDeploy(ctx context.Context, name string) error {
	deadline := time.Now().Add(30 * time.Minute)
	for {
		a, ok := s.store.Get(name)
		if !ok {
			return fmt.Errorf("a app %s foi apagada", name)
		}
		if !a.Deploying() {
			if a.Status != store.StatusDeployed {
				return fmt.Errorf("o deploy de %s falhou", name)
			}
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("o deploy de " + name + " demorou demais")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
