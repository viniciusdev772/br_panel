package agent

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/node"
	"github.com/viniciusdev772/br_panel/internal/validate"
)

// Storage routes (node/volumes.go). They run as root over folders the app controls, so the policy
// is exact: a volume is <data>/volumes/<app>/<name>, a mounted file <data>/files/<app>/<id>, and a
// mount point is inside the app's checkout or an absolute place outside the protected folders.

// fileIDRe accepts the id of a "file" mount and the two certificate files the panel keeps for apps
// that terminate TLS themselves (deploy.Paths.TLSFile).
var fileIDRe = regexp.MustCompile(`^([0-9]{1,18}|tls-fullchain\.pem|tls-privkey\.pem)$`)

// dataRel returns path relative to the data folder it is in (never the systemd folder).
func (p Policy) dataRel(path string) (string, bool) {
	if !p.pathOK(path) {
		return "", false
	}
	for _, r := range p.Roots {
		root := filepath.Clean(r)
		if r == "" || root == "/" || unitRoot(root) {
			continue
		}
		if rel, ok := strings.CutPrefix(path, root+string(filepath.Separator)); ok {
			return rel, true
		}
	}
	return "", false
}

// dataDir is the folder the panel keeps its data in on this server ("" when none was sent).
func (p Policy) dataDir() string {
	for _, r := range p.Roots {
		if root := filepath.Clean(r); r != "" && root != "/" && !unitRoot(root) {
			return root
		}
	}
	return ""
}

// volumeDirOK accepts exactly <data>/volumes/<app>/<name> (also with the staging suffix when
// staging is true).
func (p Policy) volumeDirOK(path string) error {
	rel, ok := p.dataRel(path)
	parts := strings.Split(rel, "/")
	if !ok || len(parts) != 3 || parts[0] != "volumes" || validate.Name(parts[1]) != nil || validate.MountName(parts[2]) != nil {
		return fmt.Errorf("não é a pasta de um volume do BR Panel: %q", path)
	}
	return nil
}

// fileMountOK accepts exactly <data>/files/<app>/<id>.
func (p Policy) fileMountOK(path string) error {
	rel, ok := p.dataRel(path)
	parts := strings.Split(rel, "/")
	if !ok || len(parts) != 3 || parts[0] != "files" || validate.Name(parts[1]) != nil || !fileIDRe.MatchString(parts[2]) {
		return fmt.Errorf("não é o arquivo de uma montagem do BR Panel: %q", path)
	}
	return nil
}

// mountPointOK accepts the destination of a mount: inside <data>/apps/<app>/src (the checkout; the
// link check runs where the folder is) or an absolute path outside the data folder that
// validate.MountTarget lets through. It returns the checkout folder when the path is inside one.
func (p Policy) mountPointOK(path string) (src string, err error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return "", fmt.Errorf("caminho inválido: %q", path)
	}
	if rel, ok := p.dataRel(path); ok {
		parts := strings.Split(rel, "/")
		if len(parts) < 4 || parts[0] != "apps" || validate.Name(parts[1]) != nil || parts[2] != "src" {
			return "", fmt.Errorf("a montagem só pode ficar no código da aplicação: %q", path)
		}
		return filepath.Join(p.dataDir(), "apps", parts[1], "src"), nil
	}
	if p.pathOK(path) {
		return "", fmt.Errorf("a montagem não pode ficar nas pastas do BR Panel: %q", path)
	}
	if err := validate.MountTarget(path, p.dataDir()); err != nil {
		return "", err
	}
	return "", nil
}

// ownerOK checks the owner a request names: an unprivileged account, or ids that are not "root".
func ownerOK(o node.Owner) error {
	if o.User != "" {
		if o.IDs {
			return errors.New("informe o usuário ou os ids, não os dois")
		}
		return userOK(o.User)
	}
	if o.IDs && (o.UID < 0 || o.GID < 0 || o.UID > 1<<31-1 || o.GID > 1<<31-1) {
		return errors.New("uid/gid inválido")
	}
	return nil
}

// bindOK is the policy for the source of a bind mount.
func (p Policy) bindOK(in node.BindCheckReq) error {
	dd := p.dataDir()
	if in.Docker {
		return validate.DockerBindSource(in.Source, dd)
	}
	return validate.Mount("bind", "m", in.Source, "m", "", dd)
}

