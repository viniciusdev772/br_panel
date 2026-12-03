package server

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Moving apps between servers and emptying a server (docs/adr/0010). The work itself is in
// deploy.Move; these handlers only validate, choose destinations and report.

// drainState remembers which servers are being emptied, so the same one is not emptied twice at once.
type drainState struct {
	mu   sync.Mutex
	busy map[string]bool
}

func (d *drainState) begin(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.busy[name] {
		return false
	}
	if d.busy == nil {
		d.busy = map[string]bool{}
	}
	d.busy[name] = true
	return true
}

func (d *drainState) end(name string) {
	d.mu.Lock()
	delete(d.busy, name)
	d.mu.Unlock()
}

// running reports whether the server called name is being emptied right now.
func (d *drainState) running(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.busy[name]
}

// movingApps lists the apps that are changing server right now.
func (s *Server) movingApps() []string {
	var out []string
	for _, a := range s.store.List() {
		if s.dep.Moving(a.Name) {
			out = append(out, a.Name)
		}
	}
	return out
}

// handleAppMove moves one app to the server in the field "node" ("local" = this server).
func (s *Server) handleAppMove(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	to := strings.TrimSpace(r.PostFormValue("node"))
	back := "/apps/" + a.Name + "?msg="
	if to != node.LocalName && validate.Name(to) != nil {
		http.Redirect(w, r, back+url.QueryEscape("Falha: servidor inválido."), http.StatusSeeOther)
		return
	}
	if err := s.dep.Move(a.Name, to, nil); err != nil {
		http.Redirect(w, r, back+url.QueryEscape("Falha: "+err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+url.QueryEscape("Mudança de servidor iniciada: a aplicação sobe no servidor novo e só depois sai do antigo. Acompanhe no log do deploy."), http.StatusSeeOther)
}

// drainSource maps the screen's server name to the app's Node field.
func drainSource(name string) string {
	if name == node.LocalName {
		return ""
	}
	return name
}

// freeMem is the memory still free on a server the panel can reach right now (-1 = unreachable).
func (s *Server) freeMem(name string) int64 {
	if name == node.LocalName {
		h := node.Local{}.Host(s.cfg.DataDir)
		return h.MemTotal - h.MemUsed
	}
	hub := s.currentHub()
	if hub == nil || !hub.Online(name) {
		return -1
	}
	h := hub.Node(name).Host(s.cfg.DataDir)
	return h.MemTotal - h.MemUsed
}

// pickDestination is the reachable server (other than from) with the most free memory. With needWG
// (the app has a domain) a server outside the private network is skipped: nginx here could not
// reach the app there, and its deploy would fail.
func (s *Server) pickDestination(from string, needWG bool) (string, bool) {
	best, bestFree := "", int64(-1)
	cands := []string{node.LocalName}
	for _, n := range s.store.ListNodes() {
		if needWG && (n.WGIP == "" || n.WGPubKey == "") { // the address is reserved at join, the key only once WireGuard is up
			continue
		}
		cands = append(cands, n.Name)
	}
	for _, c := range cands {
		if c == from {
			continue
		}
		if f := s.freeMem(c); f > bestFree {
			best, bestFree = c, f
		}
	}
	return best, bestFree >= 0
}

// handleServerDrain moves every movable app of the server elsewhere, one after the other, and
// says right away what will move and what stays (and why). The moves go on in the background;
// each result lands in the activity feed.
func (s *Server) handleServerDrain(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	back := "/servers/?msg="
	fail := func(msg string) { http.Redirect(w, r, back+url.QueryEscape("Falha: "+msg), http.StatusSeeOther) }
	if name != node.LocalName {
		if validate.Name(name) != nil {
			fail("servidor inválido.")
			return
		}
		if _, ok := s.store.GetNode(name); !ok {
			fail("servidor não encontrado.")
			return
		}
	}
	to := strings.TrimSpace(r.PostFormValue("to"))
	if to != "" {
		if to == name {
			fail("o destino é o próprio servidor.")
			return
		}
		if to != node.LocalName {
			if _, ok := s.store.GetNode(to); !ok || validate.Name(to) != nil {
				fail("servidor de destino não encontrado.")
				return
			}
		}
		if s.freeMem(to) < 0 {
			fail("o servidor de destino está sem contato com o painel.")
			return
		}
	}
	src := drainSource(name)
	var moving, staying []string
	var queue []string
	for _, a := range s.store.List() {
		if a.Node != src {
			continue
		}
		if err := s.dep.Movable(a); err != nil {
			staying = append(staying, fmt.Sprintf("%s (%s)", a.Name, err))
			continue
		}
		moving = append(moving, a.Name)
		queue = append(queue, a.Name)
	}
	_, dbs := s.store.NodeApps(src)
	for _, d := range dbs {
		staying = append(staying, d+" (banco de dados: ainda roda só no servidor onde foi criado)")
	}
	if len(queue) > 0 {
		if _, ok := s.pickDestinationOr(name, to, false); !ok {
			fail("não há outro servidor com contato para receber as aplicações.")
			return
		}
		if !s.drain.begin(name) {
			fail("este servidor já está sendo esvaziado.")
			return
		}
		go s.runDrain(name, to, queue)
	}
	var msg string
	switch {
	case len(moving) == 0 && len(staying) == 0:
		msg = "O servidor já está vazio."
	case len(moving) == 0:
		msg = "Falha: nada pôde ser movido. Ficam: " + strings.Join(staying, "; ") + "."
	default:
		msg = "Esvaziando: " + strings.Join(moving, ", ") + " vão para outro servidor, uma de cada vez."
		if len(staying) > 0 {
			msg += " Ficam: " + strings.Join(staying, "; ") + "."
		}
		msg += " O resultado de cada uma aparece na atividade."
	}
	s.store.AddEvent("app", name, "Esvaziar servidor: "+msg)
	http.Redirect(w, r, back+url.QueryEscape(msg), http.StatusSeeOther)
}

func (s *Server) pickDestinationOr(from, to string, needWG bool) (string, bool) {
	if to != "" {
		return to, true
	}
	return s.pickDestination(from, needWG)
}

// runDrain moves the apps in order. The destination is chosen again for each one, since the
// memory of the servers changes as apps land on them.
func (s *Server) runDrain(from, to string, apps []string) {
	defer s.drain.end(from)
	var ok, bad []string
	for _, app := range apps {
		a, _ := s.store.Get(app)
		dest, found := s.pickDestinationOr(from, to, a.Domain != "")
		if !found {
			bad = append(bad, app+" (nenhum servidor com contato)")
			continue
		}
		done := make(chan error, 1)
		if err := s.dep.Move(app, dest, func(err error) { done <- err }); err != nil {
			bad = append(bad, fmt.Sprintf("%s (%v)", app, err))
			continue
		}
		if err := <-done; err != nil {
			bad = append(bad, fmt.Sprintf("%s (%v)", app, err))
			continue
		}
		ok = append(ok, app+" → "+serverName(dest))
	}
	msg := "Esvaziar " + from + " terminou."
	if len(ok) > 0 {
		msg += " Movidas: " + strings.Join(ok, ", ") + "."
	}
	if len(bad) > 0 {
		slices.Sort(bad)
		msg += " Falharam: " + strings.Join(bad, "; ") + "."
	}
	s.store.AddEvent("app", from, msg)
}

func serverName(n string) string {
	if n == node.LocalName || n == "" {
		return "este servidor"
	}
	return n
}
