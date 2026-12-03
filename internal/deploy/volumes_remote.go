package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Storage of an app on another server (docs/adr/0010): the folders, files and mount points are made
// on that server through its agent (node.Storage), with the same owners and modes as here. Backups
// are archived there and stream back to this server's backup folder, so scheduling, retention, the
// S3 destination and the download keep working from the panel exactly as for a local app.

// storageOf is the storage interface of a server, or why it has none (an agent of an old version).
func storageOf(srv node.Node) (node.Storage, error) {
	if s, ok := srv.(node.Storage); ok {
		return s, nil
	}
	return nil, fmt.Errorf("o servidor %s não sabe guardar pastas: atualize o agente dele", srv.Name())
}

// prepareMountsRemote is prepareMounts for a systemd app on another server.
func (d *Deployer) prepareMountsRemote(a store.App) (mountSetup, error) {
	var m mountSetup
	user, err := d.remoteUser()
	if err != nil {
		return m, err
	}
	st, err := storageOf(d.serverFor(a))
	if err != nil {
		return m, err
	}
	owner := node.Owner{User: user}
	src := d.ProjectDir(a)
	for _, mo := range d.Store.ListMounts(a.Name) {
		if err := validate.Mount(mo.Kind, mo.Name, mo.Source, mo.Target, mo.Content, d.DataDir); err != nil {
			return m, fmt.Errorf("armazenamento %q: %w", mo.Name, err)
		}
		var source string
		switch mo.Kind {
		case store.MountVolume:
			source = d.Paths.VolumeDir(a.Name, mo.Name)
			if err := st.PrepareVolume(source, owner); err != nil {
				return m, fmt.Errorf("pasta guardada %q no servidor %s: %w", mo.Name, a.Node, err)
			}
		case store.MountBind:
			if err := st.CheckBind(mo.Source, false); err != nil {
				return m, fmt.Errorf("montagem %q no servidor %s: %w", mo.Name, a.Node, err)
			}
			source = mo.Source
		case store.MountFile:
			source = d.Paths.FileMount(a.Name, mo.ID)
			if err := st.PrepareFile(source, mo.Content, owner); err != nil {
				return m, fmt.Errorf("arquivo montado %q no servidor %s: %w", mo.Name, a.Node, err)
			}
		}
		target := mo.Target
		if !filepath.IsAbs(target) {
			target = filepath.Join(src, target)
		}
		// The agent refuses a link in the checkout on the way to a relative target.
		if err := st.PrepareMountPoint(target, mo.Kind == store.MountFile); err != nil {
			return m, fmt.Errorf("montagem %q no servidor %s: %w", mo.Name, a.Node, err)
		}
		if mo.Kind == store.MountFile {
			m.ReadOnly = append(m.ReadOnly, source+":"+target)
		} else {
			m.Bind = append(m.Bind, source+":"+target)
		}
		m.Env = append(m.Env, [2]string{validate.MountEnvName(mo.Name), source})
	}
	return m, nil
}

