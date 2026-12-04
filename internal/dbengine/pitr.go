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

	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/systemd"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

const (
	pitrSetupTimeout   = 3 * time.Hour // the first full backup of a big database
	pitrRestoreTimeout = 6 * time.Hour
	pitrRecoveryWait   = 45 * time.Minute // WAL replay after the files are in place
)

// ErrPITRDocker is the answer for a database in a container.
var ErrPITRDocker = errors.New("a recuperação até uma data e hora ainda existe só para bancos PostgreSQL que rodam como serviço (systemd); para um banco em contêiner use o backup diário com destino S3")

// pitrFor loads the database and checks it can have point-in-time recovery.
func (m *Manager) pitrFor(name string) (store.Database, error) {
	d, ok := m.Store.GetDatabase(name)
	if !ok {
		return d, errors.New("banco não encontrado")
	}
	if Kind(d.Kind) != Postgres {
		return d, errors.New("a recuperação até uma data e hora existe só para PostgreSQL")
	}
	if isDockerDB(d) {
		return d, ErrPITRDocker
	}
	if d.Status != store.DBReady {
		return d, errors.New("o banco ainda não está pronto")
	}
	return d, nil
}

// newCipher is the repository's encryption password (never shown; sealed in the panel's database).
func newCipher() string { return GeneratePassword() + GeneratePassword() }

// pitrTarget resolves the S3 destination that holds the repository.
func (m *Manager) pitrTarget(name string) (store.BackupTarget, error) {
	t, ok := m.Store.BackupTargetByName(name)
	switch {
	case name == "":
		return t, errors.New("escolha um destino S3 (Integrações) para guardar o histórico do banco")
	case !ok:
		return t, fmt.Errorf("o destino S3 %q não existe", name)
	case t.Broken:
		return t, fmt.Errorf("o segredo do destino S3 %q está ilegível; salve-o de novo", name)
	}
	return t, nil
}

// writePITRConf renders and stores pgbackrest.conf (0600) on the server of the database and
// returns the path of the pgbackrest program there.
func (m *Manager) writePITRConf(ctx context.Context, log io.Writer, s svc, p store.DBPITR) (string, error) {
	bin, err := s.ensureProgram(ctx, log, "pgbackrest", "pgbackrest")
	if err != nil {
		return "", err
	}
	t, err := m.pitrTarget(p.Destination)
	if err != nil {
		return "", err
	}
	conf, err := pgbackrestConf(pitrConfParams{Inst: s.inst, Target: t, Cipher: p.Cipher, Retention: p.RetentionFull})
	if err != nil {
		return "", err
	}
	dir := s.inst.PITRDir()
	for _, d := range []string{dir, dir + "/log", dir + "/lock", dir + "/spool"} {
		if err := s.mkdirPrivate(ctx, log, d); err != nil {
			return "", err
		}
	}
	if err := s.r.writeFile(s.inst.PITRConf(), []byte(conf), 0o600); err != nil {
		return "", err
	}
	return bin, nil
}

// pbRun runs pgbackrest as the database user; the database password reaches it through the
// environment (libpq reads PGPASSWORD), never argv.
func (s svc) pbRun(ctx context.Context, log io.Writer, bin string, args ...string) error {
	return s.r.run(ctx, log, true, pgEngine{}.env(s.inst), bin, args...)
}

func (s svc) pbOut(ctx context.Context, bin string, args ...string) (string, error) {
	return s.r.out(ctx, pgEngine{}.env(s.inst), bin, args...)
}

// psql runs one statement as the database's superuser on its own server.
func (s svc) psql(ctx context.Context, bins any, sql string) (string, error) {
	return pgEngine{}.psql(ctx, s.r, s.inst, bins, "postgres", "-c", sql)
}

func sqlQuote(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }

// ---- turning it on ----

