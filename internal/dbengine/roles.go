package dbengine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/store"
)

// Extra accounts ("usuários") of PostgreSQL and MySQL/MariaDB databases: the panel generates the
// password, keeps it sealed (store.DBUser) and runs the SQL through the same runner the engine uses
// for everything else, so it works on the panel's server, in a container and on another server.
// The SQL, which carries the password, always travels on stdin, never in argv.

// Account rights.
const (
	AccessRead  = "read"
	AccessWrite = "write"
)

// userNameRe is the account and extra-database identifier: lower case, no quotes or dashes, so it
// is safe inside "…", `…` and '…' in every engine.
var userNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)

// reservedUsers can never be created: they are the engines' own administrators and roles.
var reservedUsers = map[string]bool{
	"root": true, "postgres": true, "admin": true, "default": true, "public": true, "mysql": true,
	"mariadb": true, "replication": true, "pg_monitor": true, "system": true, "user": true, "users": true,
}

// ValidUserName checks the name of an extra account or database.
func ValidUserName(n string) error {
	if !userNameRe.MatchString(n) {
		return errors.New("nome inválido: use 1-31 caracteres (a-z, 0-9, _), começando com letra")
	}
	if reservedUsers[n] || strings.HasPrefix(n, "pg_") {
		return fmt.Errorf("o nome %q é reservado", n)
	}
	return nil
}

// ParseAccess reads the rights as the forms and the CLI write them.
func ParseAccess(v string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "leitura", "read", "r", "somente-leitura":
		return AccessRead, nil
	case "escrita", "write", "w", "rw", "leitura e escrita", "leitura-e-escrita", "leitura-escrita":
		return AccessWrite, nil
	}
	return "", errors.New("permissão inválida: use leitura ou escrita (leitura e escrita)")
}

// AccessLabel is the access in Portuguese.
func AccessLabel(a string) string {
	if a == AccessWrite {
		return "leitura e escrita"
	}
	return "leitura"
}

// SupportsUsers reports whether the engine has extra accounts.
func SupportsUsers(k Kind) bool { return k == Postgres || k == MySQL }

// engCtx is an engine with the runner, binaries and instance that reach one running database,
// whatever its runtime (host, container, another server).
type engCtx struct {
	e    engine
	bins any
	r    runner
	inst Instance
}

// engCtx finds how to talk to the database called name.
func (m *Manager) engCtx(name string) (engCtx, error) {
	inst, ops, err := m.opsFor(name)
	if err != nil {
		return engCtx{}, err
	}
	switch o := ops.(type) {
	case hostOps:
		return engCtx{o.e, o.bins, o.r, inst}, nil
	case remoteOps:
		return engCtx{o.e, o.bins, o.r, inst}, nil
	case dockerOps:
		r, vi := o.view(inst)
		return engCtx{o.k.host, o.k.bins, r, vi}, nil
	}
	return engCtx{}, errors.New("tipo de execução desconhecido")
}

// sql runs statements on database db (PostgreSQL) or the server (MySQL) with the text on stdin.
func (c engCtx) sql(ctx context.Context, db, script string) (string, error) {
	switch pe := c.e.(type) {
	case pgEngine:
		return c.r.outStdin(ctx, pe.env(c.inst), strings.NewReader(script), c.bins.(pgBins).tool("psql"),
			"-h", c.inst.ConnHost(), "-p", strconv.Itoa(c.inst.Port), "-U", c.inst.Username, "-d", db, "-X", "-At", "-v", "ON_ERROR_STOP=1", "-f", "-")
	case mysqlEngine:
		return c.r.outStdin(ctx, pe.env(c.inst), strings.NewReader(script), c.bins.(mysqlBins).client, pe.clientArgs(c.inst)...)
	}
	return "", errors.New("este banco não tem usuários extras")
}

// pgSQLUser is the SQL that creates (or resets) the role and gives it its rights. dbname is the
// database the rights apply to; the role only gets CONNECT there, so the other databases of the
// server stay closed to it (PUBLIC keeps CONNECT, but without table rights it sees nothing).
func pgUserServerSQL(user, pw string, create bool) string {
	if create {
		return fmt.Sprintf("CREATE ROLE \"%s\" LOGIN PASSWORD '%s';\n", user, pw)
	}
	return fmt.Sprintf("ALTER ROLE \"%s\" PASSWORD '%s';\n", user, pw)
}

