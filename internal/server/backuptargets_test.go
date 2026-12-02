package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/viniciusdev772/br_panel/internal/s3"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/volume"
)

// fakeBucket is a path-style S3 without signature checks (the s3 package tests cover those): it
// remembers objects and the Authorization header of each call.
type fakeBucket struct {
	mu    sync.Mutex
	objs  map[string]string
	auths []string
}

func newBucket(t *testing.T, objs map[string]string) (*fakeBucket, *httptest.Server) {
	t.Helper()
	b := &fakeBucket{objs: objs}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.auths = append(b.auths, r.Header.Get("Authorization"))
		key := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/meu-bucket"), "/")
		switch {
		case r.Method == "GET" && key == "":
			p := r.URL.Query().Get("prefix")
			var sb strings.Builder
			sb.WriteString("<ListBucketResult><IsTruncated>false</IsTruncated>")
			for k, v := range b.objs {
				if strings.HasPrefix(k, p) {
					fmt.Fprintf(&sb, "<Contents><Key>%s</Key><Size>%d</Size><LastModified>2024-01-01T00:00:00Z</LastModified></Contents>", k, len(v))
				}
			}
			sb.WriteString("</ListBucketResult>")
			io.WriteString(w, sb.String())
		case r.Method == "PUT":
			body, _ := io.ReadAll(r.Body)
			b.objs[key] = string(body)
		case r.Method == "DELETE":
			delete(b.objs, key)
			w.WriteHeader(204)
		case r.Method == "GET":
			v, ok := b.objs[key]
			if !ok {
				w.WriteHeader(404)
				return
			}
			io.WriteString(w, v)
		}
	}))
	t.Cleanup(srv.Close)
	return b, srv
}

func (b *fakeBucket) keys() map[string]bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string]bool{}
	for k := range b.objs {
		out[k] = true
	}
	return out
}

func TestRetentionVictims(t *testing.T) {
	objs := []s3.Object{}
	add := func(keys ...string) {
		for _, k := range keys {
			objs = append(objs, s3.Object{Key: k})
		}
	}
	add("p/apps/web/uploads-20240101-000000.tar.gz", "p/apps/web/uploads-20240102-000000.tar.gz", "p/apps/web/uploads-20240103-000000.tar.gz",
		"p/apps/web/media-20240101-000000.tar.gz", "p/apps/web/media-20240102-000000.tar.gz",
		"p/apps/web/leia-me.txt", "p/apps/web/sub/uploads-20230101-000000.tar.gz",
		"p/apps/web2/uploads-20200101-000000.tar.gz", "outra/uploads-20200101-000000.tar.gz")
	got := retentionVictims(objs, "p/apps/web/", 2, volume.ParseFile)
	want := []string{"p/apps/web/uploads-20240101-000000.tar.gz"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("apagar %v, quero %v", got, want)
	}
	if got := retentionVictims(objs, "p/apps/web/", 1, volume.ParseFile); len(got) != 3 {
		t.Errorf("keep=1: %v", got)
	}
	if got := retentionVictims(objs, "p/apps/web/", 0, volume.ParseFile); got != nil {
		t.Errorf("keep=0 nunca apaga: %v", got)
	}
	// Databases: one series; a file that is not a backup name is left alone.
	dbs := []s3.Object{{Key: "db/pg/20240101-000000.sql.gz"}, {Key: "db/pg/20240102-000000.sql.gz"}, {Key: "db/pg/20240103-000000.sql.gz"}, {Key: "db/pg/notas.txt"}, {Key: "db/pg2/20200101-000000.sql.gz"}}
	if got := retentionVictims(dbs, "db/pg/", 2, seriesFunc("db/pg/x")); strings.Join(got, ",") != "db/pg/20240101-000000.sql.gz" {
		t.Errorf("bancos: %v", got)
	}
}

