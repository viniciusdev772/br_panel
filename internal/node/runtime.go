package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"

	"github.com/viniciusdev772/br_panel/internal/nodeenv"
)

// PathRuntime installs one language runtime from a closed list (see RuntimeReq.Validate).
const PathRuntime = "/v1/runtime"

// The runtimes a server may be asked to install. Each one is a closed entry: Node.js comes from the
// pinned nvm release (internal/nodeenv, the same installer the panel's own server uses), Python and
// Go from the distribution's apt packages. Nothing is ever piped from the internet into a shell.
const (
	RuntimeNode   = "node"
	RuntimePython = "python"
	RuntimeGo     = "go"
)

// runtimePkgs are the packages of the runtimes that come from the distribution, by package manager.
var runtimePkgs = map[string]PkgNames{
	RuntimePython: {
		Apt: []string{"python3", "python3-venv", "python3-pip"}, Dnf: []string{"python3", "python3-pip"},
		Zypper: []string{"python3", "python3-pip"}, Apk: []string{"python3", "py3-pip"}, Pacman: []string{"python", "python-pip"},
	},
	RuntimeGo: {Apt: []string{"golang-go"}, Dnf: []string{"golang"}, Zypper: []string{"go"}, Apk: []string{"go"}, Pacman: []string{"go"}},
}

// RuntimeReq is the body of PathRuntime.
type RuntimeReq struct {
	Name string `json:"name"`
	// Version is the Node.js version (nodeenv.ValidVersion, "" = the default); empty for the others.
	Version string `json:"version,omitempty"`
	// DataDir is the panel's data folder on that server: nvm lives in <DataDir>/nvm. Only Node.js.
	DataDir string `json:"data_dir,omitempty"`
	// User is the apps' account, checked to run node after the install. Only Node.js.
	User string `json:"user,omitempty"`
}

var runtimeUserRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// Validate checks the request: a name from the list and fields that cannot reach a shell.
func (q RuntimeReq) Validate() error {
	switch q.Name {
	case RuntimeNode:
		if q.Version != "" && !nodeenv.ValidVersion(q.Version) {
			return fmt.Errorf("versão do Node.js inválida: %q", q.Version)
		}
		if !filepath.IsAbs(q.DataDir) || filepath.Clean(q.DataDir) != q.DataDir || q.DataDir == "/" {
			return errors.New("pasta de dados inválida")
		}
		if q.User != "" && (!runtimeUserRe.MatchString(q.User) || q.User == "root") {
			return fmt.Errorf("usuário inválido: %q", q.User)
		}
	case RuntimePython, RuntimeGo:
		if q.Version != "" || q.DataDir != "" || q.User != "" {
			return fmt.Errorf("%s não aceita versão nem pasta: vem do pacote da distribuição", q.Name)
		}
	default:
		return fmt.Errorf("runtime não permitido: %q", q.Name)
	}
	return nil
}

// Runtimer is a Node that can install runtimes (Local and Remote). Like Packager it is separate
// from Node so that fakes of Node keep compiling.
type Runtimer interface {
	InstallRuntime(ctx context.Context, log io.Writer, q RuntimeReq) error
}

// InstallRuntime implements Runtimer on this machine. It does nothing when the runtime is already
// there (Node.js: node and npm on the PATH).
func (Local) InstallRuntime(ctx context.Context, log io.Writer, q RuntimeReq) error {
	if err := q.Validate(); err != nil {
		return err
	}
	if q.Name == RuntimeNode {
		user := q.User
		in := nodeenv.New(filepath.Join(q.DataDir, "nvm"), func() string { return user }, func() string { return q.Version })
		return in.Ensure(ctx, log)
	}
	if q.Name == RuntimeGo {
		err := installGoOfficial(ctx, log)
		if err == nil {
			return nil
		}
		fmt.Fprintf(log, "o Go oficial não instalou (%v): usando o pacote da distribuição\n", err)
	}
	return LocalSysPkgs(log).Install(ctx, runtimePkgs[q.Name])
}

// InstallRuntime implements Runtimer. The output comes back when the install finishes.
func (r *Remote) InstallRuntime(ctx context.Context, log io.Writer, q RuntimeReq) error {
	fmt.Fprintf(log, "instalando %s no servidor %s\n", q.Name, r.name)
	var rep Reply
	if err := r.call(ctx, PathRuntime, q, &rep); err != nil {
		return err
	}
	_, _ = io.WriteString(log, rep.Out)
	return replyErr(rep)
}
