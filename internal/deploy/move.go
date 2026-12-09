package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// Moving an app to another server (docs/adr/0010) is a deploy on the destination followed by the
// cleanup of the old server. The order is what keeps the site up: the old instances keep running
// and Nginx keeps pointing at them until the new ones answer on their port (the vhost is
// published last, like in any deploy); only then are the old units and files removed. A failure
// before that puts the app back on its old server and removes what was started on the new one.

// moveOp is the "this deploy is a move" variation of a deploy run.
type moveOp struct {
	from string      // source server (filled by beginMove; "" = the panel's own)
	to   string      // destination server ("" = the panel's own)
	done func(error) // called once, with the outcome of the whole move
}

// tryShipMoveImage attempts to stream the active release image of a Docker app from its origin
// server to the move destination so the move skips cloning and rebuilding (docs/adr/0011).
// On any failure it logs a warning and returns empty strings so the caller falls back to the
// regular build/pull path on the destination.
func (d *Deployer) tryShipMoveImage(ctx context.Context, a store.App, opts startOpts, log io.Writer) (ref, commit, msg string) {
	if opts.move == nil || !a.IsDocker() || a.Docker.Source == "compose" {
		return "", "", ""
	}
	oldRel, ok := d.Store.ActiveRelease(a.Name)
	if !ok || oldRel.Image == "" || !strings.HasPrefix(oldRel.Image, docker.ReservedRepo) {
		return "", "", ""
	}
	if err := d.ShipImage(ctx, log, opts.move.from, a.Node, oldRel.Image); err != nil {
		fmt.Fprintf(log, "AVISO: não foi possível enviar a imagem pronta de %s (%v); seguindo com o build/download no destino.\n", serverLabel(opts.move.from), err)
		return "", "", ""
	}
	return oldRel.Image, oldRel.Commit, oldRel.CommitMsg
}

// errMoveNotStarted is the outcome of a move whose deploy ended before it could begin.
var errMoveNotStarted = errors.New("a mudança foi cancelada antes de começar (a aplicação foi excluída ou o log do deploy não abriu)")

// moveState is what a move remembers between its steps.
type moveState struct {
	old, cur store.App
	storage  bool // the app has volumes or host folders that were looked after (volumes_remote.go)
	stopped  bool // the old instances were stopped to copy the volumes: abortMove starts them again
}

// Movable says why the app cannot change server at all (nil = it can). The reasons are written
// for the person: what is in the way and what to do about it.
func (d *Deployer) Movable(a store.App) error {
	if a.IsDocker() && a.Docker.Source == "compose" {
		return errors.New("apps Docker de origem compose ainda não mudam de servidor; crie a aplicação de novo no servidor desejado")
	}
	return nil
}

// CheckMove validates moving a to the server called to ("" or node.LocalName = the panel's own).
func (d *Deployer) CheckMove(a store.App, to string) error {
	if to == node.LocalName {
		to = ""
	}
	if err := d.Movable(a); err != nil {
		return err
	}
	if to == a.Node {
		return errors.New("a aplicação já está nesse servidor")
	}
	if to != "" {
		if _, ok := d.Store.GetNode(to); !ok {
			return fmt.Errorf("o servidor %q não existe; veja a lista em Servidores", to)
		}
		if a.IsDocker() {
			// The app is published again from scratch there: it must pass what a container app on
			// that server must (source, databases, storage) and, to build, have the apps' user.
			cand := a
			cand.Node = to
			if err := d.remoteDockerOK(cand); err != nil {
				return err
			}
			if !a.Docker.NeedsRepo() {
				return nil
			}
		}
		if _, err := d.remoteUser(); err != nil {
			return err
		}
	}
	return nil
}

// Move changes the server of the app. A published app is deployed on the destination in the
// background (done, when not nil, receives the outcome); an app that never ran just changes its
// setting. The error is a validation failure, in Portuguese.
func (d *Deployer) Move(name, to string, done func(error)) error {
	if to == node.LocalName {
		to = ""
	}
	a, ok := d.Store.Get(name)
	if !ok {
		return errors.New("aplicação não encontrada")
	}
	if err := d.CheckMove(a, to); err != nil {
		return err
	}
	// A first deploy still running has written nothing yet but would go on on the old server:
	// it takes the normal path below, which refuses while a deploy runs.
	if !d.backendFor(a).published(a) && a.LastDeploy.IsZero() && a.Status != store.StatusDeploying {
		if err := d.Store.SetNode(name, to); err != nil {
			return err
		}
		d.Store.AddEvent("app", name, "Aplicação movida para "+serverLabel(to))
		if done != nil {
			done(nil)
		}
		return nil
	}
	if !d.markMoving(name, true) {
		return errors.New("esta aplicação já está mudando de servidor; espere terminar")
	}
	// The start goroutine always calls done (deploy.go), so the mark is always cleared.
	finish := func(err error) {
		d.markMoving(name, false)
		if done != nil {
			done(err)
		}
	}
	if !d.start(name, "mudança para "+serverLabel(to), startOpts{move: &moveOp{to: to, done: finish}}) {
		d.markMoving(name, false)
		return errors.New("há um deploy desta aplicação em andamento; espere terminar e tente de novo")
	}
	return nil
}

// markMoving sets or clears the "being moved" mark of an app; setting fails when it is already set.
func (d *Deployer) markMoving(name string, on bool) bool {
	d.moveMu.Lock()
	defer d.moveMu.Unlock()
	if d.moves == nil {
		d.moves = map[string]bool{}
	}
	if !on {
		delete(d.moves, name)
		return true
	}
	if d.moves[name] {
		return false
	}
	d.moves[name] = true
	return true
}

