package dbengine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// tempFile writes data (0600) into a file only the engine's client reads, and returns its path and
// a function that erases it. The secrets of mongosh and mongodump (a connection string) travel this
// way instead of argv.
//
//   - on this server (or a container whose run folder is mounted from it): a random file in dir;
//   - on another server: the same, written by the agent as the database user (stdin of an Exec);
//   - in a container of another server, where there is no shared folder: a file in /tmp of the
//     container, written with an exec.
func (r runner) tempFile(ctx context.Context, dir, prefix, ext string, data []byte) (string, func(), error) {
	switch {
	case r.rn != nil:
		p := filepath.Join(dir, randomName(prefix, ext))
		if err := r.writeFile(p, data, 0o600); err != nil {
			return "", nil, err
		}
		return p, func() { _ = r.remove(p) }, nil
	case r.ct != nil && r.ct.remote:
		p := "/tmp/" + randomName(prefix, ext)
		if err := r.ct.put(ctx, p, data); err != nil {
			return "", nil, err
		}
		return p, func() {
			cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_, _ = r.ct.out(cctx, nil, nil, "rm", "-f", "--", p)
		}, nil
	}
	f, err := os.CreateTemp(dir, prefix+"-*"+ext)
	if err != nil {
		return "", nil, err
	}
	_ = f.Chmod(0o600)
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(f.Name())
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		return "", nil, err
	}
	return f.Name(), func() { _ = os.Remove(f.Name()) }, nil
}

func randomName(prefix, ext string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s-%s%s", prefix, hex.EncodeToString(b), ext)
}