// PITRInfo is what the screens and the CLI show about point-in-time recovery. No secret.
type PITRInfo struct {
	Possible      bool         `json:"possible"`
	Reason        string       `json:"reason,omitempty"`
	Enabled       bool         `json:"enabled"`
	Status        string       `json:"status,omitempty"` // off | provisioning | ready | failed
	Error         string       `json:"error,omitempty"`
	Destination   string       `json:"destination,omitempty"`
	RetentionFull int          `json:"retention_full,omitempty"`
	From          *time.Time   `json:"from,omitempty"` // oldest moment that can be recovered
	To            *time.Time   `json:"to,omitempty"`   // now (the WAL is shipped every minute)
	LastFull      *time.Time   `json:"last_full,omitempty"`
	LastDiff      *time.Time   `json:"last_diff,omitempty"`
	Backups       []PITRBackup `json:"backups"`
	InfoError     string       `json:"info_error,omitempty"` // why the window could not be read right now
	Busy          string       `json:"busy,omitempty"`
}

func ptrTime(t time.Time) *time.Time {
	if t.IsZero() || t.Unix() <= 0 {
		return nil
	}
	return &t
}

// PITRInfo describes the recovery setup of d; with a ready setup it asks the repository for the
// window (a few seconds: one call to pgbackrest on the database's server).
func (m *Manager) PITRInfo(ctx context.Context, d store.Database) PITRInfo {
	out := PITRInfo{Possible: true, Backups: []PITRBackup{}, Busy: m.Busy(d.Name)}
	switch {
	case Kind(d.Kind) != Postgres:
		out.Possible, out.Reason = false, "a recuperação até uma data e hora existe só para PostgreSQL"
		return out
	case isDockerDB(d):
		out.Possible, out.Reason = false, ErrPITRDocker.Error()
		return out
	}
	p, has := m.Store.GetDBPITR(d.Name)
	if !has {
		return out
	}
	out.Status, out.Error, out.Destination, out.RetentionFull = p.Status, p.Error, p.Destination, p.RetentionFull
	out.Enabled = p.Status == store.PITRReady || p.Status == store.PITRProvisioning
	out.LastFull, out.LastDiff = ptrTime(p.LastFull), ptrTime(p.LastDiff)
	if p.Status != store.PITRReady {
		return out
	}
	backups, err := m.pitrBackups(ctx, m.Instance(d), p)
	if err != nil {
		out.InfoError = firstLine(err.Error())
		return out
	}
	out.Backups = backups
	if len(backups) > 0 {
		from := backups[0].Stop
		for _, b := range backups {
			if b.Stop.Before(from) {
				from = b.Stop
			}
		}
		now := time.Now()
		out.From, out.To = &from, &now
	}
	return out
}

// pitrBackups reads the repository's backups through pgbackrest info.
func (m *Manager) pitrBackups(ctx context.Context, inst Instance, p store.DBPITR) ([]PITRBackup, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	s := m.svcFor(inst)
	bin := s.which("pgbackrest")
	if bin == "" {
		return nil, errors.New("o pgBackRest não está instalado no servidor")
	}
	if _, err := m.writePITRConf(ctx, io.Discard, s, p); err != nil { // keeps the S3 keys current
		return nil, err
	}
	raw, err := s.pbOut(ctx, bin, pitrArgs(inst, "--output=json", "info")...)
	if err != nil {
		return nil, err
	}
	backups, _, err := parsePITRInfo(raw, inst.Name)
	return backups, err
}

