package dbengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/settings"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Moving a database to another server (docs/adr/0010). The database keeps its name, kind, runtime
// and credentials, so what changes for the apps is only where ${{banco.VAR}} points.
//
// Order of events, built so that any failure leaves the source database exactly as it was:
//
//  1. check everything that can be checked (server, engine, port, a running source);
//  2. create the empty database on the new server with the same credentials, while the source
//     keeps serving;
//  3. stop the apps that use it (MoveHooks.Quiesce) so nothing writes during the copy;
//  4. dump on the source, restore on the new server (the file passes through the panel's server in
//     the database's backup folder, 0600, and is erased at the end), and compare the table lists;
//  5. switch the record to the new server and redeploy the apps (MoveHooks.Switched), which
//     refreshes their variables;
//  6. only then delete the source (a server that cannot be reached is warned about, not waited for).
//
// A failure up to step 5 deletes the half-made copy, puts the record back and starts the apps again.

// MoveHooks connect a move to the apps, which dbengine does not know (server.New builds them).
type MoveHooks struct {
	// Quiesce stops the apps that use the database and returns what is needed to start them again,
	// and the names of the apps it stopped (they are redeployed by Switched). nil skips it with a
	// warning in the log.
	Quiesce func(ctx context.Context, log io.Writer) (resume func(), err error)
	// Switched runs once the record points at the new server: it redeploys the apps so that their
	// variables resolve to the new address, and fails when one does not come up.
	Switched func(ctx context.Context, log io.Writer) error
}

const moveTimeout = 90 * time.Minute

// movePlan is a move that passed the checks.
type movePlan struct {
	src, dst store.Database
}