func TestCleanPrefix(t *testing.T) {
	for in, want := range map[string]string{"": "", " / ": "", "painel": "painel/", "/a/b/": "a/b/", "x.y_z-1/w": "x.y_z-1/w/"} {
		if got, err := cleanPrefix(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"../x", "a/../b", "a//b", "a b", "á", "./x"} {
		if _, err := cleanPrefix(bad); err == nil {
			t.Errorf("%q deveria falhar", bad)
		}
	}
}

func TestBackupTargetRoutesNeedSessionAndCSRF(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	_, srv := newBucket(t, map[string]string{})
	if err := s.store.Create(store.App{Name: "loja", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3010}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateDatabase(store.Database{Name: "pg", Kind: "postgres", Port: 5432, Status: store.DBReady, BackupSchedule: "off"}); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"name": {"nuvem"}, "endpoint": {srv.URL}, "bucket": {"meu-bucket"}, "region": {"eu-test-1"},
		"access_key": {"AKEXEMPLO"}, "secret_key": {"segredo-super-secreto"}, "path_style": {"on"}, "prefix": {"painel"}}
	paths := []string{"/backup-targets", "/backup-targets/1/test", "/backup-targets/1/delete",
		"/apps/loja/backup-target", "/apps/loja/backup-fetch", "/databases/pg/backup-target", "/databases/pg/backup-fetch"}
	for _, p := range paths {
		if w := do(h, "POST", p, form); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Errorf("%s sem sessão: %d %s", p, w.Code, w.Header().Get("Location"))
		}
		if w := do(h, "POST", p, form, c); w.Code != http.StatusForbidden {
			t.Errorf("%s sem CSRF: %d", p, w.Code)
		}
	}
	if len(s.store.ListBackupTargets()) != 0 {
		t.Fatal("nada pode ter sido criado sem CSRF")
	}

	csrf := csrfOf(t, h, "/integrations", c)
	form.Set("csrf", csrf)
	bad := url.Values{"csrf": {csrf}, "name": {"x"}, "endpoint": {"ftp://x"}, "bucket": {"meu-bucket"}, "access_key": {"a"}, "secret_key": {"b"}}
	if w := do(h, "POST", "/backup-targets", bad, c); !strings.Contains(w.Header().Get("Location"), "N%C3%A3o+salvo") || len(s.store.ListBackupTargets()) != 0 {
		t.Errorf("endpoint inválido: %s", w.Header().Get("Location"))
	}
	if w := do(h, "POST", "/backup-targets", form, c); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "N%C3%A3o") {
		t.Fatalf("criar: %d %s", w.Code, w.Header().Get("Location"))
	}
	ts := s.store.ListBackupTargets()
	if len(ts) != 1 || ts[0].Prefix != "painel/" || ts[0].SecretKey != "segredo-super-secreto" || ts[0].Keep != store.DefaultKeepBackups {
		t.Fatalf("destinos: %+v", ts)
	}
	if w := do(h, "POST", "/backup-targets", form, c); !strings.Contains(w.Header().Get("Location"), "j%C3%A1+existe") {
		t.Errorf("nome repetido: %s", w.Header().Get("Location"))
	}

	// Neither the API nor the pages show the secret key.
	for _, p := range []string{"/api/backup-targets", "/integrations", "/apps/loja", "/databases/pg"} {
		if w := do(h, "GET", p, nil); w.Code != http.StatusSeeOther {
			t.Errorf("%s sem sessão: %d", p, w.Code)
		}
		body := do(h, "GET", p, nil, c).Body.String()
		if strings.Contains(body, "segredo-super-secreto") {
			t.Errorf("%s mostra a chave secreta", p)
		}
		if !strings.Contains(body, "nuvem") {
			t.Errorf("%s não mostra o destino", p)
		}
	}

	// test: lists, writes and deletes a small object, signed with the access key
	if w := do(h, "POST", "/backup-targets/"+id64(ts[0].ID)+"/test", url.Values{"csrf": {csrf}}, c); !strings.Contains(w.Header().Get("Location"), "conclu%C3%ADdo") {
		t.Errorf("teste: %s", w.Header().Get("Location"))
	}

	// attach the app and the database; unknown targets are refused; "off" detaches
	for _, p := range []string{"/apps/loja/backup-target", "/databases/pg/backup-target"} {
		if w := do(h, "POST", p, url.Values{"csrf": {csrf}, "target": {"nao-existe"}}, c); !strings.Contains(w.Header().Get("Location"), "N%C3%A3o+salvo") {
			t.Errorf("%s destino inexistente: %s", p, w.Header().Get("Location"))
		}
		if w := do(h, "POST", p, url.Values{"csrf": {csrf}, "target": {"nuvem"}}, c); strings.Contains(w.Header().Get("Location"), "N%C3%A3o") {
			t.Errorf("%s: %s", p, w.Header().Get("Location"))
		}
	}
	if s.store.AppBackupTarget("loja") != "nuvem" || s.store.DatabaseBackupTarget("pg") != "nuvem" {
		t.Fatal("destino não gravado")
	}
	if w := do(h, "POST", "/apps/nada/backup-target", url.Values{"csrf": {csrf}, "target": {"nuvem"}}, c); w.Code != http.StatusNotFound {
		t.Errorf("app inexistente: %d", w.Code)
	}
	if w := do(h, "POST", "/databases/nada/backup-target", url.Values{"csrf": {csrf}, "target": {"nuvem"}}, c); w.Code != http.StatusNotFound {
		t.Errorf("banco inexistente: %d", w.Code)
	}
	if w := do(h, "POST", "/apps/loja/backup-target", url.Values{"csrf": {csrf}, "target": {"off"}}, c); strings.Contains(w.Header().Get("Location"), "N%C3%A3o") || s.store.AppBackupTarget("loja") != "" {
		t.Errorf("desligar: %s", w.Header().Get("Location"))
	}

	// removing the target detaches the database
	if w := do(h, "POST", "/backup-targets/"+id64(ts[0].ID)+"/delete", url.Values{"csrf": {csrf}}, c); w.Code != http.StatusSeeOther {
		t.Fatalf("remover: %d", w.Code)
	}
	if len(s.store.ListBackupTargets()) != 0 || s.store.DatabaseBackupTarget("pg") != "" {
		t.Error("o destino removido continua ligado")
	}
}