// EnablePITR turns recovery on in the background: installs pgBackRest, writes its configuration,
// makes PostgreSQL archive its WAL, creates the repository and takes the first full backup.
// destination is the S3 destination's name ("" = the one the database already sends its backups
// to). It restarts the database once, for a few seconds, when archiving was off.
func (m *Manager) EnablePITR(name, destination string, retention int) error {
	d, err := m.pitrFor(name)
	if err != nil {
		return err
	}
	if destination == "" {
		destination = m.Store.DatabaseBackupTarget(name)
	}
	if _, err := m.pitrTarget(destination); err != nil {
		return err
	}
	if retention == 0 {
		retention = DefaultRetentionFull
	}
	if retention < 1 || retention > MaxRetentionFull {
		return fmt.Errorf("o número de backups completos guardados deve ficar entre 1 e %d", MaxRetentionFull)
	}
	cur, has := m.Store.GetDBPITR(name)
	if has && (cur.Status == store.PITRReady || cur.Status == store.PITRProvisioning) {
		return errors.New("a recuperação até uma data e hora já está ligada")
	}
	if !has {
		cur = store.DBPITR{Name: name, Cipher: newCipher()} // kept after turning off: the repository stays readable
	} else if cur.Destination != destination {
		return fmt.Errorf("este banco já tem histórico no destino %q; use o mesmo destino ou exclua o banco", cur.Destination)
	}
	cur.Destination = destination
	cur.RetentionFull, cur.Status, cur.Error = retention, store.PITRProvisioning, ""
	if !m.begin(name, "pitr") {
		return errors.New("já há uma operação em andamento neste banco")
	}
	if err := m.Store.SetDBPITR(cur); err != nil {
		m.end(name)
		if errors.Is(err, store.ErrNoKey) {
			return errors.New("o painel não tem a chave de segredos (secret.key); sem ela a senha de cifra do histórico não pode ser guardada")
		}
		return err
	}
	m.record("database", name, "Ligando a recuperação até uma data e hora")
	go func() {
		defer m.end(name)
		lf := m.openLog(name)
		defer lf.Close()
		ctx, cancel := context.WithTimeout(context.Background(), pitrSetupTimeout)
		defer cancel()
		fmt.Fprintf(lf, "\n== recuperação até uma data e hora (pgBackRest) em %s ==\n", time.Now().Format(time.RFC3339))
		if err := m.setupPITR(ctx, d, cur, lf); err != nil {
			fmt.Fprintf(lf, "FALHOU: %v\n", err)
			m.Store.SetDBPITRStatus(name, store.PITRFailed, firstLine(err.Error()))
			m.recordT(store.TopicBackupFail, "error", "backup", name, "Falha ao ligar a recuperação até uma data e hora: "+firstLine(err.Error()))
			return
		}
		m.Store.SetDBPITRStatus(name, store.PITRReady, "")
		m.Store.SetDBPITRRan(name, "full", time.Now())
		m.record("backup", name, "Recuperação até uma data e hora ligada")
	}()
	return nil
}

// setupPITR is the body of EnablePITR.
func (m *Manager) setupPITR(ctx context.Context, d store.Database, p store.DBPITR, log io.Writer) error {
	inst, _, bins, err := m.get(d.Name)
	if err != nil {
		return err
	}
	s := m.svcFor(inst)
	bin, err := m.writePITRConf(ctx, log, s, p)
	if err != nil {
		return err
	}
	cmd, err := pitrArchiveCommand(bin, inst)
	if err != nil {
		return err
	}
	mode, _ := s.psql(ctx, bins, "SHOW archive_mode")
	for _, sql := range []string{
		"ALTER SYSTEM SET archive_mode = 'on'",
		"ALTER SYSTEM SET archive_command = " + sqlQuote(cmd),
		fmt.Sprintf("ALTER SYSTEM SET archive_timeout = %d", pitrArchiveTimeout),
	} {
		if _, err := s.psql(ctx, bins, sql); err != nil {
			return err
		}
	}
	revert := func() { m.revertArchive(s, bins) }
	if strings.TrimSpace(mode) == "on" {
		if _, err := s.psql(ctx, bins, "SELECT pg_reload_conf()"); err != nil {
			revert()
			return err
		}
	} else {
		fmt.Fprintln(log, "reiniciando o banco para ligar o arquivamento do WAL…")
		if err := m.restartDBWait(ctx, d, s); err != nil {
			revert()
			return err
		}
	}
	for _, args := range [][]string{{"stanza-create"}, {"check"}, {"--log-level-console=info", "--type=full", "backup"}} {
		if err := s.pbRun(ctx, log, bin, pitrArgs(inst, args...)...); err != nil {
			revert()
			return err
		}
	}
	return nil
}

// revertArchive stops a failed setup from leaving PostgreSQL with an archive_command that fails
// (the WAL would pile up on the disk): the command becomes a no-op until the next restart turns
// archiving off.
func (m *Manager) revertArchive(s svc, bins any) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, sql := range []string{"ALTER SYSTEM SET archive_command = '/bin/true'", "ALTER SYSTEM RESET archive_mode", "SELECT pg_reload_conf()"} {
		_, _ = s.psql(ctx, bins, sql)
	}
}

