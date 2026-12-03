package dbengine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/store"
)

// PostgreSQL extensions come from a closed list: the id is all that crosses the form, the CLI or
// the agent, and everything that reaches SQL, apt or an image name is a constant of this table.

// Extension describes one entry of the list.
type Extension struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
	// SQL is the extension name given to CREATE EXTENSION (a constant, quoted when it is used).
	SQL string `json:"-"`
	// Package is the apt package suffix (postgresql-<major>-<Package>); empty for contrib
	// extensions, which ship inside postgresql-<major>.
	Package string `json:"-"`
	// Preload is the library that must be in shared_preload_libraries (needs a restart).
	Preload string `json:"-"`
	// NeedsRestart is shown to the user before the switch is turned on.
	NeedsRestart bool `json:"needs_restart"`
}

var extensionList = []Extension{
	{ID: "pgvector", Label: "pgvector", Description: "Busca por similaridade de vetores (IA, embeddings).", SQL: "vector", Package: "pgvector"},
	{ID: "postgis", Label: "PostGIS", Description: "Dados geográficos: pontos, rotas e áreas.", SQL: "postgis", Package: "postgis-3"},
	{ID: "pg_trgm", Label: "pg_trgm", Description: "Busca por texto parecido e índices de LIKE.", SQL: "pg_trgm"},
	{ID: "uuid-ossp", Label: "uuid-ossp", Description: "Gera identificadores UUID.", SQL: "uuid-ossp"},
	{ID: "citext", Label: "citext", Description: "Texto que ignora maiúsculas e minúsculas.", SQL: "citext"},
	{ID: "hstore", Label: "hstore", Description: "Pares chave/valor numa coluna.", SQL: "hstore"},
	{ID: "pg_stat_statements", Label: "pg_stat_statements", Description: "Estatísticas das consultas (precisa reiniciar o banco).",
		SQL: "pg_stat_statements", Preload: "pg_stat_statements", NeedsRestart: true},
}

// Extensions lists the extensions a PostgreSQL database can turn on.
func Extensions() []Extension { return append([]Extension(nil), extensionList...) }

// ExtensionOf finds an extension by id.
func ExtensionOf(id string) (Extension, bool) {
	for _, x := range extensionList {
		if x.ID == id {
			return x, true
		}
	}
	return Extension{}, false
}

// ParseExtensions validates a list of ids (duplicates dropped, catalog order) for a new database.
func ParseExtensions(ids []string) ([]string, error) {
	want := map[string]bool{}
	for _, raw := range ids {
		for _, id := range strings.Split(raw, ",") {
			if id = strings.TrimSpace(id); id == "" {
				continue
			}
			if _, ok := ExtensionOf(id); !ok {
				return nil, fmt.Errorf("extensão desconhecida: %q (use %s)", id, extensionIDs())
			}
			want[id] = true
		}
	}
	var out []string
	for _, x := range extensionList {
		if want[x.ID] {
			out = append(out, x.ID)
		}
	}
	return out, nil
}

func extensionIDs() string {
	var ids []string
	for _, x := range extensionList {
		ids = append(ids, x.ID)
	}
	return strings.Join(ids, ", ")
}

// SplitExtensions reads the stored comma-separated list.
func SplitExtensions(csv string) []string {
	if csv == "" {
		return nil
	}
	return strings.Split(csv, ",")
}

func hasExtension(csv, id string) bool {
	for _, e := range SplitExtensions(csv) {
		if e == id {
			return true
		}
	}
	return false
}

// preloadLibs is the shared_preload_libraries value of a database ("" when none is needed).
func preloadLibs(inst Instance) string {
	var libs []string
	for _, id := range SplitExtensions(inst.Extensions) {
		if x, ok := ExtensionOf(id); ok && x.Preload != "" {
			libs = append(libs, x.Preload)
		}
	}
	return strings.Join(libs, ",")
}

// ---- container images ----

// postgisTags maps a PostgreSQL major to the newest postgis/postgis tag published for it.
var postgisTags = map[string]string{"14": "14-3.5", "15": "15-3.5", "16": "16-3.5", "17": "17-3.5", "18": "18-3.6"}