func pgGrantSQL(user, dbname, access string) string {
	var b strings.Builder
	rights, seq := "SELECT", "USAGE, SELECT"
	if access == AccessWrite {
		rights, seq = "SELECT, INSERT, UPDATE, DELETE", "USAGE, SELECT, UPDATE"
	}
	fmt.Fprintf(&b, "GRANT CONNECT ON DATABASE \"%s\" TO \"%s\";\n", dbname, user)
	fmt.Fprintf(&b, "GRANT USAGE ON SCHEMA public TO \"%s\";\n", user)
	fmt.Fprintf(&b, "GRANT %s ON ALL TABLES IN SCHEMA public TO \"%s\";\n", rights, user)
	fmt.Fprintf(&b, "GRANT %s ON ALL SEQUENCES IN SCHEMA public TO \"%s\";\n", seq, user)
	// tables the main account creates later
	fmt.Fprintf(&b, "ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT %s ON TABLES TO \"%s\";\n", rights, user)
	fmt.Fprintf(&b, "ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT %s ON SEQUENCES TO \"%s\";\n", seq, user)
	return b.String()
}

func pgDropSQL(user string) string {
	return fmt.Sprintf("ALTER DEFAULT PRIVILEGES IN SCHEMA public REVOKE ALL ON TABLES FROM \"%[1]s\";\n"+
		"ALTER DEFAULT PRIVILEGES IN SCHEMA public REVOKE ALL ON SEQUENCES FROM \"%[1]s\";\n"+
		"DROP OWNED BY \"%[1]s\";\n", user)
}

func mysqlUserSQL(user, pw, dbname, access string, create bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4;\n", dbname)
	if create {
		fmt.Fprintf(&b, "CREATE USER '%s'@'%%' IDENTIFIED BY '%s';\n", user, pw)
	} else {
		fmt.Fprintf(&b, "ALTER USER '%s'@'%%' IDENTIFIED BY '%s';\n", user, pw)
	}
	rights := "SELECT"
	if access == AccessWrite {
		rights = "SELECT, INSERT, UPDATE, DELETE"
	}
	fmt.Fprintf(&b, "GRANT %s ON `%s`.* TO '%s'@'%%';\n", rights, dbname, user)
	return b.String()
}

const userOpTimeout = 2 * time.Minute