// restartDBWait restarts the database's unit and waits until it listens again.
func (m *Manager) restartDBWait(ctx context.Context, d store.Database, s svc) error {
	if out, err := m.ctl(d, "restart", systemd.DBUnitName(d.Name)); err != nil {
		return fmt.Errorf("reiniciar o banco: %s", out)
	}
	if !s.srv.Listening(ctx, s.inst.probeHost(), d.Port, 2*time.Minute) {
		return errors.New("o banco não voltou a responder depois de reiniciar")
	}
	return nil
}

// DisablePITR stops archiving (restarting the database once) and removes the configuration with
// the S3 keys. The repository in the bucket stays, and so does the encryption password, so that
// turning it on again continues the same history.
func (m *Manager) DisablePITR(name string) error {
	d, err := m.pitrFor(name)
	if err != nil {
		return err
	}
	if _, has := m.Store.GetDBPITR(name); !has {
		return errors.New("a recuperação até uma data e hora não está ligada")
	}
	if !m.begin(name, "pitr") {
		return errors.New("já há uma operação em andamento neste banco")
	}
	defer m.end(name)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	inst, _, bins, err := m.get(name)
	if err != nil {
		return err
	}
	s := m.svcFor(inst)
	for _, sql := range []string{"ALTER SYSTEM RESET archive_command", "ALTER SYSTEM SET archive_mode = 'off'"} {
		if _, err := s.psql(ctx, bins, sql); err != nil {
			return err
		}
	}
	if err := m.restartDBWait(ctx, d, s); err != nil {
		return err
	}
	if err := s.r.removeAll(inst.PITRDir()); err != nil {
		return fmt.Errorf("remover a configuração do pgBackRest: %w", err)
	}
	m.Store.SetDBPITRStatus(name, store.PITROff, "")
	m.record("backup", name, "Recuperação até uma data e hora desligada (o histórico no S3 foi mantido)")
	return nil
}

// ---- scheduled backups ----

// scheduledPITR takes the daily differential and the weekly full backup of every database with
// recovery on; called by the scheduler every few minutes.
func (m *Manager) scheduledPITR(now time.Time) {
	for _, p := range m.Store.ListDBPITR() {
		d, ok := m.Store.GetDatabase(p.Name)
		if !ok || d.Status != store.DBReady || isDockerDB(d) || m.State(d) != "active" {
			continue
		}
		if kind := pitrDue(now, p.LastFull, p.LastDiff); kind != "" {
			_ = m.PITRBackup(p.Name, kind, "agendado")
		}
	}
}

// PITRBackup takes a full or differential backup of the repository in the background.
func (m *Manager) PITRBackup(name, kind, reason string) error {
	if kind != "full" && kind != "diff" {
		return errors.New("tipo de backup inválido (full ou diff)")
	}
	d, err := m.pitrFor(name)
	if err != nil {
		return err
	}
	p, has := m.Store.GetDBPITR(name)
	if !has || p.Status != store.PITRReady {
		return errors.New("a recuperação até uma data e hora não está ligada")
	}
	if !m.begin(name, "pitr-backup") {
		return errors.New("já há uma operação em andamento neste banco")
	}
	go func() {
		defer m.end(name)
		lf := m.openLog(name)
		defer lf.Close()
		ctx, cancel := context.WithTimeout(context.Background(), pitrSetupTimeout)
		defer cancel()
		fmt.Fprintf(lf, "\n== backup %s do histórico (%s) ==\n", kind, reason)
		inst := m.Instance(d)
		s := m.svcFor(inst)
		bin, err := m.writePITRConf(ctx, lf, s, p)
		if err == nil {
			err = s.pbRun(ctx, lf, bin, pitrArgs(inst, "--log-level-console=info", "--type="+kind, "backup")...)
		}
		if err != nil {
			fmt.Fprintf(lf, "FALHOU: %v\n", err)
			m.recordT(store.TopicBackupFail, "error", "backup", name, "Backup do histórico falhou ("+reason+")")
			return
		}
		m.Store.SetDBPITRRan(name, kind, time.Now())
		m.recordT(store.TopicBackupOK, "info", "backup", name, "Backup do histórico concluído ("+kind+", "+reason+")")
	}()
	return nil
}

