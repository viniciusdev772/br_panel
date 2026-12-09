// Package cli is the command line of BR Panel: the same `brpanel` binary, run with a command
// (`brpanel apps list`), talks to the running panel through a root-only Unix socket. This file is the
// single catalog of commands: it feeds --help, the guide for AI agents (`brpanel guide`) and the
// /cli page of the panel, so the three can never disagree.
package cli

import "strings"

// Flag is one option of a command.
type Flag struct {
	Name  string // without dashes
	Value string // placeholder shown in help; empty for a switch
	Desc  string
}

// Cmd is one command of the CLI.
type Cmd struct {
	Group    string
	Name     string   // canonical name, e.g. "apps deploy"
	Aliases  []string // other full names that run the same command
	Args     string   // positional arguments, e.g. "NOME"
	Min      int      // how many positional arguments are required
	Summary  string
	Flags    []Flag
	Examples []string
	Danger   bool // destructive: refuses to run without --yes
}

// Usage is the one-line syntax, e.g. "brpanel apps deploy NOME [--wait]".
func (c Cmd) Usage() string {
	u := "brpanel " + c.Name
	if c.Args != "" {
		u += " " + c.Args
	}
	for _, f := range c.Flags {
		if f.Value == "" {
			u += " [--" + f.Name + "]"
		} else {
			u += " [--" + f.Name + " " + f.Value + "]"
		}
	}
	if c.Danger {
		u += " --yes"
	}
	return u
}

// globalFlags work on every command.
var globalFlags = []Flag{
	{"json", "", "imprime a resposta em JSON (para programas lerem)"},
	{"yes", "", "confirma comandos que apagam dados"},
	{"data", "PASTA", "pasta de dados do painel (padrão /var/lib/brpanel)"},
	{"local", "", "usa o socket deste servidor mesmo com um login remoto salvo"},
}

// appFlags are shared by `apps create` and `apps set`.
var appFlags = []Flag{
	{"branch", "BRANCH", "branch do Git (padrão main)"},
	{"root", "PASTA", "monorepo: pasta da aplicação dentro do repositório, como apps/web (vazio = repositório inteiro)"},
	{"watch", "PADROES", "monorepo: pastas extras que também publicam a app, separadas por vírgula (! no começo ignora), ex.: 'packages/ui/**,!**/*.md'"},
	{"domain", "DOMINIO", "domínio do site; o painel configura Nginx e SSL. auto = endereço automático NOME.IP.sslip.io (sem DNS, só HTTP)"},
	{"edge", "panel|node", "onde ficam o Nginx e o SSL: panel (este servidor, padrão) ou node (no servidor remoto da app; exige domínio)"},
	{"port", "PORTA", "porta do app (vazio = o painel escolhe)"},
	{"build", "COMANDO", "comando de build (vazio = detectar sozinho)"},
	{"start", "COMANDO", "comando de início; use $PORT e $HOST (vazio = detectar sozinho)"},
	{"replicas", "N", "quantidade de instâncias (1 a 16)"},
	{"memory-mb", "MB", "limite de memória por instância (0 = sem limite)"},
	{"cpu-percent", "PCT", "limite de CPU por instância (100 = uma CPU, 0 = sem limite)"},
	{"rate-limit", "REQ_S", "requisições por segundo por IP no Nginx (0 = desligado)"},
	{"auto-deploy", "", "deploy automático a cada push (só GitHub); --no-auto-deploy desliga"},
	{"autoscale", "", "liga o autoscale; --no-autoscale desliga"},
	{"scale-min", "N", "autoscale: mínimo de instâncias"},
	{"scale-max", "N", "autoscale: máximo de instâncias"},
	{"scale-cpu", "PCT", "autoscale: CPU média alvo, em %"},
	{"scale-mem", "PCT", "autoscale: memória média alvo, em % (0 = ignorar)"},

	// Docker apps (--runtime docker). The runtime is chosen when the app is created and never changes.
	{"runtime", "systemd|docker", "como a app roda (padrão systemd); só vale ao criar, não muda depois"},
	{"image", "IMAGEM", "Docker: imagem pronta, como nginx:1.27 ou ghcr.io/dono/app:v1"},
	{"registry", "NOME", "Docker: registro cadastrado (docker registry-list) para baixar a imagem"},
	{"container-port", "PORTA", "Docker: porta em que a app escuta DENTRO do contêiner (vazio = a da imagem; --port é a porta no servidor)"},
	{"cmd", "TEXTO", "Docker: comando que troca o CMD da imagem, em palavras como no shell (sem sh -c), ex.: 'node server.js'"},
	{"health-path", "/CAMINHO", "Docker: o deploy só vira a chave quando este caminho HTTP responde 2xx/3xx (vazio = basta conectar na porta)"},
	{"health-host", "HOST", "Docker: cabeçalho Host da sondagem de saúde (padrão: o domínio da app)"},
	{"health-any", "", "Docker: aceita qualquer status abaixo de 500 na sondagem; --no-health-any desliga"},
	{"strategy", "bluegreen|recreate", "Docker: bluegreen sobe a versão nova ao lado da antiga e troca sem parada (precisa de domínio); recreate troca no lugar"},
	{"hardening", "standard|strict|permissive", "Docker: proteção do contêiner (padrão standard: sem privilégios extras além do necessário às imagens oficiais)"},
	{"cap-add", "CAP", "Docker: capability extra permitida (ex.: NET_RAW); repita para várias"},
	{"read-only", "", "Docker: sistema de arquivos do contêiner só leitura (com /tmp em memória); --no-read-only desliga"},
	{"publish", "PORTA:PORTA[/udp]", "Docker: publica uma porta TCP/UDP crua no servidor (SERVIDOR:CONTÊINER, ex.: 2525:25 ou 3478:3478/udp; só em 127.0.0.1; use 0.0.0.0:2525:25 com --publish-public para abrir ao mundo); repita; a lista informada substitui a anterior; força a estratégia recreate e 1 instância"},
	{"publish-public", "", "Docker: confirma que as portas --publish com 0.0.0.0 ficam abertas ao mundo (o Docker ignora o UFW nelas)"},
	{"publish-low", "", "Docker: confirma portas --publish do servidor abaixo de 1024"},
	{"unpublish", "", "Docker: remove todas as portas publicadas"},
	{"dockerfile", "CAMINHO", "Docker: constrói a imagem com este Dockerfile do repositório (relativo à raiz do repositório); use no lugar de --image"},
	{"context", "PASTA", "Docker: pasta enviada ao build (relativa à raiz do repositório; padrão a raiz); o Dockerfile precisa estar dentro dela"},
	{"target", "ESTAGIO", "Docker: estágio final de um Dockerfile com vários estágios (padrão o último)"},
	{"build-arg", "CHAVE=VALOR", "Docker: argumento de build, visível em `docker history` (nomes com SENHA, SECRET, TOKEN ou KEY são recusados); repita; a lista informada substitui a anterior"},
	{"build-secret", "NOME", "Docker: nome de uma variável de ambiente da app entregue ao build como segredo do BuildKit (RUN --mount=type=secret,id=NOME); repita; a lista informada substitui a anterior"},
	{"platform", "linux/amd64", "Docker: plataforma do build (padrão a do servidor)"},
	{"pull", "", "Docker: busca de novo as imagens base a cada build (sempre vale para latest ou sem versão); --no-pull desliga"},
	{"source", "auto|compose", "Docker: auto gera o Dockerfile pelo tipo do código (Node.js, Go, Python, Rust, Ruby, PHP ou site estático) quando o repositório não tem um; compose roda uma pilha Docker Compose (use com --repo, ou com --compose-inline-file); use no lugar de --image e --dockerfile; com auto, --build, --start e --root se aplicam"},
	{"compose-file", "CAMINHO", "Docker Compose: arquivo compose do repositório, relativo à raiz dele (padrão: compose.yaml, compose.yml, docker-compose.yaml ou docker-compose.yml na raiz); implica --source compose"},
	{"compose-inline-file", "ARQUIVO", "Docker Compose: lê este arquivo do SEU computador e o guarda no painel como o arquivo compose (não precisa de repositório); implica --source compose"},
	{"compose-service", "NOME", "Docker Compose: serviço de entrada, o que recebe as visitas pelo domínio (padrão: o único serviço que declara uma porta)"},
	{"compose-port", "PORTA", "Docker Compose: porta do serviço de entrada DENTRO do contêiner (padrão: a única que ele declara)"},
}

func with(base []Flag, extra ...Flag) []Flag { return append(append([]Flag{}, extra...), base...) }