// prepareDockerMountsRemote is prepareDockerMounts on another server: the sources are made there,
// owned by the image user's numeric ids, and the agent judges every bind source again with the
// rules of validate.DockerBindSource when the container is created.
func (d *Deployer) prepareDockerMountsRemote(a store.App, owner string) (dockerMounts, error) {
	var out dockerMounts
	st, err := storageOf(d.serverFor(a))
	if err != nil {
		return out, err
	}
	uid, gid, hasOwner := parseOwner(owner)
	o := node.Owner{IDs: hasOwner, UID: uid, GID: gid}
	for _, mo := range d.Store.ListMounts(a.Name) {
		if err := validate.ContainerMount(mo.Target); err != nil {
			return out, fmt.Errorf("armazenamento %q: %w", mo.Name, err)
		}
		var source string
		switch mo.Kind {
		case store.MountVolume:
			source = d.Paths.VolumeDir(a.Name, mo.Name)
			if err := st.PrepareVolume(source, o); err != nil {
				return out, fmt.Errorf("armazenamento %q no servidor %s: %w", mo.Name, a.Node, err)
			}
		case store.MountBind:
			if err := st.CheckBind(mo.Source, true); err != nil {
				return out, fmt.Errorf("armazenamento %q no servidor %s: %w", mo.Name, a.Node, err)
			}
			source = mo.Source
		case store.MountFile:
			source = d.Paths.FileMount(a.Name, mo.ID)
			if err := st.PrepareFile(source, mo.Content, o); err != nil {
				return out, fmt.Errorf("armazenamento %q no servidor %s: %w", mo.Name, a.Node, err)
			}
		default:
			return out, fmt.Errorf("armazenamento %q: tipo desconhecido", mo.Name)
		}
		out.Mounts = append(out.Mounts, docker.Mount{Type: "bind", Source: source, Target: mo.Target, ReadOnly: mo.Kind == store.MountFile})
		out.Env = append(out.Env, [2]string{validate.MountEnvName(mo.Name), mo.Target})
	}
	tls, err := d.prepareTLSMounts(a, owner)
	if err != nil {
		return out, err
	}
	out.Mounts = append(out.Mounts, tls...)
	return out, nil
}

// hashWriter / hashReader compute the SHA-256 of what passes, so the panel can check that the
// archive it stored or sent is the one the server reported.
type hashWriter struct {
	w io.Writer
	h interface {
		io.Writer
		Sum([]byte) []byte
	}
}

func (h hashWriter) Write(b []byte) (int, error) {
	n, err := h.w.Write(b)
	_, _ = h.h.Write(b[:n])
	return n, err
}

