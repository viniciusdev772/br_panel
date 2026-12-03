package agent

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
	"runtime"
	"time"
)

// maxBinary bounds the download: the program is about 20 MB.
const maxBinary = 200 << 20

// restartDelay lets the answer of the update request leave before the service is restarted.
var restartDelay = time.Second

// UpdateFunc returns the Policy.Update of an agent whose program is the file target. It downloads
// the panel's program (over the same pinned TLS as the tunnel), requires its SHA-256 to be sha,
// swaps target atomically (rename, which is safe for a running program) and calls restart shortly
// after returning. A wrong checksum or a failed download leaves the current program untouched.
func UpdateFunc(cfg Config, target string, restart func()) func(ctx context.Context, sha string) error {
	return UpdateFuncGuarded(cfg, target, restart, nil)
}

// UpdateFuncGuarded is UpdateFunc that keeps the old program as <target>.prev and calls arm after
// the swap (see rollback.go); when arm fails the old program is put back and the update fails.
func UpdateFuncGuarded(cfg Config, target string, restart func(), arm func() error) func(ctx context.Context, sha string) error {
	return func(ctx context.Context, sha string) error {
		want, err := hex.DecodeString(sha)
		if err != nil || len(want) != sha256.Size {
			return errors.New("checksum inválido")
		}
		hc := &http.Client{Timeout: 4 * time.Minute, Transport: &http.Transport{TLSClientConfig: pinned(cfg.Pin)}}
		defer hc.CloseIdleConnections()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+cfg.Panel+"/agent/brpanel-agent?arch="+runtime.GOARCH, nil)
		if err != nil {
			return err
		}
		resp, err := hc.Do(req)
		if err != nil {
			return fmt.Errorf("baixando o agente novo: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
			return fmt.Errorf("o painel recusou enviar o agente: %d %s", resp.StatusCode, msg)
		}
		tmp, err := os.CreateTemp(filepath.Dir(target), ".brpanel-agent-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name()) // a no-op after the rename
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, maxBinary+1))
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("baixando o agente novo: %w", err)
		}
		if n > maxBinary || n == 0 {
			return errors.New("o agente baixado tem tamanho inválido")
		}
		if subtle.ConstantTimeCompare(h.Sum(nil), want) != 1 {
			return errors.New("o SHA-256 do agente baixado não confere; nada foi trocado")
		}
		if err := os.Chmod(tmp.Name(), 0o755); err != nil {
			return err
		}
		hadOld := false
		if _, err := os.Stat(target); err == nil {
			if err := keepPrev(target); err != nil {
				return fmt.Errorf("guardando o agente atual para rollback: %w", err)
			}
			hadOld = true
		}
		if err := os.Rename(tmp.Name(), target); err != nil {
			return err
		}
		if arm != nil && hadOld {
			if err := arm(); err != nil {
				_ = os.Rename(target+".prev", target) // no safety net: do not leave the new one in place
				return err
			}
		}
		if restart != nil {
			time.AfterFunc(restartDelay, restart)
		}
		return nil
	}
}
