package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/node"
)

// countingStorage is a real Local that counts how many storage calls got past the policy.
type countingStorage struct {
	node.Local
	n atomic.Int32
}

func (c *countingStorage) PrepareVolume(p string, o node.Owner) error {
	c.n.Add(1)
	return c.Local.PrepareVolume(p, o)
}
func (c *countingStorage) PrepareFile(p, s string, o node.Owner) error {
	c.n.Add(1)
	return c.Local.PrepareFile(p, s, o)
}
func (c *countingStorage) PrepareMountPoint(p string, f bool) error {
	c.n.Add(1)
	return c.Local.PrepareMountPoint(p, f)
}
func (c *countingStorage) CheckBind(p string, d bool) error {
	c.n.Add(1)
	return c.Local.CheckBind(p, d)
}
func (c *countingStorage) VolumeArchive(ctx context.Context, r node.VolumeArchiveReq, w io.Writer) (string, error) {
	c.n.Add(1)
	return c.Local.VolumeArchive(ctx, r, w)
}
func (c *countingStorage) VolumeExtract(ctx context.Context, r node.VolumeExtractReq, in io.Reader) (string, error) {
	c.n.Add(1)
	return c.Local.VolumeExtract(ctx, r, in)
}
func (c *countingStorage) VolumeSwap(d string) error { c.n.Add(1); return c.Local.VolumeSwap(d) }

func storageRig(t *testing.T) (root string, c *countingStorage, r *node.Remote) {
	t.Helper()
	root = t.TempDir()
	units := filepath.Join(t.TempDir(), "systemd", "system")
	c = &countingStorage{}
	return root, c, pipeRemote(t, Handler(c, Policy{Roots: []string{root, units}}))
}

// The good path first: the three kinds of path the panel uses work and do what they say.
func TestStoragePolicyAcceptsThePanelsPaths(t *testing.T) {
	root, c, r := storageRig(t)
	vol := filepath.Join(root, "volumes", "loja", "dados")
	if err := r.PrepareVolume(vol, node.Owner{}); err != nil {
		t.Fatalf("volume: %v", err)
	}
	if fi, err := os.Stat(vol); err != nil || fi.Mode().Perm() != 0o750 {
		t.Fatalf("modo do volume: %v %v", fi, err)
	}
	if fi, _ := os.Stat(filepath.Dir(vol)); fi.Mode().Perm() != 0o711 {
		t.Errorf("modo da pasta do app: %v", fi.Mode().Perm())
	}
	f := filepath.Join(root, "files", "loja", "7")
	if err := r.PrepareFile(f, "x=1\n", node.Owner{}); err != nil {
		t.Fatalf("arquivo: %v", err)
	}
	if b, _ := os.ReadFile(f); string(b) != "x=1\n" {
		t.Errorf("conteúdo: %q", b)
	}
	if fi, _ := os.Stat(f); fi.Mode().Perm() != 0o600 {
		t.Errorf("modo do arquivo: %v", fi.Mode().Perm())
	}
	point := filepath.Join(root, "apps", "loja", "src", "web", "uploads")
	if err := r.PrepareMountPoint(point, false); err != nil {
		t.Fatalf("ponto de montagem: %v", err)
	}
	if fi, err := os.Stat(point); err != nil || !fi.IsDir() {
		t.Errorf("ponto: %v", err)
	}
	if c.n.Load() != 3 {
		t.Errorf("chamadas: %d", c.n.Load())
	}
}

