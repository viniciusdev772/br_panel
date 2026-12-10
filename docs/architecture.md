# Arquitetura

O BR Panel é um único binário Go (`cmd/brpanel`) que gerencia aplicações como **serviços systemd** (o padrão) e, opcionalmente por app, como **contêineres Docker** ([ADR 0008](adr/0008-docker-e-systemd.md), em implementação por pacotes). O estado fica em um banco SQLite; a interface é uma exportação estática do Next.js (HeroUI, Tailwind) construída em `frontend/`, embutida no binário em `web/app/` e servida na raiz, falando só JSON com os mesmos handlers da CLI ([ADR 0009](adr/0009-interface-nextjs-estatica.md)); cada página HTML tem a própria CSP, calculada pelos hashes dos scripts do Next; o suporte a vários servidores com um agente está descrito na [ADR 0010](adr/0010-varios-servidores.md).

## Pacotes

| Pacote | Responsabilidade |
|---|---|
| `cmd/brpanel` | Flags (`-addr`, `-data`), diretórios, abertura do banco, ciclo de vida |
| `internal/server` | Camada HTTP: rotas, serviço da interface (`appui.go`), API JSON, setup inicial, login, apps, monitoramento, webhook |
| `internal/deploy` | Pipeline de deploy: git → detecção → build → unit → Nginx/SSL; layout em disco; escolha de porta |
| `internal/detect` | Detecta Node, Go, Rust, Python, Ruby, PHP e estáticos; lê `Procfile` e `brpanel.json`; `PlanDockerfile` gera o Dockerfile da origem Docker automática; `Classify` (monorepo declarado ou código na raiz com outras partes publicáveis em subpastas) e `EnvVars` (variáveis lidas pelo código e pelo `.env.example`) |
| `internal/dbengine` | Bancos de dados: motores (Postgres, MySQL/MariaDB, MongoDB, Redis), provisionamento, backups, dados, referências `${{db.VAR}}` |
| `internal/volume` | Volumes das aplicações: `tar.gz` (criar e extrair, com opção de manter uid/gid numéricos para apps Docker) e arquivos de backup, sem programa externo |
| `internal/nginx` | Vhosts reverse-proxy, `nginx -t` com rollback, certbot (webroot); folha (`execx`, `validate`) |
| `internal/systemd` | Renderiza units; `systemctl`, `journalctl`; status do serviço |
| `internal/monitor` | Coleta de métricas a cada 15 s (servidor, apps, bancos, contêineres, outros servidores) → pontos em camadas no SQLite; nomes e unidades em `names.go` |
| `internal/alerts` | Regras de alerta (15 padrão), avaliador a cada 30 s, estado (dispara, repete, resolve) e histórico; lê as métricas por uma interface `Source` e envia por `notify` (só `store` e `notify`) |
| `internal/sysinfo` | Leitura de cgroup v2 e `/proc` (RAM, carga, disco, uptime) |
| `internal/cloudflare` | Registro DNS A do domínio da app via API Token da Cloudflare (só biblioteca padrão) |
| `internal/mailserver` | Servidor de e-mail do modelo Stalwart: configura e lê o servidor pela API de gestão (só por endereço interno), caixas e registros de DNS (usa só `validate`) |
| `internal/mailcheck` | Diagnóstico de e-mail (DNS, PTR, SPF/DKIM/DMARC, TLS, MTA-STS, porta 25 de saída), em linguagem simples; folha (só biblioteca padrão), com resolvedor e discagem injetados |
| `internal/monorepo` | Monorepo: quais apps um push afeta (`Affected`, glob com `**` e `!`, arquivos globais da raiz) e a lista de arquivos alterados de um push (`ChangedPaths`); só biblioteca padrão |
| `internal/buildcache` | Cache de pacotes dos builds em `<data>/cache` (npm, pnpm, Yarn, Bun, pip, Go, Cargo, Composer): variáveis de ambiente, tamanhos, limpeza por idade e total (só biblioteca padrão) |
| `internal/nodeenv` | Instala o Node.js com o nvm (versão fixa) em `<data>/nvm` e liga node/npm/npx em `/usr/local/bin` |
| `internal/githubapp` | Assinatura de webhooks, JWT de App, token de instalação por repositório, criação do App pelo fluxo de manifest |
| `internal/settings` | Configuração guardada no banco (inclui as chaves `docker_*`), validação, Argon2id |
| `internal/store` | SQLite: apps, projetos (grupos de apps e bancos), configurações, métricas; migrações |
| `internal/auth` | Sessões, CSRF, bloqueio por IP, `ClientIP`/`IsHTTPS` |
| `internal/validate` | Validadores de entrada (nome, repositório, branch, domínio, env…) e os do Docker (`docker.go`: imagem, nome de contêiner e rede, capabilities, montagens, comando, origem de bind, sub-rede) |
| `internal/execx` | Execução de comandos do host com log; `RunOpts` (diretório, ambiente explícito, stdin e saída capturada) |
| `internal/cron` | Lê agendas cron de cinco campos (e @daily…) e calcula a próxima batida em horário de parede, com salto e volta do horário de verão tratados; só biblioteca padrão |
| `internal/secretbox` | Sela segredos guardados no banco (senha de registro, canais de notificação, chaves S3) com AES-256-GCM; chave em `<data>/secret.key` (0600); só biblioteca padrão |
| `internal/docker` | Cliente do Docker Engine: API REST sobre o socket unix (só `net/http`; versão negociada `min(daemon, 1.44)`, recusa abaixo de 1.41), contêineres, logs (demux e remontagem de linhas), stats e leitura direta do cgroup (v1 e v2), exec (mata o processo pelo PID host ao cancelar), eventos, imagens (pull com erro em banda, `ExportImage`/`ImportImage` em fluxo e `ImageMeta`), redes, volumes, uso de disco; CLI só para `buildx build` e `docker compose` (sanitizador de arquivos compose por lista de permitidos em `composesan.go`; ambiente em lista branca, segredos fora do argv, `DOCKER_CONFIG` descartável com um registro). Recebe valores simples e nunca importa `store`, `settings` nem `deploy` |
| `internal/docker/dockertest` | Só para testes: daemon falso do Engine (API em memória num socket unix) e os auxiliares dos testes com daemon real (`RequireDaemon`, `RealImage`, `Cleanup`, `FreePort`) |
| `internal/node` | O servidor onde uma app roda ([ADR 0010](adr/0010-varios-servidores.md)): interface `Node` (systemctl, journal, arquivos, pastas, porta aberta, estatísticas, `Exec` com saída em tempo real, usuário das apps, detecção do código, rede WireGuard) e capacidades opcionais (`Packager`, `Edge`, `DockerCLI`, `DockerImages`, `Storage`, `Sampler`, `Firewaller`…); `node.Local` repassa para `execx`, `systemd`, `sysinfo`, `detect` e `nginx`. `node.Remote` é o mesmo contrato por HTTP dentro do túnel (`wire.go`). O runtime systemd do `deploy` passa por `Deployer.serverFor(app)`, que devolve o servidor da app (`App.Node`) |
| `internal/cluster` | CA própria, listener TLS dos agentes, convite (`/join`) e túnel yamux (`/tunnel`); `Hub.Node(nome)` devolve o `node.Remote` do servidor e `Hub.OnConnect` avisa o painel quando um túnel abre |
| `internal/agent` | O agente dos outros servidores (modo `brpanel agent` do mesmo binário): serve um `node.Local` pelo túnel atrás da `Policy` (units `brpanel*`, arquivos e comandos só nas pastas do painel, comandos só com o usuário das apps, WireGuard só em 10.77.0.0/24, rotas tipadas de borda `/v1/nginx/*` revalidando cada campo com `validate`) |
| `web` | A interface embutida (`go:embed`): `web/app` é a exportação estática de `frontend/` (`make ui`) |

### Dependências permitidas

```mermaid
graph LR
  cmd[cmd/brpanel] --> server
  cmd --> store
  server --> cron & cloudflare & nodeenv & dbengine & deploy & monitor & auth & settings & store & githubapp & nginx & detect & systemd & sysinfo & validate & volume & web
  server --> docker & notify & s3 & secretbox & alerts
  deploy --> cron & cloudflare & nodeenv & detect & nginx & githubapp & settings & store & systemd & validate & execx & dbengine & volume
  deploy --> docker
  deploy --> node
  node --> execx & systemd & sysinfo & detect & volume & nodeenv & buildcache & nginx
  server --> cluster & node
  cluster --> node
  agent --> cluster & node & validate & docker & detect & nginx
  cmd --> agent & secretbox
  dbengine --> settings & store & systemd & validate & execx & docker
  monitor --> store & sysinfo & systemd & node
  alerts --> store & notify
  monitor --> docker
  nginx --> execx & validate
  volume --> stdlib[Biblioteca padrão]
  store --> settings
  store --> secretbox
  settings --> cloudflare & githubapp & validate
  systemd --> sysinfo
  detect --> validate
  docker --> execx & validate
```

