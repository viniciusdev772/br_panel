package server

import (
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"log"
	"net/http"
)

// The manifest flow of the GitHub App (githubsetup.go) leaves the interface twice: a form posts to
// github.com, and the browser comes back from it. Those two moments are tiny server-rendered pages
// with their own CSP (one stylesheet, by hash; no script), so they work without the interface's
// bundle and without loosening the panel's policy.

const flowCSS = `:root{color-scheme:light dark}
body{margin:0;font:16px/1.5 system-ui,sans-serif;background:#f7faf8;color:#14201a}
main{max-width:34rem;margin:0 auto;padding:2.5rem 1.25rem}
h1{font-size:1.6rem;line-height:1.2;margin:0 0 1rem}
ol{padding-left:1.25rem}li{margin:.4rem 0}
.muted{color:#52625a}
a.button,button{display:inline-block;font:inherit;font-weight:600;background:#0a7a43;color:#fff;border:0;border-radius:10px;padding:.65rem 1.1rem;text-decoration:none;cursor:pointer}
a.back{margin-left:1rem;color:#0a7a43;font-weight:600}
@media (prefers-color-scheme:dark){body{background:#0f1712;color:#e6efe9}.muted{color:#9bb0a4}a.button,button{background:#35c47c;color:#06140c}a.back{color:#35c47c}}`

var flowCSSHash = func() string {
	sum := sha256.Sum256([]byte(flowCSS))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}()

var flowTmpl = template.Must(template.New("flow").Parse(`<!doctype html>
<html lang="pt-BR"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex">
<title>{{.Title}} · BR Panel</title><style>` + flowCSS + `</style></head>
<body><main><h1>{{.Title}}</h1>
{{if .Error}}<p>{{.Error}}</p><p><a class="button" href="{{.Back}}">Voltar</a></p>
{{else if .CreateURL}}<ol>
<li>Clique em <b>Continuar no GitHub</b>. O painel envia o formulário do App já preenchido (webhook de push e permissão <i>Contents: read-only</i>).</li>
<li>No GitHub, confira o nome (ele precisa ser único; pode trocar) e confirme com <b>Create GitHub App</b>.</li>
<li>O GitHub devolve você ao painel, que guarda o App ID, a chave privada e o segredo do webhook sozinho.</li>
<li>Por fim, instale o App nos repositórios desejados e marque <i>Publicar sozinho a cada envio ao GitHub</i> no serviço.</li>
</ol>
<p class="muted">O App é criado na conta do GitHub em que você estiver logado. Este pedido vale por 15 minutos.</p>
<form method="post" action="{{.CreateURL}}"><input type="hidden" name="manifest" value="{{.Manifest}}"><button type="submit">Continuar no GitHub</button><a class="back" href="{{.Back}}">Cancelar</a></form>
{{else}}<p><b>GitHub App criado e salvo.</b> O painel já guardou o App ID, a chave privada e o segredo do webhook.</p>
<p>Falta instalar o App nos repositórios que terão publicação automática.</p>
<p><a class="button" href="{{.InstallURL}}">Instalar nos repositórios</a><a class="back" href="{{.Back}}">Voltar ao painel</a></p>
{{end}}</main></body></html>
`))

// flowPage is what the two pages show: a failure, the form that goes to GitHub, or the end.
type flowPage struct {
	Title, Error, Back  string
	CreateURL, Manifest string
	InstallURL          string
}

// writeFlowPage sends one of the pages with its own policy; the form may post to github.com.
func writeFlowPage(w http.ResponseWriter, code int, p flowPage) {
	p.Back = "/settings/github/"
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src "+flowCSSHash+"; form-action 'self' https://github.com; base-uri 'none'; frame-ancestors 'none'")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if err := flowTmpl.Execute(w, p); err != nil {
		log.Printf("página do GitHub App: %v", err)
	}
}
