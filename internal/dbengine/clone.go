package dbengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Clone creates a new database of the same kind, runtime and server as src and fills it from a
// backup: the file the admin names (one of src's backups, on this server or at its S3 destination)
// or, when none is named, a dump of src taken right now. The source is only read: a dump taken for
// the clone is deleted again once it has been copied.
//
// The new database is created and provisioned in the background like any other; the data is
// restored (with the ordinary Restore) as soon as it is ready, so the usual busy flag, log and
// events apply. Accounts and external-access settings of the source are not copied.
func (m *Manager) Clone(src, newName, file string) (store.Database, error) {
	if err := validate.Name(newName); err != nil {
		return store.Database{}, err
	}
	d, ok := m.Store.GetDatabase(src)
	if !ok {
		return store.Database{}, errors.New("banco de origem não encontrado")
	}
	if d.Status != store.DBReady {
		return store.Database{}, errors.New("o banco de origem ainda não está pronto")
	}
	if newName == src {
		return store.Database{}, errors.New("o banco novo precisa de outro nome")
	}
	fromS3 := false
	if file != "" {
		if !ValidBackupFile(file) {
			return store.Database{}, errors.New("nome de backup inválido")
		}
		if _, local := m.BackupPath(src, file); !local {
			if m.Store.DatabaseBackupTarget(src) == "" || m.Download == nil {
				return store.Database{}, errors.New("backup não encontrado neste servidor e o banco não tem destino S3")
			}
			fromS3 = true
		}
	} else if m.Busy(src) != "" {
		return store.Database{}, errors.New("já há uma operação em andamento no banco de origem")
	}
	opts := CreateOpts{Node: d.Node, Project: d.Project} // the copy sits beside the original
	if d.Runtime == store.RuntimeDocker {
		opts.Runtime, opts.Image = store.RuntimeDocker, d.Image
	}
	nd, err := m.CreateWith(newName, Kind(d.Kind), opts)
	if err != nil {
		return store.Database{}, err
	}
	m.record("database", newName, "Clone de "+src+" iniciado")
	go m.finishClone(d, nd.Name, file, fromS3)
	return nd, nil
}

// finishClone gets the backup into the new database's folder and restores it.
func (m *Manager) finishClone(src store.Database, dst, file string, fromS3 bool) {
	fail := func(lf io.Writer, err error) {
		fmt.Fprintf(lf, "\nclonagem FALHOU: %v\n", err)
		m.recordT(store.TopicBackupFail, "error", "backup", dst, "Clonagem de "+src.Name+" falhou: "+firstLine(err.Error()))
	}
	// wait for provisioning (it truncates the log when it starts, so the log is opened after)
	deadline := time.Now().Add(provisionTimeout)
	for {
		g, ok := m.Store.GetDatabase(dst)
		if !ok {
			return // deleted meanwhile
		}
		if g.Status == store.DBReady {
			break
		}
		if g.Status == store.DBFailed || time.Now().After(deadline) {
			m.recordT(store.TopicBackupFail, "error", "backup", dst, "Clonagem de "+src.Name+" cancelada: o banco novo não ficou pronto")
			return
		}
		time.Sleep(time.Second)
	}
	lf, err := os.OpenFile(m.logPath(dst), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		lf = os.Stderr
	} else {
		defer lf.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), backupTimeout)
	defer cancel()
	dir := filepath.Join(m.DBRoot(), dst, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fail(lf, err)
		return
	}
	fmt.Fprintf(lf, "\n== clonando %s ==\n", src.Name)
	var err2 error
	switch {
	case file == "":
		file, err2 = m.dumpFor(ctx, src, dir, lf)
	case fromS3:
		fmt.Fprintf(lf, "baixando %s do S3 (%s)\n", file, m.Store.DatabaseBackupTarget(src.Name))
		err2 = m.Download(ctx, m.Store.DatabaseBackupTarget(src.Name), RemoteKey(src.Name, file), filepath.Join(dir, file))
	default:
		p, _ := m.BackupPath(src.Name, file)
		err2 = copyFile0600(p, filepath.Join(dir, file))
	}
	if err2 != nil {
		fail(lf, err2)
		return
	}
	if err := m.Restore(dst, file); err != nil {
		fail(lf, err)
	}
}

// dumpFor takes a backup of src into the source's own backup folder (where the engines write it,
// also on another server), copies it into dir and deletes the original: the source's list of
// backups is left as it was.
func (m *Manager) dumpFor(ctx context.Context, src store.Database, dir string, log io.Writer) (string, error) {
	if !m.begin(src.Name, "clone") {
		return "", errors.New("já há uma operação em andamento no banco de origem")
	}
	defer m.end(src.Name)
	inst, ops, err := m.opsFor(src.Name)
	if err != nil {
		return "", err
	}
	file := time.Now().Format("20060102-150405") + "." + ops.backupExt()
	tmp := filepath.Join(inst.BackupDir(), file)
	fmt.Fprintf(log, "dump do banco de origem → %s\n", file)
	if err := ops.backup(ctx, inst, tmp, log); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	defer os.Remove(tmp)
	return file, copyFile0600(tmp, filepath.Join(dir, file))
}

func copyFile0600(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}
