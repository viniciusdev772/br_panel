package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/dbengine"
	"github.com/viniciusdev772/br_panel/internal/deploy"
	"github.com/viniciusdev772/br_panel/internal/s3"
	"github.com/viniciusdev772/br_panel/internal/store"
	"github.com/viniciusdev772/br_panel/internal/validate"
	"github.com/viniciusdev772/br_panel/internal/volume"
)

// s3Timeout bounds the quick calls (test, listing, retention). Uploads and downloads are bounded
// by the deployer's and the database manager's own backup timeouts.
const s3Timeout = 30 * time.Second

var prefixRe = regexp.MustCompile(`^[A-Za-z0-9._/-]*$`)

// cleanPrefix normalizes the folder inside the bucket: "" or "a/b/" (no leading slash, trailing
// slash, no "..", no empty segments).
func cleanPrefix(p string) (string, error) {
	p = strings.Trim(strings.TrimSpace(p), "/")
	if p == "" {
		return "", nil
	}
	if len(p) > 200 || !prefixRe.MatchString(p) || strings.Contains(p, "//") {
		return "", errors.New("pasta inválida (use letras, números, ponto, hífen, sublinhado e barras)")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return "", errors.New("a pasta não pode ter . nem ..")
		}
	}
	return p + "/", nil
}

// s3Client opens the client of the destination called name.
func (s *Server) s3Client(name string) (*s3.Client, store.BackupTarget, error) {
	t, ok := s.store.BackupTargetByName(name)
	if !ok {
		return nil, t, errors.New("o destino de backup " + strconv.Quote(name) + " não existe mais")
	}
	return s.clientOf(t)
}

func (s *Server) clientOf(t store.BackupTarget) (*s3.Client, store.BackupTarget, error) {
	if t.Broken {
		return nil, t, errors.New("o segredo do destino " + strconv.Quote(t.Name) + " não pode mais ser lido; remova e crie o destino de novo")
	}
	c, err := s3.New(s3.Config{Endpoint: t.Endpoint, Region: t.Region, Bucket: t.Bucket, AccessKey: t.AccessKey, SecretKey: t.SecretKey, PathStyle: t.PathStyle})
	return c, t, err
}

// uploadBackup is the hook deploy and dbengine call after a local backup: it copies the file to
// the destination and applies the retention to the folder of that app or database. A retention
// failure is only logged: the upload, which is what matters, worked.
func (s *Server) uploadBackup(ctx context.Context, target, file, key string) error {
	c, t, err := s.s3Client(target)
	if err != nil {
		return err
	}
	if err := c.PutFile(ctx, t.Prefix+key, file); err != nil {
		return err
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s3Timeout)
	defer cancel()
	if err := s.applyRetention(rctx, c, t, key); err != nil {
		log.Printf("retenção dos backups em %q: %v", t.Name, err)
	}
	return nil
}

// downloadBackup is the way back: it fetches key from the destination into dst.
func (s *Server) downloadBackup(ctx context.Context, target, key, dst string) error {
	c, t, err := s.s3Client(target)
	if err != nil {
		return err
	}
	return c.GetFile(ctx, t.Prefix+key, dst)
}