func registerVolumes(mux *http.ServeMux, n node.Node, p Policy) {
	storage := func() (node.Storage, error) {
		if s, ok := n.(node.Storage); ok {
			return s, nil
		}
		return nil, errors.New("este servidor não guarda pastas")
	}
	deny := func(w http.ResponseWriter, err error) { http.Error(w, err.Error(), http.StatusForbidden) }
	reply := func(w http.ResponseWriter, err error) {
		rep := node.Reply{}
		if err != nil {
			rep.Err = err.Error()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}
	// json routes: decode, judge, call.
	jsonRoute := func(path string, in func() any, do func(s node.Storage, v any) error) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			v := in()
			if err := json.NewDecoder(r.Body).Decode(v); err != nil {
				deny(w, errors.New("pedido inválido"))
				return
			}
			s, err := storage()
			if err != nil {
				deny(w, err)
				return
			}
			var derr *denied
			err = do(s, v)
			if errors.As(err, &derr) {
				deny(w, derr.err)
				return
			}
			reply(w, err)
		})
	}

	jsonRoute(node.PathVolumePrepare, func() any { return new(node.VolumePrep) }, func(s node.Storage, v any) error {
		in := v.(*node.VolumePrep)
		if err := cmp.Or(p.volumeDirOK(in.Path), ownerOK(in.Owner)); err != nil {
			return &denied{err}
		}
		return s.PrepareVolume(in.Path, in.Owner)
	})
	jsonRoute(node.PathMountFile, func() any { return new(node.MountFileReq) }, func(s node.Storage, v any) error {
		in := v.(*node.MountFileReq)
		if err := cmp.Or(p.fileMountOK(in.Path), ownerOK(in.Owner)); err != nil {
			return &denied{err}
		}
		if len(in.Content) > validate.MaxFileBytes || strings.ContainsRune(in.Content, 0) {
			return &denied{errors.New("conteúdo do arquivo inválido")}
		}
		return s.PrepareFile(in.Path, in.Content, in.Owner)
	})
	jsonRoute(node.PathMountPoint, func() any { return new(node.MountPointReq) }, func(s node.Storage, v any) error {
		in := v.(*node.MountPointReq)
		src, err := p.mountPointOK(in.Path)
		if err != nil {
			return &denied{err}
		}
		if src != "" {
			// The repository is hostile: a committed link on the way would make root create the
			// mount point somewhere else.
			if err := node.NoSymlinks(src, in.Path); err != nil {
				return err
			}
		}
		return s.PrepareMountPoint(in.Path, in.File)
	})
	jsonRoute(node.PathBindCheck, func() any { return new(node.BindCheckReq) }, func(s node.Storage, v any) error {
		in := v.(*node.BindCheckReq)
		if err := p.bindOK(*in); err != nil {
			return &denied{err}
		}
		return s.CheckBind(in.Source, in.Docker)
	})
	jsonRoute(node.PathVolumeSwap, func() any { return new(node.File) }, func(s node.Storage, v any) error {
		in := v.(*node.File)
		if err := p.volumeDirOK(in.Path); err != nil {
			return &denied{err}
		}
		return s.VolumeSwap(in.Path)
	})

	mux.HandleFunc("POST "+node.PathVolumeArchive, func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		var in node.VolumeArchiveReq
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			deny(w, errors.New("pedido inválido"))
			return
		}
		if err := p.volumeDirOK(in.Dir); err != nil {
			deny(w, err)
			return
		}
		s, err := storage()
		if err != nil {
			deny(w, err)
			return
		}
		w.Header().Set("Trailer", node.VolumeSumTrailer+", "+node.VolumeErrTrailer)
		w.Header().Set("Content-Type", "application/gzip")
		w.WriteHeader(http.StatusOK)
		sum, err := s.VolumeArchive(r.Context(), in, w)
		if err != nil {
			w.Header().Set(node.VolumeErrTrailer, cmp.Or(strings.Join(strings.Fields(err.Error()), " "), "falhou"))
			return
		}
		w.Header().Set(node.VolumeSumTrailer, sum)
	})
	mux.HandleFunc("POST "+node.PathVolumeExtract, func(w http.ResponseWriter, r *http.Request) {
		req, err := node.ParseVolumeExtract(r.URL.Query())
		if err == nil {
			err = cmp.Or(p.volumeDirOK(req.Dir), ownerOK(req.Owner))
		}
		if err != nil {
			deny(w, err)
			return
		}
		s, err := storage()
		if err != nil {
			deny(w, err)
			return
		}
		rep := node.ExtractReply{}
		if sum, err := s.VolumeExtract(r.Context(), req, r.Body); err != nil {
			rep.Err = err.Error()
			// Drain what is still coming so the sender sees the answer, not a broken pipe.
			_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
		} else {
			rep.SHA256 = sum
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	})
}

// denied marks an error as a policy refusal (HTTP 403) rather than a failure of the operation.
type denied struct{ err error }

func (d *denied) Error() string { return d.err.Error() }

// bindMountOK judges one bind mount of a container: the folder or file the panel keeps for the app
// (volumes, mounted files) or a host folder that passes the rules of validate.DockerBindSource, never
// creating anything on the host (BindOptions.CreateMountpoint stays false) and never over the
// container's system folders.
func (p Policy) bindMountOK(mo map[string]any) error {
	src, _ := mo["Source"].(string)
	target, _ := mo["Target"].(string)
	if err := validate.ContainerMount(target); err != nil {
		return err
	}
	if bo, ok := mo["BindOptions"].(map[string]any); ok {
		for k, v := range bo {
			if k != "CreateMountpoint" || v != false {
				return fmt.Errorf("BindOptions.%s não é permitido", k)
			}
		}
	}
	if p.volumeDirOK(src) == nil || p.fileMountOK(src) == nil {
		return nil
	}
	if p.pathOK(src) { // anything else inside the panel's folders (env files, databases, other apps)
		return fmt.Errorf("a pasta %q é do BR Panel e não pode ser montada", src)
	}
	return validate.DockerBindSource(src, p.dataDir())
}
