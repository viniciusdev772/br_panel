package agent

import (
	"archive/tar"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/node"
)

const (
	// maxManifestBytes bounds metadata JSON files (manifest.json, index.json, repositories) read
	// into memory while inspecting an incoming image tar stream.
	maxManifestBytes = 1 << 20
	// streamBufSize is the reusable copy buffer for streaming image layers without buffering them.
	streamBufSize = 32 << 10
)

var errImageTooLarge = errors.New("a imagem excede o limite máximo permitido")

func (p Policy) imageLimit() int64 {
	if p.MaxImageBytes > 0 {
		return p.MaxImageBytes
	}
	return node.MaxImageBytes
}

// registerDockerTransfer serves the typed streaming image routes (docs/adr/0011). Neither
// /images/*/get nor /images/load is exposed on the generic Docker proxy: every export and import
// must pass through these routes, which enforce the brpanel/<app>:rN namespace and size limit.
func registerDockerTransfer(mux *http.ServeMux, p Policy) {
	mux.HandleFunc("POST "+node.PathDockerImageExport, func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		var in node.DockerImageExportReq
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			http.Error(w, "pedido inválido", http.StatusForbidden)
			return
		}
		if _, err := panelReleaseRefOK(in.Ref); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		rc, err := p.dockerClient().ExportImage(r.Context(), in.Ref)
		if err != nil {
			status := http.StatusInternalServerError
			switch {
			case docker.IsNotFound(err):
				status = http.StatusNotFound
			case errors.Is(err, docker.ErrNoDocker):
				status = http.StatusBadGateway
			}
			http.Error(w, err.Error(), status)
			return
		}
		defer rc.Close()

		w.Header().Set("Trailer", node.ExecErrTrailer)
		w.Header().Set("Content-Type", "application/x-tar")
		w.WriteHeader(http.StatusOK)

		lim := &byteLimitReader{r: rc, limit: p.imageLimit()}
		buf := make([]byte, streamBufSize)
		res := node.ExecOK
		if _, err := io.CopyBuffer(w, lim, buf); err != nil {
			res = cmp.Or(strings.Join(strings.Fields(err.Error()), " "), "falhou")
		}
		w.Header().Set(node.ExecErrTrailer, res)
	})

	mux.HandleFunc("POST "+node.PathDockerImageImport, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		for k := range q {
			if k != "ref" {
				http.Error(w, fmt.Sprintf("parâmetro %q não é aceito", k), http.StatusForbidden)
				return
			}
		}
		ref := q.Get("ref")
		app, err := panelReleaseRefOK(ref)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if err := p.streamImportImage(r.Context(), r.Body, app, ref); err != nil {
			var policyErr *importPolicyError
			switch {
			case errors.Is(err, errImageTooLarge):
				http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			case errors.As(err, &policyErr):
				http.Error(w, policyErr.Error(), http.StatusForbidden)
			default:
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(node.Reply{Err: err.Error()})
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(node.Reply{})
	})
}

type importPolicyError struct{ msg string }

func (e *importPolicyError) Error() string { return e.msg }

// byteLimitReader wraps r and fails with errImageTooLarge as soon as more than limit bytes are read.
type byteLimitReader struct {
	r     io.Reader
	limit int64
	read  int64
}

func (l *byteLimitReader) Read(p []byte) (int, error) {
	if l.read > l.limit {
		return 0, errImageTooLarge
	}
	rem := l.limit - l.read + 1 // +1 so reading one byte beyond limit triggers the error immediately
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	n, err := l.r.Read(p)
	l.read += int64(n)
	if l.read > l.limit {
		return 0, errImageTooLarge
	}
	return n, err
}

// streamImportImage streams a docker-save tar archive from in to the local daemon's /images/load
// while inspecting every metadata entry (manifest.json, index.json, repositories) on the fly.
// Because tar.Writer.Close (which writes the archive EOF blocks) is called ONLY after the whole
// stream is read and every RepoTag is verified to sit inside brpanel/<app>:rN, any forbidden tag,
// oversized payload or truncated archive aborts the pipe before the daemon can commit the load.
func (p Policy) streamImportImage(ctx context.Context, in io.Reader, wantApp, wantRef string) error {
	loadCtx, cancelLoad := context.WithCancel(ctx)
	defer cancelLoad()

	pr, pw := io.Pipe()
	loadDone := make(chan error, 1)
	go func() {
		err := p.dockerClient().ImportImage(loadCtx, pr)
		_ = pr.CloseWithError(err)
		loadDone <- err
	}()

	valErr := filterImageTar(in, pw, p.imageLimit(), wantApp, wantRef)
	if valErr != nil {
		cancelLoad()
		_ = pw.CloseWithError(valErr)
		<-loadDone
		return valErr
	}
	_ = pw.Close()
	return <-loadDone
}

