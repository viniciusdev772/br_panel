package agent

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/viniciusdev772/br_panel/internal/docker/dockertest"
	"github.com/viniciusdev772/br_panel/internal/node"
)

// makeImageTar builds a synthetic docker-save tar archive; manifestLast puts manifest.json after
// the layer (matching real `docker save` ordering).
func makeImageTar(t *testing.T, id string, tags []string, layerSize int, manifestLast bool, extras map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	writeEntry := func(name string, data []byte) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	cfgName := strings.TrimPrefix(id, "sha256:") + ".json"
	cfgBytes, _ := json.Marshal(map[string]any{"id": id, "architecture": "amd64"})
	manBytes, _ := json.Marshal([]map[string]any{{"Config": cfgName, "RepoTags": tags, "Layers": []string{"layer.tar"}}})
	layer := bytes.Repeat([]byte("A"), layerSize)

	if !manifestLast {
		writeEntry("manifest.json", manBytes)
	}
	writeEntry(cfgName, cfgBytes)
	writeEntry("layer.tar", layer)
	for k, v := range extras {
		writeEntry(k, v)
	}
	if manifestLast {
		writeEntry("manifest.json", manBytes)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDockerImageTransferHappyPath(t *testing.T) {
	srcDk := dockertest.New(t)
	wantID := srcDk.AddImage("brpanel/loja:r3", dockertest.ImageSpec{Arch: "amd64", ExposedPorts: []string{"8080/tcp"}})
	dstDk := dockertest.New(t)

	srcH := Handler(&recorder{}, Policy{Roots: []string{t.TempDir()}, DockerSocket: srcDk.Sock})
	dstH := Handler(&recorder{}, Policy{Roots: []string{t.TempDir()}, DockerSocket: dstDk.Sock})

	// Export from source agent.
	expRec := httptest.NewRecorder()
	expReq := httptest.NewRequest(http.MethodPost, node.PathDockerImageExport, strings.NewReader(`{"ref":"brpanel/loja:r3"}`))
	srcH.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusOK {
		t.Fatalf("export status %d: %s", expRec.Code, expRec.Body.String())
	}
	if tr := expRec.Result().Trailer.Get(node.ExecErrTrailer); tr != node.ExecOK {
		t.Fatalf("export trailer = %q, quero %q", tr, node.ExecOK)
	}

	// Stream exported tar into destination agent.
	impRec := httptest.NewRecorder()
	impReq := httptest.NewRequest(http.MethodPost, node.PathDockerImageImport+"?ref=brpanel/loja:r3", bytes.NewReader(expRec.Body.Bytes()))
	dstH.ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusOK {
		t.Fatalf("import status %d: %s", impRec.Code, impRec.Body.String())
	}
	var rep node.Reply
	if err := json.Unmarshal(impRec.Body.Bytes(), &rep); err != nil || rep.Err != "" {
		t.Fatalf("import reply = %+v err=%v", rep, err)
	}

	gotID, gotArch, err := dstDk.Client().ImageMeta(context.Background(), "brpanel/loja:r3")
	if err != nil || gotID != wantID || gotArch != "amd64" {
		t.Fatalf("destino ImageMeta = (%q, %q, %v), quero (%q, amd64, nil)", gotID, gotArch, err, wantID)
	}
}

func TestDockerImageImportAcceptsManifestLast(t *testing.T) {
	dstDk := dockertest.New(t)
	dstH := Handler(&recorder{}, Policy{Roots: []string{t.TempDir()}, DockerSocket: dstDk.Sock})
	const wantID = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	tarBytes := makeImageTar(t, wantID, []string{"brpanel/api:r7"}, 8192, true, nil)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, node.PathDockerImageImport+"?ref=brpanel/api:r7", bytes.NewReader(tarBytes))
	dstH.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("import manifest-last status %d: %s", rec.Code, rec.Body.String())
	}
	gotID, _, err := dstDk.Client().ImageMeta(context.Background(), "brpanel/api:r7")
	if err != nil || gotID != wantID {
		t.Fatalf("ImageMeta = (%q, %v), quero %q", gotID, err, wantID)
	}
}

