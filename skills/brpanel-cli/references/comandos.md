# Referência dos comandos do `brpanel`

Todos os comandos. Se uma linha daqui discordar do programa, vale o programa: `brpanel help COMANDO`.
No servidor use `sudo brpanel ...`. De outro computador, depois do `brpanel login`, sem `sudo`.

**Opções de qualquer comando:** `--json` (saída em JSON), `--yes` (confirma o que apaga),
`--data PASTA` (pasta de dados do painel, padrão `/var/lib/brpanel`) e `--local` (usa o socket do
servidor mesmo com login remoto salvo).

**Sinônimos aceitos** (para não travar): `app`/`aplicacao` = `apps`, `db`/`banco` = `dbs`,
`ls`/`list`, `rm`/`remove`/`delete`, `info`/`show`, `redeploy`/`deploy`, `log`/`logs`.
Atalhos: `brpanel ls`, `brpanel deploy NOME`, `brpanel logs NOME`, `brpanel install n8n`.
As palavras dos comandos são em inglês; as mensagens, em português.

Convenção: em `NOME` você coloca o nome da app ou do banco; `--opção VALOR` leva um valor;
`--opção` sozinha é uma chave liga/desliga (`--no-opção` desliga, quando existe).

## Geral

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `status` | Servidor (CPU, memória, disco) e estado de cada app e banco | | `brpanel status` |
| `events` | Últimos acontecimentos (deploys, backups, criações) | `--limit N` (até 30) | `brpanel events --limit 5` |
| `guide` | Guia completo em texto puro, sempre atual | | `brpanel guide` |
| `skills install` | Grava os skills de agente em `~/.claude/skills`; rode de novo para atualizar | `--dir PASTA` | `brpanel skills install` |
| `version` | Mostra a versão deste programa | | `brpanel version` |
| `update` | Vê se há versão nova e pergunta antes de atualizar (no servidor reinicia o painel) | `--check`, `--notice on\|off` | `brpanel update --check` |
| `help` | Lista os comandos ou explica um | | `brpanel help apps deploy` |