`docker` e `secretbox` são importados por `server`, `deploy`, `dbengine`, `monitor` (só `docker`) e `store` (só `secretbox`); `cron` por `server` e `deploy`. `docker` nunca importa `store`, `settings` nem `deploy`; `notify` e `s3` só são usados por `server`, e `deploy`/`dbengine` recebem o envio ao S3 como função injetada ([ADR 0008](adr/0008-docker-e-systemd.md)).

Pacotes de `internal/` nunca importam `server`. A regra completa está em `.claude/rules/architecture.md`.

## Fluxos

### Primeiro início
1. `server.New` carrega as configurações; sem hash de admin, `configured=false`.
2. `announceSetup` gera um token de uso único (log + `<data>/setup_token`).
3. O middleware `gate` redireciona tudo que não é a interface (páginas e arquivos públicos) nem a sessão para `/setup/`; o link do log é `/setup/?code=…`, que a tela de setup lê e tira do endereço. O formulário exige o token, cria o admin e as configurações iniciais, apaga o token e abre a sessão.

### Deploy (`deploy.Deployer.Start`)
`BeginDeploy` (compare-and-set no SQLite) → `git clone/fetch --depth 1` (com token do GitHub App só para o git, se houver) → `autoConfigure` (apenas se o comando de início está vazio; grava build/start/porta detectados) → build via `sh -c` → env file + unit → `systemctl daemon-reload/enable/restart` → DNS na Cloudflare (se há token) → vhost Nginx e certificado (se há domínio) → `FinishDeploy`. Um push durante o deploy marca "pendente" e dispara mais um deploy ao final.

### Runtime do app (`deploy/backend.go`)
O que depende de *como o app roda* fica atrás da interface `backend` (`build`, `activate`, `scale`, `restart`, `control`, `status`, `logs`, `remove`, `published`), com uma implementação por runtime: `systemdBackend` (`systemd_backend.go`, o código de sempre) e `dockerBackend` (`docker_backend.go`: build por imagem pronta, ativação blue/green por bloco de portas, escala, reinício, logs, remoção; `docker_run.go` monta o contêiner endurecido e as montagens; `docker_gate.go` é o portão de saúde que sonda o IP do contêiner; `docker_reconcile.go` reconcilia os contêineres por labels ao iniciar; `docker_compose.go` roda apps Docker Compose (arquivo conferido por `docker.SanitizeCompose`, modelo por versão, `up --wait`, volta ao modelo anterior se falhar); `releases.go` cuida de credenciais, retenção e do retrato de cada versão). Fluxo de um deploy Docker: `deploy()` (sem git para `image`) → `BeginRelease` → `build` (pull + tag `brpanel/<app>:rN`) → `activate` (contêineres no bloco ocioso → portão → `ActivateRelease` → vhost do Nginx → escoamento → remove os antigos → retenção). `Deployer.backendFor(app)` escolhe pelo `store.App.Runtime` (`""` = systemd; imutável depois da criação). Fora do pacote `deploy`, ninguém chama `systemd.*` para apps: `server` usa a fachada `Deployer.Status/State/Logs/Control/Restart/Scale/StopForMaintenance/StartAfter/Exec`. Cada app tem um mutex (`lockApp`) que serializa ativação, escala, reinício e controle; `Scale` recusa enquanto um deploy segura o app.

Portas: `App.Port` é o início da reserva; `Slots()` portas por app (réplicas, ou o máximo do autoscale; apps Docker blue/green reservam o dobro). `port_off` e `active_n` guardam o bloco vivo, `InstancePort(k)` dá a porta de cada instância e `ReservedRanges()` alimenta `PortConflict`, `PickPortRange` e `UsedPorts`. As portas são **por servidor**: `UsedPortsOn(node)`, `PickPortRangeOn(node, …)` e `PortConflict` só comparam apps e bancos do mesmo servidor.

### App em outro servidor (`deploy/remote.go`, [ADR 0010](adr/0010-varios-servidores.md), [ADR 0011](adr/0011-borda-por-servidor-e-imagem-pronta.md))
`App.Node` (coluna `apps.node`, `""` = este servidor) escolhe a máquina; `Deployer.Servers` (posto por `server` a partir do `cluster.Hub`) devolve o `node.Node` dela, ou um servidor "sem contato" quando não há túnel. Funcionam apps systemd, Docker (imagem, Dockerfile e automática; o compose segue só neste servidor), modelos (menos os que criam banco junto) e armazenamento (pastas guardadas, arquivos montados, via `node.Storage`, `deploy/volumes_remote.go`). Bancos (PostgreSQL, MariaDB, Redis e MongoDB, systemd ou contêiner) também podem rodar em outro servidor (`databases.node`; muda por `POST /databases/{name}/move`, `server/dbmove.go`, `dbengine/move.go`): `Manager.Servers` devolve o `node.Node`, o motor é instalado pela rota tipada `/v1/packages`, `initdb`/configuração/clientes rodam por `Exec` como o usuário dos bancos, o banco escuta no IP WireGuard e os backups continuam em arquivos no painel (`dbengine/remote.go`, `dbengine/manager_remote.go`, ADR 0010). `deployRemote`: `EnsureUser` (usuário das apps, obrigatório) → `MkdirAll` da pasta da app → `git clone/fetch` por `Exec` como o usuário das apps (o token do GitHub vai só ao git, por `GIT_CONFIG_*` no ambiente, dentro do túnel) → `Project` (pasta do monorepo sem atalhos + detecção e programas que faltam **lá**) → build `sh -c` por `Exec` com o cache de pacotes do próprio servidor (`/v1/cache`) e o atalho do lockfile, instalando Node/Python/Go antes por `/v1/runtime` quando faltam → env + units gravados lá (`HOST` = IP WireGuard do servidor enquanto o vhost do painel carrega o tráfego, ou `127.0.0.1` depois que a borda do servidor assumiu com `App.Edge = "node"`) → `systemctl` lá → vhost Nginx e SSL. Quando `App.Edge` é `""` ou `"panel"`, o vhost fica no servidor principal com upstreams `10.77.0.N:porta` (`Deployer.site`). Quando `App.Edge = "node"` (`deploy/edge.go`), o painel garante `nginx`/`certbot` lá (`/v1/packages`; a instalação segura o início de serviços com um `policy-rc.d` temporário, tira o site padrão da distro e só liga o nginx depois de `nginx -t`), aplica o vhost pelo agente (`/v1/nginx/apply`), aponta o registro DNS A para o IP público do servidor (via `Deployer.EnsureDNS`; sem integração de DNS, escreve no log o registro A manual), pede o certificado lá (`/v1/nginx/cert`, sem derrubar o deploy se falhar) e **só então** remove o vhost antigo do painel (`leavePanelEdge`). Até esse ponto (`Deployer.viaPanel`: o vhost do painel ainda existe) a app continua alcançável pela rede privada, então uma instalação ou um `NginxApply` que falha deixa o domínio no painel, também na versão que o deploy restaura. Contêineres de outro servidor publicam a porta no IP WireGuard (quando ele vale) e sempre em `127.0.0.1` (`publishIPs`), e os dois vhosts os alcançam durante a troca nos dois sentidos; instâncias systemd ficam no IP WireGuard durante a troca (o vhost do servidor aponta para lá) e, depois do publish, `moveToNodeEdge` remove o vhost do painel e as reinicia em `127.0.0.1`. Voltar para `"panel"` reaponta o DNS para o principal e remove o vhost remoto (`/v1/nginx/remove`). O vhost só gera `listen [::]` onde a máquina do nginx tem IPv6 (`nginx.HasIPv6`, `Manager.IPv6`). A verificação de porta depois do deploy (`verifyRemotePorts`) pergunta ao servidor se a instância responde e, quando a borda está no painel, confere se este servidor a alcança pela rede privada. Tarefas agendadas de uma app remota também rodam lá por `Exec`.

### Rede privada entre servidores (`server/wireguard.go`, `node/wireguard.go`)
Estrela: este servidor é o centro em `10.77.0.1/24`, escutando na porta UDP `wg_port` (padrão 51820); cada outro servidor recebe `10.77.0.N` ao entrar (`Store.AssignWGIP`, colunas `nodes.wg_ip`/`wg_pubkey`) e só conhece o centro, com `PersistentKeepalive` (funciona atrás de NAT, como o agente) e `AllowedIPs = 10.77.0.0/24`. Quando o túnel de um agente abre (`Hub.OnConnect`), `syncWireGuard` pede a chave pública deste servidor, configura o outro pelo agente (`PathWireGuard`; o destino vai como `:porta` e o agente completa com o endereço por onde alcança o painel) e reescreve os pares daqui; remover o servidor o tira da lista. Em cada máquina `node.Local.WireGuard` instala `wireguard-tools` com apt quando falta, gera a chave com `wg genkey` em `/etc/wireguard/brpanel.key` (0600, nunca sai da máquina), grava `/etc/wireguard/brpanel.conf` (0600) e ativa `wg-quick@brpanel`; se só os pares mudaram, troca com `wg syncconf` sem derrubar os túneis.

