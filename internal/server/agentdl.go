package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/viniciusdev772/br_panel/internal/cli"
)

// The agent for another processor (docs/adr/0010). The panel sends its own executable when the
// architecture matches; for any other it downloads brpanel-linux-<arch> of the GitHub release
// with the panel's own version, checks the published SHA-256 and keeps it under
// <data>/cluster/agents/<version>/, so the invitation, the SSH install and the update all find
// the same checked file.

// maxAgentAsset bounds one download (the program is about 20 MB).
const maxAgentAsset = 200 << 20

var (
	releaseVersionRe = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
	agentArchRe      = regexp.MustCompile(`^(amd64|arm64)$`)
)

// agentFetcher serves the agent program for a processor.
type agentFetcher struct {
	dir     string // <data>/cluster/agents
	version string // the panel's release ("vX.Y.Z"); "dev" has no release to download
	base    string // GitHub releases/download URL, without version
	client  *http.Client
	self    func() (io.ReadCloser, error) // this executable, for the panel's own architecture
	mu      sync.Mutex
}

// Binary implements cluster.Hub.Binary.
func (f *agentFetcher) Binary(arch string) (io.ReadCloser, error) {
	if !agentArchRe.MatchString(arch) {
		return nil, fmt.Errorf("processador %q sem agente publicado: só existem amd64 e arm64", arch)
	}
	if arch == runtime.GOARCH {
		return f.self()
	}
	if !releaseVersionRe.MatchString(f.version) {
		return nil, fmt.Errorf("este painel é uma versão de desenvolvimento (%s) e não há release para baixar o agente %s; instale o binário brpanel-linux-%s como /usr/local/bin/brpanel-agent no servidor, ou use um painel de release", f.version, arch, arch)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	dir := filepath.Join(f.dir, f.version)
	file := filepath.Join(dir, "brpanel-linux-"+arch)
	if want, ok := readSum(file + ".sha256"); ok {
		if got, err := fileSum(file); err == nil && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1 {
			return os.Open(file)
		}
	}
	// A missing, damaged or tampered copy is fetched again, never trusted.
	_ = os.Remove(file)
	_ = os.Remove(file + ".sha256")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	asset := f.base + "/" + f.version + "/brpanel-linux-" + arch
	var sum strings.Builder
	if err := f.get(ctx, asset+".sha256", 4096, &sum); err != nil {
		return nil, fmt.Errorf("não consegui baixar a soma de verificação do agente %s da versão %s: %w", arch, f.version, err)
	}
	want, _, _ := strings.Cut(strings.TrimSpace(sum.String()), " ")
	want = strings.ToLower(want)
	if b, err := hex.DecodeString(want); err != nil || len(b) != sha256.Size {
		return nil, errors.New("a soma de verificação publicada para o agente é inválida")
	}
	tmp, err := os.CreateTemp(dir, ".agente-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name()) // a no-op after the rename
	h := sha256.New()
	err = f.get(ctx, asset, maxAgentAsset, io.MultiWriter(tmp, h))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, fmt.Errorf("não consegui baixar o agente %s da versão %s: %w", arch, f.version, err)
	}
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(h.Sum(nil))), []byte(want)) != 1 {
		return nil, errors.New("o SHA-256 do agente baixado não confere com o publicado na release; nada foi guardado nem enviado")
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(file+".sha256", []byte(want+"\n"), 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp.Name(), file); err != nil {
		return nil, err
	}
	return os.Open(file)
}

// get downloads url into w, at most max bytes (one more is an error: the file is too big).
func (f *agentFetcher) get(ctx context.Context, url string, max int64, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s respondeu %s", url, resp.Status)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, max+1))
	if err != nil {
		return err
	}
	if n > max {
		return errors.New("o arquivo é maior que o limite")
	}
	return nil
}

func readSum(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	s := strings.TrimSpace(string(b))
	return s, len(s) == 2*sha256.Size
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// agentFetcher returns the panel's agent source; tests replace s.agentDL before the first use.
// Callers hold hubMu (startHub) or run after the hub exists.
func (s *Server) agentFetcher() *agentFetcher {
	if s.agentDL == nil {
		s.agentDL = &agentFetcher{dir: filepath.Join(s.cfg.DataDir, "cluster", "agents"), version: cli.Version,
			base: cli.ReleaseDownloadBase(), client: &http.Client{Timeout: 5 * time.Minute}, self: ownBinary}
	}
	return s.agentDL
}

// ownBinary opens the running executable.
func ownBinary() (io.ReadCloser, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return os.Open(exe)
}
