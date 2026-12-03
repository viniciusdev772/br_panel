package node

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/viniciusdev772/br_panel/internal/detect"
)

// Exec implements Node. With a User it drops privileges the way the deploy always has: runuser
// with -m, which keeps the given environment (HOME included: a --no-create-home system user has no
// home of its own, and npm, pip or cargo fail creating their caches there).
func (Local) Exec(ctx context.Context, c Cmd, out io.Writer) error {
	name, args := c.Name, c.Args
	if c.User != "" {
		args = append([]string{"-u", c.User, "-m", "--", name}, args...)
		name = "runuser"
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = c.Dir
	if len(c.Stdin) > 0 {
		cmd.Stdin = bytes.NewReader(c.Stdin)
	}
	cmd.Env = c.Env
	if cmd.Env == nil {
		cmd.Env = []string{} // never the agent's own environment
	}
	cmd.Stdout, cmd.Stderr = out, out // the same writer: exec copies both through one pipe
	ownGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", c.Name, err)
	}
	return nil
}

// MkdirAll implements Node.
func (Local) MkdirAll(path, owner string) error {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	if owner == "" {
		return nil
	}
	u, err := user.Lookup(owner)
	if err != nil {
		return fmt.Errorf("usuário %q: %w", owner, err)
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	return os.Lchown(path, uid, gid)
}

// RemoveAll implements Node.
func (Local) RemoveAll(path string) error { return os.RemoveAll(path) }

// EnsureUser implements Node (the same account settings.EnsureAppUser creates on the panel's
// server; node does not import settings).
func (Local) EnsureUser(name string) error {
	if _, err := user.Lookup(name); err == nil {
		return nil
	}
	out, err := exec.Command("useradd", "--system", "--no-create-home", "--shell", "/usr/sbin/nologin", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("falha ao criar o usuário %q: %s", name, strings.TrimSpace(string(out)))
	}
	return nil
}

// Project implements Node.
func (Local) Project(src, root string) (ProjectInfo, error) {
	if err := realDir(src, filepath.Join(src, filepath.FromSlash(root))); err != nil {
		return ProjectInfo{}, err
	}
	var p ProjectInfo
	if p.Det = detect.DetectApp(src, root); p.Det != nil {
		p.Missing = detect.MissingRequirements(p.Det, exec.LookPath)
	}
	return p, nil
}

// realDir checks that target, inside base, is a folder reached without any symbolic link.
func realDir(base, target string) error {
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("pasta fora do código baixado: %q", target)
	}
	p := base
	parts := []string{"."}
	if rel != "." {
		parts = strings.Split(rel, string(filepath.Separator))
	}
	for _, seg := range parts {
		p = filepath.Join(p, seg)
		fi, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("a pasta %q não existe no repositório; confira o nome", rel)
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%q é um atalho no repositório; o caminho não pode passar por ele", seg)
		}
		if !fi.IsDir() {
			return fmt.Errorf("%q não é uma pasta", seg)
		}
	}
	return nil
}
