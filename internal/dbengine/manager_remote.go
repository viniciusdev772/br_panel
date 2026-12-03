package dbengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Databases on another server (store.Database.Node, docs/adr/0010): the same engines and the same
// systemd unit (brpaneldb-<name>), driven through the server's agent (see remote.go). The database
// listens on the server's address in the private WireGuard network, not on 0.0.0.0.

// ErrRemoteDocker is the answer to a Docker database on another server.
var ErrRemoteDocker = errors.New("bancos em contêiner Docker ainda rodam só neste servidor; escolha \"Este servidor\" ou o runtime systemd")

// offline is the server called name when the panel has no way to reach it.
func offline(name string) node.Node {
	return node.NewRemote(name, func(context.Context) (net.Conn, error) { return nil, node.ErrUnreachable })
}

// serverFor is the server the database runs on (never nil: an unreachable one answers "sem contato").
func (m *Manager) serverFor(d store.Database) node.Node {
	if m.Servers != nil {
		if n := m.Servers(d.Node); n != nil {
			return n
		}
	}
	return offline(d.Node)
}

// NodeIP is the address of the server called name in the private network ("" while it has none).
func (m *Manager) NodeIP(name string) string {
	n, ok := m.Store.GetNode(name)
	if !ok || n.WGPubKey == "" {
		return ""
	}
	return n.WGIP
}

// ctl runs systemctl on the server the database lives on.
func (m *Manager) ctl(d store.Database, args ...string) (string, error) {
	if d.Node != "" {
		return m.serverFor(d).Ctl(args...)
	}
	return systemd.Ctl(args...)
}

// createRemote registers a database on another server and provisions it in the background.
func (m *Manager) createRemote(name string, k Kind, o CreateOpts) (store.Database, error) {
	if o.Runtime == store.RuntimeDocker {
		return store.Database{}, ErrRemoteDocker
	}
	if o.Runtime != "" && o.Runtime != "systemd" {
		return store.Database{}, fmt.Errorf("execução inválida: %q (use systemd ou docker)", o.Runtime)
	}
	if err := validate.Name(name); err != nil {
		return store.Database{}, err
	}
	if k == MongoDB {
		return store.Database{}, errors.New("o MongoDB ainda roda só neste servidor; escolha PostgreSQL, MySQL/MariaDB ou Redis para outro servidor")
	}
	version, exts, err := m.planCreate(k, "systemd", o.Node, o)
	if err != nil {
		return store.Database{}, err
	}
	if _, err := engineOf(k); err != nil {
		return store.Database{}, err
	}
	if err := validate.Name(o.Node); err != nil {
		return store.Database{}, errors.New("servidor inválido")
	}
	n, ok := m.Store.GetNode(o.Node)
	if !ok {
		return store.Database{}, fmt.Errorf("o servidor %q não existe; veja a lista em Servidores", o.Node)
	}
	if n.WGIP == "" || n.WGPubKey == "" {
		return store.Database{}, fmt.Errorf("o servidor %q ainda não entrou na rede privada (WireGuard): o banco só escuta nela. Veja em Servidores se ele está ligado e se a porta UDP do WireGuard está aberta aqui", o.Node)
	}
	if m.Settings().DBUser == "" {
		return store.Database{}, errors.New("defina o usuário dos bancos nas configurações do painel")
	}
	sp, _ := SpecOf(k)
	used := m.Store.UsedPortsOn(o.Node)
	port := 0
	for p := sp.BasePort; p < sp.BasePort+500; p++ {
		if !used[p] {
			port = p
			break
		}
	}
	if port == 0 {
		return store.Database{}, errors.New("não há porta livre para o banco nesse servidor")
	}
	d := store.Database{Name: name, Kind: string(k), Port: port, Username: defaultUser(k), Password: GeneratePassword(), DBName: defaultDB(k), Node: o.Node, Version: version, Extensions: exts}
	if err := os.MkdirAll(filepath.Join(m.DBRoot(), name, "backups"), 0o700); err != nil { // the backups live here
		return d, err
	}
	if err := m.Store.CreateDatabase(d); err != nil {
		if errors.Is(err, store.ErrExists) {
			return d, errors.New("já existe uma aplicação ou banco com esse nome")
		}
		return d, err
	}
	m.record("database", name, fmt.Sprintf("Criando %s no servidor %s", sp.Label, o.Node))
	go m.provision(m.Instance(d))
	return d, nil
}