// extensionImage picks the image of a PostgreSQL container that needs extensions packaged with the
// server: the official postgres image has neither pgvector nor PostGIS. Each of them is its own
// image, and an image carries one of them: asking for both on Docker is refused (the native
// runtime installs any combination). It returns "" when the plain postgres image will do.
func extensionImage(version string, exts []string) (string, error) {
	vec, geo := false, false
	for _, id := range exts {
		switch id {
		case "pgvector":
			vec = true
		case "postgis":
			geo = true
		}
	}
	if !vec && !geo {
		return "", nil
	}
	if vec && geo {
		return "", errors.New("em contêiner o PostgreSQL vem com uma só destas extensões já instalada (pgvector ou PostGIS), porque cada uma é uma imagem diferente; escolha uma, ou use o runtime systemd para as duas")
	}
	known := false
	for _, v := range node.PGMajors {
		known = known || v == version
	}
	if !known {
		return "", fmt.Errorf("pgvector e PostGIS em contêiner pedem uma versão principal do PostgreSQL (%s)", strings.Join(node.PGMajors, ", "))
	}
	if vec {
		return "pgvector/pgvector:pg" + version, nil
	}
	return "postgis/postgis:" + postgisTags[version], nil
}

// dockerImageFor is DockerImage plus the extension images of PostgreSQL.
func dockerImageFor(k Kind, version, exts string) (string, error) {
	if k == Postgres {
		img, err := extensionImage(version, SplitExtensions(exts))
		if err != nil || img != "" {
			return img, err
		}
	}
	return DockerImage(k, version)
}

// imageHas tells whether a container image already ships the packaged extension.
func imageHas(image string, x Extension) bool {
	switch x.ID {
	case "pgvector":
		return strings.HasPrefix(image, "pgvector/pgvector:")
	case "postgis":
		return strings.HasPrefix(image, "postgis/postgis:")
	}
	return true
}

// ---- turning extensions on ----

// packager is who installs packages on the server a database lives on.
func (m *Manager) packager(d store.Database) (node.Packager, error) {
	if d.Node == "" {
		if m.LocalPackages != nil {
			return m.LocalPackages, nil
		}
		return node.Local{}, nil
	}
	pk, ok := m.serverFor(d).(node.Packager)
	if !ok {
		return nil, fmt.Errorf("o servidor %s não instala pacotes", d.Node)
	}
	return pk, nil
}

// pgExec runs one SQL statement as the database's superuser, in its own database.
func (m *Manager) pgExec(ctx context.Context, d store.Database, sql string) error {
	inst := m.Instance(d)
	if isDockerDB(d) {
		ops, err := m.dockerOpsFor(inst)
		if err != nil {
			return err
		}
		do := ops.(dockerOps)
		r, vi := do.view(inst)
		_, err = pgEngine{}.psql(ctx, r, vi, do.k.bins, vi.DBName, "-c", sql)
		return err
	}
	inst, e, bins, err := m.get(d.Name)
	if err != nil {
		return err
	}
	_, err = e.(pgEngine).psql(ctx, m.runnerFor(inst), inst, bins, inst.DBName, "-c", sql)
	return err
}

// createExtension installs the package of x (when it has one) and runs CREATE EXTENSION.
func (m *Manager) createExtension(ctx context.Context, d store.Database, x Extension, log io.Writer) error {
	if x.Package != "" {
		if isDockerDB(d) {
			if !imageHas(d.Image, x) {
				return fmt.Errorf("a imagem %s não traz %s; crie o banco já com a extensão (a imagem muda) e restaure um backup nele", d.Image, x.Label)
			}
		} else {
			d = m.resolveVersion(d)
			if d.Version == "" {
				return errors.New("não foi possível descobrir a versão do PostgreSQL deste banco")
			}
			pk, err := m.packager(d)
			if err != nil {
				return err
			}
			fmt.Fprintf(log, "instalando %s para o PostgreSQL %s…\n", x.Label, d.Version)
			if err := pk.InstallPackages(ctx, log, []string{"postgresql-" + d.Version + "-" + x.Package}); err != nil {
				return fmt.Errorf("instalar %s: %w", x.Label, err)
			}
		}
	}
	fmt.Fprintf(log, "$ psql -c CREATE EXTENSION %s\n", x.SQL)
	return m.pgExec(ctx, d, `CREATE EXTENSION IF NOT EXISTS "`+x.SQL+`"`)
}

// applyInitialExtensions turns on the extensions chosen at creation. One that fails does not fail
// the database: it leaves the list and the log says why.
func (m *Manager) applyInitialExtensions(ctx context.Context, inst Instance, log io.Writer) {
	if Kind(inst.Kind) != Postgres || inst.Extensions == "" {
		return
	}
	var kept []string
	for _, id := range SplitExtensions(inst.Extensions) {
		x, ok := ExtensionOf(id)
		if !ok {
			continue
		}
		if err := m.createExtension(ctx, inst.Database, x, log); err != nil {
			fmt.Fprintf(log, "AVISO: a extensão %s não foi ligada: %v\n", x.Label, err)
			m.record("database", inst.Name, "Extensão "+x.Label+" não foi ligada: "+firstLine(err.Error()))
			continue
		}
		kept = append(kept, id)
	}
	_ = m.Store.SetDatabaseExtensions(inst.Name, strings.Join(kept, ","))
}