Banco (migração 11): colunas `runtime`, `docker`, `port_off`, `active_n`, `active_release` em `apps`; `runtime`, `image` em `databases`; `topic`, `level` em `events`; tabelas `releases` (histórico de releases, ambiente selado com `secretbox`) e `registries` (senha selada). `Store.AddEventT` grava o evento com tópico/nível e avisa os assinantes de `Store.Subscribe` (fila própria por assinante, nunca bloqueia).

### Webhook do GitHub
`POST /webhooks/github` → confere `X-Hub-Signature-256` → evento `push` em `refs/heads/<branch>` → apps com deploy automático cujo repositório (sem diferenciar maiúsculas) e branch coincidem → `Deployer.Start`.

### Banco de dados (`dbengine.Manager`)
`Create` valida o nome (apps e bancos compartilham o namespace), exige o motor instalado, cria o usuário de serviço, escolhe uma
porta livre e grava o registro (`provisioning`); em segundo plano: diretórios → `initdb`/`mariadb-install-db` (como o usuário do
banco) → arquivos de configuração → unit `brpaneldb-<nome>.service` → `systemctl enable/restart` → espera a porta → cria banco e
usuário (`postStart`) → `ready`. Segredos nunca vão em argv (variáveis de ambiente `PGPASSWORD`/`MYSQL_PWD`/`REDISCLI_AUTH` ou arquivos 0600
temporários). Cada motor implementa a interface `engine` (`locate`, `init`, `configure`, `execStart`, `postStart`, `url`, `backup`,
`restore`, `setPassword`, `tables`, `preview`).

Um banco com `Runtime == docker` (os quatro motores) segue o mesmo caminho, mas `doProvision` chama `dockerProvision` (`dbengine/dockerdb.go`): imagem → uid da imagem → configuração → rede `brpanel-db-<nome>` → contêiner `brpaneldb-<nome>` → saudável → `postStart`. As operações sobre um banco no ar passam pela interface `dbOps` (`hostOps` roda os clientes do servidor, `dockerOps` os roda por `docker exec` com o `runner.ct`); `Manager.State/Status/Logs` escondem o runtime de `server`, canvas e CLI.

`ResolveFor(valor, bancos, Target)` resolve `${{db.VAR}}` para o runtime de quem lê (processo do host ou contêiner; `Resolve` é o alvo zero). `hostfwd.go` cria, por banco systemd citado por um app em contêiner, a rede Docker `brpanel-hostdb-<banco>` (`/29` de um bloco privado persistido em `docker_host_subnet`) e o repasse `brpanelfwdh-<banco>` no gateway; `Deployer.dockerDBContext` (`deploy/docker_net.go`) devolve as redes a juntar e os gateways antes de montar o ambiente do contêiner. Detalhes e tabela de alcance em [referencia-tecnica.md](referencia-tecnica.md).

### Opções do Nginx por aplicação (`store.Web`, `nginx`, `deploy.ApplySite`)

A aba **Site** grava `store.Web` (JSON na coluna `apps.web`, separado do formulário da aplicação: `UpdateConfig` não o toca; `SetWeb` o salva). `siteFor` copia as opções para `nginx.Site`, e `renderVhost` gera um conjunto de blocos `server` por domínio (principal, extras e redirecionamentos), cada um com o próprio `ssl_certificate`; o grupo `upstream` e a zona de limite ficam uma vez só no topo. Domínios sem certificado servem em HTTP e `Ensure` emite os que faltam um a um (falha em um não impede os outros). Um redirecionamento aponta para `https` só quando o destino já tem certificado.

Senha: `server` ganha `auth_basic` com o arquivo `brpanel-<app>.htpasswd` (bcrypt `$2y$`, gerado por `nginx.HashPassword`); o local do desafio ACME tem `auth_basic off`. Manutenção: `error_page 503` para um local nomeado que serve `brpanel-<app>.maintenance.html` (título e texto escapados) e `location / { return 503; }`; com ela ligada a senha é dispensada. Os dois arquivos ficam ao lado do vhost e são regravados ou removidos junto com ele. `ApplySite` só recarrega o vhost (rápido) e, ao adicionar domínio, roda `Ensure` em segundo plano com o log na aba Logs; antes de salvar no banco o vhost novo passa por `nginx -t`, então uma configuração recusada nunca é guardada.

### Armazenamento das aplicações (`deploy.prepareMounts`)

Na aba **Armazenamento** da aplicação: o tipo `volume` é uma pasta gerenciada pelo painel em `<data>/volumes/<app>/<nome>` (dono: usuário das apps), `bind` aponta para uma pasta que já existe no servidor e `file` guarda um texto no banco e o grava em arquivo montado **somente leitura** (`<data>/files/<app>/<id>`, 0600). Tudo valida em `internal/validate` (nome; destino relativo ou absoluto; caminhos proibidos no destino e no `bind`: `/etc`, `/proc`, `/sys`, `/dev`, `/boot`, `/root`, `/run`, o diretório de dados e, no destino, `/usr` e outros).

Antes de escrever as units, `prepareMounts` valida as linhas de novo, cria as pastas de cada volume, grava os arquivos do tipo `file` e cria o destino de cada montagem (dentro da pasta do código quando relativo). Cada instância recebe as mesmas linhas `BindPaths=`/`BindReadOnlyPaths=` e a variável `VOLUME_<NOME>` com o caminho real; as instâncias compartilham a mesma pasta; `Scale` refaz a preparação antes de subir instâncias novas. Remover a montagem não apaga a pasta; excluir a aplicação apaga volumes, arquivos e backups, com confirmação na tela.

Backups de volume (mesmo padrão dos bancos): **agora** ou agenda (desligado/diário/semanal, goroutine `RunVolumeScheduler` no `server.Run`) escrevem `<data>/backups/volumes/<app>/<volume>-AAAA-MM-DD-hhmmss.tar.gz` — os 7 mais recentes de cada volume permanecem. Uma `restauração` descompacta em uma pasta temporária, recusa entradas que tentam sair da pasta (`../`, caminhos absolutos, links duros, dispositivos e um link plantado pelo próprio app), para as instâncias, troca a pasta e as inicia de novo.

### Monorepo (`RootDir`, `WatchPaths`)

Vários apps do painel podem apontar para o mesmo repositório; cada um tem `store.App.RootDir` (pasta dentro do repositório, validada por `validate.RootDir`: relativa, sem `..`, sem `.git`, só `[A-Za-z0-9._-]` e barras) e `WatchPaths` (padrões extras, `validate.WatchPaths`). Vazio mantém o comportamento de sempre.

**Deploy.** Cada app clona o repositório inteiro (`--depth 1`) em `apps/<app>/src`; depois do checkout, `checkProjectDir` confirma que a pasta existe, é um diretório e que **nenhum trecho do caminho é link simbólico** (o repositório não é confiável e o painel age como root ao criar pontos de montagem). `ProjectDir(a)` (`src/<RootDir>`) é o diretório de trabalho do build (`sh -c`), da detecção (`detect.DetectApp`), das montagens de armazenamento (destinos relativos) e do `WorkingDirectory=` da unit. Os deploys de apps com `RootDir` do mesmo repositório rodam **um de cada vez** (`waitSiblings`, na fila; o limite de tempo só conta depois que entram), para um push que toca vários não fazer N clones e instalações ao mesmo tempo.

**Detecção** (`detect/workspaces.go`, `detect.go`). `Workspaces(repo)` lê, sem executar nada, `workspaces` do package.json (lista ou `{packages}`), `pnpm-workspace.yaml` (globs e `!`), `go.work` e `[workspace]` do Cargo; sem workspaces, procura pastas com manifesto em até dois níveis (`apps/x`, `backend`). Cada candidata traz caminho, nome, tipo e `deployable` (bibliotecas ficam separadas); links simbólicos são ignorados. Para um app Node dentro de um workspace, o lockfile vem da raiz do workspace e o build é `cd ../.. && <install> && <build filtrado>`: pnpm `--filter '<nome>...' run build`, npm `--workspace='<nome>' --if-present`, Yarn 1 `workspace`, Yarn 2+ `workspaces foreach -Rt --from` (com `yarn install --immutable`), Bun `--filter`, e `turbo run build --filter='<nome>...'` ou `nx build` quando há `turbo.json`/`nx.json`. O nome só entra no comando se casar com a sintaxe de nomes do npm e vai entre aspas simples. Membro de workspace Cargo inicia por `../../target/release/<bin>`. A pulada de instalação (`depscache.go`) entende o `cd ../..` e calcula o fingerprint no lockfile da raiz do workspace, sem sair do checkout.

**Webhook** (`server/webhook.go`). Une `added`, `modified` e `removed` de todos os commits do push (`monorepo.ChangedPaths`) e, para cada app ligado ao repositório e à branch, chama `monorepo.Affected`: sem pasta e sem padrões o app é o repositório inteiro e todo push conta; com pasta contam os arquivos dela e os arquivos globais da raiz (package.json, lockfiles, `pnpm-workspace.yaml`, `turbo.json`, `tsconfig*.json`, `go.work`, `Cargo.toml`…); depois os `WatchPaths` são avaliados em ordem e **o último que casa vence** (`!` exclui), como no Coolify. Na dúvida deploya tudo: push forçado ou de branch nova (`forced`/`created`), sem commits, só commits sem arquivos ou com 20 ou mais commits (o GitHub já documentou esse limite no payload, e na dúvida o painel assume o menor). A resposta diz quantos deploys foram ignorados.