// remoteProvision is doProvision on another server.
func (m *Manager) remoteProvision(ctx context.Context, inst Instance, log io.Writer) error {
	srv := m.serverFor(inst.Database)
	if inst.BindIP == "" {
		return fmt.Errorf("o servidor %s não está na rede privada", inst.Node)
	}
	e, err := engineOf(Kind(inst.Kind))
	if err != nil {
		return err
	}
	fmt.Fprintf(log, "servidor: %s (o banco é instalado e roda lá, em %s)\n", inst.Node, inst.BindIP)
	if err := srv.EnsureUser(inst.RunUser); err != nil {
		return fmt.Errorf("usuário dos bancos no servidor %s: %w", inst.Node, err)
	}
	if err := srv.MkdirAll(m.DBRoot(), ""); err != nil {
		return err
	}
	for _, d := range []string{inst.Dir, inst.DataDir(), inst.RunDir(), inst.BackupDir()} {
		if err := srv.MkdirAll(d, inst.RunUser); err != nil {
			return err
		}
	}
	r := m.runnerFor(inst)
	// postgres insists on 0700/0750 data directories; backups are the database user's only.
	for _, d := range []string{inst.DataDir(), inst.BackupDir()} {
		if err := r.run(ctx, log, true, nil, "chmod", "0700", d); err != nil {
			return err
		}
	}
	if inst, err = m.provisionVersion(ctx, inst); err != nil {
		return err
	}
	bins, err := locateFor(e, r, inst.Database)
	if err != nil {
		pk, ok := srv.(node.Packager)
		if !ok {
			return fmt.Errorf("%w (e o servidor não instala pacotes)", err)
		}
		fmt.Fprintf(log, "%v: instalando no servidor %s\n", err, inst.Node)

		if err := pk.InstallPackages(ctx, log, packagesFor(Kind(inst.Kind), inst.Version)); err != nil {
			return fmt.Errorf("instalar o banco no servidor %s: %w", inst.Node, err)
		}
		if bins, err = locateFor(e, r, inst.Database); err != nil {
			return err
		}
	}
	if empty, _ := r.dirEmpty(inst.DataDir()); empty {
		if err := e.init(ctx, r, inst, bins, log); err != nil {
			return err
		}
	}
	if err := e.configure(r, inst, bins); err != nil {
		return err
	}
	if err := m.remoteApply(ctx, inst, e, bins, log); err != nil {
		return err
	}
	fmt.Fprintf(log, "aguardando o banco na porta %d…\n", inst.Port)
	if !srv.Listening(ctx, inst.probeHost(), inst.Port, 120*time.Second) {
		return fmt.Errorf("o banco não respondeu em %s:%d no servidor %s", inst.BindAddr(), inst.Port, inst.Node)
	}
	return e.postStart(ctx, r, inst, bins, log)
}

// probeHost is the host the agent probes the port at ("" = loopback).
func (i Instance) probeHost() string {
	if h := i.ConnHost(); h != "127.0.0.1" {
		return h
	}
	return ""
}

// remoteApply writes the unit on the server and (re)starts the database.
func (m *Manager) remoteApply(ctx context.Context, inst Instance, e engine, bins any, log io.Writer) error {
	srv := m.serverFor(inst.Database)
	u := systemd.Unit{App: inst.Name, Desc: "BR Panel database " + inst.Name, WorkDir: inst.Dir,
		StartCmd: e.execStart(inst, bins), User: inst.RunUser, Extra: e.extraUnit(), MemoryMB: inst.MemoryMB, CPUPercent: inst.CPUPercent,
		// the engine binds the private address: wait for the interface that owns it
		UnitExtra: []string{"After=wg-quick@" + node.WGInterface + ".service"}}
	if err := srv.WriteFile(m.unitFile(inst.Name), []byte(u.Render()), 0o644); err != nil {
		return fmt.Errorf("gravar a unit no servidor %s: %w", inst.Node, err)
	}
	unit := systemd.DBUnitName(inst.Name)
	for _, args := range [][]string{{"daemon-reload"}, {"enable", unit}, {"restart", unit}} {
		if err := srv.Systemctl(ctx, log, args...); err != nil {
			return fmt.Errorf("systemctl %s: %w", args[0], err)
		}
	}
	return nil
}

// remoteReapply is remoteApply for a change of settings (acesso externo) outside provisioning.
func (m *Manager) remoteReapply(inst Instance, e engine, bins any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	return m.remoteApply(ctx, inst, e, bins, io.Discard)
}

// remoteDelete removes the unit, the data and the folders from the server. A server that cannot be
// reached refuses: deleting only the record would leave the database running there for good.
func (m *Manager) remoteDelete(d store.Database) error {
	srv := m.serverFor(d)
	unit := systemd.DBUnitName(d.Name)
	if out, err := srv.Ctl("disable", "--now", unit); err != nil && errors.Is(err, node.ErrUnreachable) {
		return fmt.Errorf("servidor %s sem contato: %s", d.Node, out)
	}
	if err := srv.Remove(m.unitFile(d.Name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("servidor %s: %w", d.Node, err)
	}
	_, _ = srv.Ctl("daemon-reload")
	if err := srv.RemoveAll(filepath.Join(m.DBRoot(), d.Name)); err != nil {
		return fmt.Errorf("servidor %s: %w", d.Node, err)
	}
	return nil
}

// remoteConnections is the "Conectar" tab of a database on another server.
func (m *Manager) remoteConnections(d store.Database, e engine) []Connection {
	inst := m.Instance(d)
	ip := inst.BindIP
	if ip == "" {
		ip = "(servidor fora da rede privada)"
	}
	out := []Connection{{Label: "URL na rede privada (outros servidores e este painel)", Value: e.url(inst, ip), Secret: true}}
	if Kind(d.Kind) != MySQL { // the apps on the database's own server keep loopback
		out = append(out, Connection{Label: "URL privada (apps no servidor " + d.Node + ")", Value: e.url(inst, PrivateHost), Secret: true})
	}
	if d.Public {
		out = append(out, Connection{Label: "URL pública", Value: e.url(inst, m.nodePublicHost(d.Node)), Secret: true})
	}
	out = append(out,
		Connection{Label: "Servidor", Value: d.Node},
		Connection{Label: "Host (rede privada)", Value: ip},
		Connection{Label: "Porta", Value: fmt.Sprint(d.Port)},
		Connection{Label: "Usuário", Value: d.Username})
	if d.DBName != "" {
		out = append(out, Connection{Label: "Banco", Value: d.DBName})
	}
	return append(out, Connection{Label: "Senha", Value: d.Password, Secret: true})
}

// nodePublicHost is the address the outside reaches the server at.
func (m *Manager) nodePublicHost(name string) string {
	if n, ok := m.Store.GetNode(name); ok && n.PublicIP != "" {
		return n.PublicIP
	}
	return "IP-DO-SERVIDOR"
}