// archiveVolumeRemote writes the volume dir of a server to dst (through a temporary name, like
// archiveVolumeOf), checking the checksum the agent reports against the bytes stored.
func archiveVolumeRemote(ctx context.Context, st node.Storage, dir, dst string, numeric bool) error {
	tmp := dst + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	h := sha256.New()
	sum, err := st.VolumeArchive(ctx, node.VolumeArchiveReq{Dir: dir, Numeric: numeric}, hashWriter{f, h})
	if err == nil && sum != hex.EncodeToString(h.Sum(nil)) {
		err = errors.New("a cópia chegou diferente da enviada pelo servidor (checksum); tente de novo")
	}
	if err := errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// restoreOwner is who gets the files of a restore on a server: the apps' account, or for a docker
// app the numeric owner of the active release's image user.
func (d *Deployer) restoreOwner(a store.App) node.Owner {
	if a.IsDocker() {
		if rel, ok := d.Store.ActiveRelease(a.Name); ok {
			if uid, gid, ok := parseOwner(rel.Owner); ok {
				return node.Owner{IDs: true, UID: uid, GID: gid}
			}
		}
		return node.Owner{}
	}
	return node.Owner{User: d.Settings().AppUser}
}

// restoreVolumeRemote is restoreVolume on another server: the backup streams to the staging folder
// there, its checksum is checked against the file's, and only then are the instances stopped, the
// folder swapped and the instances started again.
func (d *Deployer) restoreVolumeRemote(ctx context.Context, a store.App, vol, backup string, log io.Writer) error {
	app := a.Name
	srv := d.serverFor(a)
	st, err := storageOf(srv)
	if err != nil {
		return err
	}
	f, err := os.Open(backup)
	if err != nil {
		return err
	}
	defer f.Close()
	dir := d.Paths.VolumeDir(app, vol)
	h := sha256.New()
	fmt.Fprintf(log, "enviando o backup ao servidor %s\n", a.Node)
	sum, err := st.VolumeExtract(ctx, node.VolumeExtractReq{Dir: dir, Numeric: a.IsDocker(), Owner: d.restoreOwner(a)}, io.TeeReader(f, h))
	if err == nil && sum != hex.EncodeToString(h.Sum(nil)) {
		err = errors.New("o servidor recebeu o backup diferente do arquivo (checksum)")
	}
	if err != nil {
		_ = srv.RemoveAll(dir + node.RestoreSuffix)
		return err
	}
	unlock, err := d.lockApp(ctx, app)
	if err != nil {
		_ = srv.RemoveAll(dir + node.RestoreSuffix)
		return fmt.Errorf("outra operação do app (deploy, escala ou reinício) não terminou a tempo: %w", err)
	}
	defer unlock()
	be := d.backendFor(a)
	control := func(action string) error {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if out, err := be.control(cctx, a, action); err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	}
	_ = control("stop")
	fmt.Fprintln(log, "instâncias paradas para trocar a pasta")
	if err := st.VolumeSwap(dir); err != nil {
		_ = srv.RemoveAll(dir + node.RestoreSuffix)
		_ = control("start")
		return err
	}
	err = control("start")
	fmt.Fprintln(log, "instâncias iniciadas de novo")
	return err
}

// ---- moving the storage with the app ----

// movesStorage lists the mounts a move has to look after: the volumes (copied) and the host folders
// (which must already exist on the destination; they are not copied).
func (d *Deployer) movesStorage(app string) (vols, binds []store.Mount) {
	for _, mo := range d.Store.ListMounts(app) {
		switch mo.Kind {
		case store.MountVolume:
			vols = append(vols, mo)
		case store.MountBind:
			binds = append(binds, mo)
		}
	}
	return vols, binds
}

// copyVolume streams one volume from one server to the other through the panel, which only
// connects the two ends: nothing is stored here. The data lands in the staging folder of the
// destination; both servers' SHA-256 of the stream must agree before it is accepted.
func copyVolume(ctx context.Context, from, to node.Storage, dir string, owner node.Owner, numeric bool) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pr, pw := io.Pipe()
	var srcSum string
	var srcErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		srcSum, srcErr = from.VolumeArchive(ctx, node.VolumeArchiveReq{Dir: dir, Numeric: numeric}, pw)
		_ = pw.CloseWithError(srcErr) // nil is a clean end of stream
	}()
	dstSum, dstErr := to.VolumeExtract(ctx, node.VolumeExtractReq{Dir: dir, Owner: owner, Numeric: numeric}, pr)
	// Unblocks the sender when the receiver gave up early.
	_ = pr.CloseWithError(errors.Join(dstErr, io.ErrClosedPipe))
	<-done
	switch {
	case srcErr != nil:
		return fmt.Errorf("lendo a pasta na origem: %w", srcErr)
	case dstErr != nil:
		return fmt.Errorf("gravando a pasta no destino: %w", dstErr)
	case srcSum != dstSum:
		return errors.New("a pasta chegou diferente do que saiu da origem (checksum); nada foi trocado")
	}
	return nil
}