### Cache de builds (`buildcache`, `deploy`)

`<data>/cache` é uma pasta só, do usuário das apps, para os pacotes de **todos** os builds: `buildEnv(a, useCache)` acrescenta `npm_config_cache`, `npm_config_store_dir` (pnpm), `YARN_CACHE_FOLDER`, `BUN_INSTALL_CACHE_DIR`, `XDG_CACHE_HOME` (pip e build do Go), `GOMODCACHE`, `CARGO_HOME` e `COMPOSER_CACHE_DIR` antes das variáveis da própria app (que podem sobrescrevê-las). Só o build recebe essas variáveis; o serviço em execução, não. Se a pasta não puder ser criada, o deploy avisa no log e as ferramentas usam o cache do `HOME` da app, como antes.

O checkout `<data>/apps/<app>/src` é reaproveitado (`git fetch --depth 1` + `reset --hard`), então `node_modules`, `.venv`, `target/` e `.next` sobrevivem entre deploys. **Pular a instalação** (`depscache.go`): se o build começa exatamente com `npm ci`, `npm install`, `pnpm install --frozen-lockfile`, `yarn install --frozen-lockfile`, `bun install` ou o `composer install` da detecção, seguido de `&&` ou sozinho, o painel calcula o SHA-256 de comando + manifesto + lockfiles + versão do Node.js + variáveis lidas pelos gerenciadores (`NODE_ENV`, `NPM_CONFIG_*`…) e o compara com `<data>/apps/<app>/deps.sha256`, gravado depois de um build que terminou bem. Igual, sem falta da pasta instalada e **com lockfile** → o prefixo de instalação é removido do comando. O arquivo é apagado antes de uma instalação e escrito só se o build inteiro passar. **Deploy do zero** (`Deployer.StartClean`, ação `deploy-clean`, `apps deploy --clean`): `cleanApp` move `src`, os caches privados do `HOME` da app (`.npm`, `.cache`, `.cargo`, `go`…) e o `deps.sha256` para o lixo (`discard`, apagado em segundo plano); volumes e arquivos de armazenamento não são tocados e o cache compartilhado também não.

**Tamanho e limpeza:** `Cache.Items` soma os arquivos por ferramenta (guardado por 30 s: as telas consultam a cada poucos segundos). `Prune(dias)` apaga arquivos cujo último uso (o maior entre mtime e atime) é mais velho que o limite e as pastas que ficaram vazias; `Clear` esvazia tudo. As duas recusam quando há deploy em andamento (`Deployer.Busy`). O tamanho aparece em **Configurações > Cache de builds**, em `/api/cache`, em `/api/overview` (`cache`) e em `brpanel status`.

### Monitoramento
**Coleta.** `monitor.Run` amostra a cada 15 s: o servidor local (`/proc` e `statfs` por `sysinfo`: CPU por modo, inclusive roubo, carga, memória, swap, PSI, rede por interface, disco por dispositivo, sistemas de arquivos reais por ponto de montagem), cada app ou banco (cgroup v2 de `brpanel-<nome>.service`, ou o cgroup do contêiner, com rede lida em `/proc/<pid>/net/dev`) e os contêineres do Docker (total, sem saúde, sem teste de saúde, reiniciados na última hora). Os outros servidores são amostrados pelo agente: `node.Node.HostMetrics` chama `GET /v1/hostmetrics` pelo túnel (`node/hostmetrics.go`, `agent/hostmetrics.go`), e o agente devolve as taxas já calculadas a partir do pedido anterior (a primeira resposta depois que ele inicia não as tem). Os nomes e as unidades ficam em `monitor/names.go` (`UnitOf`, `KnownHostMetric`); alvos: `host:local`, `host:<servidor>`, `app:<nome>`, `db:<nome>`.

**Armazenamento.** As tabelas `series` (alvo, nome, label) e `points` (série, camada, instante; valores em centésimos, inteiros) guardam média e máximo em quatro camadas: 15 s por 24 h, 1 min por 7 dias, 5 min por 30 dias e 1 h por 365 dias. A compactação roda a cada minuto (`Store.CompactPoints`) e a limpeza apaga cada camada no seu prazo. A leitura (`Window`, `QuerySeries`, `SeriesTargets`, `LatestSamples`) escolhe a camada mais fina que cobre o período, com no máximo 720 pontos por série. A tabela antiga `metrics` continua (24 h): o autoscale e `/apps/{name}/metrics` leem dela.

**Leitura.** `server/api_metrics.go`: `GET /api/v1/metrics/targets` (valores mais recentes de cada alvo em `now`; séries com label saem como `nome|label`, por exemplo `fs.used|/` e `net.rx|eth0`; sem label, `fs.used` e `fs.total` são os da raiz; mais `load.percore` e `uptime`; o objeto `fleet` soma os servidores: online/total, CPU média, memória, disco, rede, contêineres e o mais quente), `GET /api/v1/metrics` (séries de um alvo) e `GET /api/v1/metrics/compare` (uma série por servidor, app ou banco). `GET /metrics` (formato Prometheus) responde só a `Authorization: Bearer brp_…`.

**Alertas** (`internal/alerts`, `server/api_alerts.go`, `server/alertsource.go`). O avaliador roda a cada 30 s sobre as regras guardadas (`store.AlertRule`, 15 padrão criadas por `EnsureDefaults`) e lê as séries pela interface `Source`, que o `server` implementa sobre o armazenamento de pontos (`alertSource`): `Window` (a camada mais fina que cobre o período; a previsão de disco usa 24 h) e `Targets` (servidores com último contato, apps, bancos e montagens). As porcentagens `fs.pct`, `mem.avail_pct`, `swap.pct` e `mem.limit_pct` são calculadas pelo avaliador a partir de bytes. A regra dispara depois de `for_seconds`, avisa ao disparar e ao resolver, e repete a cada 6 h (1 h nos críticos); o histórico fica no banco. O envio usa os canais de `notify` (Telegram, Discord, Slack, ntfy, webhook e e-mail SMTP); a mensagem inclui o link da tela (`/servers/<nome>/`, `/apps/<nome>/`, `/databases/<nome>/`).

### Templates

`internal/templates` guarda o catálogo (folha, só biblioteca padrão). Um template é um *preset* de aplicação, não um tipo novo de app: `Instantiate` devolve o `Plan` (repositório, branch, build, início, variáveis com segredos aleatórios e montagens) e `handleTemplateInstall` faz as mesmas validações do formulário de aplicação, escolhe a porta, cria o app, as montagens `volume` e dispara o deploy. Templates de arquivos usam `Repo = "template:<id>"`: no deploy, `writeTemplateFiles` grava os arquivos na pasta do código (sempre sobrescritos; `node_modules` e binários baixados ficam) em vez do `git clone`. Templates com repositório usam a versão como branch/tag. Em ambos `ensureRequires` confere os programas (`node`, `npm`, `curl`, `git`) e instala o Node.js com o nvm se for o que falta, e a versão chega ao build pela variável `TPL_VERSION`, validada porque vai a um comando de shell. `templates.ForRepo` reconhece o template do app pelo repositório, sem coluna nova no banco.

Receitas Docker: `Template.Docker` (`DockerPreset`: imagem com `{{version}}` ou compose inline, porta, usuário, saúde, variáveis, montagens com destino absoluto, `Needs` de bancos) e `Instantiate` com `Input.Runtime` devolve `Plan.Docker`; o pacote continua folha (só campos simples) e `server/templates.go` monta o `store.DockerSpec`. Um template sem `Start` só existe como contêiner. `Needs` cria o banco com `dbm.CreateWith(..., Runtime: docker)` e o deploy do app só começa quando ele fica pronto.

### Servidor de e-mail (`mailserver`, `mailcheck`, `server/api_mail*.go`)

O modelo `stalwart` roda o Stalwart em contêiner, com as portas 25, 465, 587 e 993 publicadas em `0.0.0.0` (só com a confirmação `PUBLISH_CONFIRM`). `internal/mailserver` fala com a API de gestão do Stalwart (JMAP `x:*`, Basic do administrador de `STALWART_RECOVERY_ADMIN`) **só** por endereço interno (loopback ou IP da rede privada do servidor da app, `Deployer.InternalURL`, sem seguir redirecionamento): configura o domínio (DKIM RSA 2048), o certificado por arquivo, a porta 587, os relatórios, o MTA-STS em teste, o backup e o relay, cada passo idempotente (`steps`), cria e apaga caixas e lê a zona de DNS (`dnsZoneFile`). O certificado do Let's Encrypt do nome do servidor vai de `<data>/files/<app>/tls-{fullchain,privkey}.pem` (0600) para a pasta `TLSDir` do contêiner (somente leitura) e o contêiner recebe SIGHUP quando muda (`RunTLSSync`, a cada 30 minutos pelo hash; o agente só aceita esses dois nomes).