## Aplicações

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `apps list` | Lista as apps com estado e domínio | | `brpanel apps list --json` |
| `apps show NOME` | Configuração e estado de uma app (sem as variáveis) | | `brpanel apps show loja` |
| `apps move NOME` | Muda a app para outro servidor: sobe no novo e só depois sai do antigo; casos que não podem mudar são recusados com o motivo | `--to SERVIDOR` obrigatória (`local` = este servidor) | `brpanel apps move loja --to loja2` |
| `apps clone NOME` | Clona uma app Docker em outro servidor usando a imagem pronta da versão ativa, sem reconstruir e sem domínio, para testar antes de promover | `--to SERVIDOR` obrigatória (`local` = este servidor), `--name NOME` (opcional) | `brpanel apps clone loja --to srv2 --name loja-teste` |
| `apps test NOME` | Testa a app (ou clone) por sondagem HTTP privada no servidor dela, sem expor na internet (status, tempo e início do corpo) | | `brpanel apps test loja-teste` |
| `apps promote NOME` | Promove um clone saudável: transfere o domínio (e extras/DNS) da origem para o clone e só depois tira o domínio da origem (que segue rodando sem domínio) | | `brpanel apps promote loja-teste` |
| `apps create` | Cria a app a partir de um repositório Git e já faz o 1º deploy | `--repo URL` (obrigatória, ou `--image IMAGEM` ou `--dockerfile CAMINHO` com `--runtime docker`), `--name`, `--node SERVIDOR|auto|local` (servidor onde a app roda; `auto` deixa o painel escolher o com mais memória livre), `--env CHAVE=VALOR` (repetível), `--project PROJETO` (cria dentro de um projeto que já existe), `--wait`, `--timeout SEGUNDOS` e as opções de configuração abaixo | `brpanel apps create --repo https://github.com/exemplo/loja --name loja --domain loja.example.com --wait` |
| `apps set NOME` | Muda a configuração (só o que você passar). Vale após `apps deploy` | `--repo URL` e as opções de configuração abaixo | `brpanel apps set loja --replicas 2 --memory-mb 512` |
| `apps deploy NOME` | Baixa o código, faz o build e reinicia | `--wait`, `--timeout SEGUNDOS`, `--clean` (refaz do zero, demora mais) | `brpanel apps deploy loja --wait` |
| `apps wait NOME` | Espera o deploy em andamento; sai com erro se falhar | `--timeout SEGUNDOS` | `brpanel apps wait loja` |
| `apps start NOME` | Liga a app | | `brpanel apps start loja` |
| `apps stop NOME` | Desliga a app (o site sai do ar) | | `brpanel apps stop loja` |
| `apps restart NOME` | Reinicia (com várias instâncias, uma por vez) | | `brpanel apps restart loja` |
| `apps logs NOME` | Mostra o log | `--kind service` (app rodando) ou `--kind deploy` (último deploy), `--lines N` (10 a 5000) | `brpanel apps logs loja --kind deploy --lines 100` |
| `apps releases NOME` | Lista as versões de um app Docker (uma por deploy) e diz quais podem voltar | | `brpanel apps releases loja` |
| `apps rollback NOME [VERSAO]` | Volta um app Docker a uma versão anterior (padrão: a anterior), sem build; a atual segue no ar até a antiga ficar saudável | `--yes` obrigatório | `brpanel apps rollback loja 3 --yes` |
| `apps exec NOME -- COMANDO` | Roda um comando dentro do contêiner de um app Docker (até 100 s e 256 KiB); sai com erro se o código não for 0 | `--instance N`, `--service NOME`, `--argv` (sem shell, para imagens sem sh) | `brpanel apps exec loja -- 'ls -la /app'` |
| `apps delete NOME` | Exclui a app, o serviço, o site **e as pastas de armazenamento com os backups delas**. Não apaga bancos | `--yes` obrigatório | `brpanel apps delete loja --yes` |
| `apps hook NOME` | URL de deploy para CI: ativa e mostra o segredo **uma vez** (é segredo, não repita na conversa) | `--regenerate` (troca o segredo), `--off` (desativa) | `brpanel apps hook loja` |
| `apps jobs NOME` | Lista as tarefas agendadas (cron) do app: agenda, estado, última e próxima execução | `--runs TAREFA` (histórico e saída das últimas execuções de uma tarefa) | `brpanel apps jobs loja --runs limpeza` |
| `apps job-add NOME TAREFA` | Cria uma tarefa agendada: comando que roda sozinho no horário (cron de 5 campos, hora do servidor). Em app Docker roda dentro do contêiner | `--schedule CRON` obrigatória (ex.: `'0 3 * * *'`, `@daily`), `--command COMANDO` obrigatório (`sh -c`, até 2000 caracteres), `--service SERVICO` (compose), `--timeout SEGUNDOS` (padrão 600, máximo 3600) | `brpanel apps job-add loja limpeza --schedule '0 3 * * *' --command 'node scripts/limpa.js'` |
| `apps job-run NOME TAREFA` | Roda a tarefa agora, em segundo plano; veja o resultado com `apps jobs NOME --runs TAREFA` | | `brpanel apps job-run loja limpeza` |
| `apps job-remove NOME TAREFA` | Remove a tarefa e o histórico dela | `--yes` obrigatório | `brpanel apps job-remove loja limpeza --yes` |

**Opções de configuração** (valem em `apps create` e `apps set`): `--branch BRANCH` (padrão `main`),
`--root PASTA` (monorepo: pasta da app no repositório, como `apps/web`), `--watch PADROES` (monorepo:
pastas extras que também publicam), `--domain DOMINIO` (`--domain auto` gera `NOME.IP.sslip.io`, sem DNS e só HTTP), `--edge panel|node` (onde ficam o Nginx e o SSL: `panel` = este servidor, padrão; `node` = no servidor remoto da app, exige domínio), `--port PORTA` (1024 a 65535; vazio = o
painel escolhe), `--build COMANDO`, `--start COMANDO` (use `$PORT` e `$HOST`), `--replicas N` (1 a 16),
`--memory-mb MB` (0 = sem limite, ou 32 em diante), `--cpu-percent PCT` (0 = sem limite, ou 5 em
diante; 100 = uma CPU), `--rate-limit REQ_S` (0 = desligado), `--auto-deploy` / `--no-auto-deploy`,
`--autoscale` / `--no-autoscale`, `--scale-min N`, `--scale-max N`, `--scale-cpu PCT` (10 a 95),
`--scale-mem PCT` (0 = ignorar, ou 10 a 95).

**Apps Docker** (opções de `apps create` e `apps set`): `--runtime systemd|docker` (padrão `systemd`;
só vale ao criar, o runtime não muda depois), `--image IMAGEM` (imagem pronta, como `nginx:1.27`;
obrigatória com `--runtime docker`), `--registry NOME` (registro cadastrado em `docker registry-list`),
`--container-port PORTA` (porta DENTRO do contêiner; `--port` é a porta no servidor), `--cmd TEXTO`
(troca o CMD da imagem, sem `sh -c`), `--health-path /CAMINHO` (o deploy só troca de versão quando esse
caminho responde 2xx/3xx), `--health-host HOST`, `--health-any` / `--no-health-any` (aceita qualquer
status abaixo de 500), `--strategy bluegreen|recreate` (bluegreen troca sem parada e exige domínio;
recreate troca no lugar), `--hardening standard|strict|permissive`, `--cap-add CAP` (repetível, só as
capabilities permitidas) e `--read-only` / `--no-read-only`. Um deploy novo sobe a versão nova ao
lado da antiga e só troca se ela ficar saudável; se falhar, a antiga continua no ar. Exemplo:
`brpanel apps create --runtime docker --image nginx:1.27 --name site --domain site.example.com --container-port 80 --wait`.