// ---- recovering ----

// RestoreOpts selects where a recovery goes.
type RestoreOpts struct {
	// Replace recovers the database itself (it is stopped, its old files kept until the new ones
	// work). The default is a new database next to it, which touches nothing.
	Replace bool
	// NewName names the new database; "" derives one from the original and the time.
	NewName string
}

// RestorePITR recovers the database to the moment target (see ParsePITRTarget) in the background
// and returns the name of the database that will hold the result.
func (m *Manager) RestorePITR(name, target string, o RestoreOpts) (string, error) {
	d, err := m.pitrFor(name)
	if err != nil {
		return "", err
	}
	t, err := ParsePITRTarget(target, time.Now())
	if err != nil {
		return "", err
	}
	p, has := m.Store.GetDBPITR(name)
	if !has || p.Status != store.PITRReady {
		return "", errors.New("a recuperação até uma data e hora não está ligada neste banco")
	}
	dest := name
	if !o.Replace {
		if dest, err = m.restoreName(name, o.NewName, t); err != nil {
			return "", err
		}
	}
	if !m.begin(name, "pitr-restore") {
		return "", errors.New("já há uma operação em andamento neste banco")
	}
	// The window is checked now, so a time before the oldest backup is refused at once.
	ictx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	backups, err := m.pitrBackups(ictx, m.Instance(d), p)
	cancel()
	if err != nil {
		m.end(name)
		return "", fmt.Errorf("não foi possível ler o histórico: %w", err)
	}
	if len(backups) == 0 {
		m.end(name)
		return "", errors.New("o histórico ainda não tem nenhum backup completo")
	}
	from := backups[0].Stop
	for _, b := range backups {
		if b.Stop.Before(from) {
			from = b.Stop
		}
	}
	if t.Before(from) {
		m.end(name)
		return "", fmt.Errorf("a data e hora são anteriores ao histórico, que começa em %s", from.Format(time.RFC3339))
	}
	if o.Replace {
		go m.restoreReplace(d, p, t)
		return name, nil
	}
	nd := store.Database{Name: dest, Kind: d.Kind, Username: d.Username, Password: d.Password, DBName: d.DBName,
		Node: d.Node, Status: store.DBProvisioning, Project: d.Project}
	if nd.Port = m.pickPortOn(d.Node, Postgres); nd.Port == 0 {
		m.end(name)
		return "", errors.New("não há porta livre para o banco novo")
	}
	if err := m.Store.CreateDatabase(nd); err != nil {
		m.end(name)
		if errors.Is(err, store.ErrExists) {
			return "", errors.New("já existe uma aplicação ou banco com esse nome")
		}
		return "", err
	}
	m.record("database", dest, fmt.Sprintf("Recuperando %s até %s em um banco novo", name, t.Format(time.RFC3339)))
	go m.restoreNew(d, nd, p, t)
	return dest, nil
}

// pickPortOn picks a free port for a database of kind k on the given server.
func (m *Manager) pickPortOn(nodeName string, k Kind) int {
	sp, _ := SpecOf(k)
	if nodeName == "" {
		return m.pickPort(sp.BasePort)
	}
	used := m.Store.UsedPortsOn(nodeName)
	for p := sp.BasePort; p < sp.BasePort+500; p++ {
		if !used[p] {
			return p
		}
	}
	return 0
}

// restoreName is the name of the new database.
func (m *Manager) restoreName(base, want string, t time.Time) (string, error) {
	name := want
	if name == "" {
		suffix := "-r" + t.UTC().Format("0102-1504")
		b := base
		if len(b)+len(suffix) > 32 {
			b = strings.TrimRight(b[:32-len(suffix)], "-")
		}
		name = b + suffix
	}
	if err := validate.Name(name); err != nil {
		return "", err
	}
	if err := m.checkPoolNameClash(name); err != nil {
		return "", err
	}
	if _, exists := m.Store.GetDatabase(name); exists {
		return "", fmt.Errorf("já existe um banco chamado %q", name)
	}
	return name, nil
}