// filterImageTar copies a tar stream from src to dst without buffering layers, validating that
// every tag declared in manifest.json (and optional index.json / repositories) stays inside
// brpanel/<wantApp>:rN and includes wantRef. dst receives the tar EOF blocks only on success.
func filterImageTar(src io.Reader, dst io.Writer, maxBytes int64, wantApp, wantRef string) error {
	lim := &byteLimitReader{r: src, limit: maxBytes}
	tr := tar.NewReader(lim)
	tw := tar.NewWriter(dst)
	buf := make([]byte, streamBufSize)

	sawManifest := false
	sawWantRef := false

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if errors.Is(err, errImageTooLarge) {
				return errImageTooLarge
			}
			return &importPolicyError{fmt.Sprintf("arquivo tar da imagem inválido ou truncado: %v", err)}
		}

		cleanName := strings.TrimPrefix(hdr.Name, "./")
		isReg := hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeRegA

		outHdr := *hdr
		outHdr.Format = tar.FormatUnknown

		switch {
		case isReg && cleanName == "manifest.json":
			data, err := readMetaEntry(tr, hdr.Size, "manifest.json")
			if err != nil {
				return err
			}
			foundRef, err := validateManifestJSON(data, wantApp, wantRef)
			if err != nil {
				return err
			}
			sawManifest = true
			if foundRef {
				sawWantRef = true
			}
			if err := tw.WriteHeader(&outHdr); err != nil {
				return err
			}
			if _, err := tw.Write(data); err != nil {
				return err
			}

		case isReg && cleanName == "index.json":
			data, err := readMetaEntry(tr, hdr.Size, "index.json")
			if err != nil {
				return err
			}
			if err := validateOCIIndexJSON(data, wantApp); err != nil {
				return err
			}
			if err := tw.WriteHeader(&outHdr); err != nil {
				return err
			}
			if _, err := tw.Write(data); err != nil {
				return err
			}

		case isReg && cleanName == "repositories":
			data, err := readMetaEntry(tr, hdr.Size, "repositories")
			if err != nil {
				return err
			}
			if err := validateRepositoriesJSON(data, wantApp); err != nil {
				return err
			}
			if err := tw.WriteHeader(&outHdr); err != nil {
				return err
			}
			if _, err := tw.Write(data); err != nil {
				return err
			}

		default:
			if err := tw.WriteHeader(&outHdr); err != nil {
				return err
			}
			if hdr.Size > 0 {
				if _, err := io.CopyBuffer(tw, tr, buf); err != nil {
					if errors.Is(err, errImageTooLarge) {
						return errImageTooLarge
					}
					return &importPolicyError{fmt.Sprintf("stream da imagem interrompido: %v", err)}
				}
			}
		}
	}

	if !sawManifest {
		return &importPolicyError{"imagem sem manifest.json"}
	}
	if !sawWantRef {
		return &importPolicyError{fmt.Sprintf("o manifest.json não contém a etiqueta esperada %q", wantRef)}
	}
	return tw.Close()
}

func readMetaEntry(r io.Reader, size int64, name string) ([]byte, error) {
	if size < 0 || size > maxManifestBytes {
		return nil, &importPolicyError{fmt.Sprintf("%s grande demais na imagem", name)}
	}
	data, err := io.ReadAll(io.LimitReader(r, maxManifestBytes+1))
	if err != nil {
		if errors.Is(err, errImageTooLarge) {
			return nil, errImageTooLarge
		}
		return nil, &importPolicyError{fmt.Sprintf("lendo %s da imagem: %v", name, err)}
	}
	if int64(len(data)) > maxManifestBytes {
		return nil, &importPolicyError{fmt.Sprintf("%s grande demais na imagem", name)}
	}
	return data, nil
}

func tagBelongsToApp(tag, wantApp string) error {
	// Strip default Docker Hub prefix when a daemon emits docker.io/brpanel/<app>:rN.
	norm := strings.TrimPrefix(tag, "docker.io/")
	app, err := panelReleaseRefOK(norm)
	if err != nil {
		return &importPolicyError{fmt.Sprintf("etiqueta não permitida na imagem: %q", tag)}
	}
	if app != wantApp {
		return &importPolicyError{fmt.Sprintf("etiqueta %q pertence a outra aplicação (esperado brpanel/%s:rN)", tag, wantApp)}
	}
	return nil
}

func validateManifestJSON(data []byte, wantApp, wantRef string) (sawWant bool, err error) {
	var items []struct {
		RepoTags []string `json:"RepoTags"`
	}
	if err := json.Unmarshal(data, &items); err != nil || len(items) == 0 {
		return false, &importPolicyError{"manifest.json da imagem inválido"}
	}
	totalTags := 0
	for _, it := range items {
		for _, tag := range it.RepoTags {
			if err := tagBelongsToApp(tag, wantApp); err != nil {
				return false, err
			}
			totalTags++
			if strings.TrimPrefix(tag, "docker.io/") == wantRef {
				sawWant = true
			}
		}
	}
	if totalTags == 0 {
		return false, &importPolicyError{"manifest.json sem etiquetas permitidas"}
	}
	return sawWant, nil
}

func validateOCIIndexJSON(data []byte, wantApp string) error {
	var idx struct {
		Manifests []struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(data, &idx); err != nil {
		return &importPolicyError{"index.json da imagem inválido"}
	}
	for _, m := range idx.Manifests {
		for _, key := range []string{"org.opencontainers.image.ref.name", "io.containerd.image.name"} {
			if tag := m.Annotations[key]; tag != "" {
				if err := tagBelongsToApp(tag, wantApp); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateRepositoriesJSON(data []byte, wantApp string) error {
	var repos map[string]map[string]string
	if err := json.Unmarshal(data, &repos); err != nil {
		return &importPolicyError{"arquivo repositories da imagem inválido"}
	}
	for repo, tags := range repos {
		for tag := range tags {
			if err := tagBelongsToApp(repo+":"+tag, wantApp); err != nil {
				return err
			}
		}
	}
	return nil
}
