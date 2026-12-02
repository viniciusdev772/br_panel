package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/volume"
)

// RemoteVolumeKey is where a volume backup of the app lives at an S3 destination, relative to the
// destination's own prefix. Retention only ever looks inside this folder.
func RemoteVolumeKey(app, file string) string { return path.Join("apps", app, file) }

// RemoteVolumeDir is the folder (with the trailing slash) that holds the app's backups.
func RemoteVolumeDir(app string) string { return path.Join("apps", app) + "/" }

// uploadVolumeBackup copies a finished local backup to the app's S3 destination, if it has one.
// A failure keeps the local file, is written to the log and raised as a backup_fail event: the
// backup itself already succeeded.
func (d *Deployer) uploadVolumeBackup(log io.Writer, app, file string) {
	target := d.Store.AppBackupTarget(app)
	if target == "" || d.Upload == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), volumeBackupTimeout)
	defer cancel()
	if err := d.Upload(ctx, target, filepath.Join(d.Paths.VolumeBackupDir(app), file), RemoteVolumeKey(app, file)); err != nil {
		fmt.Fprintf(log, "%s: envio ao S3 (%s) FALHOU: %v\n", file, target, err)
		d.recordT(store.TopicBackupFail, "error", app, "Envio do backup "+file+" ao S3 ("+target+") falhou; a cópia local foi mantida")
		return
	}
	fmt.Fprintf(log, "%s: enviado ao S3 (%s)\n", file, target)
}

// FetchVolumeBackup downloads a backup of the app from its S3 destination into the local backup
// folder, in the background. Afterwards it is listed like any local backup and RestoreVolume
// applies it.
func (d *Deployer) FetchVolumeBackup(app, file string) error {
	if _, ok := volume.ParseFile(file); !ok {
		return errors.New("nome de backup inválido")
	}
	target := d.Store.AppBackupTarget(app)
	if target == "" || d.Download == nil {
		return errors.New("a aplicação não tem um destino S3 configurado")
	}
	if !d.beginVolume(app, "download") {
		return errVolumeBusy
	}
	go func() {
		defer d.endVolume(app)
		log, done := d.volumeLog(app)
		defer done()
		ctx, cancel := context.WithTimeout(context.Background(), volumeBackupTimeout)
		defer cancel()
		fmt.Fprintf(log, "\n== baixando %s do S3 (%s) em %s ==\n", file, target, time.Now().Format(time.RFC3339))
		dir := d.Paths.VolumeBackupDir(app)
		err := os.MkdirAll(dir, 0o750)
		if err == nil {
			err = d.Download(ctx, target, RemoteVolumeKey(app, file), filepath.Join(dir, file))
		}
		if err != nil {
			fmt.Fprintf(log, "FALHOU: %v\n", err)
			d.recordT(store.TopicBackupFail, "error", app, "Download do backup "+file+" do S3 falhou")
			return
		}
		fmt.Fprintf(log, "baixado: %s\n", file)
		d.record(app, "Backup "+file+" baixado do S3 ("+target+")")
	}()
	return nil
}