// pitrRestoreArgs is the pgbackrest restore of the original's repository into dataDir.
func pitrRestoreArgs(orig Instance, dataDir string, t time.Time) []string {
	return pitrArgs(orig, "--log-level-console=info", "--pg1-path="+dataDir, "--type=time", "--target="+pitrTargetArg(t),
		"--target-action=promote", "restore")
}

// restoreNew lays the backup down in the new database's folder, starts it as a normal database
// and waits until the recovery is done.
func (m *Manager) restoreNew(orig, nd store.Database, p store.DBPITR, t time.Time) {
	defer m.end(orig.Name)
	lf := m.openLog(nd.Name)
	defer lf.Close()
	ctx, cancel := context.WithTimeout(context.Background(), pitrRestoreTimeout)
	defer cancel()
	fmt.Fprintf(lf, "== recuperando %s até %s em %s ==\n", orig.Name, t.Format(time.RFC3339), nd.Name)
	fail := func(err error) {
		fmt.Fprintf(lf, "\n== FALHOU: %v ==\n", err)
		m.Store.SetDatabaseStatus(nd.Name, store.DBFailed)
		m.recordT(store.TopicBackupFail, "error", "backup", nd.Name, "Recuperação falhou: "+firstLine(err.Error()))
	}
	oi := m.Instance(orig)
	ni := m.Instance(nd)
	s := m.svcFor(ni)
	if ni.Remote() {
		if err := s.srv.EnsureUser(ni.RunUser); err != nil {
			fail(err)
			return
		}
	}
	for _, dir := range []string{ni.Dir, ni.DataDir(), ni.RunDir(), ni.BackupDir()} {
		if err := s.mkdirPrivate(ctx, lf, dir); err != nil {
			fail(err)
			return
		}
	}
	// The original's configuration (its repository, its stanza) drives the restore; only the
	// destination folder is the new one.
	osv := m.svcFor(oi)
	bin, err := m.writePITRConf(ctx, lf, osv, p)
	if err != nil {
		fail(err)
		return
	}
	if err := s.pbRun(ctx, lf, bin, pitrRestoreArgs(oi, ni.DataDir(), t)...); err != nil {
		fail(err)
		return
	}
	// The copy must not archive into the original's repository.
	autoPath := filepath.Join(ni.DataDir(), "postgresql.auto.conf")
	if raw, err := s.r.readFile(autoPath); err == nil {
		if err := s.r.writeFile(autoPath, []byte(stripArchiveSettings(string(raw))), 0o600); err != nil {
			fail(err)
			return
		}
	}
	perr := m.doProvision(ctx, ni, lf)
	if perr != nil && m.unitFailed(nd) {
		fail(perr)
		return
	}
	if err := m.waitRecovered(ctx, ni, lf); err != nil {
		fail(err)
		return
	}
	m.Store.SetDatabaseStatus(nd.Name, store.DBReady)
	fmt.Fprintln(lf, "\n== banco pronto ==")
	m.record("backup", nd.Name, fmt.Sprintf("Recuperado de %s até %s", orig.Name, t.Format(time.RFC3339)))
}

// unitFailed tells whether the database's unit gave up.
func (m *Manager) unitFailed(d store.Database) bool {
	s := m.State(d)
	return s == "failed" || s == "inactive" || s == "unknown"
}