// planMove validates a move of database name to the server called to ("" or node.LocalName = the
// panel's own) and returns the target record (same name and credentials, new server and port).
func (m *Manager) planMove(name, to string) (movePlan, error) {
	src, ok := m.Store.GetDatabase(name)
	if !ok {
		return movePlan{}, errors.New("banco não encontrado")
	}
	if to == node.LocalName {
		to = ""
	}
	if to != "" && validate.Name(to) != nil {
		return movePlan{}, errors.New("servidor inválido")
	}
	if to == src.Node {
		return movePlan{}, errors.New("o banco já está nesse servidor")
	}
	if src.Status != store.DBReady {
		return movePlan{}, errors.New("o banco ainda não está pronto")
	}
	if st := m.State(src); st != "active" {
		return movePlan{}, fmt.Errorf("o banco precisa estar ligado para ser movido (estado: %s)", st)
	}
	dst := src
	dst.Node = to
	dst.Status = store.DBProvisioning
	sp, _ := SpecOf(Kind(src.Kind))
	if to == "" {
		if isDockerDB(src) {
			if _, err := m.dockerClient(); err != nil {
				return movePlan{}, err
			}
		} else if e, err := engineOf(Kind(src.Kind)); err != nil {
			return movePlan{}, err
		} else if _, err := e.locate(); err != nil {
			return movePlan{}, fmt.Errorf("%s não está instalado neste servidor (%w): instale em Bancos de dados", src.Kind, err)
		}
		if m.Settings().DBUser == "" && !isDockerDB(src) {
			return movePlan{}, errors.New("defina o usuário dos bancos nas configurações do painel")
		}
		dst.Port = src.Port
		if m.Store.UsedPorts()[dst.Port] || !canListen("tcp", fmt.Sprintf("0.0.0.0:%d", dst.Port)) {
			if dst.Port = m.pickPort(sp.BasePort); dst.Port == 0 {
				return movePlan{}, errors.New("não há porta livre para o banco")
			}
		}
		return movePlan{src, dst}, nil
	}
	n, ok := m.Store.GetNode(to)
	if !ok {
		return movePlan{}, fmt.Errorf("o servidor %q não existe; veja a lista em Servidores", to)
	}
	if n.WGIP == "" || n.WGPubKey == "" {
		return movePlan{}, fmt.Errorf("o servidor %q ainda não entrou na rede privada (WireGuard): o banco só escuta nela", to)
	}
	if m.Settings().DBUser == "" && !isDockerDB(src) {
		return movePlan{}, errors.New("defina o usuário dos bancos nas configurações do painel")
	}
	dst.Port = src.Port
	if m.Store.UsedPortsOn(to)[dst.Port] {
		if dst.Port = m.freePortOn(to, sp.BasePort); dst.Port == 0 {
			return movePlan{}, errors.New("não há porta livre para o banco nesse servidor")
		}
	}
	if isDockerDB(src) {
		dk, err := m.dockerFor(dst)
		if err != nil {
			return movePlan{}, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := dk.Ping(ctx); err != nil {
			return movePlan{}, fmt.Errorf("o Docker do servidor %s não responde: %w", to, err)
		}
	}
	return movePlan{src, dst}, nil
}

// Move moves a database to another server in the background. The checks run before it returns, so a
// refusal is an error here; progress is in the database's log and events, and Busy reports "move".
func (m *Manager) Move(name, to string, h MoveHooks) error {
	p, err := m.planMove(name, to)
	if err != nil {
		return err
	}
	if !m.begin(name, "move") {
		return errors.New("já há uma operação em andamento neste banco")
	}
	go func() {
		defer m.end(name)
		ctx, cancel := context.WithTimeout(context.Background(), moveTimeout)
		defer cancel()
		_ = m.runMove(ctx, p, h)
	}()
	return nil
}

// MoveWait is Move that waits for the end and returns its outcome (the tests and the CLI use it).
func (m *Manager) MoveWait(ctx context.Context, name, to string, h MoveHooks) error {
	p, err := m.planMove(name, to)
	if err != nil {
		return err
	}
	if !m.begin(name, "move") {
		return errors.New("já há uma operação em andamento neste banco")
	}
	defer m.end(name)
	return m.runMove(ctx, p, h)
}

// where names a server for a message.
func where(n string) string {
	if n == "" {
		return "este servidor"
	}
	return "o servidor " + n
}

func (m *Manager) runMove(ctx context.Context, p movePlan, h MoveHooks) (err error) {
	name := p.src.Name
	lf, lerr := os.OpenFile(m.logPath(name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if lerr != nil {
		lf = nil
	}
	var log io.Writer = io.Discard
	if lf != nil {
		defer lf.Close()
		log = lf
	}
	fmt.Fprintf(log, "\n== movendo %s de %s para %s ==\n", name, where(p.src.Node), where(p.dst.Node))
	m.record("database", name, fmt.Sprintf("Movendo o banco de %s para %s", where(p.src.Node), where(p.dst.Node)))
	defer func() {
		if err != nil {
			fmt.Fprintf(log, "\n== MOVER FALHOU: %v (o banco continua em %s) ==\n", err, where(p.src.Node))
			m.recordT(store.TopicBackupFail, "error", "database", name, "Mover o banco falhou: "+firstLine(err.Error()))
		}
	}()

	// 2. the empty copy on the new server
	if err := m.prepareTarget(p.dst); err != nil {
		return err
	}
	dstInst := m.Instance(p.dst)
	fmt.Fprintf(log, "criando o banco vazio em %s\n", where(p.dst.Node))
	if err := m.doProvision(ctx, dstInst, log); err != nil {
		m.discard(p.dst, log)
		return fmt.Errorf("criar o banco em %s: %w", where(p.dst.Node), err)
	}

	// 3. nothing writes while the data is copied
	resume := func() {}
	if h.Quiesce != nil {
		r, qerr := h.Quiesce(ctx, log)
		if qerr != nil {
			m.discard(p.dst, log)
			if r != nil {
				r()
			}
			return fmt.Errorf("parar as apps que usam o banco: %w", qerr)
		}
		if r != nil {
			resume = r
		}
	} else {
		fmt.Fprintln(log, "AVISO: as apps que usam o banco não foram paradas; o que elas gravarem agora não será copiado")
	}
	fail := func(e error) error {
		m.discard(p.dst, log)
		resume()
		return e
	}

	// 4. dump, restore, compare
	if cerr := m.copyData(ctx, p, dstInst, log); cerr != nil {
		return fail(cerr)
	}

	// 5. cutover
	hadForward := m.ForwardState(p.src).Active
	if err := m.Store.SetDatabaseNode(name, p.dst.Node, p.dst.Port); err != nil {
		return fail(err)
	}
	m.Store.SetDatabaseStatus(name, store.DBReady)
	if hadForward { // the apps that rely on the standard port keep it on the new server
		if ferr := m.EnableForward(name); ferr != nil {
			fmt.Fprintf(log, "AVISO: o repasse da porta padrão não foi refeito em %s: %v\n", where(p.dst.Node), ferr)
		}
	}
	if h.Switched != nil {
		if serr := h.Switched(ctx, log); serr != nil {
			fmt.Fprintf(log, "as apps não subiram com o banco novo (%v): voltando ao servidor antigo\n", serr)
			if rerr := m.Store.SetDatabaseNode(name, p.src.Node, p.src.Port); rerr != nil {
				return fmt.Errorf("%w (e não consegui voltar o registro: %v; o banco antigo segue em %s)", serr, rerr, where(p.src.Node))
			}
			m.discard(p.dst, log)
			if rerr := h.Switched(ctx, log); rerr != nil {
				fmt.Fprintf(log, "AVISO: as apps não subiram de volta: %v\n", rerr)
				resume()
			}
			return fmt.Errorf("redeploy das apps: %w", serr)
		}
	}

	// 6. the source goes away only now
	if cerr := m.discardNow(p.src, log); cerr != nil {
		fmt.Fprintf(log, "AVISO: o banco novo está pronto, mas não consegui limpar o antigo em %s: %v\n", where(p.src.Node), cerr)
		m.record("database", name, fmt.Sprintf("Banco movido; sobrou lixo em %s: %s", where(p.src.Node), firstLine(cerr.Error())))
	}
	fmt.Fprintf(log, "\n== banco movido para %s ==\n", where(p.dst.Node))
	m.record("database", name, "Banco movido para "+where(p.dst.Node))
	return nil
}

// prepareTarget readies what a database on this server needs (the panel's own server as target).
func (m *Manager) prepareTarget(dst store.Database) error {
	if dst.Node != "" || isDockerDB(dst) {
		return nil
	}
	return m.ensureLocalRoot()
}

// ensureLocalRoot creates the database user and the folder that holds every instance here.
func (m *Manager) ensureLocalRoot() error {
	if err := settings.EnsureAppUser(m.Settings().DBUser); err != nil {
		return err
	}
	if err := os.MkdirAll(m.DBRoot(), 0o711); err != nil { // the service user must be able to traverse it
		return err
	}
	return os.Chmod(m.DBRoot(), 0o711)
}

// copyData dumps the source, restores into the new instance and checks that the tables match.
func (m *Manager) copyData(ctx context.Context, p movePlan, dstInst Instance, log io.Writer) error {
	srcInst, srcOps, err := m.opsFor(p.src.Name)
	if err != nil {
		return fmt.Errorf("preparar a origem: %w", err)
	}
	dstOps, err := m.opsOf(dstInst)
	if err != nil {
		return fmt.Errorf("preparar o destino: %w", err)
	}
	if err := os.MkdirAll(m.backupRoot(p.src.Name), 0o700); err != nil {
		return err
	}
	// Not named like a backup (ValidBackupFile): it never shows in the list or gets uploaded.
	file := filepath.Join(m.backupRoot(p.src.Name), randomName("move", "."+srcOps.backupExt()))
	defer func() { _ = os.Remove(file) }()

	fmt.Fprintf(log, "\n== copiando os dados ==\n")
	if err := srcOps.backup(ctx, srcInst, file, log); err != nil {
		return fmt.Errorf("copiar os dados da origem: %w", err)
	}
	// Both ends use the same engine, so the dump of one is the restore of the other. A server that
	// is not this one receives the file at the same path (the backups folder of the database).
	if dstOps.restoreOffline() {
		m.stopDB(dstInst.Database)
		rerr := dstOps.restore(ctx, dstInst, file, log)
		m.startDB(dstInst.Database)
		if rerr != nil {
			return fmt.Errorf("restaurar no destino: %w", rerr)
		}
	} else if err := dstOps.restore(ctx, dstInst, file, log); err != nil {
		return fmt.Errorf("restaurar no destino: %w", err)
	}
	return m.compareTables(ctx, srcInst, srcOps, dstInst, dstOps, log)
}

// compareTables checks that the copy has the same tables/collections as the source. Redis is left
// out: its key listing is a page of a scan, not a stable list.
func (m *Manager) compareTables(ctx context.Context, srcInst Instance, srcOps dbOps, dstInst Instance, dstOps dbOps, log io.Writer) error {
	if Kind(srcInst.Kind) == Redis {
		return nil
	}
	a, err := srcOps.tables(ctx, srcInst)
	if err != nil {
		return fmt.Errorf("conferir a origem: %w", err)
	}
	var b []string
	for i := 0; i < 20; i++ { // a restored server may need a moment to list
		if b, err = dstOps.tables(ctx, dstInst); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if err != nil {
		return fmt.Errorf("conferir o destino: %w", err)
	}
	slices.Sort(a)
	slices.Sort(b)
	if !slices.Equal(a, b) {
		return fmt.Errorf("a cópia não confere com a origem (%d tabelas na origem, %d no destino)", len(a), len(b))
	}
	fmt.Fprintf(log, "conferido: %d tabelas/coleções iguais nos dois lados\n", len(a))
	return nil
}

// discard removes a half-made or no-longer-needed instance, reporting trouble in the log only.
func (m *Manager) discard(d store.Database, log io.Writer) {
	if err := m.discardNow(d, log); err != nil {
		fmt.Fprintf(log, "AVISO: não consegui limpar %s: %v\n", where(d.Node), err)
	}
}

// discardNow removes the running parts and the data of an instance (not the record and not the
// backups folder of the panel, which belongs to the database whatever server it runs on).
func (m *Manager) discardNow(d store.Database, log io.Writer) error {
	fmt.Fprintf(log, "limpando o banco em %s\n", where(d.Node))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if isDockerDB(d) {
		if err := m.dockerDelete(ctx, d, true); err != nil {
			return err
		}
	}
	if d.Node != "" {
		return m.remoteDelete(d)
	}
	_ = m.disableForwardOf(d)
	m.UnexposeOnHub(d.Name)
	m.RemoveHostForward(ctx, d.Name)
	if !isDockerDB(d) {
		_, _ = m.ctl(d, "disable", "--now", "brpaneldb-"+d.Name+".service")
		if err := os.Remove(m.unitFile(d.Name)); err != nil && !os.IsNotExist(err) {
			return err
		}
		_, _ = m.ctl(d, "daemon-reload")
	}
	entries, err := os.ReadDir(filepath.Join(m.DBRoot(), d.Name))
	if err != nil {
		return nil
	}
	var first error
	for _, en := range entries {
		if en.Name() == "backups" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(m.DBRoot(), d.Name, en.Name())); err != nil && first == nil {
			first = err
		}
	}
	return first
}
