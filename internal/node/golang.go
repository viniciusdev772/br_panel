package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"time"

	"github.com/viniciusdev772/br_panel/internal/execx"
)

// Go comes from go.dev, the way https://go.dev/doc/install documents it: the current stable
// release's archive from dl.google.com, its SHA-256 taken from go.dev's own list (a different
// server than the file), unpacked into /usr/local/go. The distribution's package is only the
// fallback: it is often several releases behind. Variables for the tests.
var (
	goListURL  = "https://go.dev/dl/?mode=json"
	goDLBase   = "https://dl.google.com/go/"
	goRoot     = "/usr/local/go"
	goBinDir   = "/usr/local/bin"
	goHTTP     = &http.Client{Timeout: 10 * time.Minute}
	goFileRe   = regexp.MustCompile(`^go[0-9]+\.[0-9]+(\.[0-9]+)?\.linux-[a-z0-9]+\.tar\.gz$`)
	goSHA256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type goRelease struct {
	Version string `json:"version"`
	Stable  bool   `json:"stable"`
	Files   []struct {
		Filename string `json:"filename"`
		OS       string `json:"os"`
		Arch     string `json:"arch"`
		SHA256   string `json:"sha256"`
		Kind     string `json:"kind"`
	} `json:"files"`
}

// installGoOfficial installs the current stable Go for this machine's processor. An existing
// /usr/local/go is kept (only linked): the panel never replaces a Go someone else installed.
func installGoOfficial(ctx context.Context, log io.Writer) error {
	if _, err := os.Stat(filepath.Join(goRoot, "bin", "go")); err == nil {
		fmt.Fprintf(log, "o Go já está em %s: só ligando ao PATH\n", goRoot)
		return linkGo()
	}
	file, sum, err := goLatest(ctx)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(goRoot), ".brpanel-go-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	archive := filepath.Join(tmp, file)
	fmt.Fprintf(log, "baixando o Go oficial: %s%s\n", goDLBase, file)
	if err := goDownload(ctx, goDLBase+file, archive, sum); err != nil {
		return err
	}
	fmt.Fprintln(log, "SHA-256 conferido com a lista oficial de go.dev")
	if err := execx.Run(ctx, log, "tar", "-C", tmp, "-xzf", archive); err != nil {
		return fmt.Errorf("extrair o Go: %w", err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "go", "bin", "go")); err != nil {
		return errors.New("o arquivo do Go não tem go/bin/go")
	}
	if err := os.Rename(filepath.Join(tmp, "go"), goRoot); err != nil {
		return err
	}
	return linkGo()
}

func goLatest(ctx context.Context) (file, sum string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, goListURL, nil)
	if err != nil {
		return "", "", err
	}
	res, err := goHTTP.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("consultar go.dev: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("go.dev respondeu %s", res.Status)
	}
	var rels []goRelease
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&rels); err != nil {
		return "", "", fmt.Errorf("lista do go.dev: %w", err)
	}
	for _, r := range rels {
		if !r.Stable {
			continue
		}
		for _, f := range r.Files {
			if f.OS == "linux" && f.Arch == runtime.GOARCH && f.Kind == "archive" && goFileRe.MatchString(f.Filename) && goSHA256Re.MatchString(f.SHA256) {
				return f.Filename, f.SHA256, nil
			}
		}
		return "", "", fmt.Errorf("o go.dev não publica o Go %s para linux/%s", r.Version, runtime.GOARCH)
	}
	return "", "", errors.New("a lista do go.dev não tem versão estável")
}

func goDownload(ctx context.Context, url, dst, want string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := goHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("baixar o Go: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("baixar o Go: %s", res.Status)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, 1<<30)); err != nil {
		f.Close()
		return fmt.Errorf("baixar o Go: %w", err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("o arquivo do Go veio com SHA-256 %s, diferente do publicado em go.dev (%s): nada foi instalado", got, want)
	}
	return nil
}

// linkGo puts go and gofmt on the PATH every service sees.
func linkGo() error {
	for _, b := range []string{"go", "gofmt"} {
		link := filepath.Join(goBinDir, b)
		_ = os.Remove(link)
		if err := os.Symlink(filepath.Join(goRoot, "bin", b), link); err != nil {
			return err
		}
	}
	return nil
}
