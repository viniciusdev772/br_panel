# Segurança

## Modelo de ameaças
- O painel roda como root e **executa código de repositórios Git** (build e início). Quem controla um repositório cadastrado controla o que roda como o usuário das aplicações. Use um repositório em que você confia e o usuário sem privilégios (Configurações).
- Quem acessa o painel como admin tem execução de código no servidor (comandos de build/início são definidos por ele).
- A internet vê: `/setup` (só antes de configurar, com token), `/login`, `/static/*` `/webhooks/github` (com HMAC) e `/github/app/callback` (só com o `state` de uso único gerado para o admin logado).

## Controles
| Risco | Controle | Onde |
|---|---|---|
| Tomada do painel no primeiro acesso | Token de instalação de uso único | `server/setup.go` |
| Senha fraca/roubada | Argon2id (32 MiB, t=3), mínimo 12 caracteres, bloqueio por IP após 5 falhas, tempo equivalente para usuário inexistente | `settings`, `auth`, `server` |
| CSRF | Token por sessão em todo POST; cookie `HttpOnly` + `SameSite=Strict` (+`Secure` sob HTTPS) | `auth`, `server.protected` |
| Injeção em comando/unit/Nginx | Validadores estritos; argv separado; `Escape` de `ExecStart`; `nginx -t` com rollback | `validate`, `systemd`, `nginx` |
| Detecção maliciosa (`package.json`) | Caminhos só passam por `safeRel`; nomes por regex | `detect` |
| Webhook forjado | HMAC-SHA256 em tempo constante antes de qualquer efeito; limite de 5 MiB | `githubapp`, `server/webhook.go` |
| Retorno forjado do GitHub na criação do App | O cookie de sessão é `SameSite=Strict` e não acompanha o redirecionamento; o callback exige o `state` aleatório de uso único (15 min, comparação em tempo constante). `code` validado por regex antes de ir à URL da API. Resposta com `Referrer-Policy: no-referrer` | `server/githubsetup.go`, `githubapp.ConvertManifest` |
| Vazamento da credencial da Cloudflare (a Global API Key dá acesso total à conta; prefira um token restrito) | Guardada só no SQLite (0600); enviada apenas em cabeçalhos (`Authorization` ou `X-Auth-Email`/`X-Auth-Key`) para `api.cloudflare.com`; nunca em log, argv, URL ou ambiente das apps; não volta ao navegador | `cloudflare`, `settings` |
| Assistente de IA agindo sem ordem (ou induzido por texto de um log/repositório) | As ferramentas são só os comandos da CLI, pelas mesmas rotas e validações; consultas rodam sozinhas, o que altera o servidor espera a aprovação do usuário na tela (o modelo não consegue passar `--yes`); segredos (`apps env`, tokens, senhas, `raw`) não são oferecidos; as ferramentas extras (`server/aitools.go`) só leem: arquivos do código ficam presos à pasta do app (sem `..` nem links para fora) e nomes de segredo (`.env`, `*.pem`, chaves, `.npmrc`…) são recusados; a descoberta com IA só envia ao modelo a árvore e arquivos-chave (sem segredos) e o resultado apenas preenche o formulário; saídas das ferramentas são tratadas como dados; limite de 10 passos e 5 min por pedido; ações aprovadas ficam nos eventos | `ai`, `server/ai.go` |
| Vazamento da chave da API de IA | Só no SQLite (0600) e no cabeçalho para o endereço configurado (https, ou http só em localhost); não volta ao navegador nem vai a log/argv; `/ai/chat` recusa token e socket da CLI, para não gastar a chave | `settings`, `ai`, `server/ai.go` |
| Vazamento do token do GitHub | Token de 1 h, só leitura, restrito ao repositório; entregue só ao `git` via `GIT_CONFIG_*`; nunca em argv/log/ambiente do build | `githubapp.AuthEnv` |
| Segredos de bancos vazando em `ps`/logs | Senhas só por variável de ambiente ou arquivo 0600 temporário (apagado); nunca em argv; config com senha 0600 | `dbengine` |
| Injeção via nomes de tabela/coleção/chave | Identificadores validados por regex e citados; chaves Redis vão como argumento (sem shell) | `dbengine` |
| Download/restauração de arquivo arbitrário | Nome de backup validado por regex e resolvido dentro de `databases/<nome>/backups` | `dbengine.ValidBackupFile` |
| Banco exposto na internet | Só `127.0.0.1` por padrão; acesso externo é opt-in explícito (e ajusta `pg_hba`) | `dbengine`, UI |
| IP forjado | `X-Real-IP`/`X-Forwarded-Proto` só de loopback | `auth` |
| Dados em repouso | Banco e env files 0600, diretório 0750 | `store`, `deploy` |
| XSS | CSP restritiva (sem inline), templates com escape automático | `server.securityHeaders` |
| Segredos novos no banco copiados junto com o SQLite (senha de registro Docker, canais de notificação, chaves S3, variáveis dos retratos de versão) | Selados com AES-256-GCM (nonce aleatório de 12 bytes, prefixo `v1:`), chave de 256 bits em `<dados>/secret.key` (0600, criada na primeira abertura, nunca substituída se estiver corrompida). Protege uma **cópia** do banco; quem controla o servidor lê a chave. A chave não entra em exportações do painel e, se for perdida, as credenciais seladas precisam ser digitadas de novo | `secretbox` |
| Imagem, contêiner, rede, montagem ou comando inválido chegando ao Docker | Validadores estritos antes de qualquer chamada: referência de imagem (o prefixo `brpanel/` é reservado às versões do próprio painel, e `docker.io/brpanel/x` conta como o mesmo), nomes sem `host`/`none`/`bridge`, capabilities só de uma lista permitida (nunca `SYS_ADMIN`, `NET_ADMIN`, `ALL`…), caminho de montagem sem `..`, espaço ou dois-pontos e nunca um socket de runtime, comando em forma exec sem expansão de shell, caminho relativo (Dockerfile, contexto) sem `..` nem `-` inicial | `validate/docker.go` |
| Pasta do servidor montada em um contêiner dando acesso de root ao host | `DockerBindSource` resolve os atalhos (o trecho existente do caminho) antes de comparar: recusa `/`, o diretório de dados, `/etc`, `/proc`, `/sys`, `/dev`, `/boot`, `/root`, `/run`, `/var/run`, `/var/lib/docker`, `/home`, `/usr`, `/bin`, `/sbin`, `/lib*`, os **pais** desses diretórios (montar `/var` exporia `/var/run/docker.sock`), atalhos quebrados e qualquer `docker.sock`/`containerd.sock`/`podman.sock`/`crio.sock`; um atalho dentro de uma pasta permitida que aponta para `/` vale como `/` | `validate.DockerBindSource` |
| Processo filho do painel herdando segredos do ambiente | `execx.RunOpts` aceita um ambiente explícito (lista de permissão, nunca o do painel), entrada pelo stdin e saída capturada fora do log; segredos não vão em argumentos | `execx` |
| Socket do Docker (equivale a root) e login de registros | Só o processo do painel (root) fala com o socket; ele nunca é montado em contêiner. As respostas de `/api/docker` e da CLI não trazem senha, e a senha do registro vai ao Docker só no cabeçalho `X-Registry-Auth`/config temporária, restrita ao servidor cadastrado | `server/docker.go`, `docker/auth.go` |
| Instalação do Docker trocar pacotes ou confiar numa chave falsa | Nunca roda `apt-get remove`; confere a impressão digital da chave do repositório da Docker e aborta se diferir; pacotes em conflito interrompem a instalação | `docker/install.go` |
| `daemon.json` quebrar o Docker | Só acrescenta chaves ausentes, valida com `dockerd --validate` antes de gravar e guarda uma cópia; JSON ilegível nunca é reescrito | `docker/daemonjson.go` |
| Contêiner alcançar os metadados da nuvem (169.254.169.254) | Regra `DOCKER-USER` instalada por uma unit oneshot (`docker_block_metadata`, melhor esforço; falha vira aviso) | `docker/install.go` |
| Contêiner alcançar o banco de outro app | Cada banco do servidor visto por contêineres tem a própria rede `brpanel-hostdb-<banco>` (`/29`) e o app entra só nas redes dos bancos que cita; o repasse escuta no gateway dessa rede e o serviço tem `IPAddressDeny=any` + `IPAddressAllow=<sub-rede> 127.0.0.0/8` | `dbengine/hostfwd.go` |
| Banco em contêiner exposto ou alcançável por outros contêineres | Cada banco em contêiner fica na própria rede `brpanel-db-<nome>` (só os apps que o citam entram) e publica a porta em `127.0.0.1` com IPv4 explícito; `0.0.0.0` só com o acesso externo ligado, e a tela e o log avisam que **o Docker ignora o UFW** nessa porta (restrinja por IP de origem na cadeia `DOCKER-USER`). Contêiner endurecido (`cap_drop ALL` com as sete capabilities das imagens oficiais, `no-new-privileges`, limite de processos, logs rotacionados); a exclusão é recusada enquanto há apps na rede | `dbengine/dockerdb.go`, `dbengine/docker.go` |
| Senha do banco em contêiner na linha de comando do `exec` | Clientes recebem a senha por variável de ambiente do exec ou pelo stdin (`ALTER USER`, `CONFIG SET requirepass`, valor de chave), nunca em argv; a senha do Redis fica em `redis.conf` 0600 e não em `Cmd`, e o `mongodump`/`mongorestore` recebem a URI por `--config` (arquivo 0600 em `run/`, apagado em seguida); teste confere o corpo das chamadas | `dbengine/containerrunner.go`, `dbengine/dockerdb.go` |