// Catalog lists every command, in the order shown in help and in the panel.
var Catalog = []Cmd{
	{Group: "Geral", Name: "status", Summary: "Resumo do servidor: CPU, memória, disco e o estado de cada app e banco.",
		Examples: []string{"brpanel status"}},
	{Group: "Geral", Name: "events", Summary: "Últimos acontecimentos (deploys, backups, criações).",
		Flags: []Flag{{"limit", "N", "quantos eventos mostrar (padrão 20)"}}, Examples: []string{"brpanel events --limit 5"}},
	{Group: "Geral", Name: "guide", Summary: "Imprime o guia completo para agentes de IA (texto puro). Cole no prompt do agente.",
		Examples: []string{"brpanel guide"}},
	{Group: "Geral", Name: "skills install", Summary: "Grava os skills para agentes de IA (Claude Code e similares) na pasta de skills do agente. Rode de novo para atualizar.",
		Flags:    []Flag{{"dir", "PASTA", "pasta de skills do agente (padrão ~/.claude/skills)"}},
		Examples: []string{"brpanel skills install", "brpanel skills install --dir ~/.config/opencode/skills"}},
	{Group: "Geral", Name: "version", Summary: "Mostra a versão deste programa.", Examples: []string{"brpanel version"}},
	{Group: "Geral", Name: "update", Summary: "Vê se há versão nova e, se você aceitar, baixa, confere o SHA-256 e atualiza este programa (no servidor, reinicia o painel). Sem --yes, pergunta antes.",
		Flags: []Flag{{"check", "", "só diz se há versão nova, sem atualizar"},
			{"notice", "on|off", "liga ou desliga o aviso de versão nova que aparece, no máximo uma vez por dia, ao usar a CLI no terminal"}},
		Examples: []string{"brpanel update", "brpanel update --check", "brpanel update --yes", "brpanel update --notice off"}},
	{Group: "Geral", Name: "help", Args: "[COMANDO]", Summary: "Lista os comandos, ou explica um comando em detalhe.",
		Examples: []string{"brpanel help", "brpanel help apps deploy"}},

	{Group: "Aplicações", Name: "apps list", Aliases: []string{"ls", "list"}, Summary: "Lista as aplicações com estado e domínio.",
		Examples: []string{"brpanel apps list", "brpanel apps list --json"}},
	{Group: "Aplicações", Name: "apps move", Args: "NOME", Min: 1,
		Flags:    []Flag{{"to", "SERVIDOR", "servidor de destino (obrigatório); local = este servidor"}},
		Summary:  "Muda a app para outro servidor ligado ao painel: ela sobe no novo e só depois sai do antigo. Casos que não podem mudar são recusados com o motivo.",
		Examples: []string{"brpanel apps move loja --to loja2", "brpanel apps move loja --to local"}},
	{Group: "Aplicações", Name: "apps clone", Args: "NOME", Min: 1,
		Flags: []Flag{
			{"to", "SERVIDOR", "servidor de destino (obrigatório; diferente do atual; local = este servidor)"},
			{"name", "NOME", "nome do clone (padrão: ORIGEM-SERVIDOR)"},
		},
		Summary:  "Clona uma app Docker em outro servidor usando a imagem pronta da versão ativa, sem reconstruir e sem domínio, para testar antes de promover.",
		Examples: []string{"brpanel apps clone loja --to srv2", "brpanel apps clone loja --to srv2 --name loja-teste"}},
	{Group: "Aplicações", Name: "apps test", Args: "NOME", Min: 1,
		Summary:  "Testa uma app (ou clone) por sondagem HTTP privada dentro do servidor dela, sem expô-la na internet (mostra status, tempo e início do corpo).",
		Examples: []string{"brpanel apps test loja-teste"}},
	{Group: "Aplicações", Name: "apps promote", Args: "NOME", Min: 1,
		Summary:  "Promove um clone saudável: transfere o domínio (e extras/DNS) da origem para o clone e só depois tira o domínio da origem (que segue rodando sem domínio).",
		Examples: []string{"brpanel apps promote loja-teste"}},
	{Group: "Aplicações", Name: "apps show", Aliases: []string{"show"}, Args: "NOME", Min: 1, Summary: "Mostra a configuração e o estado de uma aplicação (sem as variáveis).",
		Examples: []string{"brpanel apps show loja"}},
	{Group: "Aplicações", Name: "apps create", Aliases: []string{"create"}, Min: 0,
		Summary: "Cria uma aplicação a partir de um repositório Git (ou, com --runtime docker, de uma imagem pronta ou de um arquivo Docker Compose) e já faz o primeiro deploy.",
		Flags: with(appFlags,
			Flag{"repo", "URL", "repositório Git (obrigatório, a menos que use --image), ex.: https://github.com/exemplo/loja"},
			Flag{"name", "NOME", "nome da app (padrão: derivado do repositório)"},
			Flag{"node", "SERVIDOR|auto|local", "servidor onde a app roda: nome de um servidor (brpanel servers list), auto (o painel escolhe o com mais memória livre) ou local (padrão: este)"},
			Flag{"env", "CHAVE=VALOR", "variável de ambiente; repita para várias"},
			Flag{"project", "PROJETO", "cria a app dentro deste projeto (ele precisa existir: brpanel projects list)"},
			Flag{"wait", "", "espera o primeiro deploy terminar e diz se deu certo"},
			Flag{"timeout", "SEGUNDOS", "com --wait: tempo máximo (padrão 600)"}),
		Examples: []string{
			"brpanel apps create --repo https://github.com/exemplo/loja --name loja --domain loja.example.com",
			"brpanel apps create --repo https://github.com/exemplo/mono --name mono-web --root apps/web --watch 'packages/ui/**' --auto-deploy",
			"brpanel apps create --repo https://github.com/exemplo/api --env NODE_ENV=production --env 'DATABASE_URL=${{pg.DATABASE_URL}}'",
			"brpanel apps create --runtime docker --image nginx:1.27 --name site --domain site.example.com --container-port 80 --wait",
			"brpanel apps create --runtime docker --image nginx:1.27 --name teste --domain auto --container-port 80 --wait",
			"brpanel apps create --runtime docker --dockerfile Dockerfile --repo https://github.com/exemplo/api --name api --domain api.example.com --container-port 3000 --build-arg NODE_ENV=production --env NPM_TOKEN=valor --build-secret NPM_TOKEN --wait",
			"brpanel apps create --runtime docker --compose-file deploy/compose.yaml --repo https://github.com/exemplo/pilha --name pilha --domain pilha.example.com --compose-service web --compose-port 3000 --wait",
			"brpanel apps create --runtime docker --compose-inline-file ./compose.yaml --name pilha --domain pilha.example.com --wait"}},
	{Group: "Aplicações", Name: "apps set", Args: "NOME", Min: 1,
		Summary: "Altera a configuração. Só o que você passar muda. Depois rode `apps deploy` para aplicar.",
		Flags:   with(appFlags, Flag{"repo", "URL", "novo repositório Git"}), Examples: []string{"brpanel apps set loja --replicas 2 --memory-mb 512", "brpanel apps set loja --edge node", "brpanel apps set loja --no-auto-deploy", "brpanel apps set mono-web --root apps/web --watch 'packages/ui/**,!**/*.md'"}},
	{Group: "Aplicações", Name: "apps deploy", Aliases: []string{"deploy", "redeploy"}, Args: "NOME", Min: 1,
		Summary: "Baixa o código, faz o build e reinicia a app. Roda em segundo plano; use --wait para esperar.",
		Flags: []Flag{{"wait", "", "espera o deploy terminar e diz se deu certo"}, {"timeout", "SEGUNDOS", "com --wait: tempo máximo (padrão 600)"},
			{"clean", "", "refaz do zero: apaga o código baixado, as dependências instaladas e o cache do app antes do build (demora mais)"}},
		Examples: []string{"brpanel apps deploy loja --wait", "brpanel apps deploy loja --clean --wait"}},
	{Group: "Aplicações", Name: "apps wait", Args: "NOME", Min: 1, Summary: "Espera o deploy em andamento terminar. Sai com erro se falhar.",
		Flags: []Flag{{"timeout", "SEGUNDOS", "tempo máximo (padrão 600)"}}, Examples: []string{"brpanel apps wait loja"}},
	{Group: "Aplicações", Name: "apps start", Aliases: []string{"start"}, Args: "NOME", Min: 1, Summary: "Liga a aplicação.", Examples: []string{"brpanel apps start loja"}},
	{Group: "Aplicações", Name: "apps stop", Aliases: []string{"stop"}, Args: "NOME", Min: 1, Summary: "Desliga a aplicação (o site sai do ar).", Examples: []string{"brpanel apps stop loja"}},
	{Group: "Aplicações", Name: "apps restart", Aliases: []string{"restart"}, Args: "NOME", Min: 1, Summary: "Reinicia a aplicação (com várias instâncias, uma por vez).", Examples: []string{"brpanel apps restart loja"}},
	{Group: "Aplicações", Name: "apps logs", Aliases: []string{"logs", "log"}, Args: "NOME", Min: 1,
		Summary:  "Mostra o log. kind=service é o log do app rodando; kind=deploy é o log do último deploy (use quando o deploy falhar).",
		Flags:    []Flag{{"kind", "service|deploy", "qual log (padrão service)"}, {"lines", "N", "quantas linhas (10 a 5000, padrão 200)"}},
		Examples: []string{"brpanel apps logs loja", "brpanel apps logs loja --kind deploy --lines 100"}},
	{Group: "Aplicações", Name: "apps releases", Args: "NOME", Min: 1,
		Summary:  "Lista as versões de um app Docker (uma por deploy): qual está no ar e quais podem ser reativadas com `apps rollback`.",
		Examples: []string{"brpanel apps releases loja"}},
	{Group: "Aplicações", Name: "apps rollback", Args: "NOME [VERSAO]", Min: 1, Danger: true,
		Summary:  "Volta um app Docker para uma versão anterior (padrão: a anterior à atual), sem baixar nem construir nada. A versão atual continua no ar até a antiga ficar saudável.",
		Examples: []string{"brpanel apps rollback loja --yes", "brpanel apps rollback loja 3 --yes"}},
	{Group: "Aplicações", Name: "apps exec", Args: "NOME -- COMANDO", Min: 2,
		Summary: "Roda um comando dentro do contêiner de um app Docker e mostra a saída (máx. 100 s e 256 KiB). Sai com erro quando o comando termina com código diferente de 0.",
		Flags: []Flag{{"instance", "N", "qual instância (padrão 0)"}, {"service", "NOME", "app Docker Compose: qual serviço"},
			{"argv", "", "executa as palavras direto, sem sh -c (imagens sem shell)"}},
		Examples: []string{"brpanel apps exec loja -- 'ls -la /app'", "brpanel apps exec loja --instance 1 -- 'node scripts/migrar.js'", "brpanel apps exec api --argv -- /bin/app --version"}},
	{Group: "Aplicações", Name: "apps delete", Aliases: []string{"delete", "rm"}, Args: "NOME", Min: 1, Danger: true,
		Summary:  "Exclui a aplicação, o serviço, o site e as pastas de armazenamento (volumes) com os backups delas. Não apaga bancos.",
		Examples: []string{"brpanel apps delete loja --yes"}},
	{Group: "Aplicações", Name: "apps hook", Args: "NOME", Min: 1,
		Summary:  "URL de deploy para CI: um segredo que, com POST em /hooks/deploy, publica a app. Sem opções, ativa e mostra o segredo UMA vez (é segredo: não repita em conversas).",
		Flags:    []Flag{{"regenerate", "", "troca o segredo (o antigo para de funcionar)"}, {"off", "", "desativa a URL de deploy"}},
		Examples: []string{"brpanel apps hook loja", "brpanel apps hook loja --regenerate", "brpanel apps hook loja --off"}},
	{Group: "Tarefas agendadas", Name: "apps jobs", Args: "NOME", Min: 1,
		Summary:  "Lista as tarefas agendadas (cron) do app: horário, estado e última execução. Com --runs mostra o histórico e a saída de uma tarefa.",
		Flags:    []Flag{{"runs", "TAREFA", "mostra as últimas execuções (saída e código) da tarefa"}},
		Examples: []string{"brpanel apps jobs loja", "brpanel apps jobs loja --runs limpeza"}},
	{Group: "Tarefas agendadas", Name: "apps job-add", Args: "NOME TAREFA", Min: 2,
		Summary: "Cria uma tarefa agendada: um comando que roda sozinho no horário (cron de 5 campos, hora do servidor). Em app Docker roda dentro do contêiner.",
		Flags: []Flag{{"schedule", "CRON", "minuto hora dia mês dia-da-semana, ex.: '0 3 * * *' ou @daily (obrigatório)"}, {"command", "COMANDO", "o que rodar, com sh -c; até 2000 caracteres (obrigatório)"},
			{"service", "SERVICO", "app Docker compose: serviço onde rodar (padrão: o principal)"}, {"timeout", "SEGUNDOS", "tempo limite; passado ele o processo é encerrado (padrão 600, máximo 3600)"}},
		Examples: []string{"brpanel apps job-add loja limpeza --schedule '0 3 * * *' --command 'node scripts/limpa.js'", "brpanel apps job-add loja relatorio --schedule @daily --command 'npm run report' --timeout 1800"}},
	{Group: "Tarefas agendadas", Name: "apps job-run", Args: "NOME TAREFA", Min: 2,
		Summary:  "Roda a tarefa agora, em segundo plano (não espera). Veja o resultado com apps jobs --runs.",
		Examples: []string{"brpanel apps job-run loja limpeza"}},
	{Group: "Tarefas agendadas", Name: "apps job-remove", Aliases: []string{"apps job-delete"}, Args: "NOME TAREFA", Min: 2, Danger: true,
		Summary:  "Remove a tarefa agendada e o histórico dela.",
		Examples: []string{"brpanel apps job-remove loja limpeza --yes"}},

	{Group: "Variáveis", Name: "apps env", Args: "NOME", Min: 1, Summary: "Mostra as variáveis de ambiente (cuidado: podem ter segredos).", Examples: []string{"brpanel apps env loja"}},
	{Group: "Variáveis", Name: "apps env-set", Args: "NOME CHAVE=VALOR [CHAVE=VALOR ...]", Min: 2,
		Summary:  "Cria ou troca variáveis. Para apontar para um banco use ${{banco.VARIAVEL}}.",
		Flags:    []Flag{{"deploy", "", "faz um novo deploy logo depois de salvar"}},
		Examples: []string{"brpanel apps env-set loja NODE_ENV=production --deploy", "brpanel apps env-set api 'DATABASE_URL=${{pg.DATABASE_URL}}'"}},
	{Group: "Variáveis", Name: "apps env-unset", Args: "NOME CHAVE [CHAVE ...]", Min: 2, Summary: "Remove variáveis.",
		Flags: []Flag{{"deploy", "", "faz um novo deploy logo depois de salvar"}}, Examples: []string{"brpanel apps env-unset loja DEBUG"}},

	{Group: "Site (Nginx)", Name: "apps domain-add", Args: "NOME DOMINIO", Min: 2,
		Summary: "Adiciona um domínio extra (com certificado próprio), um redirecionamento ou um domínio para outra porta do contêiner (a API S3 do MinIO).",
		Flags: []Flag{{"redirect-to", "DOMINIO", "em vez de servir o site, redireciona para este domínio"}, {"permanent", "", "redirecionamento permanente (301)"},
			{"port", "PORTA", "app Docker: o domínio abre esta porta de dentro do contêiner (publicada só em 127.0.0.1; pode pedir um deploy)"},
			{"label", "TEXTO", "com --port: para que serve o endereço, como aparece em Como acessar"}},
		Examples: []string{"brpanel apps domain-add loja shop.example.com", "brpanel apps domain-add loja www.example.com --redirect-to example.com --permanent",
			"brpanel apps domain-add arquivos s3.example.com --port 9000 --label \"API S3\""}},
	{Group: "Site (Nginx)", Name: "apps domain-remove", Args: "NOME DOMINIO", Min: 2, Summary: "Remove um domínio extra ou redirecionamento.", Examples: []string{"brpanel apps domain-remove loja shop.example.com"}},
	{Group: "Site (Nginx)", Name: "apps maintenance", Args: "NOME on|off", Min: 2, Summary: "Liga ou desliga a página de manutenção.",
		Flags:    []Flag{{"title", "TEXTO", "título da página"}, {"text", "TEXTO", "mensagem da página"}},
		Examples: []string{"brpanel apps maintenance loja on --title 'Voltamos já' --text 'Estamos atualizando.'", "brpanel apps maintenance loja off"}},
	{Group: "Site (Nginx)", Name: "apps auth-add", Args: "NOME USUARIO", Min: 2, Summary: "Protege o site com usuário e senha (senha lida da entrada padrão, nunca na linha de comando).",
		Flags:    []Flag{{"password-stdin", "", "lê a senha da entrada padrão (obrigatório)"}},
		Examples: []string{"printf '%s' 'senha-de-exemplo' | brpanel apps auth-add loja cliente --password-stdin"}},
	{Group: "Site (Nginx)", Name: "apps auth-remove", Args: "NOME USUARIO", Min: 2, Summary: "Remove um usuário da senha do site.", Examples: []string{"brpanel apps auth-remove loja cliente"}},
	{Group: "Site (Nginx)", Name: "apps limits", Args: "NOME", Min: 1, Summary: "Define o tamanho máximo de upload e o tempo de leitura (0 = padrão).",
		Flags:    []Flag{{"upload-mb", "MB", "tamanho máximo de upload"}, {"read-timeout", "SEGUNDOS", "tempo de leitura do proxy"}},
		Examples: []string{"brpanel apps limits loja --upload-mb 100 --read-timeout 120"}},

	{Group: "Bancos de dados", Name: "dbs list", Aliases: []string{"dbs"}, Summary: "Lista os bancos (PostgreSQL, MySQL/MariaDB, MongoDB, Redis).", Examples: []string{"brpanel dbs list"}},
	{Group: "Bancos de dados", Name: "dbs show", Args: "NOME", Min: 1, Summary: "Mostra o banco e as referências ${{...}} que as apps usam para conectar.", Examples: []string{"brpanel dbs show pg"}},
	{Group: "Bancos de dados", Name: "dbs create", Summary: "Cria um banco, como serviço systemd (o servidor do banco precisa estar instalado) ou como contêiner Docker (--runtime docker; só precisa do Docker rodando).",
		Flags: []Flag{{"kind", "postgres|mysql|mariadb|mongodb|redis", "tipo do banco (obrigatório)"}, {"name", "NOME", "nome (obrigatório)"},
			{"runtime", "systemd|docker", "como o banco roda (padrão: systemd); docker usa a imagem oficial (postgres, mariadb para mysql, mongo e redis)"},
			{"version", "VERSAO", "PostgreSQL: versão principal (18, 17, 16, 15, 14; padrão 18); Redis: valkey (padrão, quando o servidor tem) ou redis; com --runtime docker vale qualquer tag da imagem oficial (ex.: 7.4)"},
			{"extensions", "LISTA", "só PostgreSQL: extensões ligadas na criação, separadas por vírgula (pgvector, postgis, pg_trgm, uuid-ossp, citext, hstore, pg_stat_statements)"},
			{"node", "SERVIDOR|local", "servidor onde o banco roda: nome de um servidor (brpanel servers list) ou local (padrão: este)"},
			{"project", "PROJETO", "cria o banco dentro deste projeto (ele precisa existir: brpanel projects list)"}},
		Examples: []string{"brpanel dbs create --kind postgres --name pg", "brpanel dbs create --kind postgres --name pg --version 17 --extensions pgvector,pg_trgm", "brpanel dbs create --kind redis --name cache --runtime docker --version redis",
			"brpanel dbs create --kind postgres --name pg --project loja"}},
	{Group: "Bancos de dados", Name: "dbs extension", Args: "NOME EXTENSAO", Min: 2, Summary: "Liga uma extensão num banco PostgreSQL já criado (pgvector, postgis, pg_trgm, uuid-ossp, citext, hstore, pg_stat_statements). A pg_stat_statements reinicia o banco. Em contêiner, pgvector e postgis só existem em bancos criados com elas.",
		Examples: []string{"brpanel dbs extension pg pgvector"}},
	{Group: "Bancos de dados", Name: "dbs limits", Args: "NOME", Min: 1, Summary: "Define o limite de memória e de CPU do banco (0 = sem limite). O banco reinicia para aplicar.",
		Flags:    []Flag{{"memory-mb", "MB", "memória máxima, de 32 até 1048576 MB (0 = sem limite)"}, {"cpu-percent", "PERCENTUAL", "CPU máxima em % de um núcleo, de 5 até 6400 (200 = dois núcleos; 0 = sem limite)"}},
		Examples: []string{"brpanel dbs limits pg --memory-mb 512 --cpu-percent 100"}},
	{Group: "Bancos de dados", Name: "dbs start", Args: "NOME", Min: 1, Summary: "Liga o banco.", Examples: []string{"brpanel dbs start pg"}},
	{Group: "Bancos de dados", Name: "dbs stop", Args: "NOME", Min: 1, Summary: "Desliga o banco.", Examples: []string{"brpanel dbs stop pg"}},
	{Group: "Bancos de dados", Name: "dbs restart", Args: "NOME", Min: 1, Summary: "Reinicia o banco.", Examples: []string{"brpanel dbs restart pg"}},
	{Group: "Bancos de dados", Name: "dbs backup", Args: "NOME", Min: 1, Summary: "Faz um backup agora (roda em segundo plano).", Examples: []string{"brpanel dbs backup pg"}},
	{Group: "Bancos de dados", Name: "dbs regenerate", Args: "NOME", Min: 1, Danger: true,
		Summary: "Troca a senha do banco. As apps que o usam precisam de novo deploy.", Examples: []string{"brpanel dbs regenerate pg --yes"}},
	{Group: "Bancos de dados", Name: "dbs pool-on", Args: "NOME", Min: 1,
		Summary:  "Liga o pooler de conexões (PgBouncer, modo transação) de um banco PostgreSQL, em uma porta própria. As apps usam ${{NOME.POOL_URL}} (ou DATABASE_POOL_URL); as variáveis de sempre não mudam. Roda em segundo plano; confira com dbs pool-status.",
		Examples: []string{"brpanel dbs pool-on pg"}},
	{Group: "Bancos de dados", Name: "dbs pool-off", Args: "NOME", Min: 1,
		Summary: "Desliga o pooler: remove o serviço e libera a porta. Apps que usam POOL_URL precisam voltar para ${{NOME.URL}}.", Examples: []string{"brpanel dbs pool-off pg"}},
	{Group: "Bancos de dados", Name: "dbs pool-status", Args: "NOME", Min: 1,
		Summary: "Mostra se o pooler está ligado, a porta e o estado. A senha não aparece.", Examples: []string{"brpanel dbs pool-status pg --json"}},
	{Group: "Bancos de dados", Name: "dbs pitr-on", Args: "NOME", Min: 1,
		Summary: "Liga \"Recuperar até uma data e hora\" (PITR) de um banco PostgreSQL com serviço systemd: guarda o histórico no destino S3 (cifrado), reinicia o banco uma vez e faz o primeiro backup completo. Backup completo semanal e diferencial diário ficam por conta do painel.",
		Flags: []Flag{{"destino", "NOME", "destino S3 (brpanel backup-target list); padrão: o que o banco já usa para os backups"},
			{"keep", "N", "backups completos guardados no histórico (1 a 30, padrão 2)"}},
		Examples: []string{"brpanel dbs pitr-on pg --destino nuvem --keep 2"}},
	{Group: "Bancos de dados", Name: "dbs pitr-off", Args: "NOME", Min: 1,
		Summary: "Desliga o histórico (o banco reinicia uma vez). O que já está no S3 fica guardado.", Examples: []string{"brpanel dbs pitr-off pg"}},
	{Group: "Bancos de dados", Name: "dbs pitr-window", Args: "NOME", Min: 1,
		Summary: "Mostra até onde dá para voltar: do backup mais antigo até agora, e os backups do histórico.", Examples: []string{"brpanel dbs pitr-window pg --json"}},
	{Group: "Bancos de dados", Name: "dbs pitr-restore", Args: "NOME", Min: 1,
		Summary: "Recupera o banco até uma data e hora. Por padrão cria um banco NOVO ao lado, sem tocar no original. Com --replace troca os dados do próprio banco (guarda os antigos até dar certo; exige --yes).",
		Flags: []Flag{{"target", "DATA-HORA", "momento com fuso, ex.: 2026-12-03T14:30:00-03:00 (obrigatório)"},
			{"new-name", "NOME", "nome do banco novo (padrão: derivado do original e da hora)"},
			{"replace", "", "recupera no próprio banco em vez de criar um novo (exige --yes)"}},
		Examples: []string{"brpanel dbs pitr-restore pg --target 2026-12-03T14:30:00-03:00", "brpanel dbs pitr-restore pg --target 2026-12-03T14:30:00-03:00 --new-name pg-ontem"}},
	{Group: "Bancos de dados", Name: "dbs delete", Args: "NOME", Min: 1, Danger: true, Summary: "Exclui o banco e todos os dados dele.", Examples: []string{"brpanel dbs delete pg --yes"}},
	{Group: "Bancos de dados", Name: "dbs clone", Args: "NOME", Min: 1,
		Summary: "Cria um banco novo (mesmo tipo e servidor) com os dados de NOME: de um backup que já existe (local ou do S3) ou de uma cópia feita agora. O banco de origem não é alterado.",
		Flags: []Flag{{"name", "NOVO", "nome do banco novo (obrigatório)"},
			{"backup", "ARQUIVO", "arquivo de backup de NOME, como 20261030-153045.dump (padrão: copia feita agora)"}},
		Examples: []string{"brpanel dbs clone pg --name pg-teste", "brpanel dbs clone pg --name pg-ontem --backup 20261030-153045.dump"}},
	{Group: "Bancos de dados", Name: "dbs users", Args: "NOME", Min: 1, Summary: "Lista os usuários extras do banco (PostgreSQL e MySQL/MariaDB) e a referência ${{...}} de cada um.", Examples: []string{"brpanel dbs users pg"}},
	{Group: "Bancos de dados", Name: "dbs user-add", Args: "NOME", Min: 1,
		Summary: "Cria um usuário extra com senha gerada pelo painel (mostrada uma vez). Nas apps use ${{NOME.users.USUARIO.URL}}.",
		Flags: []Flag{{"user", "USUARIO", "nome do usuário: a-z, 0-9 e _ (obrigatório)"}, {"access", "leitura|escrita", "leitura, ou escrita (leitura e escrita) (obrigatório)"},
			{"database", "BANCO", "banco do servidor que ele acessa (padrão o principal; um nome novo cria o banco)"}},
		Examples: []string{"brpanel dbs user-add pg --user relatorios --access leitura"}},
	{Group: "Bancos de dados", Name: "dbs user-delete", Args: "NOME USUARIO", Min: 2, Danger: true, Summary: "Remove um usuário extra (os dados do banco ficam).", Examples: []string{"brpanel dbs user-delete pg relatorios --yes"}},
	{Group: "Bancos de dados", Name: "dbs user-password", Args: "NOME USUARIO", Min: 2, Summary: "Gera uma senha nova para o usuário extra (mostrada uma vez); as apps que o usam precisam de novo deploy.", Examples: []string{"brpanel dbs user-password pg relatorios"}},
	{Group: "Bancos de dados", Name: "dbs access", Args: "NOME", Min: 1,
		Summary: "Liga ou desliga o acesso externo. Ligar exige a lista de IPs que podem conectar (--allow) ou a confirmação --any-ip; com PostgreSQL e MySQL/MariaDB a conexão usa TLS.",
		Flags: []Flag{{"allow", "IPS", "IPs ou faixas CIDR separados por vírgula, ex.: 203.0.113.7,198.51.100.0/24"}, {"any-ip", "", "confirma que qualquer IP pode conectar"},
			{"off", "", "desliga o acesso externo"}, {"tls", "on|off", "TLS na conexão externa (padrão on onde o banco tem)"},
			{"tls-required", "", "MySQL/MariaDB: exige TLS de todos os clientes TCP, também das apps deste servidor"}},
		Examples: []string{"brpanel dbs access pg --allow 203.0.113.7", "brpanel dbs access pg --off"}},

	{Group: "Templates (um clique)", Name: "templates list", Aliases: []string{"templates"},
		Summary:  "Lista os apps prontos para instalar com um clique (n8n, Uptime Kuma, Gitea, Vaultwarden, WordPress…), como serviço do sistema ou contêiner Docker.",
		Examples: []string{"brpanel templates list", "brpanel templates list --json"}},
	{Group: "Templates (um clique)", Name: "templates show", Args: "ID", Min: 1,
		Summary: "Mostra o que o template instala, o que ele precisa e o que fazer depois.", Examples: []string{"brpanel templates show n8n"}},
	{Group: "Templates (um clique)", Name: "templates install", Aliases: []string{"install"}, Args: "ID", Min: 1,
		Summary: "Instala o template como uma aplicação nova (cria, prepara e inicia em segundo plano). Use --wait para esperar.",
		Flags: []Flag{{"name", "NOME", "nome da aplicação (padrão: o id do template)"}, {"domain", "DOMINIO", "domínio com Nginx e SSL (sem ele, abre pela porta do servidor); auto = NOME.IP.sslip.io, sem DNS e só HTTP"},
			{"version", "VERSAO", "versão a instalar (padrão: a do template; veja templates show)"}, {"api-domain", "DOMINIO", "templates com API separada (MinIO): domínio da API, como o endpoint S3 dos SDKs (auto = NOME-api.IP.sslip.io)"}, {"field", "CHAVE=VALOR", "responde uma pergunta do template (usuário, senha, banco; veja templates show); repita para várias"}, {"runtime", "systemd|docker", "como rodar: systemd ou docker (padrão: systemd; só docker nos templates que só existem em contêiner)"},
			{"project", "PROJETO", "instala dentro deste projeto (ele precisa existir); os bancos que o template cria junto entram no mesmo projeto"}, {"wait", "", "espera a instalação terminar e diz se deu certo"},
			{"timeout", "SEGUNDOS", "com --wait: tempo máximo (padrão 600)"}},
		Examples: []string{"brpanel templates install n8n --domain flows.example.com --wait", "brpanel install gitea --name git", "brpanel templates install vaultwarden --domain senhas.example.com --runtime docker --wait", "brpanel templates install minio --domain minio.example.com --api-domain s3.example.com --wait", "brpanel templates install grafana --field GF_SECURITY_ADMIN_USER=ana --wait",
			"brpanel templates install n8n --project automacao --wait"}},

	{Group: "Projetos", Name: "projects list", Aliases: []string{"projects"},
		Summary:  "Lista os projetos (grupos de serviços, isto é, de apps e bancos, como no EasyPanel): os serviços de cada um, quantos estão rodando e quantos com falha. No fim, as apps e bancos sem projeto.",
		Examples: []string{"brpanel projects list", "brpanel projects list --json"}},
	{Group: "Projetos", Name: "projects show", Args: "NOME", Min: 1,
		Summary: "Mostra o projeto e o estado de cada serviço dele (apps e bancos).", Examples: []string{"brpanel projects show loja"}},
	{Group: "Projetos", Name: "projects create", Args: "NOME", Min: 1,
		Summary:  "Cria um projeto vazio (o nome segue a regra das apps: a-z, 0-9 e -, começando com letra; pode repetir o nome de uma app). Depois ponha apps e bancos nele com projects add, ou crie-os já dentro com --project.",
		Flags:    []Flag{{"title", "TEXTO", "título mostrado no painel (até 60 caracteres)"}, {"description", "TEXTO", "descrição (até 300 caracteres)"}},
		Examples: []string{"brpanel projects create loja --title 'Loja da Ana'", "brpanel projects create blog --description 'Site e banco do blog'"}},
	{Group: "Projetos", Name: "projects edit", Aliases: []string{"projects set"}, Args: "NOME", Min: 1,
		Summary:  "Muda o título e/ou a descrição do projeto (só o que você passar; vazio apaga). O nome não muda.",
		Flags:    []Flag{{"title", "TEXTO", "novo título (até 60 caracteres)"}, {"description", "TEXTO", "nova descrição (até 300 caracteres)"}},
		Examples: []string{"brpanel projects edit loja --title 'Loja nova'", "brpanel projects edit loja --description ''"}},
	{Group: "Projetos", Name: "projects delete", Args: "NOME", Min: 1, Danger: true,
		Summary:  "Exclui o projeto. Recusa enquanto ele tiver apps ou bancos: mude-os de projeto (projects add OUTRO SERVICO) ou tire-os (projects remove) antes. Nunca apaga apps nem bancos.",
		Examples: []string{"brpanel projects delete loja --yes"}},
	{Group: "Projetos", Name: "projects add", Args: "NOME SERVICO", Min: 2,
		Summary:  "Põe uma app ou um banco (SERVICO, pelo nome) no projeto. Se ele estava em outro projeto, muda de projeto. Não reinicia nada.",
		Examples: []string{"brpanel projects add loja api", "brpanel projects add loja pg"}},
	{Group: "Projetos", Name: "projects remove", Args: "NOME SERVICO", Min: 2,
		Summary:  "Tira a app ou o banco do projeto: ele fica sem projeto e nada é apagado.",
		Examples: []string{"brpanel projects remove loja pg"}},

	{Group: "Servidor de e-mail", Name: "mail status", Aliases: []string{"mail"}, Args: "NOME", Min: 1,
		Summary:  "Mostra o servidor de e-mail da app (modelo Stalwart): os registros de DNS para criar e a lista de conferência até a nota 10 (DNS, PTR, porta 25 de saída, certificado, MTA-STS), cada item com o que fazer.",
		Flags:    []Flag{{"force", "", "confere de novo agora (sem isso, vale a conferência de até 1 minuto atrás)"}, {"records", "", "mostra só os registros de DNS para criar"}},
		Examples: []string{"brpanel mail status email", "brpanel mail status email --force", "brpanel mail status email --records"}},
	{Group: "Servidor de e-mail", Name: "mail provision", Args: "NOME", Min: 1,
		Summary:  "Configura o servidor de e-mail (domínio, DKIM, porta 587, relatórios, MTA-STS em teste, backup). Pode rodar de novo sem estragar. Se criar o postmaster@ agora, a senha aparece uma vez.",
		Examples: []string{"brpanel mail provision email"}},
	{Group: "Servidor de e-mail", Name: "mail accounts", Args: "NOME", Min: 1,
		Summary: "Lista as caixas de e-mail do servidor.", Examples: []string{"brpanel mail accounts email"}},
	{Group: "Servidor de e-mail", Name: "mail account-add", Args: "NOME CAIXA", Min: 2,
		Summary:  "Cria uma caixa de e-mail (CAIXA é a parte antes do @). A senha aparece uma vez; sem --password-stdin o painel gera uma.",
		Flags:    []Flag{{"password-stdin", "", "lê a senha da entrada padrão (mínimo 10 caracteres) em vez de gerar uma"}},
		Examples: []string{"brpanel mail account-add email ana", "printf '%s' 'senha-de-exemplo-1' | brpanel mail account-add email contato --password-stdin"}},
	{Group: "Servidor de e-mail", Name: "mail account-remove", Args: "NOME CAIXA", Min: 2, Danger: true,
		Summary:  "Apaga a caixa de e-mail e as mensagens dela (postmaster não se apaga).",
		Examples: []string{"brpanel mail account-remove email ana --yes"}},
	{Group: "Servidor de e-mail", Name: "mail dns", Args: "NOME", Min: 1,
		Summary:  "Cria os registros de DNS do e-mail na Cloudflare (A, MX, SPF mesclado, DKIM, DMARC, MTA-STS, SRV). Só funciona com a integração Cloudflare ligada e o domínio numa zona dela; nunca apaga nada e não cria PTR (esse é do provedor do servidor).",
		Examples: []string{"brpanel mail dns email"}},
	{Group: "Servidor de e-mail", Name: "mail extras", Args: "NOME", Min: 1,
		Summary:  "Adiciona mta-sts.DOMINIO à app (e, com --autoconfig, autoconfig.DOMINIO e autodiscover.DOMINIO) para o Nginx do painel servir a política MTA-STS e a configuração automática dos aplicativos de e-mail. Os nomes precisam de DNS (mail dns cria).",
		Flags:    []Flag{{"autoconfig", "", "também adiciona autoconfig e autodiscover"}},
		Examples: []string{"brpanel mail extras email", "brpanel mail extras email --autoconfig"}},

	{Group: "Notificações", Name: "notify list", Aliases: []string{"notify"}, Summary: "Lista os canais de aviso (Discord, Slack, Telegram, ntfy, webhook, e-mail). Endereços e tokens nunca aparecem.", Examples: []string{"brpanel notify list"}},
	{Group: "Notificações", Name: "notify add", Args: "NOME", Min: 1,
		Summary: "Cria um canal que recebe avisos de deploy, backup, queda, falta de memória e tarefas. Sem --topics, recebe tudo menos \"backup concluído\".",
		Flags: []Flag{{"type", "discord|slack|telegram|ntfy|webhook|email", "onde enviar (obrigatório)"}, {"url", "ENDERECO", "discord, slack, ntfy (com o tópico) ou webhook; precisa ser https"},
			{"token", "TOKEN", "telegram: token do bot; ntfy: token de um tópico protegido"}, {"chat", "ID", "telegram: número do chat ou @canal"},
			{"topics", "LISTA", "assuntos separados por vírgula: deploy_ok,deploy_fail,rollback,backup_fail,backup_ok,unhealthy,oom,crash,job_fail,disk_low"},
			{"apps", "LISTA", "só de estas apps ou bancos, separados por vírgula (padrão: todos)"},
			{"private", "", "ntfy, webhook ou e-mail num servidor seu: aceita http e endereços da rede interna"},
			{"host", "SERVIDOR", "e-mail: servidor SMTP, como smtp.exemplo.com.br"}, {"port", "N", "e-mail: porta (padrão 587, ou 465 com --tls tls)"}, {"user", "USUARIO", "e-mail: usuário do SMTP (opcional)"},
			{"password-stdin", "", "e-mail: lê a senha do SMTP da entrada padrão (nunca na linha de comando)"}, {"from", "ENDERECO", "e-mail: remetente"}, {"to", "LISTA", "e-mail: destinatários separados por vírgula"},
			{"tls", "starttls|tls|none", "e-mail: starttls (padrão, porta 587), tls (porta 465) ou none (só rede própria, com --private)"}},
		Examples: []string{"brpanel notify add equipe --type discord --url https://discord.com/api/webhooks/123/exemplo --topics deploy_fail,backup_fail",
			"brpanel notify add celular --type ntfy --url https://ntfy.sh/meu-topico-secreto --apps loja",
			"printf '%s' 'senha-de-exemplo' | brpanel notify add email --type email --host smtp.example.com --user avisos@example.com --password-stdin --from avisos@example.com --to ana@example.com,bia@example.com"}},
	{Group: "Alertas", Name: "alerts list", Aliases: []string{"alerts"},
		Summary:  "Mostra os alertas ativos agora e os últimos já resolvidos (CPU, disco, memória, servidor sem contato, app reiniciando, certificado).",
		Examples: []string{"brpanel alerts", "brpanel alerts list --json"}},
	{Group: "Alertas", Name: "alerts rules", Summary: "Lista as regras de alerta (limite, duração, gravidade, canais) e se estão ligadas.", Examples: []string{"brpanel alerts rules"}},
	{Group: "Alertas", Name: "alerts rule-set", Args: "NOME", Min: 1,
		Summary: "Cria a regra NOME ou altera a que já tem esse nome (só muda o que você passar). Os avisos vão para os canais de notify list; sem --channels, para todos.",
		Flags: []Flag{{"kind", "threshold|disk_fill|offline|cert|restart_loop|oom", "tipo da regra (padrão threshold ao criar)"},
			{"target-kind", "host|app|db", "o que observar (padrão host)"}, {"target", "NOME", "só este servidor, app ou banco (padrão: todos)"},
			{"metric", "METRICA", "métrica de um limite, como cpu.used, cpu.steal, mem.avail_pct, swap.pct, fs.pct, psi.mem.full, mem.limit_pct"},
			{"label", "ROTULO", "ponto de montagem do disco (como /) quando a métrica é de disco"},
			{"op", ">|<", "dispara quando o valor fica acima (>) ou abaixo (<) do limite"},
			{"threshold", "NUMERO", "o limite (em %, ou horas em disk_fill, dias em cert, vezes em restart_loop)"},
			{"for", "SEGUNDOS", "quanto tempo o limite precisa ser passado antes de avisar"},
			{"severity", "warn|critical", "aviso (renotifica a cada 6 h) ou crítico (a cada 1 h)"},
			{"channels", "LISTA", "nomes de canais separados por vírgula (padrão: todos); use \"\" para voltar a todos"},
			{"enabled", "on|off", "liga ou desliga a regra"}},
		Examples: []string{"brpanel alerts rule-set cpu-loja --target-kind app --target loja --metric cpu --threshold 150 --for 300 --severity critical",
			"brpanel alerts rule-set \"CPU do servidor alta\" --threshold 80 --channels equipe"}},
	{Group: "Alertas", Name: "alerts rule-toggle", Args: "ID", Min: 1, Summary: "Liga ou desliga uma regra (o ID vem de alerts rules).", Examples: []string{"brpanel alerts rule-toggle 3"}},
	{Group: "Alertas", Name: "alerts defaults", Summary: "Recria as regras padrão que foram apagadas e volta as outras aos valores originais. Regras suas não mudam.", Examples: []string{"brpanel alerts defaults"}},

	{Group: "Notificações", Name: "notify test", Args: "NOME", Min: 1, Summary: "Envia uma mensagem de teste pelo canal e diz se chegou.", Examples: []string{"brpanel notify test equipe"}},
	{Group: "Notificações", Name: "notify remove", Aliases: []string{"notify delete"}, Args: "NOME", Min: 1, Danger: true, Summary: "Remove o canal.", Examples: []string{"brpanel notify remove equipe --yes"}},

	{Group: "Servidores", Name: "servers list", Aliases: []string{"servers"}, Summary: "Lista este servidor e os outros ligados ao painel (ligado ou sem contato, IP, processador, memória e disco) e os convites ainda não usados.", Examples: []string{"brpanel servers list"}},
	{Group: "Servidores", Name: "servers invite", Args: "NOME", Min: 1,
		Summary:  "Cria um convite de uso único (vale 1 hora) e mostra o comando para colar como root na VPS nova. O convite é um segredo: não o publique.",
		Examples: []string{"brpanel servers invite loja2"}},
	{Group: "Servidores", Name: "servers invite-revoke", Args: "NOME", Min: 1,
		Summary:  "Cancela o convite pendente do servidor NOME: o comando que ele gerou deixa de funcionar na hora. Não mexe em servidores já ligados.",
		Examples: []string{"brpanel servers invite-revoke loja2"}},
	{Group: "Servidores", Name: "servers remove", Aliases: []string{"servers delete"}, Args: "NOME", Min: 1, Danger: true,
		Summary: "Tira o servidor do painel: o acesso do agente dele é cortado na hora. Não apaga nada dentro da VPS.", Examples: []string{"brpanel servers remove loja2 --yes"}},
	{Group: "Servidores", Name: "servers drain", Args: "NOME", Min: 1, Danger: true,
		Flags:    []Flag{{"to", "SERVIDOR", "servidor de destino (padrão: o painel escolhe, a cada app, o com mais memória livre); local = este servidor"}},
		Summary:  "Move todas as apps do servidor para outro, uma de cada vez, e diz o que fica (bancos e apps que não podem mudar). Roda em segundo plano; o resultado de cada app aparece em brpanel events.",
		Examples: []string{"brpanel servers drain loja2 --yes", "brpanel servers drain loja2 --to local --yes"}},
	{Group: "Servidores", Name: "servers update", Args: "NOME", Min: 1,
		Summary:  "Atualiza o agente do servidor para a versão deste painel (o agente baixa, confere o SHA-256 e reinicia; as apps continuam rodando). Pode levar até 5 minutos.",
		Examples: []string{"brpanel servers update loja2"}},

	{Group: "Balanceamento", Name: "lb list", Aliases: []string{"lb"},
		Summary:  "Lista os grupos de balanceamento DNS entre servidores com membros, IPs públicos e estado de saúde.",
		Examples: []string{"brpanel lb list", "brpanel lb list --json"}},
	{Group: "Balanceamento", Name: "lb show", Args: "DOMINIO", Min: 1,
		Summary:  "Mostra os membros, IPs públicos, saúde e registros A no DNS de um domínio balanceado.",
		Examples: []string{"brpanel lb show api.example.com"}},
	{Group: "Balanceamento", Name: "lb add", Args: "DOMINIO APP", Min: 2,
		Summary:  "Adiciona um clone (com edge=node em outro servidor) ao balanceamento DNS do domínio, configurando o vhost dele sem tirar o domínio do líder.",
		Examples: []string{"brpanel lb add api.example.com api-srv2"}},
	{Group: "Balanceamento", Name: "lb remove", Args: "DOMINIO APP", Min: 2,
		Summary:  "Remove um membro do balanceamento DNS do domínio, apaga o vhost no servidor dele e tira seu IP do DNS (o líder só pode sair sozinho).",
		Examples: []string{"brpanel lb remove api.example.com api-srv2"}},

	{Group: "Backups no S3", Name: "backup-target list", Aliases: []string{"backup-target"}, Summary: "Lista os destinos S3 (AWS S3, MinIO, Backblaze B2, R2...) que recebem cópia dos backups. A chave secreta nunca aparece.", Examples: []string{"brpanel backup-target list"}},
	{Group: "Backups no S3", Name: "backup-target add", Args: "NOME", Min: 1,
		Summary: "Cria um destino S3. A chave secreta vem pela entrada padrão (--secret-stdin), nunca na linha de comando. Depois use backup-target test e backup-target use.",
		Flags: []Flag{{"endpoint", "ENDERECO", "servidor S3, como https://s3.us-east-1.amazonaws.com ou https://minio.example.com (obrigatório)"},
			{"bucket", "BUCKET", "nome do bucket (obrigatório)"}, {"access-key", "CHAVE", "chave de acesso (obrigatório)"},
			{"secret-stdin", "", "lê a chave secreta da entrada padrão (obrigatório)"}, {"region", "REGIAO", "região (padrão us-east-1)"},
			{"prefix", "PASTA", "pasta dentro do bucket, como painel/servidor1"}, {"keep", "N", "quantos backups manter por volume ou banco (1 a 365, padrão 14)"},
			{"path-style", "on|off", "endereço servidor/bucket (on, padrão: MinIO e servidores próprios) ou bucket.servidor (off: AWS S3)"}},
		Examples: []string{"printf '%s' 'chave-secreta-de-exemplo' | brpanel backup-target add nuvem --endpoint https://minio.example.com --bucket backups --access-key AKEXEMPLO --secret-stdin --keep 7"}},
	{Group: "Backups no S3", Name: "backup-target test", Args: "NOME", Min: 1, Summary: "Confere o acesso: lista o bucket, grava e apaga um arquivo pequeno.", Examples: []string{"brpanel backup-target test nuvem"}},
	{Group: "Backups no S3", Name: "backup-target remove", Aliases: []string{"backup-target delete"}, Args: "NOME", Min: 1, Danger: true,
		Summary: "Remove o destino. Apps e bancos que o usavam voltam a guardar backups só no servidor; os arquivos já enviados ficam no bucket.", Examples: []string{"brpanel backup-target remove nuvem --yes"}},
	{Group: "Backups no S3", Name: "backup-target use", Args: "DESTINO|off", Min: 1,
		Summary:  "Faz os próximos backups de uma app (volumes) ou de um banco também irem para o destino. Use off para voltar a só no servidor.",
		Flags:    []Flag{{"app", "NOME", "a aplicação"}, {"db", "NOME", "o banco de dados"}},
		Examples: []string{"brpanel backup-target use nuvem --app loja", "brpanel backup-target use nuvem --db pg", "brpanel backup-target use off --app loja"}},
	{Group: "Backups no S3", Name: "backup-target files",
		Summary:  "Lista os backups de uma app ou banco que estão no destino S3 (os mais novos primeiro).",
		Flags:    []Flag{{"app", "NOME", "a aplicação"}, {"db", "NOME", "o banco de dados"}},
		Examples: []string{"brpanel backup-target files --app loja", "brpanel backup-target files --db pg --json"}},
	{Group: "Backups no S3", Name: "backup-target fetch", Args: "ARQUIVO", Min: 1,
		Summary:  "Baixa um backup do S3 para a lista local de backups da app ou do banco; depois ele pode ser restaurado no painel. Veja os nomes com backup-target files.",
		Flags:    []Flag{{"app", "NOME", "a aplicação"}, {"db", "NOME", "o banco de dados"}},
		Examples: []string{"brpanel backup-target fetch uploads-20240101-000000.tar.gz --app loja", "brpanel backup-target fetch 20240101-000000.sql.gz --db pg"}},

	{Group: "Acesso remoto", Name: "login", Args: "[SERVIDOR]",
		Summary: "Conecta esta máquina a um painel remoto (IP ou domínio) com um token. Depois, todos os comandos passam a controlar esse servidor.",
		Flags: []Flag{{"token-stdin", "", "lê o token da entrada padrão (para scripts e agentes)"},
			{"allow-http", "", "aceita servidor sem SSL (o token viaja sem criptografia; evite fora de uma rede de confiança)"}},
		Examples: []string{"brpanel login painel.example.com", "printf '%s' 'brp_exemplo' | brpanel login painel.example.com --token-stdin"}},
	{Group: "Acesso remoto", Name: "logout", Summary: "Esquece o servidor remoto salvo; os comandos voltam a usar o socket local.", Examples: []string{"brpanel logout"}},
	{Group: "Acesso remoto", Name: "whoami", Summary: "Mostra qual servidor os comandos estão controlando (local ou remoto).", Examples: []string{"brpanel whoami"}},
	{Group: "Acesso remoto", Name: "tokens list", Aliases: []string{"tokens"}, Summary: "Lista os tokens de acesso remoto (o segredo nunca é mostrado de novo).", Examples: []string{"brpanel tokens list"}},
	{Group: "Acesso remoto", Name: "tokens create", Summary: "Cria um token para o brpanel login de outro computador. O segredo aparece só desta vez.",
		Flags:    []Flag{{"name", "NOME", "nome do token, ex.: notebook (obrigatório)"}},
		Examples: []string{"brpanel tokens create --name notebook"}},
	{Group: "Acesso remoto", Name: "tokens revoke", Aliases: []string{"tokens delete"}, Args: "ID", Min: 1, Danger: true,
		Summary: "Revoga um token: quem o usa perde o acesso na hora. O ID vem de tokens list.", Examples: []string{"brpanel tokens revoke 2 --yes"}},

	{Group: "Cache de builds", Name: "cache status", Aliases: []string{"cache"},
		Summary:  "Mostra quanto espaço o cache de pacotes dos builds (npm, pip, Go, Cargo...) ocupa, por ferramenta. O cache é um só para todas as apps.",
		Examples: []string{"brpanel cache status", "brpanel cache status --json"}},
	{Group: "Cache de builds", Name: "cache prune",
		Summary:  "Apaga do cache os pacotes que nenhum build usa há N dias (padrão 30). Recusa se houver deploy em andamento.",
		Flags:    []Flag{{"days", "DIAS", "sem uso há quantos dias (0 a 3650, padrão 30)"}},
		Examples: []string{"brpanel cache prune", "brpanel cache prune --days 7"}},
	{Group: "Cache de builds", Name: "cache clear", Danger: true,
		Summary:  "Esvazia todo o cache de pacotes. O próximo build de cada app baixa tudo de novo. Recusa se houver deploy em andamento.",
		Examples: []string{"brpanel cache clear --yes"}},

	{Group: "Docker", Name: "docker status", Aliases: []string{"docker"},
		Summary:  "Mostra se o Docker está instalado e rodando, a versão, os plugins buildx e compose, as contagens e os avisos. O Docker é opcional: serve para apps e bancos em contêiner.",
		Examples: []string{"brpanel docker status", "brpanel docker status --json"}},
	{Group: "Docker", Name: "docker install",
		Summary:  "Instala o Docker Engine com o script oficial da Docker (get.docker.com) e, se ele falhar, pelo repositório oficial conferindo a chave (Ubuntu, Debian, Fedora, RHEL, Rocky, AlmaLinux, CentOS; Amazon Linux pelo pacote dele). Se já houver um Docker respondendo, só confere versão e plugins e diz o que falta; nunca remove pacotes.",
		Flags:    []Flag{{"wait", "", "espera a instalação terminar e diz se deu certo"}},
		Examples: []string{"brpanel docker install --wait"}},
	{Group: "Docker", Name: "docker live-restore", Args: "on|off", Min: 1,
		Summary:  "Liga ou desliga o live-restore no daemon.json (com cópia de segurança) e recarrega o Docker sem parar nada. Ligado, reiniciar ou atualizar o Docker não derruba os contêineres.",
		Examples: []string{"brpanel docker live-restore on"}},
	{Group: "Docker", Name: "docker registry-list", Aliases: []string{"docker registries"},
		Summary:  "Lista os registros de imagens salvos (nome, servidor, usuário e quantos apps usam). A senha nunca é mostrada.",
		Examples: []string{"brpanel docker registry-list"}},
	{Group: "Docker", Name: "docker registry-add", Args: "NOME", Min: 1,
		Summary: "Salva o login de um registro de imagens (ghcr.io, docker.io, privado). A senha ou token é lida da entrada padrão e guardada criptografada.",
		Flags: []Flag{{"server", "HOST", "servidor do registro, só o host, ex.: ghcr.io (obrigatório)"}, {"user", "USUARIO", "usuário do registro (obrigatório)"},
			{"password-stdin", "", "lê a senha ou token da entrada padrão (obrigatório)"}},
		Examples: []string{"printf '%s' 'token-de-exemplo' | brpanel docker registry-add ghcr --server ghcr.io --user meu-usuario --password-stdin"}},
	{Group: "Docker", Name: "docker registry-remove", Args: "NOME", Min: 1, Danger: true,
		Summary: "Remove o login de um registro. Recusa se algum app ainda usa esse registro.", Examples: []string{"brpanel docker registry-remove ghcr --yes"}},
	{Group: "Docker", Name: "docker ps",
		Summary:  "Lista os contêineres do Docker (os do painel e os de fora), com estado, dono e portas publicadas. Portas marcadas PÚBLICA respondem para a internet inteira. Não mostra variáveis nem comandos.",
		Flags:    []Flag{{"all", "", "inclui os contêineres parados"}},
		Examples: []string{"brpanel docker ps", "brpanel docker ps --all --json"}},
	{Group: "Docker", Name: "docker images",
		Summary:  "Lista as imagens do Docker com tamanho e uso. As imagens brpanel/… são as versões dos apps usadas para reverter e nunca são limpas.",
		Examples: []string{"brpanel docker images"}},
	{Group: "Docker", Name: "docker df",
		Summary:  "Mostra quanto disco o Docker usa (imagens, volumes, cache de build), o espaço livre e a última limpeza. A medição fica guardada por 1 minuto.",
		Flags:    []Flag{{"refresh", "", "mede de novo agora (percorre o disco, pode demorar)"}},
		Examples: []string{"brpanel docker df"}},
	{Group: "Docker", Name: "docker prune", Danger: true,
		Summary: "Limpa o Docker pelo painel, preservando as versões dos apps e tudo que elas usam. Escolha o que limpar. Recusa enquanto houver deploy em andamento. Volumes só saem com --volumes e perdem dados.",
		Flags: []Flag{{"images", "", "imagens sem nome (restos de builds)"}, {"cache", "", "cache de build"}, {"containers", "", "contêineres parados do painel (nunca bancos)"},
			{"all-images", "", "também as imagens que nenhum contêiner usa"}, {"volumes", "", "volumes do Docker que ninguém usa (apps do painel ficam de fora; perde dados)"}},
		Examples: []string{"brpanel docker prune --images --cache --yes", "brpanel docker prune --all-images --containers --yes"}},
	{Group: "Avançado", Name: "raw", Args: "GET|POST CAMINHO [campo=valor ...]", Min: 2,
		Summary:  "Último recurso: chama uma rota do painel diretamente (POST leva campos de formulário). Prefira os comandos acima.",
		Examples: []string{"brpanel raw GET /api/overview", "brpanel raw POST /apps/loja/restart"}},
}