`internal/mailcheck` (folha) monta a lista de conferência a partir do DNS, das portas e dos certificados: A/MX, PTR (com texto do pedido e o link do provedor detectado), HELO, TLS das portas 25/465/993, SPF (uma só política, até 10 consultas), DKIM contra a chave do servidor, DMARC, MTA-STS (TXT + arquivo `text/plain` sem redirecionamento), TLS-RPT, SRV, relay aberto (opcional) e a **porta 25 de saída**, medida no servidor da app (`node.MailProber`: direto no principal; em outro servidor pela rota `/v1/mail/probe` do agente, com três destinos fixos `gmail`, `outlook` e `control587`). Blacklists não são consultadas por DNS público (resposta falsa de "limpo").

`GET /api/v1/apps/{name}/mail/check` junta tudo: registros esperados do servidor (mais o A do nome e os CNAME de `mta-sts`, `autoconfig` e `autodiscover`), IP público do servidor da app, relay configurado (com o `include` do SPF de provedores conhecidos) e a sonda da porta 25; o resultado fica 1 minuto em cache por app (`force=1` confere de novo). `POST /apps/{name}/mail/dns` grava os registros pela Cloudflare (`Upsert`; SPF por `EnsureSPF`, que mescla ao existente e recusa passar de 10 consultas) e nunca apaga nem cria PTR. `POST /apps/{name}/mail/extras` acrescenta `mta-sts.<domínio>` (e `autoconfig`/`autodiscover`) como domínios extras da app, pelo mesmo caminho de `domain-add` (Nginx do painel + certificado, apontando para a porta do Stalwart, que serve a política e o arquivo de configuração). A aba "E-mail" da página da app (só para apps do modelo; `template` vem em `GET /api/v1/apps/{name}`) mostra tudo isso e a CLI repete com `brpanel mail …`.

### CLI

`brpanel <comando>` (qualquer primeiro argumento sem `-`) executa `cli.Run` em vez de subir o servidor. O cliente fala HTTP sobre o socket Unix `<data>/brpanel.sock` (modo 0600, criado por `Server.serveCLI`). O handler do socket é o mesmo `routes()` com a requisição marcada no contexto (`viaCLI`, só `cliHandler` marca); `cliAuth` então chama `auth.Grant`, que abre uma sessão descartável de 1 minuto e coloca cookie e campo `csrf` na requisição. Assim as rotas `protected()` e os handlers são os da interface web, sem uma segunda API para manter; `render` devolve só `{error, flash}` em JSON para a CLI, que lê o resultado das ações no `?msg=` do redirecionamento. As leituras estruturadas são `/api/apps`, `/api/apps/{name}` e `/api/databases` (tipos em `cli/wire.go`). **Interface nova (ADR 0009):** pedidos com `Accept: application/json` passam por `jsonAPI` (`server/jsonapi.go`), que converte o que os mesmos handlers já fazem: redirecionamento com `?msg=` vira `{ok, message, location}` (200) ou `{ok:false, error}` (422, pelos mesmos prefixos de falha da CLI, `cli.FailedMessage`); redirecionamento para `/login` vira 401 e para `/setup` 409; página re-renderizada com erro vira 422; `http.Error` vira `{error}` com o mesmo status. O CSRF também é aceito no header `X-CSRF-Token`. **Acesso remoto:** qualquer requisição ao listener HTTP com `Authorization: Bearer brp_…` passa por `cliAuth` (`server/tokens.go`): o SHA-256 do segredo é buscado em `api_tokens`, falhas contam no mesmo bloqueio por IP do login (`auth.Locked/Fail`), token inválido responde 401 antes de qualquer rota, e um token válido marca a requisição como `viaCLI` e recebe o `Grant` como no socket. Outros esquemas de `Authorization` são ignorados (pedido comum de navegador). No cliente, `brpanel login` valida o token em `/api/overview` e grava `{server, token}` em `os.UserConfigDir()/brpanel/config.json` (0600); com login salvo os comandos usam `bearerRT` sobre HTTPS em vez do socket (`--local` força o socket). `cmd/brpanel-cli` é o mesmo `cli.Run` sem o servidor, compilável para Windows/macOS (o servidor depende de Linux); os instaladores `scripts/install-cli.{sh,ps1}` baixam os assets `brpanel-cli-<os>-<arch>` da release.

`cli/catalog.go` é a fonte única dos comandos: gera `--help`, `brpanel guide`, `/cli` e `/cli/guide.txt`, e `cli_test.go` garante que cada exemplo documentado é aceito pelo parser.
`skills/embed.go` embute as pastas `brpanel-*` (`go:embed`) e `brpanel skills install` as grava na pasta de skills do agente, sem precisar do repositório; o pacote `skills` é folha, só biblioteca padrão.

## Rotas HTTP