## Limitações conhecidas
- Contêineres em qualquer rede bridge ainda alcançam serviços do host ouvindo em `0.0.0.0` e o próprio painel quando `-addr` não é loopback: use `-addr 127.0.0.1:…` atrás do Nginx (ou descarte no INPUT o tráfego das bridges para a porta do painel). Um app em contêiner que cita um banco do servidor cria uma dependência de firewall (regra do `ufw` acima).
- Todos os bancos rodam com o mesmo usuário de sistema (`brdb`): isolamento por porta/credencial, não por usuário do SO.
- Senhas dos bancos ficam em texto no SQLite (necessárias para as referências `${{db.VAR}}`).
- Segredos (chave `.pem`, segredo do webhook, chave da Cloudflare e da IA) ficam **em texto** no SQLite; proteja o disco e os backups. Só os segredos novos do Docker (registros, notificações, S3, retratos de versão) são selados com `secretbox`, e a chave fica na mesma pasta de dados: o selo protege uma cópia do banco, não um servidor comprometido.
- O deploy não é atômico nem sem queda de serviço: o build roda no diretório do serviço em execução.
- Não há proteção contra repetição de webhooks assinados (apenas dispara outro deploy).
- Repositórios privados via SSH exigem uma chave de deploy gerenciada manualmente.

Para reportar uma vulnerabilidade, veja `SECURITY.md`.