func TestDockerImageTransferRefusesMaliciousInputs(t *testing.T) {
	dk := dockertest.New(t)
	dk.AddImage("brpanel/loja:r1", dockertest.ImageSpec{})
	h := Handler(&recorder{}, Policy{Roots: []string{t.TempDir()}, DockerSocket: dk.Sock, MaxImageBytes: 4096})

	// 1. Generic Docker proxy must NOT expose /images/load or /images/*/get.
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, node.ProxyPrefix + "/images/load"},
		{http.MethodGet, node.ProxyPrefix + "/images/brpanel/loja:r1/get"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusForbidden {
			t.Errorf("proxy genérico %s %s retornou %d, quero 403", tc.method, tc.path, rec.Code)
		}
	}

	// 2. Invalid export references and unknown JSON fields must be refused.
	for _, body := range []string{
		`{"ref":""}`,
		`{"ref":"nginx:1.27"}`,
		`{"ref":"brpanel/loja:latest"}`,
		`{"ref":"brpanel/loja:r1 extra"}`,
		`{"ref":"brpanel/../outro:r1"}`,
		`{"ref":"brpanel/loja:r1","extra":"x"}`,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, node.PathDockerImageExport, strings.NewReader(body)))
		if rec.Code != http.StatusForbidden {
			t.Errorf("export %s retornou %d, quero 403", body, rec.Code)
		}
	}

	// 3. Invalid import query refs and extra query params must be refused.
	for _, q := range []string{
		"",
		"?ref=nginx:latest",
		"?ref=brpanel/loja:latest",
		"?ref=brpanel/a%20b:r1",
		"?ref=brpanel/../x:r1",
		"?ref=brpanel/loja:r1&extra=1",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, node.PathDockerImageImport+q, strings.NewReader("")))
		if rec.Code != http.StatusForbidden {
			t.Errorf("import %q retornou %d, quero 403", q, rec.Code)
		}
	}

	// 4. Tar containing a tag outside brpanel/ (both manifest-first and manifest-last) must be rejected and never loaded.
	for _, manifestLast := range []bool{false, true} {
		badTar := makeImageTar(t, "sha256:2222222222222222222222222222222222222222222222222222222222222222", []string{"nginx:latest"}, 128, manifestLast, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, node.PathDockerImageImport+"?ref=brpanel/loja:r2", bytes.NewReader(badTar)))
		if rec.Code != http.StatusForbidden {
			t.Errorf("import tag fora do namespace (manifestLast=%v): status %d, quero 403 (%s)", manifestLast, rec.Code, rec.Body.String())
		}
		if ok, _ := dk.Client().ImageExists(context.Background(), "nginx:latest"); ok {
			t.Fatalf("tag proibida nginx:latest chegou ao daemon (manifestLast=%v)", manifestLast)
		}
	}

	// 5. Tar targeting a different app (brpanel/outra:r2) when importing brpanel/loja:r2 must be rejected.
	otherAppTar := makeImageTar(t, "sha256:3333333333333333333333333333333333333333333333333333333333333333", []string{"brpanel/outra:r2"}, 128, true, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, node.PathDockerImageImport+"?ref=brpanel/loja:r2", bytes.NewReader(otherAppTar)))
	if rec.Code != http.StatusForbidden {
		t.Errorf("import tag de outro app: status %d, quero 403", rec.Code)
	}

	// 6. Tar with malicious tag smuggled in OCI index.json must be rejected.
	badIndex := []byte(`{"manifests":[{"annotations":{"org.opencontainers.image.ref.name":"ubuntu:24.04"}}]}`)
	ociBadTar := makeImageTar(t, "sha256:4444444444444444444444444444444444444444444444444444444444444444", []string{"brpanel/loja:r2"}, 64, true, map[string][]byte{"index.json": badIndex})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, node.PathDockerImageImport+"?ref=brpanel/loja:r2", bytes.NewReader(ociBadTar)))
	if rec.Code != http.StatusForbidden {
		t.Errorf("import index.json malicioso: status %d, quero 403", rec.Code)
	}

	// 7. Oversized tar (> Policy.MaxImageBytes = 4096) must be rejected with 413.
	bigTar := makeImageTar(t, "sha256:5555555555555555555555555555555555555555555555555555555555555555", []string{"brpanel/loja:r5"}, 8192, true, nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, node.PathDockerImageImport+"?ref=brpanel/loja:r5", bytes.NewReader(bigTar)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("import corpo gigante: status %d, quero 413 (%s)", rec.Code, rec.Body.String())
	}

	// 8. Truncated tar must be rejected and not loaded.
	goodTar := makeImageTar(t, "sha256:6666666666666666666666666666666666666666666666666666666666666666", []string{"brpanel/loja:r6"}, 512, true, nil)
	truncTar := goodTar[:len(goodTar)/2]
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, node.PathDockerImageImport+"?ref=brpanel/loja:r6", bytes.NewReader(truncTar)))
	if rec.Code != http.StatusForbidden {
		t.Errorf("import tar truncado: status %d, quero 403 (%s)", rec.Code, rec.Body.String())
	}
	if ok, _ := dk.Client().ImageExists(context.Background(), "brpanel/loja:r6"); ok {
		t.Fatal("tar truncado não deveria carregar imagem no daemon")
	}
}