**Portas TCP/UDP cruas** (apps Docker que não são HTTP: SMTP, MQTT, TURN, jogos): `--publish
PORTA_DO_SERVIDOR:PORTA_DO_CONTÊINER[/udp]` (repetível; a lista informada substitui a anterior;
`--unpublish` remove todas). Por padrão a porta fica só em `127.0.0.1`. Para abrir ao mundo escreva
`0.0.0.0:PORTA:PORTA` e confirme com `--publish-public`; portas abaixo de 1024 pedem `--publish-low`;
22, 80 e 443 nunca. ATENÇÃO: o Docker publica antes do UFW, então `ufw deny` não protege uma porta
aberta ao mundo (use uma regra na cadeia `DOCKER-USER`). Com portas publicadas o app usa a estratégia
`recreate` e uma instância só. Exemplo:
`brpanel apps set smtp --publish 0.0.0.0:2525:25 --publish-public`.

**Construir de um Dockerfile** (no lugar de `--image`, com `--runtime docker`): `--dockerfile CAMINHO`
(Dockerfile do repositório, relativo à raiz do repositório; exige `--repo`), `--context PASTA` (pasta enviada
ao build; o Dockerfile precisa estar dentro dela), `--target ESTAGIO`, `--build-arg CHAVE=VALOR`
(repetível; visível no histórico da imagem, nomes com SENHA, SECRET, TOKEN ou KEY são recusados; a lista
informada substitui a anterior), `--build-secret NOME` (repetível; nome de uma variável da app entregue
ao build como segredo do BuildKit, fora da imagem; a variável precisa existir em `--env`),
`--platform linux/amd64` e `--pull` / `--no-pull` (busca de novo as imagens base; vale sempre para
`latest`). Os builds rodam um por vez. Exemplo:
`brpanel apps create --runtime docker --dockerfile Dockerfile --repo https://github.com/exemplo/api --name api --domain api.example.com --container-port 3000 --build-arg NODE_ENV=production --env NPM_TOKEN=valor --build-secret NPM_TOKEN --wait`.

**Sem Dockerfile no repositório** (no lugar de `--image` e `--dockerfile`, com `--runtime docker`):
`--source auto` (exige `--repo`). O painel reconhece o tipo do código (Node.js com npm/pnpm/yarn/bun,
Go, Python, Rust, Ruby, PHP ou site estático), gera o Dockerfile (usuário sem privilégios, cache de
dependências, o app lê `$PORT`) e constrói a imagem. `--build COMANDO` (só Node.js), `--start COMANDO`
(roda dentro do contêiner), `--root PASTA` (monorepo: o build usa o repositório inteiro e roda nessa
pasta), `--container-port PORTA` e `--platform linux/amd64` continuam valendo; vazios, o painel deriva
tudo dos arquivos do repositório a cada deploy. Se o repositório já tem um Dockerfile, prefira
`--dockerfile`. Exemplo:
`brpanel apps create --runtime docker --source auto --repo https://github.com/exemplo/site --name site --domain site.example.com --wait`.

**Docker Compose** (no lugar de `--image` e `--dockerfile`, com `--runtime docker`): `--source compose`, ou
direto `--compose-file CAMINHO` (arquivo do repositório, relativo à raiz dele; sem ele o painel
procura compose.yaml, compose.yml, docker-compose.yaml e docker-compose.yml; exige `--repo`) ou
`--compose-inline-file ARQUIVO` (lê um arquivo do SEU computador e o guarda no painel; dispensa `--repo`,
mas exige `--name`). `--compose-service NOME` escolhe o serviço de entrada (o que recebe as visitas pelo
domínio; padrão: o único que declara uma porta) e `--compose-port PORTA` a porta dele dentro do contêiner.
O painel confere o arquivo contra uma lista do que é permitido e roda a cópia conferida: sem `privileged`,
sem o socket do Docker, sem binds de pastas do servidor, sem portas publicadas (só o serviço de entrada,
em 127.0.0.1, atrás do domínio), imagens que o arquivo declara são baixadas e as com `build:` são
construídas. Cada serviço recebe limites de memória e processos, `init`, `no-new-privileges` e logs
rotacionados. Volumes nomeados viram pastas em Armazenamento (com backup). Uma instância de cada
serviço: não há `--replicas` nem autoscale. Se a versão nova não subir, a anterior volta sozinha.
`apps exec NOME --service SERVICO -- COMANDO` roda um comando em um serviço. Exemplo:
`brpanel apps create --runtime docker --compose-file deploy/compose.yaml --repo https://github.com/exemplo/pilha --name pilha --domain pilha.example.com --compose-service web --compose-port 3000 --wait`.

