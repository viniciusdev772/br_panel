package dbengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
)

const poolTimeout = 10 * time.Minute

// ---- the server a database's helper services run on ----

// localNode is this server as a node.Node (tests replace it through Manager.LocalNode).
func (m *Manager) localNode() node.Node {
	if m.LocalNode != nil {
		return m.LocalNode
	}
	return node.Local{}
}

// svc is the server where a database lives, with the runner that executes programs there as the
// database user. The pooler and the recovery code work the same way on this server and on
// another one: only the Node and the runner differ.
type svc struct {
	m    *Manager
	inst Instance
	srv  node.Node
	r    runner
}

// On this server the runner is anchored at the database's folder (safefile.go): pool/ and
// pgbackrest/ belong to the database user, and root writes pgbouncer.ini, userlist.txt and
// pgbackrest.conf there, so a plain path would follow a link that user planted (and chown its
// target to it).
func (m *Manager) svcFor(inst Instance) svc {
	if inst.Remote() {
		return svc{m: m, inst: inst, srv: m.serverFor(inst.Database), r: m.runnerFor(inst)}
	}
	return svc{m: m, inst: inst, srv: m.localNode(), r: m.runnerFor(inst)}
}

// which finds a program on the server.
func (s svc) which(name string) string {
	extra := []string{"/usr/sbin", "/usr/bin", "/usr/local/bin", "/usr/local/sbin"}
	if s.r.rn != nil {
		return s.r.which(extra, name)
	}
	return which(extra, name)
}

// ensureProgram returns the path of a program, installing the package that ships it (from the
// closed list of node.PackagesOK) when the server lacks it.
func (s svc) ensureProgram(ctx context.Context, log io.Writer, program, pkg string) (string, error) {
	if p := s.which(program); p != "" {
		return p, nil
	}
	pk, ok := s.srv.(node.Packager)
	if !ok {
		return "", fmt.Errorf("%s não está instalado e o servidor não instala pacotes", program)
	}
	fmt.Fprintf(log, "instalando %s no servidor %s…\n", pkg, s.srv.Name())
	if err := pk.InstallPackages(ctx, log, []string{pkg}); err != nil {
		return "", fmt.Errorf("instalar %s: %w", pkg, err)
	}
	if p := s.which(program); p != "" {
		return p, nil
	}
	return "", fmt.Errorf("%s não foi encontrado depois de instalar o pacote %s", program, pkg)
}

// mkdirPrivate creates a folder only the database user can enter.
func (s svc) mkdirPrivate(ctx context.Context, log io.Writer, dir string) error {
	if s.r.rn == nil {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
		return chownTo(dir, s.inst.RunUser)
	}
	if err := s.srv.MkdirAll(dir, s.inst.RunUser); err != nil {
		return err
	}
	return s.r.run(ctx, log, true, nil, "chmod", "0700", dir)
}

func (s svc) unitPath(unit string) string {
	return filepath.Join(s.m.Settings().UnitDir, unit)
}

// writeUnit renders and writes a unit and reloads systemd.
func (s svc) writeUnit(ctx context.Context, log io.Writer, unit string, u systemd.Unit) error {
	if err := s.srv.WriteFile(s.unitPath(unit), []byte(u.Render()), 0o644); err != nil {
		return fmt.Errorf("gravar a unit: %w", err)
	}
	return s.srv.Systemctl(ctx, log, "daemon-reload")
}

// ---- state of a database's pooler ----

// PoolInfo is what the screens and the CLI show about a database's pooler. It carries no secret.
type PoolInfo struct {
	Possible bool   `json:"possible"` // only PostgreSQL has one
	Reason   string `json:"reason,omitempty"`
	Enabled  bool   `json:"enabled"`
	Status   string `json:"status,omitempty"` // provisioning | ready | failed
	Error    string `json:"error,omitempty"`
	State    string `json:"state,omitempty"` // service state: active, inactive, failed…
	Port     int    `json:"port,omitempty"`
	Size     int    `json:"size,omitempty"`
	Host     string `json:"host,omitempty"`           // address apps on the same server use
	Alias    string `json:"container_host,omitempty"` // name apps in containers use on the database's network
	Mode     string `json:"mode"`
	Busy     bool   `json:"busy"`
}