// applyRetention deletes the oldest objects of the series the new key belongs to. It lists and
// deletes only inside the folder of that app or database.
func (s *Server) applyRetention(ctx context.Context, c *s3.Client, t store.BackupTarget, key string) error {
	folder := path.Dir(key) + "/"
	objs, err := c.List(ctx, t.Prefix+folder)
	if err != nil {
		return err
	}
	var errs []error
	for _, k := range retentionVictims(objs, t.Prefix+folder, t.Keep, seriesFunc(key)) {
		if err := c.Delete(ctx, k); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// seriesFunc says how to group the files of a folder: volume backups per volume, database backups
// all together. Names it does not recognize are not ours and are never deleted.
func seriesFunc(key string) func(name string) (string, bool) {
	if strings.HasPrefix(key, "db/") {
		return func(name string) (string, bool) { return "", dbengine.ValidBackupFile(name) }
	}
	return volume.ParseFile
}

// retentionVictims returns the keys to delete: inside folder (a full key prefix ending in "/"),
// everything of each series except the newest keep objects. The names carry their timestamp, so
// the newest sorts last.
func retentionVictims(objs []s3.Object, folder string, keep int, series func(string) (string, bool)) []string {
	if keep < 1 {
		return nil
	}
	groups := map[string][]string{}
	for _, o := range objs {
		if !strings.HasPrefix(o.Key, folder) {
			continue
		}
		name := o.Key[len(folder):]
		if name == "" || strings.Contains(name, "/") {
			continue
		}
		if g, ok := series(name); ok {
			groups[g] = append(groups[g], name)
		}
	}
	var out []string
	for _, names := range groups {
		sort.Strings(names)
		for i := 0; i < len(names)-keep; i++ {
			out = append(out, folder+names[i])
		}
	}
	sort.Strings(out)
	return out
}

// ---- page, API and handlers ----

// targetView is a destination as the page and /api/backup-targets show it: never the secret key.
type targetView struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Endpoint  string   `json:"endpoint"`
	Region    string   `json:"region"`
	Bucket    string   `json:"bucket"`
	Prefix    string   `json:"prefix"`
	AccessKey string   `json:"access_key"`
	PathStyle bool     `json:"path_style"`
	Keep      int      `json:"keep"`
	Apps      []string `json:"apps"`
	DBs       []string `json:"dbs"`
	Broken    bool     `json:"broken,omitempty"`
}

func (s *Server) targetViews() []targetView {
	out := []targetView{}
	for _, t := range s.store.ListBackupTargets() {
		a, d := s.store.BackupTargetUsers(t.Name)
		if a == nil {
			a = []string{}
		}
		if d == nil {
			d = []string{}
		}
		out = append(out, targetView{ID: t.ID, Name: t.Name, Endpoint: t.Endpoint, Region: t.Region, Bucket: t.Bucket, Prefix: t.Prefix,
			AccessKey: t.AccessKey, PathStyle: t.PathStyle, Keep: t.Keep, Apps: a, DBs: d, Broken: t.Broken})
	}
	return out
}

func (s *Server) handleAPIBackupTargets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.targetViews())
}

// remoteFile is one backup found at a destination.
type remoteFile struct {
	File  string    `json:"file"`
	Size  int64     `json:"size"`
	Time  time.Time `json:"time"`
	Local bool      `json:"local"` // already in the local backup folder
}