// byName finds a command by canonical name or alias.
func byName(name string) *Cmd {
	for i := range Catalog {
		c := &Catalog[i]
		if c.Name == name {
			return c
		}
		for _, a := range c.Aliases {
			if a == name {
				return c
			}
		}
	}
	return nil
}

// Names lists every canonical command name.
func Names() []string {
	out := make([]string, len(Catalog))
	for i, c := range Catalog {
		out[i] = c.Name
	}
	return out
}

// Group is a run of commands under one heading.
type Group struct {
	Name string
	Cmds []Cmd
}

// Groups returns the catalog split by group, in order, for the panel page.
func Groups() []Group {
	var out []Group
	for _, c := range Catalog {
		if n := len(out); n == 0 || out[n-1].Name != c.Group {
			out = append(out, Group{Name: c.Group})
		}
		out[len(out)-1].Cmds = append(out[len(out)-1].Cmds, c)
	}
	return out
}

// firstWord maps the words people (and small models) naturally write to the canonical ones.
var firstWord = map[string]string{
	"app": "apps", "application": "apps", "aplicacao": "apps", "aplicacoes": "apps", "aplicação": "apps", "aplicações": "apps",
	"db": "dbs", "database": "dbs", "databases": "dbs", "banco": "dbs", "bancos": "dbs",
	"project": "projects", "projeto": "projects", "projetos": "projects",
	"event": "events", "evento": "events", "eventos": "events",
	"alert": "alerts", "alerta": "alerts", "alertas": "alerts",
	"backup-targets": "backup-target", "s3": "backup-target", "token": "tokens", "notification": "notify", "notifications": "notify", "notificacao": "notify", "notificacoes": "notify", "aviso": "notify", "avisos": "notify", "entrar": "login", "sair": "logout", "server": "servers", "servidor": "servers", "servidores": "servers", "template": "templates", "modelo": "templates", "modelos": "templates",
	"ajuda": "help", "--help": "help", "-h": "help", "-help": "help", "guia": "guide",
}