func TestUploadAppliesRetentionOnlyUnderTheAppFolder(t *testing.T) {
	s, _ := newTestServer(t)
	b, srv := newBucket(t, map[string]string{
		"painel/apps/loja/uploads-20240101-000000.tar.gz":  "a",
		"painel/apps/loja/uploads-20240102-000000.tar.gz":  "b",
		"painel/apps/loja2/uploads-20200101-000000.tar.gz": "outra app",
		"painel/db/pg/20200101-000000.sql.gz":              "banco",
		"fora/uploads-20200101-000000.tar.gz":              "fora do prefixo",
		"painel/apps/loja/anotacoes.txt":                   "não é backup",
	})
	if _, err := s.store.AddBackupTarget(store.BackupTarget{Name: "nuvem", Endpoint: srv.URL, Region: "eu-test-1", Bucket: "meu-bucket", Prefix: "painel/",
		AccessKey: "AKEXEMPLO", SecretKey: "segredo-super-secreto", PathStyle: true, Keep: 2}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "uploads-20240103-000000.tar.gz")
	if err := os.WriteFile(file, []byte("novo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.uploadBackup(t.Context(), "nuvem", file, "apps/loja/uploads-20240103-000000.tar.gz"); err != nil {
		t.Fatal(err)
	}
	got := b.keys()
	if !got["painel/apps/loja/uploads-20240103-000000.tar.gz"] || got["painel/apps/loja/uploads-20240101-000000.tar.gz"] || !got["painel/apps/loja/uploads-20240102-000000.tar.gz"] {
		t.Errorf("retenção: %v", got)
	}
	for _, k := range []string{"painel/apps/loja2/uploads-20200101-000000.tar.gz", "painel/db/pg/20200101-000000.sql.gz", "fora/uploads-20200101-000000.tar.gz", "painel/apps/loja/anotacoes.txt"} {
		if !got[k] {
			t.Errorf("%s não podia ser apagado", k)
		}
	}
	for _, a := range b.auths {
		if !strings.Contains(a, "Credential=AKEXEMPLO/") || strings.Contains(a, "segredo-super-secreto") {
			t.Errorf("Authorization inesperado: %q", a)
		}
	}
	// A server that is down is an error the caller can report; the local file stays.
	srv.Close()
	if err := s.uploadBackup(t.Context(), "nuvem", file, "apps/loja/x-20240104-000000.tar.gz"); err == nil || strings.Contains(err.Error(), "segredo-super-secreto") {
		t.Errorf("falha esperada sem vazar o segredo: %v", err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Error("o arquivo local deve continuar")
	}
	if err := s.uploadBackup(t.Context(), "nao-existe", file, "apps/loja/x"); err == nil {
		t.Error("destino inexistente deve falhar")
	}
}

func TestRemoteListingAndFetch(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	_, srv := newBucket(t, map[string]string{
		"apps/loja/uploads-20240101-000000.tar.gz":  "conteudo",
		"apps/loja/uploads-20240102-000000.tar.gz":  "conteudo2",
		"apps/loja/lixo.txt":                        "x",
		"apps/loja2/uploads-20240101-000000.tar.gz": "de outra app",
	})
	if _, err := s.store.AddBackupTarget(store.BackupTarget{Name: "nuvem", Endpoint: srv.URL, Region: "eu-test-1", Bucket: "meu-bucket", AccessKey: "a", SecretKey: "b", PathStyle: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.Create(store.App{Name: "loja", Repo: "https://github.com/o/r", Branch: "main", StartCmd: "x", Port: 3010}); err != nil {
		t.Fatal(err)
	}
	if w := do(h, "GET", "/api/backup-targets/files?app=loja", nil, c); w.Code != http.StatusBadGateway {
		t.Errorf("sem destino na app: %d", w.Code)
	}
	if err := s.store.SetAppBackupTarget("loja", "nuvem"); err != nil {
		t.Fatal(err)
	}
	body := do(h, "GET", "/api/backup-targets/files?app=loja", nil, c).Body.String()
	if !strings.Contains(body, "uploads-20240101-000000.tar.gz") || !strings.Contains(body, "uploads-20240102-000000.tar.gz") || strings.Contains(body, "lixo") || strings.Contains(body, "outra") {
		t.Errorf("listagem: %s", body)
	}
	// The page only reaches the bucket with ?remote=1.
	if page := do(h, "GET", "/apps/loja", nil, c).Body.String(); strings.Contains(page, "uploads-20240101") || !strings.Contains(page, "remote=1") {
		t.Error("a página não deve listar o bucket sem ?remote=1")
	}
	if page := do(h, "GET", "/apps/loja?remote=1", nil, c).Body.String(); !strings.Contains(page, "uploads-20240101-000000.tar.gz") {
		t.Error("?remote=1 deve listar os backups do S3")
	}
	csrf := csrfOf(t, h, "/integrations", c)
	if w := do(h, "POST", "/apps/loja/backup-fetch", url.Values{"csrf": {csrf}, "file": {"../x.tar.gz"}}, c); !strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Errorf("nome inválido: %s", w.Header().Get("Location"))
	}
	if w := do(h, "POST", "/apps/loja/backup-fetch", url.Values{"csrf": {csrf}, "file": {"uploads-20240101-000000.tar.gz"}}, c); strings.Contains(w.Header().Get("Location"), "Falha") {
		t.Fatalf("fetch: %s", w.Header().Get("Location"))
	}
	for i := 0; i < 300 && s.dep.VolumeBusy("loja") != ""; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	p, ok := s.dep.VolumeBackupPath("loja", "uploads-20240101-000000.tar.gz")
	if !ok {
		t.Fatal("o backup baixado deveria estar na lista local")
	}
	if b, _ := os.ReadFile(p); string(b) != "conteudo" {
		t.Errorf("conteúdo baixado: %q", b)
	}
}
