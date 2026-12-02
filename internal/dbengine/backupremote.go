package dbengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// RemoteKey is where a backup of the database lives at an S3 destination, relative to the
// destination's own prefix. Retention only ever looks inside RemoteDir.
func RemoteKey(db, file string) string { return path.Join("db", db, file) }

// RemoteDir is the folder (with the trailing slash) that holds the database's backups.
func RemoteDir(db string) string { return path.Join("db", db) + "/" }

// uploadBackup copies a finished local backup to the database's S3 destination, if it has one. A
// failure keeps the local file, goes to the log and raises a backup_fail event.
func (m *Manager) uploadBackup(log io.Writer, name, file string) {
	target := m.Store.DatabaseBackupTarget(name)
	if target == "" || m.Upload == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), backupTimeout)
	defer cancel()
	if err := m.Upload(ctx, target, filepath.Join(m.DBRoot(), name, "backups", file), RemoteKey(name, file)); err != nil {
		fmt.Fprintf(log, "envio ao S3 (%s) FALHOU: %v\n", target, err)
		m.recordT(store.TopicBackupFail, "error", "backup", name, "Envio do backup "+file+" ao S3 ("+target+") falhou; a cópia local foi mantida")
		return
	}
	fmt.Fprintf(log, "enviado ao S3 (%s)\n", target)
}

// FetchBackup downloads a backup of the database from its S3 destination into the local backup
// folder, in the background; Restore applies it afterwards like any local backup.
func (m *Manager) FetchBackup(name, file string) error {
	if !ValidBackupFile(file) {
		return errors.New("nome de backup inválido")
	}
	if _, ok := m.Store.GetDatabase(name); !ok {
		return errors.New("banco não encontrado")
	}
	target := m.Store.DatabaseBackupTarget(name)
	if target == "" || m.Download == nil {
		return errors.New("o banco não tem um destino S3 configurado")
	}
	if !m.begin(name, "download") {
		return errors.New("já há uma operação em andamento neste banco")
	}
	go func() {
		defer m.end(name)
		ctx, cancel := context.WithTimeout(context.Background(), backupTimeout)
		defer cancel()
		lf, _ := os.OpenFile(m.logPath(name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
		if lf != nil {
			defer lf.Close()
		} else {
			lf = os.Stderr
		}
		fmt.Fprintf(lf, "\n== baixando %s do S3 (%s) ==\n", file, target)
		dir := filepath.Join(m.DBRoot(), name, "backups")
		err := os.MkdirAll(dir, 0o750)
		if err == nil {
			err = m.Download(ctx, target, RemoteKey(name, file), filepath.Join(dir, file))
		}
		if err != nil {
			fmt.Fprintf(lf, "FALHOU: %v\n", err)
			m.recordT(store.TopicBackupFail, "error", "backup", name, "Download do backup "+file+" do S3 falhou")
			return
		}
		m.record("backup", name, "Backup "+file+" baixado do S3 ("+target+")")
	}()
	return nil
}