## Variáveis de ambiente

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `apps env NOME` | Mostra as variáveis (**podem ter segredos**) | | `brpanel apps env loja` |
| `apps env-set NOME CHAVE=VALOR ...` | Cria ou troca variáveis; as outras ficam como estão | `--deploy` (deploy logo depois) | `brpanel apps env-set loja NODE_ENV=production --deploy` |
| `apps env-unset NOME CHAVE ...` | Remove variáveis | `--deploy` | `brpanel apps env-unset loja DEBUG` |

## Site (Nginx)

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `apps domain-add NOME DOMINIO` | Domínio extra (certificado próprio), redirecionamento ou domínio para outra porta do contêiner | `--redirect-to DOMINIO`, `--permanent` (301), `--port PORTA` (app Docker), `--label TEXTO` | `brpanel apps domain-add loja www.example.com --redirect-to example.com --permanent` · `brpanel apps domain-add arquivos s3.example.com --port 9000 --label "API S3"` |
| `apps domain-remove NOME DOMINIO` | Remove domínio extra ou redirecionamento | | `brpanel apps domain-remove loja shop.example.com` |
| `apps maintenance NOME on` ou `off` | Liga ou desliga a página de manutenção (503) | `--title TEXTO`, `--text TEXTO` | `brpanel apps maintenance loja on --title 'Voltamos já'` |
| `apps auth-add NOME USUARIO` | Senha no site (a senha vem da entrada padrão) | `--password-stdin` obrigatória | `printf '%s' 'senha-de-exemplo' \| brpanel apps auth-add loja cliente --password-stdin` |
| `apps auth-remove NOME USUARIO` | Remove um usuário da senha do site | | `brpanel apps auth-remove loja cliente` |
| `apps limits NOME` | Upload máximo e tempo de leitura (0 = padrão) | `--upload-mb MB`, `--read-timeout SEGUNDOS` | `brpanel apps limits loja --upload-mb 100 --read-timeout 120` |