// Everything outside <data>/volumes/<app>/<name>, <data>/files/<app>/<id> and the app's checkout is
// refused before it reaches the server.
func TestStoragePolicyRefusesOtherPaths(t *testing.T) {
	root, c, r := storageRig(t)
	other := t.TempDir()
	ctx := context.Background()
	badVol := map[string]string{
		"fora das pastas":          "/etc/passwd",
		"raiz de dados":            root,
		"pasta volumes":            filepath.Join(root, "volumes"),
		"pasta do app":             filepath.Join(root, "volumes", "loja"),
		"fundo demais":             filepath.Join(root, "volumes", "loja", "dados", "x"),
		"com ..":                   root + "/volumes/loja/../../../etc",
		"não limpo":                root + "/volumes/loja//dados",
		"relativo":                 "volumes/loja/dados",
		"env do app":               filepath.Join(root, "env", "loja.env"),
		"banco de dados":           filepath.Join(root, "databases", "pg", "x"),
		"nome de volume inválido":  filepath.Join(root, "volumes", "loja", "Dados"),
		"nome de volume com ponto": filepath.Join(root, "volumes", "loja", "d.restore"),
		"app inválido":             filepath.Join(root, "volumes", "LOJA", "dados"),
		"outra raiz":               filepath.Join(other, "volumes", "loja", "dados"),
		"pasta de units":           "/etc/systemd/system/x",
	}
	for name, p := range badVol {
		if err := r.PrepareVolume(p, node.Owner{}); err == nil {
			t.Errorf("PrepareVolume %s: devia recusar %q", name, p)
		}
		if _, err := r.VolumeArchive(ctx, node.VolumeArchiveReq{Dir: p}, io.Discard); err == nil {
			t.Errorf("VolumeArchive %s: devia recusar %q", name, p)
		}
		if _, err := r.VolumeExtract(ctx, node.VolumeExtractReq{Dir: p}, strings.NewReader("")); err == nil {
			t.Errorf("VolumeExtract %s: devia recusar %q", name, p)
		}
		if err := r.VolumeSwap(p); err == nil {
			t.Errorf("VolumeSwap %s: devia recusar %q", name, p)
		}
	}
	badFile := map[string]string{
		"fora":             "/etc/cron.d/x",
		"id com letras":    filepath.Join(root, "files", "loja", "abc"),
		"id com ..":        filepath.Join(root, "files", "loja", "..", "x"),
		"um nível a menos": filepath.Join(root, "files", "7"),
		"um a mais":        filepath.Join(root, "files", "loja", "7", "x"),
		"volume":           filepath.Join(root, "volumes", "loja", "dados"),
	}
	for name, p := range badFile {
		if err := r.PrepareFile(p, "x", node.Owner{}); err == nil {
			t.Errorf("PrepareFile %s: devia recusar %q", name, p)
		}
	}
	badPoint := map[string]string{
		"env":              filepath.Join(root, "env", "x"),
		"volumes":          filepath.Join(root, "volumes", "loja", "dados"),
		"fora do código":   filepath.Join(root, "apps", "loja", "x"),
		"raiz do código":   filepath.Join(root, "apps", "loja", "src"),
		"pasta de units":   "/etc/systemd/system/brpanel-x.service.d",
		"etc":              "/etc/cron.d/x",
		"usr":              "/usr/local/x",
		"root":             "/root/.ssh",
		"raiz":             "/",
		"relativo":         "src/x",
		"com ..":           root + "/apps/loja/src/../../../env",
		"com espaço":       "/srv/a b",
		"com nulo":         "/srv/a\x00b",
		"dentro dos dados": filepath.Join(root, "backups", "x"),
	}
	for name, p := range badPoint {
		if err := r.PrepareMountPoint(p, false); err == nil {
			t.Errorf("PrepareMountPoint %s: devia recusar %q", name, p)
		}
	}
	if err := r.PrepareVolume(filepath.Join(root, "volumes", "loja", "dados"), node.Owner{User: "root"}); err == nil {
		t.Error("o dono root devia ser recusado")
	}
	if err := r.PrepareVolume(filepath.Join(root, "volumes", "loja", "dados"), node.Owner{User: "a b; id"}); err == nil {
		t.Error("o dono malicioso devia ser recusado")
	}
	if err := r.PrepareVolume(filepath.Join(root, "volumes", "loja", "dados"), node.Owner{User: "nobody", IDs: true, UID: 1}); err == nil {
		t.Error("usuário e ids juntos devem ser recusados")
	}
	if n := c.n.Load(); n != 0 {
		t.Fatalf("%d pedido(s) recusado(s) chegaram ao servidor", n)
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 0 {
		t.Errorf("a pasta de dados devia continuar vazia: %v", entries)
	}
}

// Bind sources are judged where the folder is, with the rules of the panel's own server.
func TestStoragePolicyBindSources(t *testing.T) {
	root, c, r := storageRig(t)
	good := t.TempDir()
	if err := r.CheckBind(good, true); err != nil {
		t.Errorf("pasta comum: %v", err)
	}
	for name, p := range map[string]string{
		"dados do painel": filepath.Join(root, "env"),
		"etc":             "/etc",
		"raiz":            "/",
		"relativo":        "srv/x",
		"com ..":          good + "/../etc",
	} {
		for _, dock := range []bool{false, true} {
			if err := r.CheckBind(p, dock); err == nil {
				t.Errorf("%s (docker=%v): devia recusar %q", name, dock, p)
			}
		}
	}
	if n := c.n.Load(); n != 1 {
		t.Errorf("só a pasta comum devia chegar ao servidor: %d", n)
	}
}

// The checkout belongs to the repository: a committed symbolic link never redirects a mount point.
func TestStorageMountPointRefusesLinkInCheckout(t *testing.T) {
	root, _, r := storageRig(t)
	outside := t.TempDir()
	src := filepath.Join(root, "apps", "loja", "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	if err := r.PrepareMountPoint(filepath.Join(src, "link", "dados"), false); err == nil {
		t.Fatal("devia recusar o atalho")
	}
	if _, err := os.Stat(filepath.Join(outside, "dados")); err == nil {
		t.Fatal("a pasta foi criada fora do código")
	}
}

type tarEntry struct {
	hdr  tar.Header
	body string
}

func makeTarGz(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := e.hdr
		h.Size = int64(len(e.body))
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A hostile archive (a backup uploaded to the panel, or a compromised origin) cannot write outside
// the staging folder, whatever it is made of; nothing is left behind and the volume is untouched.
func TestStorageExtractRefusesHostileArchives(t *testing.T) {
	root, _, r := storageRig(t)
	vol := filepath.Join(root, "volumes", "loja", "dados")
	if err := r.PrepareVolume(vol, node.Owner{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vol, "meu.txt"), []byte("intacto"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	reg := func(name string) tar.Header { return tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644} }
	cases := map[string][]tarEntry{
		"com ..":           {{hdr: reg("../fora.txt"), body: "x"}},
		"com .. no meio":   {{hdr: reg("a/../../fora.txt"), body: "x"}},
		"caminho absoluto": {{hdr: reg(filepath.Join(outside, "abs.txt")), body: "x"}},
		"link para fora e escrita através dele": {
			{hdr: tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: outside, Mode: 0o777}},
			{hdr: reg("l/atravessou.txt"), body: "x"},
		},
		"diretório que vira link": {
			{hdr: tar.Header{Name: "d", Typeflag: tar.TypeSymlink, Linkname: outside, Mode: 0o777}},
			{hdr: tar.Header{Name: "d/", Typeflag: tar.TypeDir, Mode: 0o755}},
			{hdr: reg("d/x.txt"), body: "x"},
		},
		"hard link":   {{hdr: tar.Header{Name: "h", Typeflag: tar.TypeLink, Linkname: "/etc/passwd"}}},
		"dispositivo": {{hdr: tar.Header{Name: "dev", Typeflag: tar.TypeChar, Devmajor: 1, Devminor: 3, Mode: 0o666}}},
		"fifo":        {{hdr: tar.Header{Name: "fifo", Typeflag: tar.TypeFifo, Mode: 0o644}}},
	}
	for name, entries := range cases {
		blob := makeTarGz(t, entries)
		_, err := r.VolumeExtract(context.Background(), node.VolumeExtractReq{Dir: vol}, bytes.NewReader(blob))
		if err == nil {
			t.Errorf("%s: devia recusar o arquivo", name)
		}
		if _, err := os.Stat(vol + node.RestoreSuffix); err == nil {
			t.Errorf("%s: a pasta temporária devia ter sido apagada", name)
		}
	}
	for _, p := range []string{"fora.txt", "abs.txt", "atravessou.txt", "x.txt"} {
		if _, err := os.Stat(filepath.Join(outside, p)); err == nil {
			t.Errorf("%s foi criado fora da pasta", p)
		}
		if _, err := os.Stat(filepath.Join(root, p)); err == nil {
			t.Errorf("%s foi criado nos dados", p)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(vol), p)); err == nil {
			t.Errorf("%s foi criado ao lado do volume", p)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(vol, "meu.txt")); string(b) != "intacto" {
		t.Errorf("o volume foi tocado: %q", b)
	}
	// Not a gzip at all, and a stream cut in the middle.
	if _, err := r.VolumeExtract(context.Background(), node.VolumeExtractReq{Dir: vol}, strings.NewReader("lixo")); err == nil {
		t.Error("lixo devia ser recusado")
	}
	good := makeTarGz(t, []tarEntry{{hdr: reg("a.txt"), body: strings.Repeat("a", 100_000)}})
	if _, err := r.VolumeExtract(context.Background(), node.VolumeExtractReq{Dir: vol}, bytes.NewReader(good[:len(good)/2])); err == nil {
		t.Error("um arquivo cortado ao meio devia ser recusado")
	}
	// And the good one still works, reports the checksum of exactly what it received, and swaps.
	sum, err := r.VolumeExtract(context.Background(), node.VolumeExtractReq{Dir: vol}, bytes.NewReader(good))
	want := sha256.Sum256(good)
	if err != nil || sum != hex.EncodeToString(want[:]) {
		t.Fatalf("extract: %q %v", sum, err)
	}
	if err := r.VolumeSwap(vol); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(vol, "a.txt")); err != nil || fi.Size() != 100_000 {
		t.Errorf("depois da troca: %v %v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(vol, "meu.txt")); err == nil {
		t.Error("a pasta antiga devia ter sido trocada")
	}
	if _, err := os.Stat(vol + ".old"); err == nil {
		t.Error("a cópia antiga devia ter sido apagada")
	}
}

// A volume folder that is a link (or not a folder) is never archived.
func TestStorageArchiveRefusesLinkAsVolume(t *testing.T) {
	root, _, r := storageRig(t)
	secret := t.TempDir()
	_ = os.WriteFile(filepath.Join(secret, "s.txt"), []byte("segredo"), 0o600)
	vol := filepath.Join(root, "volumes", "loja", "dados")
	if err := os.MkdirAll(filepath.Dir(vol), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, vol); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := r.VolumeArchive(context.Background(), node.VolumeArchiveReq{Dir: vol}, &out); err == nil {
		t.Fatalf("devia recusar; recebeu %d bytes", out.Len())
	}
	if bytes.Contains(out.Bytes(), []byte("segredo")) {
		t.Fatal("vazou o conteúdo")
	}
}

// What the archive route sends and the sum it reports describe the same bytes; a cut stream is an
// error, never a short archive.
func TestStorageArchiveChecksumAndCut(t *testing.T) {
	root, _, r := storageRig(t)
	vol := filepath.Join(root, "volumes", "loja", "dados")
	if err := os.MkdirAll(vol, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vol, "a"), bytes.Repeat([]byte("z"), 200_000), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	sum, err := r.VolumeArchive(context.Background(), node.VolumeArchiveReq{Dir: vol}, &out)
	h := sha256.Sum256(out.Bytes())
	if err != nil || sum != hex.EncodeToString(h[:]) {
		t.Fatalf("sum %q %v", sum, err)
	}
	if _, err := r.VolumeArchive(context.Background(), node.VolumeArchiveReq{Dir: vol + "x"}, io.Discard); err == nil {
		t.Error("pasta que não existe devia dar erro")
	}
}

// The docker proxy accepts the bind mounts the panel makes for a container's storage and nothing
// else: never the panel's own folders, the system, or the Docker socket.
func TestDockerProxyBindMounts(t *testing.T) {
	root := t.TempDir()
	pol := Policy{Roots: []string{root}}
	host := t.TempDir()
	mk := func(src, target string, extra string) map[string]any {
		body := `{"Image":"nginx:alpine","Labels":{"brpanel.managed":"1"},"HostConfig":{"Mounts":[{"Type":"bind","Source":` + jsonStr(src) + `,"Target":` + jsonStr(target) + `,"ReadOnly":false` + extra + `}]}}`
		var m map[string]any
		if err := jsonUnmarshal(body, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	noCreate := `,"BindOptions":{"CreateMountpoint":false}`
	ok := [][2]string{
		{filepath.Join(root, "volumes", "loja", "dados"), "/var/lib/dados"},
		{filepath.Join(root, "files", "loja", "3"), "/etc/app.conf"},
		{host, "/ext"},
	}
	for _, c := range ok {
		if err := createOK(mk(c[0], c[1], noCreate), pol); err != nil {
			t.Errorf("%v devia passar: %v", c, err)
		}
	}
	bad := map[string][2]string{
		"raiz":                  {"/", "/host"},
		"etc":                   {"/etc", "/x"},
		"socket":                {"/var/run/docker.sock", "/x"},
		"dados do painel":       {root, "/x"},
		"env do painel":         {filepath.Join(root, "env"), "/x"},
		"pasta de volumes":      {filepath.Join(root, "volumes"), "/x"},
		"volume de outro nível": {filepath.Join(root, "volumes", "loja"), "/x"},
		"banco do painel":       {filepath.Join(root, "databases", "pg"), "/x"},
		"pai dos dados":         {filepath.Dir(root), "/x"},
		"com ..":                {filepath.Join(root, "volumes", "loja", "dados", "..", "..", ".."), "/x"},
		"destino /proc":         {host, "/proc/x"},
		"destino é o socket":    {host, "/var/run/docker.sock"},
		"destino relativo":      {host, "x"},
		"origem relativa":       {"volumes/loja/dados", "/x"},
	}
	for name, c := range bad {
		if err := createOK(mk(c[0], c[1], noCreate), pol); err == nil {
			t.Errorf("%s: %v devia ser recusado", name, c)
		}
	}
	if err := createOK(mk(host, "/ext", `,"BindOptions":{"CreateMountpoint":true}`), pol); err == nil {
		t.Error("CreateMountpoint=true devia ser recusado")
	}
	if err := createOK(mk(host, "/ext", `,"BindOptions":{"Propagation":"shared"}`), pol); err == nil {
		t.Error("Propagation devia ser recusado")
	}
	if err := createOK(mk(host, "/ext", `,"VolumeOptions":{}`), pol); err == nil {
		t.Error("campo desconhecido devia ser recusado")
	}
	// A link that points at the data folder from an allowed place is resolved and refused.
	link := filepath.Join(host, "atalho")
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if err := createOK(mk(link, "/x", noCreate), pol); err == nil {
		t.Error("atalho para os dados do painel devia ser recusado")
	}
}

func jsonStr(s string) string { b, _ := json.Marshal(s); return string(b) }

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }

// The Docker socket is only refused for containers (a systemd app binds what validate.Mount allows,
// like on the panel's own server).
func TestStoragePolicyDockerSocketBind(t *testing.T) {
	_, c, r := storageRig(t)
	if err := r.CheckBind("/var/run/docker.sock", true); err == nil {
		t.Error("o socket do Docker não pode ser montado em contêiner")
	}
	if c.n.Load() != 0 {
		t.Error("não devia chegar ao servidor")
	}
}

// An emulator on another server gets /dev/kvm and a bigger /dev/shm; any other device, a device
// mapped to another path or extra fields are refused, like a hostile panel request would be.
func TestDockerProxyDevices(t *testing.T) {
	pol := Policy{Roots: []string{t.TempDir()}}
	mk := func(hc string) map[string]any {
		var m map[string]any
		if err := jsonUnmarshal(`{"Image":"nginx:alpine","Labels":{"brpanel.managed":"1"},"HostConfig":{`+hc+`}}`, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	for _, hc := range []string{
		`"Devices":[{"PathOnHost":"/dev/kvm","PathInContainer":"/dev/kvm","CgroupPermissions":"rwm"}]`,
		`"ShmSize":1073741824`,
		`"GroupAdd":["992"]`,
	} {
		if err := createOK(mk(hc), pol); err != nil {
			t.Errorf("%s devia passar: %v", hc, err)
		}
	}
	for _, hc := range []string{
		`"Devices":[{"PathOnHost":"/dev/sda","PathInContainer":"/dev/sda","CgroupPermissions":"rwm"}]`,
		`"Devices":[{"PathOnHost":"/dev/mem","PathInContainer":"/dev/mem","CgroupPermissions":"rwm"}]`,
		`"Devices":[{"PathOnHost":"/dev/kvm","PathInContainer":"/dev/sda","CgroupPermissions":"rwm"}]`,
		`"Devices":[{"PathOnHost":"/dev/../dev/sda","PathInContainer":"/dev/kvm","CgroupPermissions":"rwm"}]`,
		`"Devices":[{"PathOnHost":"/dev/kvm","PathInContainer":"/dev/kvm","CgroupPermissions":"rwm","Extra":1}]`,
		`"Devices":[{"PathOnHost":"/dev/kvm","PathInContainer":"/dev/kvm","CgroupPermissions":"m"}]`,
		`"Devices":"/dev/kvm"`,
		`"DeviceCgroupRules":["a *:* rwm"]`,
		`"ShmSize":-1`,
		`"ShmSize":99999999999999`,
		`"ShmSize":"1g"`,
		`"GroupAdd":["0"]`,
		`"GroupAdd":["root"]`,
		`"GroupAdd":"992"`,
		`"GroupAdd":["1","2","3"]`,
	} {
		if err := createOK(mk(hc), pol); err == nil {
			t.Errorf("%s devia ser recusado", hc)
		}
	}
}