// remoteBackups lists the backups of an app ("app") or database ("db") at its destination, newest
// first.
func (s *Server) remoteBackups(ctx context.Context, kind, name string) ([]remoteFile, error) {
	var target, folder string
	var ok func(string) bool
	var local func(string) bool
	if kind == "db" {
		target, folder, ok = s.store.DatabaseBackupTarget(name), dbengine.RemoteDir(name), dbengine.ValidBackupFile
		local = func(f string) bool { _, ok := s.dbm.BackupPath(name, f); return ok }
	} else {
		target, folder = s.store.AppBackupTarget(name), deploy.RemoteVolumeDir(name)
		ok = func(f string) bool { _, ok := volume.ParseFile(f); return ok }
		local = func(f string) bool { _, ok := s.dep.VolumeBackupPath(name, f); return ok }
	}
	if target == "" {
		return nil, errors.New("não há destino S3 configurado")
	}
	c, t, err := s.s3Client(target)
	if err != nil {
		return nil, err
	}
	objs, err := c.List(ctx, t.Prefix+folder)
	if err != nil {
		return nil, err
	}
	out := []remoteFile{}
	for _, o := range objs {
		f := strings.TrimPrefix(o.Key, t.Prefix+folder)
		if f == "" || strings.Contains(f, "/") || !ok(f) {
			continue
		}
		out = append(out, remoteFile{File: f, Size: o.Size, Time: o.Modified, Local: local(f)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File > out[j].File })
	return out, nil
}

func (s *Server) handleAPIRemoteBackups(w http.ResponseWriter, r *http.Request) {
	kind, name := "app", r.URL.Query().Get("app")
	if name == "" {
		kind, name = "db", r.URL.Query().Get("db")
	}
	if validate.Name(name) != nil {
		http.Error(w, "informe app= ou db=", http.StatusBadRequest)
		return
	}
	if _, ok := s.store.Get(name); kind == "app" && !ok {
		http.NotFound(w, r)
		return
	}
	if _, ok := s.store.GetDatabase(name); kind == "db" && !ok {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s3Timeout)
	defer cancel()
	files, err := s.remoteBackups(ctx, kind, name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, files)
}

// addTargetInfo gives the app or database page what its backup section needs: the destinations to
// pick from, the current one and, when the page was opened with ?remote=1, the remote list. The
// list is never fetched by default: an unreachable bucket must not slow the page down.
func (s *Server) addTargetInfo(p *page, r *http.Request, kind, name string) {
	p.Targets = s.targetViews()
	p.TargetKind = kind
	if kind == "db" {
		p.CurTarget = s.store.DatabaseBackupTarget(name)
	} else {
		p.CurTarget = s.store.AppBackupTarget(name)
	}
	if p.CurTarget == "" || r.URL.Query().Get("remote") != "1" {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s3Timeout)
	defer cancel()
	p.RemoteShown = true
	var err error
	if p.Remote, err = s.remoteBackups(ctx, kind, name); err != nil {
		p.RemoteErr = err.Error()
	}
}

func targetBack(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/integrations?msg="+url.QueryEscape(msg)+"#s3", http.StatusSeeOther)
}

// handleTargetAdd creates a destination. Everything is validated before it is stored; the secret
// key arrives in the form body (never in a URL) and is stored sealed.
func (s *Server) handleTargetAdd(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	t := store.BackupTarget{
		Name: strings.TrimSpace(r.PostFormValue("name")), Endpoint: strings.TrimRight(strings.TrimSpace(r.PostFormValue("endpoint")), "/"),
		Region: strings.TrimSpace(r.PostFormValue("region")), Bucket: strings.TrimSpace(r.PostFormValue("bucket")),
		AccessKey: strings.TrimSpace(r.PostFormValue("access_key")), SecretKey: strings.TrimSpace(r.PostFormValue("secret_key")),
		PathStyle: truthy(r.PostFormValue("path_style")), Keep: store.DefaultKeepBackups,
	}
	if t.Region == "" {
		t.Region = "us-east-1"
	}
	err := validate.Name(t.Name)
	if err == nil && len(s.store.ListBackupTargets()) >= store.MaxBackupTargets {
		err = errors.New("o limite é de " + strconv.Itoa(store.MaxBackupTargets) + " destinos")
	}
	if err == nil {
		t.Prefix, err = cleanPrefix(r.PostFormValue("prefix"))
	}
	if v := strings.TrimSpace(r.PostFormValue("keep")); err == nil && v != "" {
		n, perr := strconv.Atoi(v)
		if perr != nil || n < 1 || n > 365 {
			err = errors.New("quantidade a manter deve ficar entre 1 e 365")
		}
		t.Keep = n
	}
	if err == nil {
		err = s3.Config{Endpoint: t.Endpoint, Region: t.Region, Bucket: t.Bucket, AccessKey: t.AccessKey, SecretKey: t.SecretKey, PathStyle: t.PathStyle}.Validate()
	}
	if err == nil {
		if _, err = s.store.AddBackupTarget(t); errors.Is(err, store.ErrExists) {
			err = errors.New("já existe um destino com esse nome")
		}
	}
	if err != nil {
		targetBack(w, r, "Não salvo: "+err.Error())
		return
	}
	s.store.AddEvent("app", "backups", "Destino de backup criado: "+t.Name)
	targetBack(w, r, "Destino criado. Use Testar para conferir o acesso ao bucket.")
}

// truthy is the checkbox/flag convention: present and not off/false/0.
func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "off", "false", "0", "no", "nao":
		return false
	}
	return true
}

