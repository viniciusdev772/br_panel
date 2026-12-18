package dbengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// ---- provisioning ----

// dockerProvision builds a database from its image: folders, ownership, config, network and
// container, then waits until it answers. Called by doProvision for Runtime == docker.
func (m *Manager) dockerProvision(ctx context.Context, inst Instance, log io.Writer) error {
	dk, err := m.dockerFor(inst.Database)
	if err != nil {
		return err
	}
	k, err := kindOf(inst)
	if err != nil {
		return err
	}
	if _, err := dk.Ping(ctx); err != nil {
		return err
	}
	if inst.Remote() {
		return m.remoteDockerProvision(ctx, dk, inst, k, log)
	}
	for _, d := range []string{inst.Dir, inst.DataDir(), inst.RunDir(), filepath.Join(inst.Dir, "conf")} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(inst.BackupDir(), 0o700); err != nil {
		return err
	}
	if ok, _ := dk.ImageExists(ctx, inst.Image); !ok {
		fmt.Fprintf(log, "baixando a imagem %s…\n", inst.Image)
		if err := dk.PullImage(ctx, inst.Image, nil, log); err != nil {
			return err
		}
	}
	o, err := resolveOwner(ctx, dk, inst.Image, k.runAs, m.ExtraLabels, log)
	if err != nil {
		return err
	}
	// The directory the engine writes is handed to the image's own account; postgres insists on 0700.
	for _, d := range []string{inst.DataDir(), inst.RunDir(), filepath.Join(inst.Dir, "conf")} {
		if err := chownIDs(d, o); err != nil {
			return err
		}
	}
	_ = os.Chmod(inst.DataDir(), 0o700)
	if k.configure != nil {
		if err := k.configure(inst, o); err != nil {
			return err
		}
	}
	if err := m.dockerRecreate(ctx, dk, inst, k, log); err != nil {
		return err
	}
	fmt.Fprintf(log, "aguardando o banco ficar saudável…\n")
	if err := waitDockerReady(ctx, dk, DockerContainerName(inst.Name), dockerProvisionWait); err != nil {
		return err
	}
	if k.ownsAccount {
		return nil
	}
	ops := dockerOps{dk: dk, k: k, kind: Kind(inst.Kind)}
	r, vi := ops.view(inst)
	return retry(ctx, 60*time.Second, func() error { return k.host.postStart(ctx, r, vi, k.bins, log) })
}

// dockerRecreate replaces the container of a database with one built from the current record
// (new password, public flag). The data lives in bind mounts, so nothing is lost.
func (m *Manager) dockerRecreate(ctx context.Context, dk *docker.Client, inst Instance, k dockerKind, log io.Writer) error {
	name := DockerContainerName(inst.Name)
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: DBNetName(inst.Name), Labels: m.netLabels()}); err != nil {
		return fmt.Errorf("rede do banco: %w", err)
	}
	if _, err := dk.InspectContainer(ctx, name); err == nil {
		if err := dk.StopContainer(ctx, name, dockerStopTimeout); err != nil && !docker.IsNotFound(err) {
			return err
		}
		if err := dk.RemoveContainer(ctx, name, true, true); err != nil && !docker.IsNotFound(err) {
			return err
		}
	}
	spec := m.containerSpec(inst, k)
	c, err := dk.CreateContainer(ctx, spec)
	if errors.Is(err, docker.ErrNoImage) {
		fmt.Fprintf(log, "baixando a imagem %s…\n", inst.Image)
		if err = dk.PullImage(ctx, inst.Image, nil, log); err == nil {
			c, err = dk.CreateContainer(ctx, spec)
		}
	}
	if err != nil {
		return fmt.Errorf("criar o contêiner: %w", err)
	}
	for _, w := range c.Warnings {
		fmt.Fprintf(log, "aviso do Docker: %s\n", w)
	}
	if inst.Public {
		fmt.Fprintf(log, "ATENÇÃO: acesso externo liga a porta %d em 0.0.0.0 e o Docker ignora o UFW para portas publicadas; restrinja por IP de origem (regra DOCKER-USER) ou use uma senha forte.\n", inst.Port)
	}
	return dk.StartContainer(ctx, c.ID)
}

