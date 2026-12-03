package server

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestAPITemplateCatalog(t *testing.T) {
	s, h := newTestServer(t)
	c := setup(t, s, h, nil)
	if w := doJSON(h, "GET", "/api/v1/templates", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("sem sessão: %d", w.Code)
	}
	w := doJSON(h, "GET", "/api/v1/templates", nil, "", c)
	if w.Code != http.StatusOK {
		t.Fatalf("catálogo: %d %s", w.Code, w.Body.String())
	}
	var out tplCatalog
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Templates) == 0 || len(out.Categories) == 0 {
		t.Fatalf("catálogo vazio: %+v", out)
	}
	var minio, grafana *tplView
	for i := range out.Templates {
		switch out.Templates[i].ID {
		case "minio":
			minio = &out.Templates[i]
		case "grafana":
			grafana = &out.Templates[i]
		}
	}
	if minio == nil || len(minio.Endpoints) == 0 || minio.Endpoints[0].Field == "" {
		t.Errorf("MinIO deveria trazer os endereços extras: %+v", minio)
	}
	if grafana == nil || len(grafana.Fields) == 0 || grafana.Fields[0].Name != "field_"+grafana.Fields[0].Key {
		t.Errorf("Grafana deveria trazer as perguntas: %+v", grafana)
	}
}
