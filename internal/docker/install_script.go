package docker

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/viniciusdev772/br_panel/internal/execx"
)

// OfficialScriptURL is Docker's own install script (https://get.docker.com, source at
// https://github.com/docker/docker-install, documented at
// https://docs.docker.com/engine/install/ubuntu/#install-using-the-convenience-script). It sets up
// the same download.docker.com repository with Docker's key and installs docker-ce with the buildx
// and compose plugins on Ubuntu, Debian, Raspbian, CentOS, RHEL and Fedora.
const OfficialScriptURL = "https://get.docker.com"

// officialScript installs Docker with the official script. It reports false (after saying why in
// the log) when the script could not be fetched, does not look like Docker's or failed: the caller
// then installs from the same official repository step by step, checking the key's fingerprint.
// The script is saved to a file and run with sh, never piped, so what ran can be read afterwards.
func (in *Installer) officialScript(ctx context.Context) bool {
	log := in.log()
	dir, err := os.MkdirTemp("", "brpanel-get-docker-")
	if err != nil {
		fmt.Fprintf(log, "script oficial do Docker: %v; seguindo pelo repositório oficial\n", err)
		return false
	}
	defer os.RemoveAll(dir)
	script := filepath.Join(dir, "get-docker.sh")
	fmt.Fprintln(log, "Instalando com o script oficial do Docker ("+OfficialScriptURL+")")
	if err := execx.Run(ctx, log, "curl", "-fsSL", "--proto", "=https", "--tlsv1.2", "-o", script, OfficialScriptURL); err != nil {
		fmt.Fprintf(log, "não consegui baixar o script oficial (%v); seguindo pelo repositório oficial\n", err)
		return false
	}
	b, err := os.ReadFile(script)
	if err != nil || !bytes.HasPrefix(b, []byte("#!/bin/sh")) || !bytes.Contains(b, []byte("github.com/docker/docker-install")) {
		fmt.Fprintln(log, "o arquivo baixado não é o script do Docker; seguindo pelo repositório oficial")
		return false
	}
	if err := execx.Run(ctx, log, "sh", script); err != nil {
		fmt.Fprintf(log, "o script oficial falhou (%v); seguindo pelo repositório oficial\n", err)
		return false
	}
	return true
}
