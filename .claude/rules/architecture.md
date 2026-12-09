# Arquitetura e dependências entre pacotes

Layout Go padrão: `cmd/brpanel` (entrada) → `internal/*` (toda a lógica, não importável de fora) → `web/` (templates e estáticos embutidos).

Direção das dependências (só para a direita/baixo; nunca o contrário):

```
cmd/brpanel → server, store, cli, secretbox      cmd/brpanel-cli → cli (só a CLI; compila em Windows/macOS)
server      → ai, alerts, auth, autoscale, buildcache, cli, monorepo, templates, cloudflare, mailserver, mailcheck, nodeenv, dbengine, deploy, detect, githubapp, monitor, nginx, settings, store, sysinfo, systemd, validate, volume, docker, execx, notify, s3, cron, secretbox, sshinstall, web
deploy      → templates, buildcache, cloudflare, nodeenv, dbengine, detect, execx, githubapp, nginx, node, settings, store, sysinfo, systemd, validate, volume, docker, cron
node        → mailcheck, execx, systemd, sysinfo, detect, volume, nodeenv, buildcache, nginx   (nunca store, settings, deploy nem server)
cluster     → node (+ yamux)           agent → cluster, node, validate, docker, detect, nginx (+ yamux)   cmd/brpanel → agent (modo `brpanel agent`)
server      → cluster, node            (o resto da linha de server acima continua valendo)
monitor     → store, sysinfo, systemd, docker, node
dbengine    → execx, settings, store, systemd, validate, docker, node   (node: bancos em outro servidor, ADR 0010; nunca agent, cluster nem server — só os testes importam agent)
autoscale   → store
alerts      → store, notify   (lê métricas por uma interface `Source`; nunca importa server, deploy nem settings)
nginx       → execx, validate           store → settings, secretbox     settings → ai, cloudflare, githubapp, nodeenv, validate
docker      → execx, validate          (nunca importa store, settings nem deploy: recebe valores simples)
ai          → cli (só o catálogo)
systemd     → sysinfo                  detect → validate
volume      → biblioteca padrão
folhas      : auth, buildcache, cli (+ skills), monorepo, templates, cloudflare, mailcheck, nodeenv, execx, githubapp, sysinfo, validate, volume, secretbox, notify, s3, cron
mailserver  → validate   (fala com o Stalwart só por endereço interno; mailservertest é só de testes)
```

- `server` é a única camada HTTP; não coloque regra de negócio nela. Se um handler precisa de mais que validar → chamar → renderizar, mova a lógica para o pacote de domínio.
- Pacotes de `internal/` nunca importam `server`. Ciclos indicam que algo está no pacote errado.
- `ai` (assistente) só usa a biblioteca padrão e `cli.Catalog`: as ferramentas do modelo são os comandos da CLI, executados por `server` dentro do processo pelas mesmas rotas. Comando novo na CLI = decidir em `ai/tools.go` se é livre, exige confirmação ou fica retido (o teste falha se faltar). Quem altera o servidor nunca roda sem a aprovação do usuário. Ferramentas que não são comandos da CLI (ler arquivo do app, sondar a porta, DNS, detectar repositório) vivem em `server/aitools.go`, são **só de leitura** (nunca `Confirm`) e precisam estar citadas no prompt de `ai/prompt.go` (o teste confere); o `ai` continua sem importar `store` nem `deploy`. A descoberta com IA (`ai.Detect`) só preenche o formulário.
- Configuração vive no SQLite (`internal/settings` + `store`). **Não crie variáveis de ambiente** nem novas flags além de `-addr`/`-data`.
- Docker (ADR 0008): `docker` (cliente do Engine) só recebe valores simples (caminho do socket, credenciais de registro como `docker.Auth`) e nunca importa `store`, `settings` nem `deploy`. `notify` e `s3` só são usados por `server`; `deploy` e `dbengine` recebem o envio ao S3 como função injetada. Segredos novos no banco (senha de registro, canais, chaves S3) passam por `secretbox`; `docker` já existe (cliente, daemon falso em `docker/dockertest` e testes com daemon real); `notify`, `s3` e `cron` já existem e são importados só por `server` (e `cron` também por `deploy`). Testes que precisam de Docker usam `dockertest.RequireDaemon` (pulam sem daemon) e só as imagens `mirror.gcr.io/library/alpine:3.20` e `public.ecr.aws/docker/library/nginx:alpine`.
- `cli` só usa a biblioteca padrão e conversa com o painel por HTTP sobre o socket: nunca importe `store`/`deploy` nela. Comando novo = uma entrada em `cli.Catalog` + um handler em `cli/commands.go`; o teste do catálogo falha se faltar um dos dois ou se o exemplo não passar no parser.
- Vários servidores (ADR 0010, em implementação): `node` (interface `Node` + `node.Local` sobre `execx`, `systemd`, `sysinfo` e `detect`; `node.Remote` é o mesmo contrato por HTTP no túnel) é por onde `deploy`, `dbengine` e `monitor` passam a tocar o sistema; `deploy` escolhe o servidor da app por `Deployer.serverFor` (`App.Node`; `Deployer.Servers` vem do `server`). `cluster` (CA, certificados, convites, listener e túnel yamux, `Hub.OnConnect`) é importado só por `server` e `agent`; `agent` expõe `node.Local` por HTTP sobre o túnel atrás da `Policy` e só é importado por `cmd/brpanel` (o agente é o modo `brpanel agent` do mesmo binário, instalado como `/usr/local/bin/brpanel-agent`). Nenhum deles importa `store`, `settings` nem `server`; o agente não tem SQLite. Rota nova do agente = constante e tipos em `node/wire.go` + método no `Node` (Local e Remote) + rota em `agent/handler.go` com a validação na `Policy` (`agent/policy.go`) e teste com entradas maliciosas. A rede WireGuard (estrela, `10.77.0.0/24`) é configurada por `server/wireguard.go` pelo `Node.WireGuard`.
- Interface (ADR 0009): `frontend/` é um projeto Next.js à parte; o Go só serve o resultado em `web/app/` (embutido, na raiz) e nunca importa nada de lá. A regra de negócio continua nos handlers de `server`, que respondem JSON quando o pedido traz `Accept: application/json` (`render` só monta esse JSON; não há página renderizada no servidor).
- Mudança de comportamento observável (rota, campo de formulário, tela) → atualize README e `docs/` no mesmo commit.