// poolPossible says whether the database can have a pooler.
func poolPossible(d store.Database) (bool, string) {
	if Kind(d.Kind) != Postgres {
		return false, "o pooler (PgBouncer) existe só para PostgreSQL"
	}
	return true, ""
}

// PoolInfo describes the pooler of d.
func (m *Manager) PoolInfo(d store.Database) PoolInfo {
	ok, why := poolPossible(d)
	out := PoolInfo{Possible: ok, Reason: why, Mode: "transaction", Busy: m.Busy(d.Name) == "pool"}
	p, has := m.Store.GetDBPool(d.Name)
	if !ok || !has {
		return out
	}
	out.Enabled, out.Status, out.Error, out.Port, out.Size = true, p.Status, p.Error, p.Port, p.Size
	out.Host = PrivateHost
	if d.Node != "" {
		out.Host = m.NodeIP(d.Node)
	}
	if isDockerDB(d) {
		out.Alias = PoolAlias(d.Name)
		out.State = m.poolContainerState(d)
	} else if d.Node != "" {
		out.State = m.serverFor(d).UnitsState([]string{PoolUnitName(d.Name)})
	} else {
		out.State = m.localNode().UnitsState([]string{PoolUnitName(d.Name)})
	}
	return out
}

// PoolURL is the connection string of the pooler for a client on the panel's server (or, for a
// database on another server, for the private network). It carries the password.
func (m *Manager) PoolURL(d store.Database) string {
	p, ok := m.Store.GetDBPool(d.Name)
	if !ok {
		return ""
	}
	host := PrivateHost
	if d.Node != "" {
		host = m.NodeIP(d.Node)
	}
	d.PoolPort = p.Port
	return poolVarsAt(d, host, p.Port)[varPoolURL]
}

