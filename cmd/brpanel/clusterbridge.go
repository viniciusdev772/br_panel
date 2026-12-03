package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The data folder of the main panel and the one of this old panel may have different paths. The
// main panel looks for env files, volumes, builds and backups under ITS data folder, and the
// units here point at THIS one. Moving the files would mean stopping the apps and rewriting the
// units, which adoption promises not to do; so the main panel's path becomes a link to this
// folder: the files stay where they are, every path on both sides resolves, nothing restarts.
// (The agent only checks paths lexically against the main panel's folders, so the link is fine
// for it.) The link is only made when it can be made safely; see bridgeCheck.

func inside(p, root string) bool { return p == root || strings.HasPrefix(p, root+"/") }

// bridgeCheck says whether principal (the main panel's data folder) can lead to old (this
// panel's) without losing anything. It changes nothing.
func bridgeCheck(principal, old string) error {
	principal, old = filepath.Clean(principal), filepath.Clean(old)
	if !filepath.IsAbs(principal) || !filepath.IsAbs(old) || principal == "/" {
		return fmt.Errorf("pastas de dados inválidas (%q aqui, %q no painel principal)", old, principal)
	}
	if principal == old {
		return nil
	}
	if inside(principal, old) || inside(old, principal) {
		return fmt.Errorf("a pasta de dados do painel principal (%s) e a daqui (%s) estão uma dentro da outra", principal, old)
	}
	fi, err := os.Lstat(principal)
	switch {
	case os.IsNotExist(err):
		return nil
	case err != nil:
		return err
	case fi.Mode()&os.ModeSymlink != 0:
		if dest, err := os.Readlink(principal); err == nil && filepath.Clean(dest) == old {
			return nil
		}
		return fmt.Errorf("%s já é um link para outro lugar", principal)
	case fi.IsDir():
		ents, err := os.ReadDir(principal)
		if err != nil {
			return err
		}
		if len(ents) == 0 {
			return nil
		}
	}
	return fmt.Errorf("a pasta de dados do painel principal (%s) já existe nesta VPS com conteúdo, e a deste painel é %s; rode com --data %s se for a mesma pasta, ou esvazie %s", principal, old, principal, principal)
}

// bridgeApply makes the main panel's data path lead to old (after a successful bridgeCheck).
func bridgeApply(principal, old string) error {
	principal, old = filepath.Clean(principal), filepath.Clean(old)
	if principal == old {
		return nil
	}
	if err := bridgeCheck(principal, old); err != nil {
		return err
	}
	if fi, err := os.Lstat(principal); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil // already in place
		}
		if err := os.Remove(principal); err != nil { // an empty folder (the check said so)
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(principal), 0o755); err != nil {
		return err
	}
	return os.Symlink(old, principal)
}