// waitRecovered polls until PostgreSQL has finished replaying WAL and promoted itself.
func (m *Manager) waitRecovered(ctx context.Context, inst Instance, log io.Writer) error {
	_, _, bins, err := m.get(inst.Name)
	if err != nil {
		return err
	}
	s := m.svcFor(inst)
	fmt.Fprintln(log, "aguardando o banco terminar a recuperação…")
	deadline := time.Now().Add(pitrRecoveryWait)
	for {
		out, err := s.psql(ctx, bins, "SELECT pg_is_in_recovery()")
		if err == nil && strings.TrimSpace(out) == "f" {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("o banco não terminou a recuperação a tempo; veja o log do serviço (o alvo pode estar fora do WAL guardado)")
		}
		if d, ok := m.Store.GetDatabase(inst.Name); ok && m.unitFailed(d) {
			return errors.New("o banco parou durante a recuperação (o alvo pode estar fora do WAL guardado)" + m.logTail(d))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

func (m *Manager) logTail(d store.Database) string {
	t := strings.TrimSpace(m.Logs(d, 8))
	if t == "" {
		return ""
	}
	return ":\n" + t
}

// restoreReplace recovers the database itself. Its old data folder is kept until the recovered
// one is running; any failure puts it back.
func (m *Manager) restoreReplace(d store.Database, p store.DBPITR, t time.Time) {
	defer m.end(d.Name)
	lf := m.openLog(d.Name)
	defer lf.Close()
	ctx, cancel := context.WithTimeout(context.Background(), pitrRestoreTimeout)
	defer cancel()
	fmt.Fprintf(lf, "\n== recuperando %s até %s (no próprio banco) ==\n", d.Name, t.Format(time.RFC3339))
	inst := m.Instance(d)
	s := m.svcFor(inst)
	old := fmt.Sprintf("%s.antigo-%s", inst.DataDir(), time.Now().Format("20060102-150405"))
	fail := func(err error) {
		fmt.Fprintf(lf, "\n== FALHOU: %v ==\n", err)
		m.recordT(store.TopicBackupFail, "error", "backup", d.Name, "Recuperação falhou: "+firstLine(err.Error()))
	}
	startPool := func() {
		if _, has := m.Store.GetDBPool(d.Name); has {
			_, _ = s.srv.Ctl("start", PoolUnitName(d.Name))
		}
	}
	bin, err := m.writePITRConf(ctx, lf, s, p)
	if err != nil {
		fail(err)
		return
	}
	m.stopDB(d)
	if err := s.mv(ctx, inst.DataDir(), old); err != nil {
		m.startDB(d)
		fail(err)
		return
	}
	rollback := func(cause error) {
		fmt.Fprintf(lf, "voltando o diretório de dados anterior…\n")
		m.stopDB(d)
		if err := s.r.removeAll(inst.DataDir()); err != nil {
			fmt.Fprintf(lf, "não foi possível limpar a tentativa: %v\n", err)
		}
		if err := s.mv(ctx, old, inst.DataDir()); err != nil {
			fail(fmt.Errorf("%w; ATENÇÃO: os dados anteriores continuam em %s", err, old))
			return
		}
		m.startDB(d)
		startPool()
		fail(fmt.Errorf("%w (o banco voltou ao estado de antes)", cause))
	}
	if err := s.mkdirPrivate(ctx, lf, inst.DataDir()); err != nil {
		rollback(err)
		return
	}
	if err := s.pbRun(ctx, lf, bin, pitrRestoreArgs(inst, inst.DataDir(), t)...); err != nil {
		rollback(err)
		return
	}
	m.startDB(d)
	if err := m.waitRecovered(ctx, inst, lf); err != nil {
		rollback(err)
		return
	}
	startPool()
	if err := s.r.removeAll(old); err != nil {
		fmt.Fprintf(lf, "aviso: não foi possível apagar %s: %v\n", old, err)
	}
	fmt.Fprintln(lf, "\n== recuperação concluída ==")
	m.record("backup", d.Name, "Recuperado até "+t.Format(time.RFC3339))
}

// mv renames a folder on the server of the database.
func (s svc) mv(ctx context.Context, from, to string) error {
	if s.r.rn == nil {
		return os.Rename(from, to)
	}
	if out, err := s.r.sh(ctx, nil, `mv -- "$1" "$2"`, from, to); err != nil {
		return fmt.Errorf("mover %s: %w: %s", filepath.Base(from), err, out)
	}
	return nil
}

// teardownExtras removes the pooler and the recovery setup of a database about to be deleted.
func (m *Manager) teardownExtras(d store.Database) error {
	if err := m.teardownPool(d); err != nil {
		return err
	}
	if _, has := m.Store.GetDBPITR(d.Name); has && !isDockerDB(d) && d.Node == "" {
		inst := m.Instance(d)
		_ = m.svcFor(inst).r.removeAll(inst.PITRDir())
	}
	return nil
}
