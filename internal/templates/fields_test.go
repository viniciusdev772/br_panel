package templates

import (
	"strings"
	"testing"
)

func TestFieldLines(t *testing.T) {
	fields := []Field{
		{Key: "OPEN", Label: "Cadastro", Kind: FieldBool, Default: "true"},
		{Key: "USER", Label: "Usuário", Default: "admin", Min: 3},
		{Key: "PASS", Label: "Senha", Kind: FieldPassword, Min: 8},
		{Key: "DB", Label: "Banco", Kind: FieldDatabase, DBKinds: []string{"postgres"}, Format: "${{{{db}}.URL}}?sslmode=disable"},
	}
	got, err := fieldLines(fields, nil)
	if err != nil || len(got) != 3 || got[0] != "OPEN=true" || got[1] != "USER=admin" || !strings.HasPrefix(got[2], "PASS=") || len(got[2]) != len("PASS=")+48 {
		t.Fatalf("padrões: %q %v", got, err)
	}
	got, err = fieldLines(fields, map[string]string{"OPEN": "", "USER": " ana ", "PASS": "senha-de-exemplo", "DB": "loja"})
	if err != nil || strings.Join(got, "\n") != "OPEN=false\nUSER=ana\nPASS=senha-de-exemplo\nDB=${{loja.URL}}?sslmode=disable" {
		t.Fatalf("respostas: %q %v", got, err)
	}
	for name, answers := range map[string]map[string]string{
		"senha curta":       {"PASS": "curta"},
		"cifrão":            {"USER": "a$HOME"},
		"aspas":             {"USER": `ana"x`},
		"quebra de linha":   {"USER": "ana\nX=1"},
		"usuário curto":     {"USER": "an"},
		"banco inválido":    {"DB": "Loja;rm"},
		"banco com espaços": {"DB": "a b"},
		"longo demais":      {"USER": strings.Repeat("a", maxFieldLen+1)},
	} {
		if _, err := fieldLines(fields, answers); err == nil {
			t.Errorf("%s: aceitou %q", name, answers)
		}
	}
}

func TestValidateFields(t *testing.T) {
	ok := Template{Fields: []Field{{Key: "A", Label: "A"}}, Credentials: []Credential{{Label: "x", Key: "A"}}}
	if err := validateFields("t", ok); err != nil {
		t.Fatal(err)
	}
	for name, tp := range map[string]Template{
		"chave inválida":    {Fields: []Field{{Key: "1A", Label: "A"}}},
		"chave repetida":    {Fields: []Field{{Key: "A", Label: "A"}, {Key: "A", Label: "B"}}},
		"sem rótulo":        {Fields: []Field{{Key: "A"}}},
		"tipo desconhecido": {Fields: []Field{{Key: "A", Label: "A", Kind: "x"}}},
		"bool sem padrão":   {Fields: []Field{{Key: "A", Label: "A", Kind: FieldBool}}},
		"banco sem formato": {Fields: []Field{{Key: "A", Label: "A", Kind: FieldDatabase, DBKinds: []string{"postgres"}}}},
		"banco sem tipos":   {Fields: []Field{{Key: "A", Label: "A", Kind: FieldDatabase, Format: "{{db}}"}}},
		"padrão com cifrão": {Fields: []Field{{Key: "A", Label: "A", Default: "$X"}}},
		"login sem rótulo":  {Credentials: []Credential{{Key: "A"}}},
		"login com os dois": {Credentials: []Credential{{Label: "x", Key: "A", Value: "b"}}},
		"login sem nenhum":  {Credentials: []Credential{{Label: "x"}}},
	} {
		if validateFields("t", tp) == nil {
			t.Errorf("%s: aceito", name)
		}
	}
}

func TestFieldsReachEveryRuntime(t *testing.T) {
	g, _ := Get("grafana")
	p, err := g.Instantiate(Input{Name: "graf", Runtime: "docker", Fields: map[string]string{"GF_SECURITY_ADMIN_USER": "ana", "GF_SECURITY_ADMIN_PASSWORD": "senha-de-exemplo"}})
	if err != nil || !strings.Contains(p.Env, "GF_SECURITY_ADMIN_USER=ana\n") || !strings.Contains(p.Env, "GF_SECURITY_ADMIN_PASSWORD=senha-de-exemplo") {
		t.Fatalf("grafana: %v\n%s", err, p.Env)
	}
	if _, err := g.Instantiate(Input{Name: "graf", Runtime: "docker", Fields: map[string]string{"GF_SECURITY_ADMIN_PASSWORD": "curta"}}); err == nil {
		t.Error("senha curta aceita")
	}
	n, _ := Get("n8n")
	p, err = n.Instantiate(Input{Name: "flows", Runtime: "systemd"})
	if err != nil || strings.Count(p.Env, "GENERIC_TIMEZONE=") != 1 || !strings.Contains(p.Env, "GENERIC_TIMEZONE=America/Sao_Paulo") {
		t.Fatalf("n8n: %v\n%s", err, p.Env)
	}
	gh, _ := Get("ghost")
	if _, err := gh.Instantiate(Input{Name: "blog", Runtime: "docker"}); err == nil || !strings.Contains(err.Error(), "domínio") {
		t.Errorf("ghost sem domínio: %v", err)
	}
	if len(Categories()) < 3 || Categories()[0] == "" {
		t.Errorf("categorias: %q", Categories())
	}
}

func TestPlainHTTPAddresses(t *testing.T) {
	n, _ := Get("n8n")
	p, err := n.Instantiate(Input{Name: "flows", Runtime: "docker", Domain: "flows.192-0-2-10.sslip.io", PlainHTTP: true})
	if err != nil || !strings.Contains(p.Env, "WEBHOOK_URL=http://flows.192-0-2-10.sslip.io/") || strings.Contains(p.Env, "https://") {
		t.Fatalf("n8n em HTTP: %v\n%s", err, p.Env)
	}
	p, err = n.Instantiate(Input{Name: "flows", Runtime: "docker", Domain: "flows.example.com"})
	if err != nil || !strings.Contains(p.Env, "WEBHOOK_URL=https://flows.example.com/") {
		t.Fatalf("n8n com domínio: %v\n%s", err, p.Env)
	}
	v, _ := Get("vaultwarden")
	if _, err := v.Instantiate(Input{Name: "cofre", Domain: "cofre.192-0-2-10.sslip.io", PlainHTTP: true}); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Errorf("vaultwarden em HTTP: %v", err)
	}
	g, _ := Get("ghost")
	if p, err := g.Instantiate(Input{Name: "blog", Domain: "blog.192-0-2-10.sslip.io", PlainHTTP: true}); err != nil || !strings.Contains(p.Env, "url=http://blog.192-0-2-10.sslip.io") {
		t.Errorf("ghost em HTTP: %v\n%s", err, p.Env)
	}
}