var verbWord = map[string]string{
	"ls": "list", "listar": "list", "all": "list",
	"info": "show", "get": "show", "ver": "show", "view": "show", "describe": "show",
	"new": "create", "add": "create", "criar": "create",
	"instalar": "install", "revogar": "revoke", "remove": "delete", "rm": "delete", "del": "delete", "excluir": "delete", "destroy": "delete",
	"redeploy": "deploy", "publish": "deploy", "log": "logs",
	"envs": "env", "variables": "env", "vars": "env",
	"domain-rm": "domain-remove", "auth-rm": "auth-remove",
	"edit": "set", "update": "set", "config": "set",
}

// resolve turns the leading words of args into a command. It tolerates plural/singular, synonyms and
// a space instead of a hyphen ("apps env set" = "apps env-set"). rest is what is left for the parser.
func resolve(args []string) (c *Cmd, rest []string) {
	low := make([]string, 0, len(args))
	for _, a := range args {
		low = append(low, strings.ToLower(a))
	}
	if len(low) == 0 {
		return nil, args
	}
	w := []string{low[0]}
	if n, ok := firstWord[w[0]]; ok {
		w[0] = n
	}
	alts := func(i int) []string { // the word as typed, then its canonical synonym
		if i >= len(low) {
			return nil
		}
		a := []string{low[i]}
		if n, ok := verbWord[low[i]]; ok {
			a = append(a, n)
		}
		return a
	}
	try := func(name string, used int) bool {
		if cmd := byName(name); cmd != nil {
			c, rest = cmd, args[used:]
			return true
		}
		return false
	}
	for _, v2 := range alts(1) {
		for _, v3 := range alts(2) {
			if try(w[0]+" "+v2+"-"+v3, 3) {
				return
			}
		}
	}
	for _, v2 := range alts(1) {
		if try(w[0]+" "+v2, 2) {
			return
		}
	}
	if try(w[0], 1) {
		return
	}
	// "dbs" alone is "dbs list"; the bare "apps" too.
	if w[0] == "apps" && try("apps list", 1) {
		return
	}
	return nil, args
}