## Bancos de dados

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `dbs list` | Lista os bancos | | `brpanel dbs list` |
| `dbs show NOME` | Estado do banco e as referências `${{...}}` para as apps | | `brpanel dbs show pg` |
| `dbs create` | Cria um banco: serviço systemd (o programa do banco precisa estar instalado) ou contêiner Docker (só precisa do Docker rodando) | `--kind` (`postgres`, `mysql`, `mariadb`, `mongodb`, `redis`) e `--name NOME`, os dois obrigatórios; `--runtime systemd` (padrão) ou `--runtime docker`; `--node SERVIDOR|local` escolhe o servidor onde o banco roda (nomes em `servers list`); `--version VERSAO` escolhe a versão: PostgreSQL `18` (padrão), `17`, `16`, `15` ou `14`; Redis `valkey` (padrão, quando o servidor tem o pacote) ou `redis`; com `--runtime docker` vale qualquer tag da imagem (ex. `7.4`; `mysql` usa a imagem do MariaDB); a versão não muda depois de criado; `--extensions LISTA` (só PostgreSQL, separadas por vírgula: `pgvector`, `postgis`, `pg_trgm`, `uuid-ossp`, `citext`, `hstore`, `pg_stat_statements`; em Docker só `pgvector` ou `postgis`, não os dois); `--project PROJETO` cria dentro de um projeto que já existe | `brpanel dbs create --kind redis --name cache --runtime docker` |
| `dbs extension NOME EXTENSAO` | Liga uma extensão num PostgreSQL já criado; `pg_stat_statements` reinicia o banco; em contêiner, `pgvector` e `postgis` só em bancos criados com elas | | `brpanel dbs extension pg pgvector` |
| `dbs limits NOME` | Limite de memória e de CPU do banco (0 = sem limite); o banco reinicia | `--memory-mb MB` (32 a 1048576), `--cpu-percent PERCENTUAL` (5 a 6400; 100 = um núcleo) | `brpanel dbs limits pg --memory-mb 512 --cpu-percent 100` |
| `dbs start NOME` | Liga o banco | | `brpanel dbs start pg` |
| `dbs stop NOME` | Desliga o banco | | `brpanel dbs stop pg` |
| `dbs restart NOME` | Reinicia o banco | | `brpanel dbs restart pg` |
| `dbs backup NOME` | Backup agora (segundo plano) | | `brpanel dbs backup pg` |
| `dbs regenerate NOME` | Troca a senha do banco; as apps que o usam precisam de novo deploy | `--yes` obrigatório | `brpanel dbs regenerate pg --yes` |
| `dbs pool-on NOME` | Liga o pooler de conexões (PgBouncer, modo transação) de um banco PostgreSQL, em porta própria; as apps usam `${{NOME.POOL_URL}}` ou `DATABASE_POOL_URL` e as variáveis de sempre não mudam. Roda em segundo plano | | `brpanel dbs pool-on pg` |
| `dbs pool-off NOME` | Desliga o pooler e libera a porta; apps que usam `POOL_URL` precisam voltar para `${{NOME.URL}}` | | `brpanel dbs pool-off pg` |
| `dbs pool-status NOME` | Mostra se o pooler está ligado, a porta e o estado (sem senha) | | `brpanel dbs pool-status pg --json` |
| `dbs pitr-on NOME` | Liga "Recuperar até uma data e hora" de um PostgreSQL com serviço systemd: histórico cifrado no destino S3, reinicia o banco uma vez e faz o primeiro backup completo; depois o painel faz completo semanal e diferencial diário | `--destino NOME` (destino S3; padrão o que o banco já usa), `--keep N` (backups completos guardados, 1 a 30, padrão 2) | `brpanel dbs pitr-on pg --destino nuvem --keep 2` |
| `dbs pitr-off NOME` | Desliga o histórico (o banco reinicia uma vez); o que já está no S3 fica guardado | | `brpanel dbs pitr-off pg` |
| `dbs pitr-window NOME` | Mostra até onde dá para voltar (do backup mais antigo até agora) e os backups do histórico | | `brpanel dbs pitr-window pg --json` |
| `dbs pitr-restore NOME` | Recupera o banco até uma data e hora. Por padrão cria um banco NOVO ao lado e não toca no original; com `--replace` troca os dados do próprio banco (guarda os antigos até dar certo) | `--target DATA-HORA` obrigatório, com fuso (`2026-12-03T14:30:00-03:00`); `--new-name NOME`; `--replace` (exige `--yes`) | `brpanel dbs pitr-restore pg --target 2026-12-03T14:30:00-03:00 --new-name pg-ontem` |
| `dbs delete NOME` | Exclui o banco **e todos os dados** | `--yes` obrigatório | `brpanel dbs delete pg --yes` |
| `dbs clone NOME` | Cria um banco novo (mesmo tipo e servidor) com os dados de NOME, de um backup existente (local ou S3) ou de uma cópia feita agora; a origem não muda | `--name NOVO` obrigatório; `--backup ARQUIVO` (ex. `20261030-153045.dump`) | `brpanel dbs clone pg --name pg-teste` |
| `dbs users NOME` | Lista os usuários extras (PostgreSQL e MySQL/MariaDB) e a referência `${{NOME.users.USUARIO.URL}}` de cada um | | `brpanel dbs users pg` |
| `dbs user-add NOME` | Cria um usuário extra com senha gerada (mostrada uma vez, nunca vai em argv) | `--user USUARIO` e `--access leitura` ou `escrita` (obrigatórios); `--database BANCO` (um nome novo cria o banco) | `brpanel dbs user-add pg --user relatorios --access leitura` |
| `dbs user-delete NOME USUARIO` | Remove o usuário extra (os dados ficam) | `--yes` obrigatório | `brpanel dbs user-delete pg relatorios --yes` |
| `dbs user-password NOME USUARIO` | Gera senha nova para o usuário extra (mostrada uma vez) | | `brpanel dbs user-password pg relatorios` |
| `dbs access NOME` | Liga ou desliga o acesso externo; ligar exige `--allow` ou `--any-ip` | `--allow IPS` (IPs/CIDR separados por vírgula); `--any-ip` confirma qualquer IP; `--off` desliga; `--tls on\|off`; `--tls-required` (MySQL/MariaDB) | `brpanel dbs access pg --allow 203.0.113.7` |

## Templates (apps prontos, systemd ou Docker)

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `templates list` | Lista os templates (n8n, Uptime Kuma, Gitea, Vaultwarden, Grafana, WordPress…) e como cada um roda | | `brpanel templates list` |
| `templates show ID` | O que instala, o que precisa e o que fazer depois | | `brpanel templates show n8n` |
| `templates install ID` | Instala como app nova | `--name NOME`, `--domain DOMINIO`, `--version VERSAO`, `--api-domain DOMINIO` (MinIO: domínio da API S3), `--field CHAVE=VALOR` (respostas do template; repita), `--runtime systemd|docker`, `--project PROJETO` (a app e os bancos que o template cria entram nesse projeto, que precisa existir), `--wait`, `--timeout SEGUNDOS` | `brpanel templates install vaultwarden --domain senhas.example.com --runtime docker --wait` · `brpanel templates install minio --domain minio.example.com --api-domain s3.example.com --wait` · `brpanel templates install grafana --field GF_SECURITY_ADMIN_USER=ana --wait` |