// handleTargetAction: delete (detaches whoever used it) or test (writes and removes a tiny object).
func (s *Server) handleTargetAction(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	t, ok := store.BackupTarget{}, false
	if err == nil {
		t, ok = s.store.GetBackupTarget(id)
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	switch r.PathValue("action") {
	case "delete":
		apps, dbs := s.store.BackupTargetUsers(t.Name)
		if err := s.store.DeleteBackupTarget(id); err != nil {
			targetBack(w, r, "Falha: "+err.Error())
			return
		}
		s.store.AddEvent("app", "backups", "Destino de backup removido: "+t.Name)
		msg := "Destino removido. Os arquivos que já estão no bucket continuam lá."
		if n := len(apps) + len(dbs); n > 0 {
			msg += " " + strconv.Itoa(n) + " app(s)/banco(s) voltaram a guardar os backups só neste servidor."
		}
		targetBack(w, r, msg)
	case "test":
		c, t, err := s.clientOf(t)
		if err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), s3Timeout)
			defer cancel()
			err = c.Check(ctx, t.Prefix)
		}
		if err != nil {
			targetBack(w, r, "Falha no teste: "+err.Error())
			return
		}
		targetBack(w, r, "Teste concluído: o painel conseguiu listar, gravar e apagar um arquivo no bucket.")
	default:
		http.NotFound(w, r)
	}
}

// handleAppBackupTarget points an app's volume backups at a destination ("" or "off" = local only).
func (s *Server) handleAppBackupTarget(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	msg := s.setTarget(r, func(t string) error { return s.store.SetAppBackupTarget(a.Name, t) })
	http.Redirect(w, r, "/apps/"+a.Name+"?msg="+url.QueryEscape(msg)+"#armazenamento", http.StatusSeeOther)
}

// handleDBBackupTarget is handleAppBackupTarget for a database.
func (s *Server) handleDBBackupTarget(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	msg := s.setTarget(r, func(t string) error { return s.store.SetDatabaseBackupTarget(d.Name, t) })
	http.Redirect(w, r, "/databases/"+d.Name+"?msg="+url.QueryEscape(msg)+"#backups", http.StatusSeeOther)
}

func (s *Server) setTarget(r *http.Request, set func(string) error) string {
	target := strings.TrimSpace(r.PostFormValue("target"))
	if target == "off" || target == "-" {
		target = ""
	}
	if target != "" && validate.Name(target) != nil {
		return "Não salvo: nome de destino inválido"
	}
	if err := set(target); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "Não salvo: o destino não existe (veja os nomes em Integrações)"
		}
		return "Falha: " + err.Error()
	}
	if target == "" {
		return "Os próximos backups ficam só neste servidor."
	}
	return "Os próximos backups também serão enviados para " + target + "."
}

// handleAppBackupFetch downloads a volume backup from the app's destination into the local list.
func (s *Server) handleAppBackupFetch(w http.ResponseWriter, r *http.Request) {
	a, ok := s.appFor(w, r)
	if !ok {
		return
	}
	msg := "Download iniciado: o backup aparece na lista em instantes e pode ser restaurado."
	if err := s.dep.FetchVolumeBackup(a.Name, r.PostFormValue("file")); err != nil {
		msg = "Falha: " + err.Error()
	}
	http.Redirect(w, r, "/apps/"+a.Name+"?msg="+url.QueryEscape(msg)+"#armazenamento", http.StatusSeeOther)
}

// handleDBBackupFetch is handleAppBackupFetch for a database.
func (s *Server) handleDBBackupFetch(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbFor(w, r)
	if !ok {
		return
	}
	msg := "Download iniciado: o backup aparece na lista em instantes e pode ser restaurado."
	if err := s.dbm.FetchBackup(d.Name, r.PostFormValue("file")); err != nil {
		msg = "Falha: " + err.Error()
	}
	http.Redirect(w, r, "/databases/"+d.Name+"?msg="+url.QueryEscape(msg)+"#backups", http.StatusSeeOther)
}
