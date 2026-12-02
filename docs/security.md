# Segurança

## Modelo de ameaças
- O painel roda como root e **executa código de repositórios Git** (build e início). Quem controla um repositório cadastrado controla o que roda como o usuário das aplicações. Use um repositório em que você confia e o usuário sem privilégios (Configurações).
- Quem acessa o painel como admin tem execução de código no servidor (comandos de build/início são definidos por ele).
- A internet vê: `/setup` (só antes de configurar, com token), `/login`, `/static/*`, `/webhooks/github` (com HMAC), `/hooks/deploy` (com o segredo da app, veja abaixo) e `/github/app/callback` (só com o `state` de uso único gerado para o admin logado).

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

## Limitações conhecidas
- Todos os bancos rodam com o mesmo usuário de sistema (`brdb`): isolamento por porta/credencial, não por usuário do SO.
- Senhas dos bancos ficam em texto no SQLite (necessárias para as referências `${{db.VAR}}`).
- Segredos (chave `.pem`, segredo do webhook, chave da Cloudflare e da IA) ficam **em texto** no SQLite; proteja o disco e os backups. Só os segredos novos do Docker (registros, notificações, S3, retratos de versão) são selados com `secretbox`, e a chave fica na mesma pasta de dados: o selo protege uma cópia do banco, não um servidor comprometido.
- O deploy não é atômico nem sem queda de serviço: o build roda no diretório do serviço em execução.
- Não há proteção contra repetição de webhooks assinados (apenas dispara outro deploy).
- Repositórios privados via SSH exigem uma chave de deploy gerenciada manualmente.

Para reportar uma vulnerabilidade, veja `SECURITY.md`.

## URL de deploy (CI) e notificações
- **`/hooks/deploy`** é o segundo POST fora de `protected()` (o primeiro é o webhook do GitHub). O segredo (`brd_` + 256 bits aleatórios) vale por app, aparece **uma vez** e só o SHA-256 fica no banco; a comparação final é em tempo constante (`auth.ConstEqual`). A forma documentada é `Authorization: Bearer <segredo>` em `POST /hooks/deploy`; `POST /hooks/deploy/<segredo>` existe para ferramentas que não mexem em cabeçalhos, e por isso o Nginx do painel serve esse caminho com `access_log off` (vhosts do painel gerados antes desta versão ganham o bloco ao republicar o painel). O painel em si não registra caminhos de requisição.
- Segredo desconhecido, trocado ou desativado responde sempre **404** (sem oráculo). Falhas contam num bloqueio **separado do login** (5 falhas por IP, 1 minuto, resposta 429), para que quem erra tokens atrás do mesmo NAT não tranque o admin. Corpo máximo de 1 KiB, ignorado. Vazou o segredo: gere outro na aba Configurações da app (o antigo morre na hora) ou desative. Quem tem o segredo só consegue **pedir um deploy** do que já está cadastrado; não escolhe código nem comandos.
- **Notificações**: o endereço de cada canal (Discord, Slack, ntfy, webhook) e o token (Telegram) são segredos de quem recebe: ficam no banco **cifrados** com a chave do painel (`secret.key`), nunca voltam pela tela, pela API ou pela CLI e não entram em log (o erro de envio não repete o endereço). O envio é só `https` (Discord e Slack só aceitam o host oficial), recusa conectar a endereços privados, de loopback ou link-local, segue no máximo 3 redirecionamentos e só dentro do mesmo host, e tem limite de 5 s por tentativa (uma repetição). A opção "rede privada" (só ntfy e webhook) libera http e endereços internos para um servidor seu: quem cria o canal já é admin. O envio é em segundo plano, com fila limitada; um canal fora do ar nunca atrasa um deploy.