func (m *Manager) netLabels() map[string]string {
	l := map[string]string{"brpanel.managed": "1", "brpanel.kind": "net"}
	for k, v := range m.ExtraLabels {
		l[k] = v
	}
	return l
}

// waitReady blocks until the container is healthy (or, without a healthcheck, stays running).
func waitDockerReady(ctx context.Context, dk *docker.Client, name string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	steady := 0
	for {
		info, err := dk.InspectContainer(ctx, name)
		if err != nil {
			return err
		}
		st := info.State
		switch {
		case st.Health != nil && st.Health.Status == "healthy":
			return nil
		case st.Health == nil && st.Running && !st.Restarting:
			if steady++; steady >= 2 {
				return nil
			}
		case !st.Running && !st.Restarting && st.Status != "created":
			return fmt.Errorf("o contêiner parou (código %d)%s", st.ExitCode, tailLogs(dk, name))
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("o banco não ficou saudável em %s%s", timeout, tailLogs(dk, name))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func tailLogs(dk *docker.Client, name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lines, err := dk.Logs(ctx, name, docker.LogOpts{Tail: 15})
	if err != nil || len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("; últimas linhas:")
	for _, l := range lines {
		b.WriteString("\n  " + l.Text)
	}
	return b.String()
}

// retry calls f until it succeeds or the time is up, returning the last error.
func retry(ctx context.Context, total time.Duration, f func() error) error {
	deadline := time.Now().Add(total)
	for {
		err := f()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// ---- lifecycle ----

// dockerControl starts, stops or restarts the container; a container that vanished (a prune, a
// manual remove) is created again from the record.
func (m *Manager) dockerControl(ctx context.Context, d store.Database, action string) error {
	dk, err := m.dockerFor(d)
	if err != nil {
		return err
	}
	name := DockerContainerName(d.Name)
	_, err = dk.InspectContainer(ctx, name)
	if err != nil && docker.IsNotFound(err) {
		if action == "stop" {
			return nil
		}
		inst := m.Instance(d)
		k, kerr := kindOf(inst)
		if kerr != nil {
			return kerr
		}
		return m.dockerRecreate(ctx, dk, inst, k, io.Discard)
	}
	if err != nil {
		return err
	}
	switch action {
	case "start":
		return dk.StartContainer(ctx, name)
	case "stop":
		return dk.StopContainer(ctx, name, dockerStopTimeout)
	}
	return dk.RestartContainer(ctx, name, dockerStopTimeout)
}

// appsOnNetwork names the app containers attached to the database's network.
func (m *Manager) appsOnNetwork(ctx context.Context, dk *docker.Client, db string) ([]string, error) {
	cs, err := dk.ListContainers(ctx, docker.ListOpts{All: true, Filters: map[string][]string{"label": {"brpanel.kind=app"}}})
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, c := range cs {
		if _, on := c.NetworkSettings.Networks[DBNetName(db)]; on {
			app := c.Labels["brpanel.app"]
			if app == "" {
				app = c.Name()
			}
			seen[app] = true
		}
	}
	var out []string
	for a := range seen {
		out = append(out, a)
	}
	sort.Strings(out)
	return out, nil
}

// dockerDelete removes the container, its network and the data. It refuses while app containers
// are attached to the network (they would lose their database under them), unless force, which
// disconnects them first.
func (m *Manager) dockerDelete(ctx context.Context, d store.Database, force bool) error {
	dk, err := m.dockerFor(d)
	if err != nil {
		return err
	}
	if apps, err := m.appsOnNetwork(ctx, dk, d.Name); err != nil && !errors.Is(err, docker.ErrNoDocker) {
		return err
	} else if len(apps) > 0 && !force {
		return fmt.Errorf("apps ainda conectados a este banco: %s (exclua-os ou tire a referência ${{%s.…}} e faça novo deploy)", strings.Join(apps, ", "), d.Name)
	}
	name := DockerContainerName(d.Name)
	if err := dk.StopContainer(ctx, name, dockerStopTimeout); err != nil && !docker.IsNotFound(err) {
		return err
	}
	if err := dk.RemoveContainer(ctx, name, true, true); err != nil && !docker.IsNotFound(err) {
		return err
	}
	if n, err := dk.InspectNetwork(ctx, DBNetName(d.Name)); err == nil {
		for id := range n.Containers {
			_ = dk.DisconnectNetwork(ctx, n.Name, id, true)
		}
		if err := dk.RemoveNetwork(ctx, n.Name); err != nil && !docker.IsNotFound(err) {
			return fmt.Errorf("remover a rede do banco: %w", err)
		}
	}
	if d.Node != "" { // the data of a database on another server is a volume there
		return remoteDockerRemove(ctx, dk, d.Name)
	}
	return nil
}

// ---- state and logs (both runtimes) ----

// State is the service state in systemd's vocabulary (active, activating, failed, inactive,
// unknown), whichever runtime the database has. A stopped Docker daemon is "unknown", never
// "inactive".
func (m *Manager) State(d store.Database) string {
	if d.Node != "" && !isDockerDB(d) {
		return m.serverFor(d).UnitsState([]string{systemd.DBUnitName(d.Name)})
	}
	if !isDockerDB(d) {
		return systemd.StateUnit(systemd.DBUnitName(d.Name))
	}
	st, _ := m.dockerStatus(d)
	return st
}

// Status is State plus uptime, restarts and PID.
func (m *Manager) Status(d store.Database) (string, systemd.ServiceInfo) {
	if d.Node != "" && !isDockerDB(d) {
		units := []string{systemd.DBUnitName(d.Name)}
		srv := m.serverFor(d)
		return srv.UnitsState(units), srv.UnitsInfo(units)
	}
	if !isDockerDB(d) {
		return systemd.StateUnit(systemd.DBUnitName(d.Name)), systemd.InfoUnit(systemd.DBUnitName(d.Name))
	}
	return m.dockerStatus(d)
}

func (m *Manager) dockerStatus(d store.Database) (string, systemd.ServiceInfo) {
	dk, err := m.dockerFor(d)
	if err != nil {
		return "unknown", systemd.ServiceInfo{State: "unknown", SubState: "Docker parado"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	info, err := dk.InspectContainer(ctx, DockerContainerName(d.Name))
	if err != nil {
		if docker.IsNotFound(err) {
			return "inactive", systemd.ServiceInfo{State: "inactive", SubState: "sem contêiner"}
		}
		return "unknown", systemd.ServiceInfo{State: "unknown", SubState: "Docker parado"}
	}
	s := info.State
	state := "inactive"
	switch {
	case s.Restarting || (s.Health != nil && s.Health.Status == "starting" && s.Running):
		state = "activating"
	case s.Running:
		state = "active"
	case s.Dead || s.OOMKilled:
		state = "failed"
	}
	si := systemd.ServiceInfo{State: state, SubState: s.Status, Restarts: info.RestartCount, PID: s.Pid}
	if s.Running {
		if t := s.Started(); !t.IsZero() {
			si.Uptime = int64(time.Since(t).Seconds())
		}
	}
	return state, si
}

// Logs returns the last lines of the database's service log (journal or container logs).
func (m *Manager) Logs(d store.Database, lines int) string {
	if d.Node != "" && !isDockerDB(d) {
		return m.serverFor(d).Journal([]string{systemd.DBUnitName(d.Name)}, lines)
	}
	if !isDockerDB(d) {
		return systemd.JournalUnit(systemd.DBUnitName(d.Name), lines)
	}
	dk, err := m.dockerFor(d)
	if err != nil {
		return "Docker parado: " + err.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ll, err := dk.Logs(ctx, DockerContainerName(d.Name), docker.LogOpts{Tail: lines, Timestamps: true})
	if err != nil {
		return "sem logs: " + err.Error()
	}
	var b strings.Builder
	for _, l := range ll {
		b.WriteString(l.Format() + "\n")
	}
	return b.String()
}

// ---- operations through exec ----

// dockerOps runs the engines' client programs inside the container. The host engines' logic is
// reused as is: the container's PATH has psql, pg_dump, redis-cli…, and the engine listens on its
// own port there. Backup files are written into the folder mounted at the same absolute path.
type dockerOps struct {
	dk   *docker.Client
	k    dockerKind
	kind Kind
	// remote: the container is in the daemon of another server (see dockerdb_remote.go).
	remote bool
}

func (m *Manager) dockerOpsFor(inst Instance) (dbOps, error) {
	dk, err := m.dockerFor(inst.Database)
	if err != nil {
		return nil, err
	}
	k, err := kindOf(inst)
	if err != nil {
		return nil, err
	}
	return dockerOps{dk: dk, k: k, kind: Kind(inst.Kind), remote: inst.Remote()}, nil
}

// view is the runner that execs in the container and the instance as seen from inside it.
func (o dockerOps) view(inst Instance) (runner, Instance) {
	inst.Port = o.k.cport
	if o.remote {
		inst.BindIP = "" // the client is inside the container: loopback
	}
	return runner{ct: &containerRunner{dk: o.dk, id: DockerContainerName(inst.Name), remote: o.remote}}, inst
}

func (o dockerOps) backupExt() string { return o.k.host.backupExt() }

// restoreOffline: a Redis container of another server is swapped from inside (see
// redisRemoteRestore), so the manager never stops it around the restore.
func (o dockerOps) restoreOffline() bool { return !o.remote && o.k.host.restoreOffline() }

func (o dockerOps) backup(ctx context.Context, inst Instance, dst string, log io.Writer) error {
	r, vi := o.view(inst)
	if o.kind == Postgres { // every database, streamed out of the container (alldbs.go)
		dbs, err := pgEngine{}.databases(ctx, r, vi, o.k.bins, log)
		if err != nil {
			return err
		}
		fmt.Fprintf(log, "bancos no backup: %s\n", strings.Join(dbs, ", "))
		return pgDockerBackup(ctx, r.ct, vi, dbs, dst, log)
	}
	if o.remote && o.kind == Redis {
		return o.remoteBackup(ctx, r, vi, dst, log)
	}
	switch o.kind {
	case MySQL:
		return mysqlDockerBackup(ctx, r.ct, vi, dst, log)
	case MongoDB:
		return mongoDockerBackup(ctx, r.ct, vi, dst, log)
	}
	return o.k.host.backup(ctx, r, vi, o.k.bins, dst, log)
}

func (o dockerOps) restore(ctx context.Context, inst Instance, src string, log io.Writer) error {
	r, vi := o.view(inst)
	if o.kind == Postgres && !isPGCustomDump(src) {
		return pgDockerRestore(ctx, r.ct, vi, src, log)
	}
	if o.remote && (o.kind == Postgres || o.kind == Redis) { // Postgres here: an old .dump
		return o.remoteRestore(ctx, r, vi, src, log)
	}
	if o.kind == Redis { // offline: the dataset file is put in place while the container is stopped
		return restoreRedisFiles(inst, src, log)
	}
	switch o.kind {
	case MySQL:
		return mysqlDockerRestore(ctx, r.ct, vi, src, log)
	case MongoDB:
		return mongoDockerRestore(ctx, r.ct, vi, src, log)
	}
	return o.k.host.restore(ctx, r, vi, o.k.bins, src, log)
}

func (o dockerOps) tables(ctx context.Context, inst Instance) ([]string, error) {
	r, vi := o.view(inst)
	return o.k.host.tables(ctx, r, vi, o.k.bins)
}

func (o dockerOps) preview(ctx context.Context, inst Instance, name string) (Preview, error) {
	r, vi := o.view(inst)
	return o.k.host.preview(ctx, r, vi, o.k.bins, name)
}

func (o dockerOps) create(ctx context.Context, inst Instance, item, value string) error {
	r, vi := o.view(inst)
	return o.k.host.create(ctx, r, vi, o.k.bins, item, value)
}

// setPassword sends the new password on stdin: an exec's command line is visible in
// `docker inspect` and in /proc of the container.
func (o dockerOps) setPassword(ctx context.Context, inst Instance, pw string) error {
	r, vi := o.view(inst)
	switch o.kind {
	case Postgres:
		sql := fmt.Sprintf(`ALTER USER "%s" PASSWORD '%s'`, vi.Username, pw)
		_, err := r.outStdin(ctx, pgEngine{}.env(vi), strings.NewReader(sql), "psql",
			"-h", "127.0.0.1", "-p", fmt.Sprint(vi.Port), "-U", vi.Username, "-d", "postgres", "-X", "-At", "-v", "ON_ERROR_STOP=1", "-f", "-")
		return err
	case Redis:
		out, err := r.outStdin(ctx, redisEngine{}.env(vi), strings.NewReader(pw), "redis-cli",
			"-h", "127.0.0.1", "-p", fmt.Sprint(vi.Port), "--no-auth-warning", "-x", "CONFIG", "SET", "requirepass")
		if err != nil {
			return err
		}
		if redisAuthErr.MatchString(out) || redisReplyErr.MatchString(out) {
			return errors.New(out)
		}
		return nil
	case MySQL:
		return mysqlDockerSetPassword(ctx, r.ct, vi, pw)
	case MongoDB:
		// The script (with both passwords) lives in a 0600 file of the run folder, never in argv.
		return o.k.host.setPassword(ctx, r, vi, o.k.bins, pw)
	}
	return fmt.Errorf("%s ainda não está disponível em contêiner", o.kind)
}

// restoreRedisFiles replaces the dataset: the append-only files would win over a restored
// snapshot, so they go. The file keeps the owner of the data directory (the image's account).
func restoreRedisFiles(inst Instance, src string, log io.Writer) error {
	fmt.Fprintf(log, "substituindo os dados por %s\n", filepath.Base(src))
	data := inst.DataDir()
	_ = os.RemoveAll(filepath.Join(data, "appendonlydir"))
	_ = os.Remove(filepath.Join(data, "appendonly.aof"))
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	dst := filepath.Join(data, "dump.rdb")
	if err := os.WriteFile(dst, raw, 0o600); err != nil {
		return err
	}
	o, ok := ownerOf(data)
	if !ok {
		return nil
	}
	return chownIDs(dst, o)
}

// reconfigure rewrites the config files of a Docker database after a password change.
func (m *Manager) dockerReconfigure(inst Instance) error {
	k, err := kindOf(inst)
	if err != nil {
		return err
	}
	if inst.Remote() { // no config file there: the password is part of the container's command
		if k.remoteCmd == nil {
			return nil
		}
		dk, err := m.dockerFor(inst.Database)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if err := m.dockerRecreate(ctx, dk, inst, k, io.Discard); err != nil {
			return err
		}
		return waitDockerReady(ctx, dk, DockerContainerName(inst.Name), dockerProvisionWait)
	}
	if k.configure == nil {
		return nil
	}
	o, _ := ownerOf(inst.DataDir())
	return k.configure(inst, o)
}

// createDocker registers a database that runs in a container and provisions it in the background.
func (m *Manager) createDocker(name string, k Kind, o CreateOpts) (store.Database, error) {
	if err := validate.Name(name); err != nil {
		return store.Database{}, err
	}
	version, exts, err := m.planCreate(k, store.RuntimeDocker, "", o)
	if err != nil {
		return store.Database{}, err
	}
	image := o.Image
	if image == "" {
		if image, err = dockerImageFor(k, version, exts); err != nil {
			return store.Database{}, err
		}
	}
	if err := validate.ImageRef(image, ""); err != nil {
		return store.Database{}, err
	}
	dk, err := m.dockerClient()
	if err != nil {
		return store.Database{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := dk.Ping(ctx); err != nil {
		return store.Database{}, err
	}
	sp, _ := SpecOf(k)
	d := store.Database{Name: name, Kind: string(k), Port: m.pickPort(sp.BasePort), Username: defaultUser(k), Password: GeneratePassword(),
		DBName: defaultDB(k), Runtime: store.RuntimeDocker, Image: image, Version: version, Extensions: exts, Project: o.Project}
	if k == MySQL {
		d.Username = "root"
	}
	if d.Port == 0 {
		return d, errors.New("não há porta livre para o banco")
	}
	if err := m.Store.CreateDatabase(d); err != nil {
		if errors.Is(err, store.ErrExists) {
			return d, errors.New("já existe uma aplicação ou banco com esse nome")
		}
		return d, err
	}
	m.record("database", name, fmt.Sprintf("Criando %s em contêiner (%s)", sp.Label, image))
	go m.provision(m.Instance(d))
	return d, nil
}

// dockerSetPublic recreates the container with the new publish address: a published port cannot
// be changed on a container that already exists.
func (m *Manager) dockerSetPublic(name string, d store.Database, public bool) error {
	if d.Public == public {
		return nil
	}
	dk, err := m.dockerFor(d)
	if err != nil {
		return err
	}
	if err := m.Store.SetDatabasePublic(name, public); err != nil {
		return err
	}
	d.Public = public
	inst := m.Instance(d)
	k, err := kindOf(inst)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	log := io.Discard
	if lf, err := os.OpenFile(m.logPath(name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640); err == nil {
		defer lf.Close()
		log = lf
	}
	if err := m.dockerRecreate(ctx, dk, inst, k, log); err != nil {
		return err
	}
	if err := waitDockerReady(ctx, dk, DockerContainerName(name), dockerProvisionWait); err != nil {
		return err
	}
	if public {
		m.record("database", name, "Acesso externo ativado (o Docker ignora o UFW nessa porta)")
	} else {
		m.record("database", name, "Acesso externo desativado")
	}
	return nil
}

// stopDB and startDB bracket an offline restore, whichever runtime the database has. Errors are
// not fatal here: the restore that follows reports what is wrong.
func (m *Manager) stopDB(d store.Database) {
	if isDockerDB(d) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_ = m.dockerControl(ctx, d, "stop")
		return
	}
	_, _ = m.ctl(d, "stop", systemd.DBUnitName(d.Name))
}

func (m *Manager) startDB(d store.Database) {
	if isDockerDB(d) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_ = m.dockerControl(ctx, d, "start")
		return
	}
	_, _ = m.ctl(d, "start", systemd.DBUnitName(d.Name))
}

// DockerReady pings the Docker daemon (the new-database form offers containers only when it
// answers).
func (m *Manager) DockerReady() bool {
	dk, err := m.dockerClient()
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = dk.Ping(ctx)
	return err == nil
}

// EnsureDBNetwork makes sure the network apps join to reach the Docker database db exists (a
// prune or a manual remove may have taken it) and that the database's container is on it, so the
// alias <db> resolves for the app that is about to start.
func (m *Manager) EnsureDBNetwork(ctx context.Context, db string) error {
	dk, err := m.dockerClient()
	if err != nil {
		return err
	}
	if _, err := dk.EnsureNetwork(ctx, docker.NetworkSpec{Name: DBNetName(db), Labels: m.netLabels()}); err != nil {
		return fmt.Errorf("rede do banco %s: %w", db, err)
	}
	if info, err := dk.InspectContainer(ctx, DockerContainerName(db)); err == nil {
		if _, on := info.NetworkSettings.Networks[DBNetName(db)]; !on {
			return dk.ConnectNetwork(ctx, DBNetName(db), info.ID, []string{db})
		}
	}
	return nil
}
