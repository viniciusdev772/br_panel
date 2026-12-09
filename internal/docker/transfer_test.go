package docker_test

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker"
	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
)

func TestExportImportAndImageMeta(t *testing.T) {
	srcSrv := dockertest.New(t)
	srcSrv.Arch = "arm64"
	wantID := srcSrv.AddImage("brpanel/loja:r4", dockertest.ImageSpec{
		Arch:         "arm64",
		ExposedPorts: []string{"3000/tcp"},
		User:         "1000",
	})
	src := srcSrv.Client()

	dstSrv := dockertest.New(t)
	dstSrv.Arch = "arm64"
	dst := dstSrv.Client()

	ctx := context.Background()

	// ImageMeta returns ID and architecture, and 404 when absent.
	id, arch, err := src.ImageMeta(ctx, "brpanel/loja:r4")
	if err != nil || id != wantID || arch != "arm64" {
		t.Fatalf("ImageMeta(src) = (%q, %q, %v), quero (%q, arm64, nil)", id, arch, err, wantID)
	}
	if _, _, err := dst.ImageMeta(ctx, "brpanel/loja:r4"); !docker.IsNotFound(err) {
		t.Fatalf("ImageMeta(dst ausente) = %v, quero IsNotFound", err)
	}

	// Export from src and stream directly into dst's ImportImage.
	rc, err := src.ExportImage(ctx, "brpanel/loja:r4")
	if err != nil {
		t.Fatalf("ExportImage: %v", err)
	}
	defer rc.Close()

	if err := dst.ImportImage(ctx, rc); err != nil {
		t.Fatalf("ImportImage: %v", err)
	}

	gotID, gotArch, err := dst.ImageMeta(ctx, "brpanel/loja:r4")
	if err != nil || gotID != wantID || gotArch != "arm64" {
		t.Fatalf("ImageMeta(dst após import) = (%q, %q, %v), quero (%q, arm64, nil)", gotID, gotArch, err, wantID)
	}
	info, err := dst.InspectImage(ctx, "brpanel/loja:r4")
	if err != nil || info.Config.FirstTCPPort() != 3000 || info.Config.User != "1000" {
		t.Fatalf("InspectImage(dst): %+v %v", info, err)
	}
}

func TestExportImportErrors(t *testing.T) {
	srv := dockertest.New(t)
	dk := srv.Client()
	ctx := context.Background()

	if _, err := dk.ExportImage(ctx, "brpanel/nao-existe:r1"); !docker.IsNotFound(err) {
		t.Fatalf("ExportImage ausente = %v, quero IsNotFound", err)
	}
	if _, err := dk.ExportImage(ctx, "../ruim"); err == nil {
		t.Fatal("ExportImage com caminho inválido deveria falhar")
	}

	// Corrupt / truncated tar triggers an in-band daemon error on /images/load.
	if err := dk.ImportImage(ctx, bytes.NewReader([]byte("not-a-valid-tar"))); err == nil || !strings.Contains(err.Error(), "importar imagem") {
		t.Fatalf("ImportImage com tar inválido = %v, esperava erro do daemon", err)
	}

	// HTTP error status from daemon becomes an APIError.
	srv.FailNext("POST /images/load", http.StatusInternalServerError, "disk full")
	if err := dk.ImportImage(ctx, bytes.NewReader([]byte("x"))); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("ImportImage HTTP 500 = %v, esperava disk full", err)
	}
}