## Projetos (grupos de serviços: apps e bancos)

Um projeto agrupa apps e bancos (os "serviços"), como no EasyPanel. Cada serviço fica em no máximo
um projeto. Projetos têm nomes próprios (podem repetir o nome de uma app). Excluir um projeto nunca
apaga apps nem bancos: o painel recusa enquanto ele tiver serviços.

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `projects list` | Lista os projetos com os serviços, quantos rodam e quantos falham; no fim, o que está sem projeto | | `brpanel projects list` |
| `projects show NOME` | O projeto e o estado de cada serviço dele (apps e bancos) | | `brpanel projects show loja` |
| `projects create NOME` | Cria um projeto vazio | `--title TEXTO` (até 60 caracteres), `--description TEXTO` (até 300) | `brpanel projects create loja --title 'Loja da Ana'` |
| `projects edit NOME` | Muda título e/ou descrição (só o que você passar); o nome não muda | `--title TEXTO`, `--description TEXTO` | `brpanel projects edit loja --title 'Loja nova'` |
| `projects delete NOME` | Exclui o projeto; recusa se ainda tiver apps ou bancos | `--yes` obrigatório | `brpanel projects delete loja --yes` |
| `projects add NOME SERVICO` | Põe a app ou o banco SERVICO no projeto (se estava em outro, muda de projeto); não reinicia nada | | `brpanel projects add loja pg` |
| `projects remove NOME SERVICO` | Tira o serviço do projeto (fica sem projeto; nada é apagado) | | `brpanel projects remove loja pg` |

## Servidor de e-mail (modelo Stalwart)

Só para apps instaladas pelo modelo `stalwart` (`brpanel templates install stalwart --domain mail.SEU-DOMINIO --field PUBLISH_CONFIRM=true`, que abre as portas 25, 465, 587 e 993 para a internet). O que só o dono pode fazer (PTR no provedor, liberar a porta 25 de saída ou usar relay) aparece na conferência de `mail status`.

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `mail status NOME` | Registros de DNS para criar e a lista de conferência até a nota 10 (DNS, PTR, porta 25 de saída, certificado, MTA-STS), cada item com o que fazer | `--force` (confere de novo agora; sem isso vale a conferência de 1 minuto atrás), `--records` (só os registros) | `brpanel mail status email --force` |
| `mail provision NOME` | Configura o servidor (domínio, DKIM, porta 587, relatórios, MTA-STS em teste, backup); pode rodar de novo; a senha de postmaster@ aparece uma vez | | `brpanel mail provision email` |
| `mail accounts NOME` | Lista as caixas de e-mail | | `brpanel mail accounts email` |
| `mail account-add NOME CAIXA` | Cria a caixa; a senha aparece **uma vez** (é segredo, não repita na conversa) | `--password-stdin` (lê a senha da entrada padrão; sem ela o painel gera uma) | `brpanel mail account-add email ana` |
| `mail account-remove NOME CAIXA` | Apaga a caixa e as mensagens (postmaster não se apaga) | `--yes` obrigatório | `brpanel mail account-remove email ana --yes` |
| `mail dns NOME` | Cria os registros de DNS na Cloudflare (nunca apaga; não cria PTR); exige a integração Cloudflare ligada | | `brpanel mail dns email` |
| `mail extras NOME` | Adiciona mta-sts.DOMINIO à app para servir a política MTA-STS | `--autoconfig` (também autoconfig e autodiscover) | `brpanel mail extras email --autoconfig` |

## Acesso remoto e tokens

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `login SERVIDOR` | Liga este computador a um painel remoto com um token | `--token-stdin`, `--allow-http` | `printf '%s' 'brp_exemplo' \| brpanel login painel.example.com --token-stdin` |
| `logout` | Esquece o servidor remoto salvo | | `brpanel logout` |
| `whoami` | Mostra qual servidor está sendo controlado | | `brpanel whoami` |
| `tokens list` | Lista os tokens (o segredo nunca volta) | | `brpanel tokens list` |
| `tokens create` | Cria um token; o segredo aparece só desta vez | `--name NOME` obrigatória | `brpanel tokens create --name notebook` |
| `tokens revoke ID` | Revoga um token na hora (ID vem de `tokens list`) | `--yes` obrigatório | `brpanel tokens revoke 2 --yes` |