// PoolLogs returns the last lines of the pooler's log.
func (m *Manager) PoolLogs(d store.Database, lines int) string {
	switch {
	case isDockerDB(d):
		dk, err := m.dockerClient()
		if err != nil {
			return "Docker parado: " + err.Error()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		ll, err := dk.Logs(ctx, PoolContainerName(d.Name), docker.LogOpts{Tail: lines, Timestamps: true})
		if err != nil {
			return "sem logs: " + err.Error()
		}
		var b strings.Builder
		for _, l := range ll {
			b.WriteString(l.Format() + "\n")
		}
		return b.String()
	case d.Node != "":
		return m.serverFor(d).Journal([]string{PoolUnitName(d.Name)}, lines)
	}
	return m.localNode().Journal([]string{PoolUnitName(d.Name)}, lines)
}

// checkPoolNameClash refuses a database name that would collide with the pooler of another one
// (brpaneldb-<x>-pool is also the unit of a database called "<x>-pool").
func (m *Manager) checkPoolNameClash(name string) error {
	if base, ok := strings.CutSuffix(name, "-pool"); ok && base != "" {
		if _, has := m.Store.GetDBPool(base); has {
			return fmt.Errorf("o nome %q é o do pooler do banco %q; escolha outro", name, base)
		}
	}
	return nil
}

// ---- turning it on and off ----

// EnablePool starts a PgBouncer for a PostgreSQL database in the background: the package is
// installed when missing, the files are written (0600) and the service (or the container) starts
// on a port of its own.
func (m *Manager) EnablePool(name string) error {
	d, ok := m.Store.GetDatabase(name)
	if !ok {
		return errors.New("banco não encontrado")
	}
	if ok, why := poolPossible(d); !ok {
		return errors.New(why)
	}
	if d.Status != store.DBReady {
		return errors.New("o banco ainda não está pronto")
	}
	if _, clash := m.Store.GetDatabase(name + "-pool"); clash {
		return fmt.Errorf("já existe um banco chamado %q, que usaria a mesma unit do pooler; exclua ou renomeie-o", name+"-pool")
	}
	cur, has := m.Store.GetDBPool(name)
	if has && cur.Status != store.PoolFailed {
		return errors.New("o pooler já está ligado")
	}
	if !m.begin(name, "pool") {
		return errors.New("já há uma operação em andamento neste banco")
	}
	port := cur.Port
	if !has {
		if port = m.pickPoolPort(d); port == 0 {
			m.end(name)
			return errors.New("não há porta livre para o pooler")
		}
	}
	if err := m.Store.SetDBPool(store.DBPool{Name: name, Port: port, Size: DefaultPoolSize, Status: store.PoolProvisioning}); err != nil {
		m.end(name)
		return err
	}
	m.record("database", name, "Ligando o pooler (PgBouncer)")
	go func() {
		defer m.end(name)
		lf := m.openLog(name)
		defer lf.Close()
		ctx, cancel := context.WithTimeout(context.Background(), poolTimeout)
		defer cancel()
		fmt.Fprintf(lf, "\n== pooler (PgBouncer) em %s ==\n", time.Now().Format(time.RFC3339))
		if err := m.provisionPool(ctx, m.Instance(d), port, DefaultPoolSize, lf); err != nil {
			fmt.Fprintf(lf, "FALHOU: %v\n", err)
			m.Store.SetDBPoolStatus(name, store.PoolFailed, firstLine(err.Error()))
			m.record("database", name, "Falha ao ligar o pooler: "+firstLine(err.Error()))
			return
		}
		m.Store.SetDBPoolStatus(name, store.PoolReady, "")
		m.record("database", name, fmt.Sprintf("Pooler ligado na porta %d", port))
	}()
	return nil
}

// openLog opens the database's log for appending (stderr when it cannot).
func (m *Manager) openLog(name string) *os.File {
	if lf, err := os.OpenFile(m.logPath(name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640); err == nil {
		return lf
	}
	return os.Stderr
}

// pickPoolPort finds a free port for a pooler on the server the database runs on.
func (m *Manager) pickPoolPort(d store.Database) int {
	if d.Node == "" {
		return m.pickPort(PoolBasePort)
	}
	used := m.Store.UsedPortsOn(d.Node)
	for p := PoolBasePort; p < PoolBasePort+500; p++ {
		if !used[p] {
			return p
		}
	}
	return 0
}

// provisionPool writes the pooler's files and (re)starts it.
func (m *Manager) provisionPool(ctx context.Context, inst Instance, port, size int, log io.Writer) error {
	if isDockerDB(inst.Database) {
		return m.dockerPoolProvision(ctx, inst, port, size, log)
	}
	s := m.svcFor(inst)
	bin, err := s.ensureProgram(ctx, log, "pgbouncer", "pgbouncer")
	if err != nil {
		return err
	}
	ini, err := poolINI(poolParamsFor(inst, port, size))
	if err != nil {
		return err
	}
	if err := s.mkdirPrivate(ctx, log, inst.PoolDir()); err != nil {
		return err
	}
	if err := s.r.writeFile(inst.PoolUserlist(), []byte(poolUserlist(inst.Username, inst.Password)), 0o600); err != nil {
		return err
	}
	if err := s.r.writeFile(inst.PoolINI(), []byte(ini), 0o600); err != nil {
		return err
	}
	dbUnit := systemd.DBUnitName(inst.Name)
	u := systemd.Unit{App: inst.Name + "-pool", Desc: "BR Panel pooler (PgBouncer) of " + inst.Name, WorkDir: inst.PoolDir(),
		StartCmd: bin + " " + inst.PoolINI(), User: inst.RunUser, Extra: []string{"LimitNOFILE=4096"},
		// restarts with the database; on another server the private address must exist first
		UnitExtra: []string{"After=" + dbUnit, "PartOf=" + dbUnit}}
	if inst.Remote() {
		u.UnitExtra = append(u.UnitExtra, "After=wg-quick@"+node.WGInterface+".service")
	}
	unit := PoolUnitName(inst.Name)
	if err := s.writeUnit(ctx, log, unit, u); err != nil {
		return err
	}
	for _, args := range [][]string{{"enable", unit}, {"restart", unit}} {
		if err := s.srv.Systemctl(ctx, log, args...); err != nil {
			return fmt.Errorf("systemctl %s: %w", args[0], err)
		}
	}
	fmt.Fprintf(log, "aguardando o pooler na porta %d…\n", port)
	if !s.srv.Listening(ctx, inst.probeHost(), port, 60*time.Second) {
		return fmt.Errorf("o pooler não respondeu na porta %d%s", port, unitTail(s.srv, unit))
	}
	return nil
}

// unitTail is the last lines of a unit's journal for an error message.
func unitTail(n node.Node, unit string) string {
	t := strings.TrimSpace(n.Journal([]string{unit}, 8))
	if t == "" {
		return ""
	}
	return "; últimas linhas:\n" + t
}

// DisablePool stops the pooler, removes its unit (or container) and files and frees its port.
// The apps that read POOL_URL lose it: they go back to the database's own port.
func (m *Manager) DisablePool(name string) error {
	d, ok := m.Store.GetDatabase(name)
	if !ok {
		return errors.New("banco não encontrado")
	}
	if _, has := m.Store.GetDBPool(name); !has {
		return errors.New("o pooler não está ligado")
	}
	if !m.begin(name, "pool") {
		return errors.New("já há uma operação em andamento neste banco")
	}
	defer m.end(name)
	if err := m.teardownPool(d); err != nil {
		return err
	}
	m.record("database", name, "Pooler desligado")
	return nil
}

// teardownPool removes the pooler of d, wherever it runs, and its record.
func (m *Manager) teardownPool(d store.Database) error {
	if _, has := m.Store.GetDBPool(d.Name); !has {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	inst := m.Instance(d)
	if isDockerDB(d) {
		if err := m.dockerPoolRemove(ctx, d.Name); err != nil {
			return err
		}
	} else {
		s := m.svcFor(inst)
		unit := PoolUnitName(d.Name)
		if out, err := s.srv.Ctl("disable", "--now", unit); err != nil && errors.Is(err, node.ErrUnreachable) {
			return fmt.Errorf("servidor %s sem contato: %s", d.Node, out)
		}
		if err := s.srv.Remove(s.unitPath(unit)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remover a unit do pooler: %w", err)
		}
		_, _ = s.srv.Ctl("daemon-reload")
		if err := s.r.removeAll(inst.PoolDir()); err != nil {
			return fmt.Errorf("remover os arquivos do pooler: %w", err)
		}
	}
	return m.Store.DeleteDBPool(d.Name)
}

// poolRefresh rewrites the pooler's files after the database's password or address changed.
// Best effort: the outcome goes to the database's log.
func (m *Manager) poolRefresh(name string) {
	p, has := m.Store.GetDBPool(name)
	d, ok := m.Store.GetDatabase(name)
	if !has || !ok || p.Status == store.PoolProvisioning {
		return
	}
	lf := m.openLog(name)
	defer lf.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	fmt.Fprintln(lf, "\n== atualizando o pooler ==")
	if err := m.provisionPool(ctx, m.Instance(d), p.Port, p.Size, lf); err != nil {
		fmt.Fprintf(lf, "FALHOU: %v\n", err)
		m.Store.SetDBPoolStatus(name, store.PoolFailed, firstLine(err.Error()))
		return
	}
	m.Store.SetDBPoolStatus(name, store.PoolReady, "")
}