| Método e caminho | Autenticação | Descrição |
|---|---|---|
| `POST /setup` | token de instalação (só antes de configurar) | Primeiro início |
| `POST /login`, `POST /logout` | — / sessão+CSRF | Sessão |
| `POST /apps` | sessão (+CSRF no POST) | Criar aplicação (`node`: servidor da app; "" ou `local` = este, `auto` = o com mais memória livre; outro precisa existir em Servidores. `edge`: `""`/`panel` = borda no painel, `node` = Nginx/SSL no servidor remoto da app, exige servidor remoto e domínio. App Docker em outro servidor só com origem imagem/Dockerfile/automática; `project` opcional: cria a app dentro de um projeto que já existe) |
| `GET /api/v1/projects` | sessão | Projetos (grupos de serviços): `{projects:[{name, title, description, created, apps, databases, running, failing}], unassigned:{apps, databases}}`, com os nomes das apps e bancos de cada um, quantos rodam e quantos falham, e os serviços sem projeto |
| `GET /api/v1/projects/{name}` | sessão | O projeto com as suas apps e bancos, nos mesmos formatos de `/api/apps` e `/api/databases` (sem valores de variáveis), e as contagens `running`/`failing` |
| `POST /projects` (`name`, `title`, `description`) | sessão+CSRF | Cria um projeto vazio |
| `POST /projects/{name}/edit` (`title`, `description`) | sessão+CSRF | Muda título e descrição (o nome não muda) |
| `POST /projects/{name}/delete` | sessão+CSRF | Exclui o projeto; recusado enquanto ele tiver serviços (nunca apaga apps nem bancos) |
| `POST /projects/{name}/add` (`service`, `kind=app\|database` opcional: sem ele o nome decide), `POST /projects/{name}/remove` (`service`, `kind`) | sessão+CSRF | Põe um serviço no projeto (se estava em outro, muda) ou tira dele; não reinicia nada |
| `POST /apps/detect` | sessão+CSRF | Detecção automática (clone temporário) |
| `POST /apps/{name}/edit` | sessão+CSRF | Editar (um app Docker mantém o runtime e o `DockerSpec` guardado; só o que o formulário envia muda). Sem o campo `node` mantém o servidor; mudar o servidor de uma app já publicada é recusado. Aceita `edge` (`panel` ou `node`; sem o campo mantém o atual). |
| `POST /apps/{name}/{deploy\|start\|stop\|restart\|delete}` | sessão+CSRF | Ações |
| `POST /apps/{name}/{mount-add\|mount-delete\|volume-backup\|volume-restore\|volume-delete\|volume-schedule}` | sessão+CSRF | Aba Armazenamento: montagens e backups dos volumes |
| `GET /apps/{name}/volume-backups/{file}` | sessão | Download de backup de volume (nome validado) |
| `POST /apps/{name}/site/{domain-add\|domain-delete\|auth-add\|auth-delete\|maintenance\|limits}` | sessão+CSRF | Aba Site: endereços extras e redirecionamentos, senha, manutenção, upload e timeout |
| `GET /apps/{name}/logs` | sessão | Redireciona para a aba Logs do serviço |
| `GET /apps/{name}/log?kind=service\|deploy&lines=N&download=1` | sessão | Texto dos logs |
| `GET /apps/{name}/metrics?range=1h\|6h\|24h` | sessão | JSON de CPU/RAM e status |
| `GET /api/overview` | sessão | JSON do canvas (host, recursos, atividade) |
| `GET /…` (qualquer caminho que nenhuma rota abaixo reivindique) | — (cada tela pede a sessão) | A interface (`web/app/`, ADR 0009), única e na raiz: `/`, `/login/`, `/setup/`, `/new/`, `/apps/<nome>/`, `/projects/<nome>/`, `/databases/…`, `/servers/`, `/balancing/`, `/templates/…`, `/settings/…`. HTML com CSP por hash, `_next/static` com cache imutável, `apps/<nome>` servido pela página-modelo `apps/_` (e `projects/<nome>` pela `projects/_`); sem a barra final o caminho redireciona (308) para a versão com barra |
| `GET /app/…` | — | Endereço das primeiras versões: redireciona (301) para o mesmo caminho sem `/app` |
| `GET /integrations`, `/docker`, `/github`, `/cli`, `/apps/new`, `/ai`, `/apps/{name}/edit` | — | Endereços das páginas clássicas, que não existem mais: redirecionam (301) para `/settings/integrations/`, `/settings/docker/`, `/settings/github/`, `/settings/access/`, `/new/`, `/` e `/apps/{name}/#configuracoes` |
| `GET /api/v1/apps/{name}` | sessão | detalhe do serviço (como acessar, pastas com o caminho no servidor e a variável, cópias, destinos, versões, tarefas, domínios com SSL, URL de CI, `docker` com a configuração do contêiner), sem valores de variáveis nem senhas |
| `GET /api/v1/apps/{name}/secrets` | sessão | Texto das variáveis e logins secretos; `Cache-Control: no-store`, só ao mostrar |
| `GET /api/v1/apps/{name}/screen` | sessão | Link assinado da tela de um emulador ou desktop (`templates.Screen`), válido por 12 h, com a senha do visualizador quando o modelo tem uma (`server/screen.go`) |
| `GET /tela/{name}/{token}/…` | link assinado | Proxy da tela até a porta do contêiner (HTML, arquivos e o WebSocket do noVNC), só GET; tira prefixo, `Cookie` e `Authorization`; responde com `Content-Security-Policy: sandbox` sem `allow-same-origin` e `frame-ancestors 'self'` |
| `GET /api/v1/database-kinds` | sessão | tipos de banco com estado de instalação, Docker e nome sugerido |
| `GET /api/v1/databases/{name}` | sessão | detalhe do banco sem segredos (conexão, backups, repasse, destinos) |
| `GET /api/v1/databases/{name}/secrets` | sessão | Senha, URLs de conexão e console; `Cache-Control: no-store`, chamado só ao mostrar ou copiar |
| `GET /api/v1/settings` | sessão | valores não secretos das Configurações (inclui `wg_mode`, `wg_port`, `wg_firewall`), flags `has_*`, `CheckSystem`, estado do GitHub e assuntos de aviso. Nenhum segredo |
| `GET /api/v1/docker/settings` | sessão | ajustes `docker_*` guardados e os valores efetivos |
| `GET /api/v1/docker/daemon?mirror=1&pool=1` | sessão | Prévia do que seria acrescentado ao `daemon.json` (só leitura) |
| `GET /api/v1/github` | sessão | Estado do domínio, SSL e GitHub App, sem chave nem segredo |
| `GET /api/v1/cli-catalog` | sessão | Comandos da CLI (de `cli.Catalog`) e o prompt para agentes de IA |
| `GET /api/v1/templates` | sessão | catálogo completo dos modelos (perguntas, endereços extras, versões, bancos existentes) |
| `GET /api/v1/new-project` | sessão | Assistente "Novo serviço" (`/new/`; o nome da rota é anterior aos projetos): GitHub App configurado?, base do endereço automático (`<ip>.sslip.io`, vazia sem IP público) e nomes já usados por apps e bancos. A criação continua em `POST /apps` |
| `GET /api/v1/servers` | sessão | Este servidor e os outros, com estado (ligado/sem contato) e uso de CPU, memória e disco; convites pendentes; `wg_mode`, latência do túnel, handshake do WireGuard por par (`direct`/`hub`) e estado do firewall (`firewall{applied,backend,ports,warning,error}`) |
| `GET /monitoring/`, `GET /monitoring/alerts/`, `GET /servers/<nome>/` | — (cada tela pede a sessão) | Telas Monitoramento, Alertas e o servidor (modelo `servers/_`; `local` é este servidor) |
| `GET /balancing/` | — (a tela pede a sessão) | Tela Balanceamento ([ADR 0011](adr/0011-borda-por-servidor-e-imagem-pronta.md)): grupos de balanceamento DNS, diagrama SVG do caminho do tráfego (visitantes → DNS → servidores, com o servidor principal fora do caminho), saúde viva de cada membro, IPs atuais no DNS e ações de adicionar/remover servidores; a página da app (`/apps/<nome>/`) traz o cartão "Entrada do tráfego" e o fluxo de clones (criar, testar, promover, descartar), e `/servers/` resume borda e cópias por servidor |
| `GET /api/v1/metrics/targets` | sessão ou token `brp_` | Alvos (`host:*`, `app:*`, `db:*`) com `now` (chaves `nome\|label` para séries rotuladas) e `fleet` (soma dos servidores) |
| `GET /api/v1/metrics?target=…&names=a,b&range=1h\|6h\|24h\|7d\|30d\|1y` (ou `from`/`to`) | sessão ou token `brp_` | Séries `{name, label, unit, points:[[ts, média, máximo]]}`; até 720 pontos por série; nomes desconhecidos são ignorados |
| `GET /api/v1/metrics/compare?kind=host\|app\|db&name=…&label=…&server=…&range=…` | sessão ou token `brp_` | A mesma métrica de cada servidor, app ou banco, uma série por alvo |
| `GET /metrics` | só token `brp_` (`Authorization: Bearer`) | Valores mais recentes no formato Prometheus (`brpanel_<métrica>{target,label}`); a sessão do navegador não basta |
| `GET /api/v1/alerts` | sessão ou token `brp_` | `{active, history}` (100 itens): `{id, rule_id, rule_name, severity, target, metric, label, value, threshold, started, resolved, message}` |
| `GET /api/v1/alerts/rules` | sessão ou token `brp_` | `{rules, channels}` (regras com `builtin`; canais só com id, nome e tipo) |
| `POST /alerts/rules` | sessão+CSRF | Cria ou edita (`id`) uma regra; em edição só muda o que foi enviado |
| `POST /alerts/rules/{id}/{delete\|toggle}`, `POST /alerts/rules/defaults` | sessão+CSRF | Remove ou liga/desliga uma regra; restaura as 15 regras padrão |
| `POST /notify` (`type=email`: `host`, `port`, `user`, `password`, `from`, `to`, `tls=starttls\|tls\|none`, `private`) | sessão+CSRF | Canal de e-mail (SMTP); a senha é selada |
| `POST /servers/invites/{name}/revoke` | sessão+CSRF | Revoga os convites pendentes do servidor |
| `POST /servers/{name}/docker-install` | sessão+CSRF | Instala o Docker Engine no servidor pelo agente; texto em fluxo terminando em `[ok]` ou `[erro]` (409 sem contato ou com outra instalação em andamento) |
| `GET /api/v1/servers/{name}/docker` | sessão | `{contact, present, version, error}`: se o servidor tem Docker (ping pelo agente) |
| `POST /servers/invite` (`name`) | sessão+CSRF | Convite de uso único (1 h) e o comando `curl … --pinnedpubkey … \| sudo sh -s -- brj_…`; abre a porta dos agentes na primeira vez |
| `POST /servers/{name}/delete` | sessão+CSRF | Esquece o servidor: o certificado do agente deixa de valer, o túnel fecha e ele sai da rede WireGuard; recusado enquanto houver apps ou bancos nele |
| `POST /servers/ssh/check` | sessão+CSRF | Adicionar por SSH, passo 1: lê a impressão digital do host sem credenciais; com ela confirmada, autentica e descreve o sistema (systemd, processador, root/sudo). Chave protegida: `key_passphrase`; sem a frase responde 422 com `need_passphrase` |
| `POST /servers/ssh/install` | sessão+CSRF | Cria o convite e instala o agente por SSH; progresso em texto em fluxo, última linha `[ok]` ou `[erro]`. Senha, chave e `key_passphrase` nunca gravadas; falha revoga o convite criado |
| `POST /servers/{name}/update` | sessão+CSRF | Atualiza o agente do servidor para a versão do painel pelo túnel (SHA-256 conferido; até 5 min) |
| `POST /servers/{name}/drain` (`to` opcional) | sessão+CSRF | Move em sequência as apps móveis do servidor para outros e informa o que ficou e por quê |
| `POST /apps/{name}/move` (`node`) | sessão+CSRF | Muda a app de servidor (systemd, Docker, de modelo, com pasta guardada; compose não): para apps Docker com release ativa, tenta enviar a imagem pronta em fluxo (`Deployer.ShipImage`, sem reconstruir no destino; falha ou arquitetura diferente avisa no log e volta ao build/download no destino), sobe no novo, troca o Nginx, limpa o antigo; com pasta guardada copia a pasta (SHA-256) e só apaga a origem no sucesso; falha volta tudo |
| `POST /apps/{name}/clone` (`to`, `name` opcional) | sessão+CSRF | Clona uma app Docker em outro servidor usando a imagem pronta da versão ativa via `ShipImage` (sem checkout nem build; recusa compose, apps com volumes/montagens e arquiteturas diferentes sem reconstruir em silêncio). Nasce sem domínio e sem auto-deploy, marca `apps.cloned_from` e mantém referências `${{banco.VAR}}` pelo mesmo repasse remoto (`deploy/dbexpose.go`) |
| `POST /apps/{name}/test` | sessão+CSRF | Sondagem HTTP privada no servidor do clone/app (`node.DetailProber` / `/v1/docker/probe`, só endereços privados, no caminho de saúde ou `/`): devolve JSON `{ok, status, duration_ms, path, snippet, error}` com até 4 KiB do corpo e sem cabeçalhos, sem expor o clone na internet |
| `POST /apps/{name}/promote` | sessão+CSRF | Promove um clone saudável (`apps.cloned_from != ''`): testa o clone, publica o vhost (borda no painel ou no servidor + DNS conforme `Edge`), transfere domínio principal e extras atomicamente (`Store.TransferDomain`) e só então remove o vhost da origem (que segue rodando sem domínio, nunca apagada). Para descartar um clone, use `apps delete` (apaga o clone e a imagem enviada sem tocar na origem) |
| `GET /api/lb`, `GET /api/lb/{domain}` | sessão ou Bearer | Estado dos grupos de balanceamento DNS (`lb_groups`/`lb_members`): membros, servidor, IP público, saúde em memória, falhas consecutivas, último erro/checagem e registros A atuais no DNS (quando há integração configurada) |
| `POST /lb/{domain}/add`, `POST /lb/{domain}/remove` (`app`) | sessão+CSRF | Balanceamento DNS entre servidores ([ADR 0011](adr/0011-borda-por-servidor-e-imagem-pronta.md), `deploy/lb.go`, `deploy/lb_health.go`): `add` configura o vhost do domínio na borda (`Edge=node`) do clone sem tirar o domínio do líder, concilia o conjunto de registros A com TTL 120 s via `Deployer.SetDNS` (`cloudflare.SetA`, preservando registros alheios) e pede o certificado no servidor do clone; `remove` apaga o vhost do clone e tira seu IP do DNS (recusa remover o líder enquanto houver outros membros). O laço `Deployer.RunLBHealth` (a cada 30 s) faz GET HTTPS direto ao IP público de cada membro com SNI e `Host` do domínio e validação normal de certificado (timeout 5 s): 3 falhas seguidas tiram o A do DNS (nunca o último saudável: se todos falham, mantém o DNS e gera alerta), 2 sucessos seguidos devolvem; toda mudança grava evento `TopicUnhealthy` no feed e notifica canais configurados |
| `POST /databases/{name}/move` (`node`; vazio = este servidor) | sessão+CSRF | Muda o banco de servidor: copia os dados, republica as apps que o usam e só então apaga o antigo; falha antes da troca deixa o antigo como estava |
| `POST /adopt` (porta dos agentes) | convite | Adota um BR Panel existente (`brpanel cluster join`): apps systemd e Docker, modelos, bancos, pastas guardadas, tarefas, domínios extras, senha de acesso, manutenção e destinos de backup (`AdoptRequest`); `dry_run:true` devolve `{name, roots}` sem gastar o convite; conflitos devolvem 409 sem gastar o convite |
| `POST /renew` (porta dos agentes) | certificado cliente válido e registrado | Renova o certificado do agente (chave nova gerada no servidor) |
| Porta dos agentes (`cluster_port`, padrão 7443, TLS 1.3) | convite / certificado cliente | `GET /agent/install.sh`, `GET /agent/brpanel-agent?arch=` (outra arquitetura: baixa `brpanel-linux-<arch>` da release, SHA-256 conferido, em cache), `POST /join` (convite + CSR), `GET /tunnel` (upgrade para yamux; só com certificado da CA e impressão digital conhecida) |
| UDP `wg_port` (padrão 51820) | chave WireGuard | Rede privada `10.77.0.0/24` em estrela com centro neste servidor; pelo túnel o painel também usa as rotas do agente `/v1/exec` (fluxo + trailer `X-Exec-Error`), `/v1/file/mkdir`, `/v1/file/removeall`, `/v1/user`, `/v1/project`, `/v1/wireguard` (modo estrela ou malha), `/v1/wireguard/status` (handshakes e tráfego), `/v1/firewall` (política só de números), `/v1/ports` (portas em escuta), `/v1/packages` (lista fechada: bancos, `nginx` e `certbot`), `/v1/nginx/apply` (aplica vhost tipado `nginx.Site`), `/v1/nginx/remove` (remove vhost por chave), `/v1/nginx/cert` (certbot webroot por domínio e e-mail validados), `/v1/nginx/status` (verifica nginx/certbot e certificado opcional), `/v1/runtime` (`node`, `python`, `go`), `/v1/cache` (`ensure`, `info`, `prune`, `clear`), `/v1/volume/prepare`, `/v1/volume/swap`, `/v1/volume/archive` (tar.gz + trailers `X-Volume-Sum`/`X-Volume-Error`), `/v1/volume/extract`, `/v1/mount/file`, `/v1/mount/point`, `/v1/mount/bind`, `/v1/docker/prepare`, `/v1/docker/build`, `/v1/docker/compose`, `/v1/docker/compose/out`, `/v1/docker/version`, `/v1/docker/install`, `/v1/docker/probe`, `/v1/docker/image/export` (tar em fluxo + trailer `X-Exec-Error`, só `brpanel/<app>:rN`), `/v1/docker/image/import` (tar em fluxo, valida `manifest.json`/`index.json`/`repositories` antes de fechar o EOF do tar), `/v1/hostmetrics` (uma leitura do servidor com as taxas calculadas pelo agente: CPU por modo, memória, carga, PSI, rede, disco e sistemas de arquivos; só leitura, sem entrada do chamador), `/v1/mail/probe` (porta 25 de saída: o corpo só nomeia `gmail`, `outlook` ou `control587`), `/v1/agent/update` (com rollback em 90 s) e o proxy `/docker/…`. Units aceitas pelo agente (`unitRe`): `brpanel-*`, `brpanelr<k>-*`, `brpaneldb-*`, `brpaneldbfw-*` e `brpanelfwd-*.service|socket`; o repasse `brpanelfwdw-<banco>` é do servidor principal e não passa pelo agente |
| `GET /api/v1/session` | — | painel configurado?, sessão aberta?, usuário e token CSRF |
| `GET /api/v1/events[?app=NOME]` | sessão | fluxo SSE com `overview` (só quando muda, um laço para todas as abas, até 32 fluxos) e `log` do deploy da app |
| `GET /api/apps`, `GET /api/apps/{name}`, `GET /api/databases` | sessão | JSON das aplicações (inclui `node`, `edge` e `cloned_from`) e bancos (sem senhas de banco nem hashes; a lista `/api/apps` também sem as variáveis, que só `/api/apps/{name}` traz); usados pela CLI |
| `GET /cli/guide.txt` | sessão | Guia em texto puro para agentes de IA |
| `POST /ai/chat` | sessão + CSRF (nunca por token ou socket da CLI) | Roda o assistente: recebe a conversa (`payload` JSON) e devolve eventos em linhas JSON (`text`, `call`, `result`, `confirm`, `state`, `error`). Ações que alteram o servidor esperam a aprovação (`approve`) |
| `GET /api/v1/apps/{name}/mail` | sessão | Servidor de e-mail (app do modelo `stalwart`; 404 nas outras): registros de DNS a criar (com TXT longo em pedaços), PTR, chaves DKIM, caixas, relay, domínios extras e se a Cloudflare está ligada. Sem segredos |
| `GET /api/v1/apps/{name}/mail/check[?force=1]` | sessão | Lista de conferência do e-mail (`mailcheck`), em cache por 1 minuto; 422 sem o IP público do servidor |
| `GET /api/v1/apps/{name}/mail/zone` | sessão | Os registros em arquivo de zona BIND (download) |
| `POST /apps/{name}/mail/provision` | sessão+CSRF | Configura o Stalwart (idempotente, com os passos); `token` = senha de postmaster@ se criada agora |
| `POST /apps/{name}/mail/accounts`, `POST /apps/{name}/mail/accounts/{account}/delete` | sessão+CSRF | Cria caixa (`name`, `password` opcional; `token` = senha, uma vez) e apaga caixa (postmaster@ não) |
| `POST /apps/{name}/mail/dns` | sessão+CSRF | Cria os registros na Cloudflare sem apagar nada (`items`: created, updated, ok ou refused com o motivo); 422 sem a integração |
| `POST /apps/{name}/mail/extras` | sessão+CSRF | Acrescenta `mta-sts.<domínio>` (e com `autoconfig=on` também `autoconfig` e `autodiscover`) como domínios extras da app |
| `POST /templates/{id}` | sessão+CSRF ou token | Instala o template como aplicação nova (nome, domínio, versão, `runtime` systemd ou docker, `node` = servidor; modelos que criam banco só em "Este servidor"; `project` opcional: a app e os bancos que o modelo cria entram nesse projeto) e inicia o deploy; templates com banco criam o banco em contêiner antes |
| `GET /api/templates` | sessão ou token | JSON do catálogo (usado pela CLI) |
| `GET /api/tokens` | sessão ou token | JSON dos tokens de acesso (nome, criação, último uso; nunca segredo nem hash) |
| `POST /cli/tokens`, `POST /cli/tokens/{id}/revoke` | sessão+CSRF ou token | Criar (o segredo aparece uma vez) e revogar token de acesso remoto |
| `POST /tools/node/install` | sessão + CSRF | Instala o Node.js com o nvm em segundo plano |
| `POST /databases/{name}/forward-on` · `forward-off` | sessão + CSRF | Liga/desliga o repasse da porta padrão (3306, 5432…) em `127.0.0.1` para a porta do banco (socket + `systemd-socket-proxyd`) |
| `GET /tools/node/status` | sessão | Andamento da instalação (log, erro, node/npm disponíveis) |
| `GET /api/github/repos` | sessão | Repositórios que o GitHub App enxerga (token de instalação só com `metadata:read`), para o seletor da nova aplicação |
| `POST /databases`, `POST /databases/install` | sessão+CSRF | Criar/instalar banco (`project` opcional em `POST /databases`: cria o banco dentro de um projeto que já existe) |
| `GET /databases/{name}/{log\|metrics\|data}` | sessão | Logs, métricas e navegador de dados |
| `GET /databases/{name}/backups/{file}` | sessão | Download de backup (nome validado) |
| `POST /databases/{name}/{start\|stop\|restart\|backup\|restore\|backup-delete\|schedule\|regenerate\|delete}` | sessão+CSRF | Ações |
| `POST /databases/{name}/public` (`public`, `allowed_ips`, `any_ip=on`, `tls`, `tls_required`) | sessão+CSRF | Acesso externo: exige lista de IPs ou "qualquer IP" explícito (substitui a antiga ação `public`); firewall nft por banco e `pg_hba` |
| `POST /databases/{name}/clone` (`new_name`, `backup`) | sessão+CSRF | Clona o banco a partir de um backup novo ou de um existente |
| `POST /databases/{name}/users`, `/users/{user}/delete`, `/users/{user}/password` | sessão+CSRF | Usuários extras (`user`, `access` leitura\|escrita, `database`); a senha nova vai em `token` |
| `POST /databases/{name}/extensions` (`extension`), `POST /databases/{name}/limits` (`memory_mb`, `cpu_percent`) | sessão+CSRF | Extensão do PostgreSQL e limites de memória e CPU |
| `POST /databases/{name}/pool` (`enabled=on\|off`) | sessão+CSRF | Pooler PgBouncer (PostgreSQL) |
| `POST /databases/{name}/pitr` (`enabled`, `destination`, `retention` 1–30), `POST /databases/{name}/pitr/restore` (`target`, `mode=new\|replace`, `new_name`, `confirm`) | sessão+CSRF | Recuperação até uma data e hora com pgBackRest (PostgreSQL systemd) |
| `GET /api/v1/databases/{name}/users`, `/users/{user}/secrets`, `/access`, `/stats`, `/pool`, `/pool/secrets`, `/pitr` | sessão | Usuários extras, senha de um usuário (`no-store`), acesso externo, estatísticas (guardadas 10 s), pooler (sem segredo), URL do pooler com senha (`no-store`) e janela de recuperação |
| `POST /apps/{name}/env` | sessão+CSRF | Salvar variáveis (valida referências a bancos) |
| `GET /api/apps/{name}/releases` | sessão | Versões de um app Docker (`cli.ReleaseInfo`) |
| `POST /apps/{name}/rollback` | sessão+CSRF | Reativa uma versão anterior (campo `seq`), sem build |
| `POST /apps/{name}/release-delete` | sessão+CSRF | Remove uma versão antiga e a imagem dela (campo `seq`) |
| `POST /apps/{name}/exec` | sessão+CSRF | Console: um comando no contêiner, saída em texto (100 s, 256 KiB) |
| `POST /settings` | sessão+CSRF | Salvar as Configurações (a tela é `/settings/`; a leitura é `GET /api/v1/settings`) |
| `GET /api/docker`, `GET /docker/install/log` | sessão | JSON `cli.DockerInfo` (sem senhas) e log da instalação; a tela é `/settings/docker/` |
| `POST /docker/install`, `POST /docker/settings`, `POST /docker/daemon` | sessão+CSRF | Instalar/usar o Docker existente (em segundo plano), salvar os `docker_*`, e `action=preview\|apply\|restart\|live-restore` do `daemon.json` (`live-restore` com `on=1\|0`: grava a chave mesmo se o arquivo disser o contrário, com cópia de segurança, e recarrega o Docker) |
| `POST /docker/registries`, `POST /docker/registries/{id}/delete` | sessão+CSRF | Login de registro de imagens (senha selada; recusa apagar um em uso) |
| `POST /apps/detect` | sessão + CSRF | Clona e analisa o repositório; aceita `root_dir` e devolve também as `apps` do monorepo e, se há Dockerfile/Compose, a sugestão `docker` |
| `GET /api/docker/containers\|images\|volumes\|networks\|df\|exposure` | sessão | Listas do Docker em DTOs de lista branca (`cli.Docker*`, sem env/cmd/rótulos); 503 com `{error}` sem Docker; `df` guardado 1 min (`?refresh=1`) |
| `POST /docker/prune` | sessão+CSRF | Limpeza feita pelo painel; `scope` (repetível) = `images\|all-images\|cache\|containers\|volumes\|all`, volumes exigem `confirm`; recusa durante deploy |
| `POST /docker/{kind}/{id}/{action}` | sessão+CSRF | `kind` ∈ containers, images, volumes, networks; `action` remove (e stop/start nos contêineres); objetos do painel são recusados |
| `GET /api/cache` | sessão | JSON do cache de builds (total e por ferramenta) e `servers[]` com o cache de cada servidor ligado (`node`, `dir`, `total`, `items`, `error`) |
| `POST /cache/prune`, `POST /cache/clear` | sessão + CSRF | Limpa os itens sem uso há N dias (`days`, padrão 30) ou esvazia o cache, também nos outros servidores ("Outros servidores: …" na mensagem); recusam com deploy em andamento |
| `POST /github/domain` | sessão + CSRF | Cria o registro DNS na Cloudflare, salva o domínio do painel e o publica |
| `POST /github/publish` | sessão + CSRF | Repete a publicação (Nginx + SSL) do painel no domínio salvo |
| `GET /github/app/new` | sessão | Página mínima do Go (`githubflow.go`, CSP própria por hash) que envia o manifest do App ao GitHub; o retorno também é uma página mínima |
| `GET /github/app/callback` | `state` de uso único | Retorno do GitHub: troca o `code` pelas credenciais do App e as salva |
| `POST /webhooks/github` | HMAC do GitHub | Eventos `ping` e `push` |
| `POST /hooks/deploy`, `POST /hooks/deploy/{token}` | segredo da app (SHA-256) | Dispara o deploy da app dona do segredo; 404 para qualquer segredo inválido; bloqueio de falhas próprio |
| `GET /api/notify` | sessão | JSON dos canais de notificação (sem endereço nem token) |
| `POST /notify`, `POST /notify/{id}/{delete\|test\|toggle}` | sessão + CSRF | Cria, remove, testa e liga/desliga um canal |
| `GET /api/backup-targets`, `GET /api/backup-targets/files?app=\|db=` | sessão | Destinos S3 dos backups (sem a chave secreta) e os backups de uma app/banco que estão no bucket |
| `POST /backup-targets`, `POST /backup-targets/{id}/{delete\|test}` | sessão + CSRF | Cria, remove e testa um destino S3 |
| `POST /apps/{name}/backup-target`, `POST /databases/{name}/backup-target` | sessão + CSRF | `target=NOME\|off`: manda os backups da app (volumes) ou do banco também para o destino |
| `POST /apps/{name}/backup-fetch`, `POST /databases/{name}/backup-fetch` | sessão + CSRF | `file=`: baixa um backup do S3 para a lista local |
| `POST /apps/{name}/hook` | sessão + CSRF | `action=create\|regenerate\|off`: gerencia a URL de deploy; o segredo é mostrado uma vez |
| `GET /api/apps/{name}/jobs`, `GET /apps/{name}/jobs/{id}/runs` | sessão | Tarefas agendadas do app e as últimas execuções de uma delas (código e saída) |
| `POST /apps/{name}/jobs`, `POST /apps/{name}/jobs/{id}/{run\|toggle\|delete}` | sessão + CSRF | Cria, roda agora, liga/desliga ou remove uma tarefa agendada |

## Diretório de dados (`-data`, padrão `/var/lib/brpanel`)

```
brpanel.db (+ -wal, -shm)   banco SQLite, modo 0600
setup_token                 só até concluir o primeiro início
apps/<app>/src/             checkout do repositório
volumes/<app>/<nome>/       pastas dos volumes das aplicações: dono = usuário das apps
files/<app>/<id>            conteúdo dos arquivos montados somente leitura: dono = usuário das apps
backups/volumes/<app>/      backups dos volumes em .tar.gz (os 7 mais recentes de cada um)
env/<app>.env               variáveis do serviço, modo 0600
logs/<app>.log              log do último deploy
logs/volume-<app>.log       backups e restaurações dos volumes
logs/db-<nome>.log          provisionamento e backups de um banco
databases/<nome>/           data/ run/ backups/ (+ redis.conf, init.sql): dono = usuário dos bancos
tmp/                        clones temporários da detecção
```

Fora dele: `brpanel-<app>.service` (`unit_dir`), `brpanel-<app>.conf` e `00-brpanel-common.conf` (`nginx_dir`), certificados do Let's Encrypt.