## Notificações

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `notify list` | Lista os canais de aviso (endereços e tokens nunca aparecem) | | `brpanel notify list` |
| `notify add NOME` | Cria um canal (Discord, Slack, Telegram, ntfy, webhook ou e-mail SMTP). Sem `--topics`, recebe tudo menos "backup concluído" | `--type` (`discord`, `slack`, `telegram`, `ntfy`, `webhook`) obrigatória, `--url ENDERECO` (https), `--token TOKEN`, `--chat ID`, `--topics LISTA`, `--apps LISTA`, `--private` (ntfy/webhook/e-mail em rede interna); e-mail: `--host SERVIDOR`, `--port N`, `--user USUARIO`, `--password-stdin` (senha pela entrada padrão), `--from ENDERECO`, `--to LISTA`, `--tls` (`starttls`, `tls` ou `none`) | `brpanel notify add equipe --type discord --url https://discord.com/api/webhooks/123/exemplo --topics deploy_fail,backup_fail` |
| `notify test NOME` | Envia uma mensagem de teste e diz se chegou | | `brpanel notify test equipe` |
| `notify remove NOME` | Remove o canal | `--yes` obrigatório | `brpanel notify remove equipe --yes` |

## Alertas

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `alerts list` | Mostra os alertas ativos e os últimos resolvidos (`brpanel alerts` é o mesmo) | | `brpanel alerts list --json` |
| `alerts rules` | Lista as regras (limite, duração, gravidade, canais, ligada ou não) | | `brpanel alerts rules` |
| `alerts rule-set NOME` | Cria a regra NOME ou altera a que já tem esse nome; só muda o que for passado | `--kind` (`threshold`, `disk_fill`, `offline`, `cert`, `restart_loop`, `oom`), `--target-kind` (`host`, `app`, `db`), `--target NOME`, `--metric METRICA`, `--label ROTULO`, `--op` (`>` ou `<`), `--threshold NUMERO`, `--for SEGUNDOS`, `--severity` (`warn`, `critical`), `--channels LISTA` (nomes de `notify list`), `--enabled` (`on`, `off`) | `brpanel alerts rule-set cpu-loja --target-kind app --target loja --metric cpu --threshold 150 --for 300 --severity critical` |
| `alerts rule-toggle ID` | Liga ou desliga uma regra (o ID vem de `alerts rules`) | | `brpanel alerts rule-toggle 3` |
| `alerts defaults` | Recria as regras padrão apagadas e volta as outras aos valores originais | | `brpanel alerts defaults` |

## Servidores

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `servers list` | Lista este servidor e os outros ligados ao painel (ligado ou sem contato, IP, processador, memória, disco) e os convites pendentes | | `brpanel servers list` |
| `servers invite NOME` | Cria um convite de uso único (vale 1 hora) e mostra o comando para colar como root na VPS nova. O convite é um segredo | | `brpanel servers invite loja2` |
| `servers invite-revoke NOME` | Cancela o convite pendente do servidor NOME: o comando gerado deixa de funcionar na hora; não mexe em servidores já ligados | | `brpanel servers invite-revoke loja2` |
| `servers remove NOME` | Tira o servidor do painel e corta o acesso do agente dele; não apaga nada na VPS | `--yes` obrigatório | `brpanel servers remove loja2 --yes` |
| `servers drain NOME` | Move todas as apps do servidor para outro, uma de cada vez, e diz o que fica (bancos e apps que não podem mudar). Roda em segundo plano | `--to SERVIDOR` (padrão: o painel escolhe; `local` = este), `--yes` obrigatório | `brpanel servers drain loja2 --yes` |
| `servers update NOME` | Atualiza o agente do servidor para a versão do painel (até 5 minutos; as apps continuam rodando) | | `brpanel servers update loja2` |

## Balanceamento (DNS)

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `lb list` | Lista os grupos de balanceamento DNS entre servidores com membros, IPs públicos e estado de saúde | | `brpanel lb list` |
| `lb show DOMINIO` | Mostra os membros, IPs públicos, saúde e registros A no DNS de um domínio balanceado | | `brpanel lb show api.example.com` |
| `lb add DOMINIO APP` | Adiciona um clone (com `edge=node` em outro servidor) ao balanceamento DNS do domínio, configurando o vhost dele sem tirar o domínio do líder | | `brpanel lb add api.example.com api-srv2` |
| `lb remove DOMINIO APP` | Remove um membro do balanceamento DNS do domínio, apaga o vhost no servidor dele e tira seu IP do DNS (o líder só pode sair sozinho) | | `brpanel lb remove api.example.com api-srv2` |

