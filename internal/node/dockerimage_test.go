package node

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRemoteDockerImagesWire(t *testing.T) {
	var gotExportRef string
	var gotImportRef string
	var gotImportBody []byte

	mux := http.NewServeMux()
	mux.HandleFunc("POST "+PathDockerImageExport, func(w http.ResponseWriter, r *http.Request) {
		var in DockerImageExportReq
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotExportRef = in.Ref
		w.Header().Set("Trailer", ExecErrTrailer)
		w.Header().Set("Content-Type", "application/x-tar")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "tar-stream-payload")
		if in.Ref == "brpanel/fail:r1" {
			w.Header().Set(ExecErrTrailer, "falha no meio")
			return
		}
		w.Header().Set(ExecErrTrailer, ExecOK)
	})
	mux.HandleFunc("POST "+PathDockerImageImport, func(w http.ResponseWriter, r *http.Request) {
		gotImportRef = r.URL.Query().Get("ref")
		gotImportBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Reply{})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	rem := NewRemote("srv2", func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	})

	var _ DockerImages = Local{}
	var _ DockerImages = rem

	ctx := context.Background()
	rc, err := rem.DockerImageExport(ctx, "brpanel/loja:r2")
	if err != nil {
		t.Fatalf("DockerImageExport: %v", err)
	}
	data, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || string(data) != "tar-stream-payload" || gotExportRef != "brpanel/loja:r2" {
		t.Fatalf("export: data=%q ref=%q err=%v", string(data), gotExportRef, err)
	}

	if err := rem.DockerImageImport(ctx, "brpanel/loja:r2", bytes.NewReader(data)); err != nil {
		t.Fatalf("DockerImageImport: %v", err)
	}
	if gotImportRef != "brpanel/loja:r2" || string(gotImportBody) != "tar-stream-payload" {
		t.Fatalf("import: ref=%q body=%q", gotImportRef, string(gotImportBody))
	}

	// An error reported in ExecErrTrailer must fail the reader on EOF.
	rcFail, err := rem.DockerImageExport(ctx, "brpanel/fail:r1")
	if err != nil {
		t.Fatalf("DockerImageExport(fail): %v", err)
	}
	_, err = io.ReadAll(rcFail)
	_ = rcFail.Close()
	if err == nil || !strings.Contains(err.Error(), "falha no meio") {
		t.Fatalf("esperava erro do trailer, veio: %v", err)
	}
}
