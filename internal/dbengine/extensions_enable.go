package dbengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// openOpLog opens the database's log for an operation running in the background.
func (m *Manager) openOpLog(name string) (io.Writer, func()) {
	lf, err := os.OpenFile(m.logPath(name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return io.Discard, func() {}
	}
	return lf, func() { lf.Close() }
}

// EnableExtension turns an extension on in an existing PostgreSQL database, in the background
// (installing a package can take minutes): the log and the events say how it ended, and Busy
// reports "extensão" meanwhile. The returned note is the warning to show right away (pg_stat_
// statements restarts the database). Turning one off is not offered: dropping an extension drops
// the data of the columns that use it.
func (m *Manager) EnableExtension(name, id string) (note string, err error) {
	x, ok := ExtensionOf(id)
	if !ok {
		return "", fmt.Errorf("extensão desconhecida: %q (use %s)", id, extensionIDs())
	}
	d, ok := m.Store.GetDatabase(name)
	if !ok {
		return "", errors.New("banco não encontrado")
	}
	if Kind(d.Kind) != Postgres {
		return "", errors.New("extensões só existem no PostgreSQL")
	}
	if d.Status != store.DBReady {
		return "", errors.New("o banco ainda não está pronto")
	}
	if hasExtension(d.Extensions, id) {
		return x.Label + " já está ligada.", nil
	}
	if isDockerDB(d) && x.Package != "" && !imageHas(d.Image, x) {
		return "", fmt.Errorf("a imagem %s não traz %s; crie um banco novo já com a extensão (a imagem muda) e restaure um backup nele", d.Image, x.Label)
	}
	if !m.begin(name, "extensão") {
		return "", errors.New("já há uma operação em andamento neste banco")
	}
	if x.NeedsRestart {
		note = "O banco vai reiniciar para carregar " + x.Label + "."
	}
	go func() {
		defer m.end(name)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		log, closeLog := m.openOpLog(name)
		defer closeLog()
		fmt.Fprintf(log, "\n== ligando a extensão %s ==\n", x.Label)
		if err := m.enableExtension(ctx, d, x, log); err != nil {
			fmt.Fprintf(log, "FALHOU: %v\n", err)
			m.record("database", name, "Falha ao ligar "+x.Label+": "+firstLine(err.Error()))
			return
		}
		m.record("database", name, "Extensão "+x.Label+" ligada")
	}()
	return note, nil
}

func (m *Manager) enableExtension(ctx context.Context, d store.Database, x Extension, log io.Writer) error {
	prev := d.Extensions
	next := strings.Join(append(SplitExtensions(prev), x.ID), ",")
	if x.Preload != "" {
		// the library loads at start: the unit (or the container) changes and the database restarts
		if err := m.Store.SetDatabaseExtensions(d.Name, next); err != nil {
			return err
		}
		d.Extensions = next
		if err := m.reapply(ctx, d, log); err != nil {
			_ = m.Store.SetDatabaseExtensions(d.Name, prev)
			return err
		}
	}
	if err := m.createExtension(ctx, d, x, log); err != nil {
		return err
	}
	return m.Store.SetDatabaseExtensions(d.Name, next)
}