## Backups no S3

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `backup-target list` | Lista os destinos S3 (AWS S3, MinIO, Backblaze B2, R2...); a chave secreta nunca aparece | | `brpanel backup-target list` |
| `backup-target add NOME` | Cria um destino S3. A chave secreta vem pela entrada padrão, nunca na linha de comando | `--endpoint ENDERECO`, `--bucket BUCKET`, `--access-key CHAVE`, `--secret-stdin` (os quatro obrigatórios), `--region REGIAO`, `--prefix PASTA`, `--keep N` (1 a 365, padrão 14), `--path-style on\|off` (padrão `on`; `off` para AWS S3) | `printf '%s' 'chave-secreta-de-exemplo' \| brpanel backup-target add nuvem --endpoint https://minio.example.com --bucket backups --access-key AKEXEMPLO --secret-stdin --keep 7` |
| `backup-target test NOME` | Confere o acesso: lista o bucket, grava e apaga um arquivo pequeno | | `brpanel backup-target test nuvem` |
| `backup-target remove NOME` | Remove o destino; apps e bancos voltam a guardar backups só no servidor e os arquivos já enviados ficam no bucket | `--yes` obrigatório | `brpanel backup-target remove nuvem --yes` |
| `backup-target use DESTINO\|off` | Faz os próximos backups de uma app (volumes) ou de um banco também irem para o destino; `off` volta a só no servidor | `--app NOME` ou `--db NOME` | `brpanel backup-target use nuvem --app loja` |
| `backup-target files` | Lista os backups de uma app ou banco que estão no destino | `--app NOME` ou `--db NOME` | `brpanel backup-target files --db pg --json` |
| `backup-target fetch ARQUIVO` | Baixa um backup do S3 para a lista local; depois restaure pelo painel | `--app NOME` ou `--db NOME` | `brpanel backup-target fetch 20240101-000000.sql.gz --db pg` |

## Cache de builds

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `cache status` | Espaço do cache de pacotes (npm, pip, Go, Cargo...), por ferramenta | | `brpanel cache status` |
| `cache prune` | Apaga o que ninguém usa há N dias (recusa se há deploy rodando) | `--days DIAS` (0 a 3650, padrão 30) | `brpanel cache prune --days 7` |
| `cache clear` | Esvazia todo o cache; o próximo build baixa tudo de novo | `--yes` obrigatório | `brpanel cache clear --yes` |

## Docker

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `docker status` | Estado do Docker (instalado, rodando, versão, buildx, compose, contagens) e avisos; o Docker é opcional | | `brpanel docker status` |
| `docker install` | Instala o Docker Engine com o script oficial (get.docker.com) ou, se ele falhar, pelo repositório oficial (Ubuntu, Debian, Fedora, RHEL, Rocky, AlmaLinux, CentOS, Amazon Linux); se já existe, só confere; nunca remove pacotes | `--wait` | `brpanel docker install --wait` |
| `docker live-restore on\|off` | Liga ou desliga o live-restore no daemon.json e recarrega o Docker sem parar nada (ligado: reiniciar o Docker não derruba os contêineres) | | `brpanel docker live-restore on` |
| `docker registry-list` | Registros de imagens salvos (a senha nunca aparece) | | `brpanel docker registry-list` |
| `docker registry-add NOME` | Salva o login de um registro; senha lida da entrada padrão | `--server HOST`, `--user USUARIO`, `--password-stdin` | `printf '%s' 'token-de-exemplo' \| brpanel docker registry-add ghcr --server ghcr.io --user meu-usuario --password-stdin` |
| `docker registry-remove NOME` | Remove um registro (recusa se um app o usa) | `--yes` obrigatório | `brpanel docker registry-remove ghcr --yes` |
| `docker ps` | Contêineres (do painel e de fora) com estado, dono e portas; portas PÚBLICA respondem para a internet; sem variáveis nem comandos | `--all` inclui os parados | `brpanel docker ps --all` |
| `docker images` | Imagens com tamanho e uso; `brpanel/…` são as versões dos apps (para reverter) | | `brpanel docker images` |
| `docker df` | Disco usado pelo Docker (imagens, volumes, cache), espaço livre e última limpeza | `--refresh` mede de novo | `brpanel docker df` |
| `docker prune` | Limpa o Docker preservando as versões dos apps; recusa durante deploy; volumes perdem dados | `--images`, `--cache`, `--containers`, `--all-images`, `--volumes`, `--yes` obrigatório | `brpanel docker prune --images --cache --yes` |

## Avançado

| Comando | Para quê | Opções | Exemplo |
|---|---|---|---|
| `raw GET ou POST CAMINHO` | Último recurso: chama uma rota do painel direto | campos `campo=valor` | `brpanel raw GET /api/overview` |