// CreateUser adds an account with a generated password and returns it (the only time the caller
// sees it besides the "mostrar" screen). dbname "" means the database's main one; another name
// creates that extra database in the same server.
func (m *Manager) CreateUser(ctx context.Context, name, user, access, dbname string) (store.DBUser, error) {
	d, ok := m.Store.GetDatabase(name)
	if !ok {
		return store.DBUser{}, errors.New("banco não encontrado")
	}
	if !SupportsUsers(Kind(d.Kind)) {
		return store.DBUser{}, errors.New("usuários extras existem só em PostgreSQL e MySQL/MariaDB")
	}
	if d.Status != store.DBReady {
		return store.DBUser{}, errors.New("o banco ainda não está pronto")
	}
	if err := ValidUserName(user); err != nil {
		return store.DBUser{}, err
	}
	if dbname == "" {
		dbname = d.DBName
	}
	if !identRe.MatchString(dbname) || strings.ContainsRune(dbname, '$') || strings.ToLower(dbname) != dbname {
		return store.DBUser{}, errors.New("nome de banco inválido: use a-z, 0-9 e _")
	}
	if strings.EqualFold(user, d.Username) {
		return store.DBUser{}, errors.New("esse nome é o da conta principal do banco")
	}
	if _, ok := m.Store.GetDBUser(name, user); ok {
		return store.DBUser{}, errors.New("já existe um usuário com esse nome neste banco")
	}
	access, err := ParseAccess(access)
	if err != nil {
		return store.DBUser{}, err
	}
	c, err := m.engCtx(name)
	if err != nil {
		return store.DBUser{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, userOpTimeout)
	defer cancel()
	pw := GeneratePassword()
	if err := c.grant(ctx, user, pw, dbname, access, true); err != nil {
		return store.DBUser{}, fmt.Errorf("não foi possível criar o usuário: %w", err)
	}
	u := store.DBUser{DB: name, Name: user, Access: access, DBName: dbname, Password: pw}
	if err := m.Store.AddDBUser(u); err != nil {
		_ = c.revoke(ctx, user, dbname) // do not leave an account the panel cannot manage
		return store.DBUser{}, err
	}
	m.record("database", name, fmt.Sprintf("Usuário %s criado (%s em %s)", user, AccessLabel(access), dbname))
	return u, nil
}

// grant creates (or resets) the account and gives it its rights.
func (c engCtx) grant(ctx context.Context, user, pw, dbname, access string, create bool) error {
	switch c.e.(type) {
	case pgEngine:
		if create {
			have, err := c.sql(ctx, "postgres", fmt.Sprintf("SELECT 1 FROM pg_database WHERE datname = '%s';\n", dbname))
			if err != nil {
				return err
			}
			if have != "1" {
				if _, err := c.sql(ctx, "postgres", fmt.Sprintf("CREATE DATABASE \"%s\";\n", dbname)); err != nil {
					return err
				}
			}
		}
		if _, err := c.sql(ctx, "postgres", pgUserServerSQL(user, pw, create)); err != nil {
			return err
		}
		_, err := c.sql(ctx, dbname, pgGrantSQL(user, dbname, access))
		return err
	case mysqlEngine:
		_, err := c.sql(ctx, "", mysqlUserSQL(user, pw, dbname, access, create))
		return err
	}
	return errors.New("este banco não tem usuários extras")
}

// revoke removes the account from the server.
func (c engCtx) revoke(ctx context.Context, user, dbname string) error {
	switch c.e.(type) {
	case pgEngine:
		if _, err := c.sql(ctx, dbname, pgDropSQL(user)); err != nil {
			return err
		}
		_, err := c.sql(ctx, "postgres", fmt.Sprintf("DROP ROLE IF EXISTS \"%s\";\n", user))
		return err
	case mysqlEngine:
		_, err := c.sql(ctx, "", fmt.Sprintf("DROP USER IF EXISTS '%s'@'%%';\n", user))
		return err
	}
	return errors.New("este banco não tem usuários extras")
}

// DeleteUser drops the account. The database it used (and its data) stays.
func (m *Manager) DeleteUser(ctx context.Context, name, user string) error {
	u, ok := m.Store.GetDBUser(name, user)
	if !ok {
		return errors.New("usuário não encontrado")
	}
	c, err := m.engCtx(name)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, userOpTimeout)
	defer cancel()
	if err := c.revoke(ctx, u.Name, u.DBName); err != nil {
		return fmt.Errorf("não foi possível remover o usuário: %w", err)
	}
	if err := m.Store.DeleteDBUser(name, user); err != nil {
		return err
	}
	m.record("database", name, "Usuário "+user+" removido")
	return nil
}

// ResetUserPassword generates a new password for the account and returns it.
func (m *Manager) ResetUserPassword(ctx context.Context, name, user string) (store.DBUser, error) {
	u, ok := m.Store.GetDBUser(name, user)
	if !ok {
		return store.DBUser{}, errors.New("usuário não encontrado")
	}
	c, err := m.engCtx(name)
	if err != nil {
		return store.DBUser{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, userOpTimeout)
	defer cancel()
	pw := GeneratePassword()
	if err := c.grant(ctx, u.Name, pw, u.DBName, u.Access, false); err != nil {
		return store.DBUser{}, fmt.Errorf("não foi possível trocar a senha: %w", err)
	}
	if err := m.Store.SetDBUserPassword(name, user, pw); err != nil {
		return store.DBUser{}, err
	}
	u.Password = pw
	m.record("database", name, "Senha do usuário "+user+" regenerada")
	return u, nil
}

// UserURL is the private connection string of an extra account (the same host the main URL uses).
func (m *Manager) UserURL(d store.Database, u store.DBUser) string {
	e, err := engineOf(Kind(d.Kind))
	if err != nil {
		return ""
	}
	return e.url(Instance{Database: userView(d, u)}, PrivateHost)
}

// userView is d seen as the account u (its name, password and database in place of the main ones).
func userView(d store.Database, u store.DBUser) store.Database {
	d.Username, d.Password, d.DBName = u.Name, u.Password, u.DBName
	return d
}