// moveStorage is the first step of a move of an app that has storage, run while the app still
// belongs to its old server: it stops the app there (a folder in use cannot be copied
// consistently), checks the host folders exist on the destination, streams every volume across
// and puts the copies in place. The old server keeps everything: it is only cleaned by
// finishMove after the new copy answers. On any failure the app is started again where it was
// and the partial copies are removed. It returns whether the app was stopped.
func (d *Deployer) moveStorage(ctx context.Context, old, cur store.App, log io.Writer) (bool, error) {
	vols, binds := d.movesStorage(old.Name)
	if len(vols) == 0 && len(binds) == 0 {
		return false, nil
	}
	fromSrv, toSrv := d.serverFor(old), d.serverFor(cur)
	from, err := storageOf(fromSrv)
	if err != nil {
		return false, err
	}
	to, err := storageOf(toSrv)
	if err != nil {
		return false, err
	}
	for _, mo := range binds {
		if err := to.CheckBind(mo.Source, false); err != nil {
			return false, fmt.Errorf("a pasta do servidor %q (montagem %q) precisa existir também em %s, pois não é copiada: %w", mo.Source, mo.Name, serverLabel(cur.Node), err)
		}
	}
	owner := node.Owner{User: d.Settings().AppUser}
	unlock, err := d.lockApp(ctx, old.Name)
	if err != nil {
		return false, fmt.Errorf("outra operação do app não terminou a tempo: %w", err)
	}
	defer unlock()

	be := d.backendFor(old)
	control := func(action string) error {
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if out, err := be.control(cctx, old, action); err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	}
	published := be.published(old)
	if published {
		fmt.Fprintf(log, "parando a aplicação em %s para copiar as pastas guardadas (ela volta se a mudança falhar)\n", serverLabel(old.Node))
		if err := control("stop"); err != nil {
			return false, fmt.Errorf("não consegui parar a aplicação em %s antes de copiar as pastas: %w", serverLabel(old.Node), err)
		}
	}
	fail := func(err error) (bool, error) {
		for _, mo := range vols {
			_ = toSrv.RemoveAll(d.Paths.VolumeDir(old.Name, mo.Name) + node.RestoreSuffix)
		}
		_ = toSrv.RemoveAll(d.Paths.VolumesDir(old.Name))
		if published {
			if serr := control("start"); serr != nil {
				fmt.Fprintf(log, "AVISO: não consegui iniciar de novo a aplicação em %s: %v\n", serverLabel(old.Node), serr)
			}
		}
		return false, err
	}
	for _, mo := range vols {
		dir := d.Paths.VolumeDir(old.Name, mo.Name)
		fmt.Fprintf(log, "copiando a pasta guardada %s de %s para %s\n", mo.Name, serverLabel(old.Node), serverLabel(cur.Node))
		// A container's files keep the numeric owners of its image user, the same on every
		// server; a systemd app's go to the app account of the destination, whose uid may differ.
		if err := copyVolume(ctx, from, to, dir, owner, old.IsDocker()); err != nil {
			return fail(fmt.Errorf("pasta guardada %q: %w", mo.Name, err))
		}
	}
	for _, mo := range vols {
		if err := to.VolumeSwap(d.Paths.VolumeDir(old.Name, mo.Name)); err != nil {
			return fail(fmt.Errorf("pasta guardada %q: %w", mo.Name, err))
		}
	}
	if len(vols) > 0 {
		fmt.Fprintf(log, "%d pasta(s) guardada(s) copiada(s) e conferidas nos dois servidores\n", len(vols))
	}
	return published, nil
}

// undoMoveStorage puts the app back to work on its old server after the deploy on the new one
// failed: the copies on the destination go away and the old instances start again.
func (d *Deployer) undoMoveStorage(mv moveState, log io.Writer) {
	if !mv.storage {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	to := d.serverFor(mv.cur)
	_ = to.RemoveAll(d.Paths.VolumesDir(mv.cur.Name))
	_ = to.RemoveAll(d.Paths.FilesDir(mv.cur.Name))
	if mv.stopped {
		if out, err := d.backendFor(mv.old).control(ctx, mv.old, "start"); err != nil {
			fmt.Fprintf(log, "AVISO: não consegui iniciar de novo a aplicação em %s: %v: %s\n", serverLabel(mv.old.Node), err, out)
		}
	}
}

// eraseOldStorage deletes the folders and files of the app on the server it left, once the new
// copy answers.
func (d *Deployer) eraseOldStorage(mv moveState) {
	if !mv.storage {
		return
	}
	from := d.serverFor(mv.old)
	for _, p := range []string{d.Paths.VolumesDir(mv.old.Name), d.Paths.FilesDir(mv.old.Name)} {
		if err := from.RemoveAll(p); err != nil {
			d.Store.AddEvent("app", mv.old.Name, fmt.Sprintf("Não consegui apagar %s no servidor %s: %v", p, serverLabel(mv.old.Node), err))
		}
	}
}