// Moving reports whether the app is being moved between servers right now.
func (d *Deployer) Moving(name string) bool {
	d.moveMu.Lock()
	defer d.moveMu.Unlock()
	return d.moves[name]
}

func serverLabel(n string) string {
	if n == "" {
		return "este servidor"
	}
	return n
}

// beginMove points the app at its destination for the deploy that follows.
func (d *Deployer) beginMove(ctx context.Context, a store.App, to string, log io.Writer) (moveState, error) {
	if err := d.CheckMove(a, to); err != nil {
		return moveState{}, err
	}
	cur := a
	cur.Node = to
	stopped, err := d.moveStorage(ctx, a, cur, log)
	if err != nil {
		return moveState{}, err
	}
	storage := len(d.Store.ListMounts(a.Name)) > 0
	if err := d.Store.SetNode(a.Name, to); err != nil {
		d.undoMoveStorage(moveState{old: a, cur: cur, storage: storage, stopped: stopped}, log)
		return moveState{}, err
	}
	if stopped {
		fmt.Fprintf(log, "movendo de %s para %s: a aplicação antiga fica parada, com os dados intactos, até a nova responder\n", serverLabel(a.Node), serverLabel(to))
	} else {
		fmt.Fprintf(log, "movendo de %s para %s: a aplicação antiga continua no ar até a nova responder\n", serverLabel(a.Node), serverLabel(to))
	}
	return moveState{old: a, cur: cur, storage: storage, stopped: stopped}, nil
}

// publishStep is the nginx step of a deploy. In a move it first waits for the new instances: a
// deploy succeeds even when the app crashes at start, and a move must not point the site at a
// broken copy and then remove the one that works.
func (d *Deployer) publishStep(ctx context.Context, a store.App, log io.Writer, opts startOpts) error {
	if opts.move != nil && !a.IsDocker() { // a container passed the health gate already
		if err := d.moveReady(ctx, a); err != nil {
			return err
		}
	}
	return d.publishApp(ctx, a, log)
}

// moveReady checks that every instance of an app with a domain answers on its port on the
// destination. An app without a domain may be a worker that never listens: it is not judged.
func (d *Deployer) moveReady(ctx context.Context, a store.App) error {
	if a.Domain == "" || a.Port == 0 {
		return nil
	}
	srv, host := d.serverFor(a), d.instanceHost(a)
	wait := max(d.watchTimes.site, instanceReadyTimeout)
	for k := 0; k < max(a.Replicas, 1); k++ {
		if !srv.Listening(ctx, host, a.InstancePort(k), wait) {
			return fmt.Errorf("a instância %d não respondeu na porta %d em %s; o site continua no servidor antigo. Confira se o app escuta em $HOST:$PORT", k, a.InstancePort(k), serverLabel(a.Node))
		}
	}
	return nil
}

// abortMove puts the app back on its old server and removes what the failed deploy started on the
// new one. The old instances were never stopped.
func (d *Deployer) abortMove(mv moveState, log io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_ = d.Store.SetNode(mv.old.Name, mv.old.Node)
	fmt.Fprintf(log, "desfazendo: a aplicação continua em %s\n", serverLabel(mv.old.Node))
	_ = d.backendFor(mv.cur).remove(ctx, mv.cur, io.Discard)
	if mv.cur.Remote() {
		d.removeRemoteEdge(ctx, io.Discard, mv.cur)
		_ = d.serverFor(mv.cur).RemoveAll(d.Paths.AppDir(mv.cur.Name))
	} else {
		d.discard(mv.cur.Name, d.Paths.AppDir(mv.cur.Name))
	}
	d.undoMoveStorage(mv, log)
	if mv.old.Domain != "" { // the vhost may already point at the new place
		if err := d.publishSite(ctx, log, mv.old); err != nil {
			fmt.Fprintf(log, "AVISO: não consegui republicar o site no servidor antigo: %v\n", err)
		}
	}
}

// finishMove stops and removes the app on its old server, now that the new one answers. A failure
// is only a warning: the move happened, and what is left behind is said in the log and the feed.
func (d *Deployer) finishMove(mv moveState, log io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	old := mv.old
	if err := d.backendFor(old).remove(ctx, old, log); err != nil {
		msg := fmt.Sprintf("a aplicação já roda em %s, mas não consegui parar a cópia antiga em %s (%v); apague as units brpanel-%s* de lá quando o servidor responder", serverLabel(mv.cur.Node), serverLabel(old.Node), err, old.Name)
		fmt.Fprintln(log, "AVISO:", msg)
		d.Store.AddEvent("app", old.Name, "Mudança concluída, com ressalva: "+msg)
		return
	}
	d.eraseOldStorage(mv)
	if old.Remote() {
		d.removeRemoteEdge(ctx, log, old)
		if err := d.serverFor(old).RemoveAll(d.Paths.AppDir(old.Name)); err != nil {
			d.Store.AddEvent("app", old.Name, fmt.Sprintf("Não consegui apagar a pasta da aplicação no servidor %s: %v", old.Node, err))
		}
	} else {
		d.discard(old.Name, d.Paths.AppDir(old.Name))
	}
	if old.IsDocker() {
		// The images of the earlier versions were on the old server and went with it: a rollback to
		// them would find nothing to start, so only the version just published stays in the list.
		d.Store.PruneReleases(old.Name, 1)
	}
	fmt.Fprintf(log, "cópia antiga removida de %s\n", serverLabel(old.Node))
	d.Store.AddEvent("app", old.Name, fmt.Sprintf("Aplicação movida de %s para %s", serverLabel(old.Node), serverLabel(mv.cur.Node)))
}
