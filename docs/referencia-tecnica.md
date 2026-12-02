# BR Panel: referência técnica

Painel web leve (Go) para VPS Linux — uma alternativa ao EasyPanel focada em **serviços nativos do
Linux (systemd)**, com Docker como runtime opcional por app.

Informe um repositório Git, branch, comando de build e de início: o painel clona, compila, cria uma
unit `brpanel-<app>.service` e sobe a aplicação. Opcionalmente publica um domínio com Nginx + SSL
automático e faz deploy a cada push via GitHub App. UI em Material 3 (Material Web 2.x), com todos os assets embutidos (sem CDN).

## Instalação e primeiro início

### Instalação rápida (Ubuntu/Debian, root)

```sh
curl -fsSL https://raw.githubusercontent.com/viniciusdev772/br_panel/main/scripts/install.sh | sudo sh
```

O script baixa o binário da última [release](https://github.com/viniciusdev772/br_panel/releases) (amd64 ou arm64),
confere a soma SHA-256, instala em `/usr/local/bin/brpanel`, cria a unit systemd, inicia o serviço e imprime o link
de configuração. Instala o `git` se faltar. Opções: `sh -s -- --with-nginx` (instala também nginx e certbot, para
domínios e SSL) e `sh -s -- --version v0.1.0` (uma versão específica). Rodar de novo **atualiza** o binário (o
anterior fica em `brpanel.bak`) e preserva a unit e os dados. Prefere ler antes de executar? O script é
[`scripts/install.sh`](scripts/install.sh).

### Compilar do código-fonte

Requer Go 1.26+ para compilar (sem CGO; o SQLite é o driver puro-Go `modernc.org/sqlite`) e, no servidor,
`git` e systemd (e opcionalmente `nginx`, `certbot`).

```sh
make build                                   # gera bin/brpanel
sudo install -m 0755 bin/brpanel /usr/local/bin/brpanel
sudo install -m 0644 deployments/systemd/brpanel.service /etc/systemd/system/
sudo systemctl enable --now brpanel
sudo journalctl -u brpanel | grep "PRIMEIRO INÍCIO"   # mostra o link de configuração
```

Abra `http://<IP-do-servidor>:8080/setup`. A tela pede só três coisas:

1. **Código de instalação** — já vem no link do log (também em `/var/lib/brpanel/setup_token`); sem o link, digite-o.
   Impede que outra pessoa configure o painel antes de você; é apagado ao concluir.
2. **Usuário** e **senha** (mín. 12 caracteres).

O usuário do sistema das aplicações (`brapps`) é criado automaticamente. Domínio, SSL e GitHub App ficam
em **Configurações** e só precisam ser preenchidos quando você quiser usá-los. A tela só avisa se faltar
algo indispensável no servidor (root, git, systemd).
Tudo é salvo no banco SQLite `/var/lib/brpanel/brpanel.db` (modo 0600) e pode ser alterado depois em
**Configurações**. Não há variáveis de ambiente: as únicas opções de inicialização são flags.

| Flag | Padrão | Descrição |
|---|---|---|
| `-addr` | `:8080` | Endereço de escuta. Depois de configurar o SSL, use `127.0.0.1:8080` e acesse pelo domínio |
| `-data` | `/var/lib/brpanel` | Banco de dados, logs e arquivos das apps |

Quem já usava a versão anterior: o `apps.json` é importado automaticamente (e renomeado para `.migrated`).

## Escolher o repositório na lista do GitHub App

Com o GitHub App configurado, a tela **Nova aplicação** mostra um campo para buscar entre os repositórios em que o App está instalado (públicos e privados, de todas as instalações). Ao escolher um, o painel preenche a URL e a branch padrão e detecta o projeto. Se o App ainda não está instalado em nenhum repositório, a tela avisa; você também pode digitar a URL na mão. A lista usa um token de instalação com a permissão mínima (*Metadata: read*), usado só para listar.

## Node.js pelo nvm

Projetos Node.js precisam de `node` e `npm` no servidor. O painel instala os dois com o [nvm](https://github.com/nvm-sh/nvm), sem usar os pacotes da distribuição:

- Em **Nova aplicação**, quando a detecção avisa que faltam `node`/`npm`, aparece o botão **Instalar Node.js com nvm**, com o andamento ao vivo; ao terminar, a detecção roda de novo.
- No **deploy**, se um projeto Node.js precisa de `node`/`npm`/`pnpm`/`yarn` e eles não existem, o painel instala sozinho antes de seguir.

O nvm (versão fixa, clonada do GitHub, sem `curl | bash`) fica em `<data>/nvm`. A versão do Node.js é a de **Configurações > Node.js** (padrão **24**; aceita `22`, `20.18.1`, `lts/*`…): evite `lts/*` com dependências antigas, porque o Node 25+ removeu APIs que elas usam. Trocar a versão depois, com o Node.js já instalado, reinstala em segundo plano e religa `node`/`npm`. O corepack é habilitado (`pnpm` e `yarn`). `node`, `npm`, `npx`, `corepack`, `pnpm` e `yarn` são ligados em `/usr/local/bin`, então builds e serviços systemd os encontram. Um `node` que já exista ali (pacote da distribuição) nunca é sobrescrito. Ao terminar, o painel confere que o usuário das aplicações consegue executá-los. Requer `git`, `bash` e `curl` ou `wget`.

## Configuração automática do projeto

Informe só o repositório: o painel dá nome à aplicação, escolhe uma porta livre e descobre como
compilar e iniciar. O botão **Detectar automaticamente** (ou sair do campo do repositório) faz um clone
temporário e mostra o que foi encontrado; se o comando de início ficar vazio, a detecção roda no deploy
e o resultado é salvo na aplicação (editável). Os comandos usam `$PORT` e `$HOST` (127.0.0.1 com domínio,
0.0.0.0 sem domínio).

| Arquivo encontrado | Tipo | Build / início (resumo) |
|---|---|---|
| `package.json` | Node.js | `npm ci`/`pnpm`/`yarn`/`bun` conforme o lockfile + `run build`; início por `start`, Next, Nuxt, Vite ou arquivo principal |
| `go.mod` | Go | `go build -o app .` (ou `./cmd/<x>`) / `./app` |
| `Cargo.toml` | Rust | `cargo build --release` / `./target/release/<nome>` |
| `requirements.txt`, `pyproject.toml` | Python | venv + pip; Django/Flask via gunicorn, FastAPI via uvicorn |
| `Gemfile` | Ruby | `bundle install`; Rails ou Rack |
| `composer.json` | PHP | `composer install`; servidor embutido do PHP |
| `index.html` | Site estático | `python3 -m http.server` |

Um `Procfile` (linha `web:`) define o comando de início, e um `brpanel.json` na raiz do repositório
(`{"build": "...", "start": "...", "port": 8080}`) sobrescreve tudo. Se faltar algum programa no servidor
(node, go, python3…), o painel avisa com a sugestão de instalação antes de tentar compilar.

## Monorepo: vários apps no mesmo repositório

Crie uma aplicação para cada projeto do repositório e informe, em **Pasta do projeto no repositório** (`--root` na CLI), o caminho dele, como `apps/web`. O botão **Descobrir automaticamente** lista as pastas que parecem aplicações (a partir de `workspaces` do package.json, `pnpm-workspace.yaml`, `go.work`, `[workspace]` do Cargo ou das pastas com manifesto) e, ao escolher uma, preenche pasta, nome (`repo-pasta`) e comandos. Bibliotecas aparecem em separado. Nada é criado sozinho.

- **Onde roda.** O build, a detecção e o serviço usam a pasta do projeto (`<data>/apps/<app>/src/<pasta>`); o repositório inteiro é clonado, porque workspaces precisam dos pacotes irmãos. Cada app ocupa o seu próprio clone.
- **Workspaces JavaScript.** O lockfile fica na raiz do workspace, então o comando de build começa com `cd ../..`, instala uma vez para o workspace e constrói só o pacote e os pacotes internos de que ele depende: pnpm `pnpm --filter '<nome>...' run build`, Yarn `workspace` (1) ou `workspaces foreach -Rt --from` (2+), Bun `--filter`, Turborepo `turbo run build --filter='<nome>...'` e Nx `nx build`. Com npm o build usa `--workspace` e **não** constrói os pacotes internos sozinho: use o Turborepo se o app depende de pacotes que precisam de build. A instalação pulada (veja abaixo) vale também aqui.
- **Go, Rust, Python, PHP e Ruby.** O projeto roda na pasta como se fosse um repositório. Em Go, `go.work` na raiz é encontrado automaticamente; membros de um workspace Cargo iniciam por `../../target/release/<binário>`.
- **Quando um push publica.** Com o GitHub App, só os apps afetados pelos arquivos do push são publicados: os da pasta do app e os arquivos globais da raiz (package.json, lockfiles, `pnpm-workspace.yaml`, `turbo.json`, `tsconfig*.json`, `go.work`, `Cargo.toml`…). Em **Outras pastas que também publicam esta aplicação** (`--watch`) você lista pacotes irmãos, um padrão por linha (`packages/ui/**`); um `!` no começo ignora (`!**/*.md`), e **o último padrão que casa vence**. Na dúvida (push forçado, branch nova, sem lista de arquivos, 20 commits ou mais) todos os apps do repositório são publicados. Um app sem pasta continua sendo publicado a cada push. Deploy manual e **Refazer do zero** nunca são filtrados.
- **Fila.** Apps do mesmo repositório com pasta publicam um de cada vez, para um push que atinge vários não rodar vários clones e instalações juntos.
- **Segurança.** A pasta só aceita um caminho relativo simples (sem `..`, barra no começo, `.git` ou caracteres de shell), é conferida depois do clone e não pode passar por link simbólico do repositório. Nomes de pacote só entram nos comandos se forem nomes npm válidos.

## Cache de builds e deploys mais rápidos

- **Código e dependências ficam entre deploys.** O código de cada app fica em `<data>/apps/<app>/src` e é atualizado com `git fetch --depth 1` e `reset --hard`: só a diferença é baixada, e `node_modules`, `.venv`, `target/` e `.next` continuam lá para builds incrementais.
- **Cache de pacotes compartilhado.** `<data>/cache` (dono: usuário das apps) guarda os pacotes de npm, pnpm, Yarn, Bun, pip, Go, Cargo e Composer para todas as apps; o build recebe `npm_config_cache`, `npm_config_store_dir`, `YARN_CACHE_FOLDER`, `BUN_INSTALL_CACHE_DIR`, `XDG_CACHE_HOME`, `GOMODCACHE`, `CARGO_HOME` e `COMPOSER_CACHE_DIR`. As variáveis da própria app vêm depois e podem sobrescrever. O serviço em execução não recebe essas variáveis. As apps compartilham o mesmo usuário, então um build pode ler o que outro baixou (os gerenciadores conferem a integridade dos pacotes); se isso não serve para você, defina `npm_config_cache` etc. nas variáveis da app.
- **Instalação pulada.** Se o comando de build começa com `npm ci`, `npm install`, `pnpm install --frozen-lockfile`, `yarn install --frozen-lockfile`, `bun install` ou `composer install --no-dev --optimize-autoloader` (o que a detecção escreve), e o manifesto, o lockfile, a versão do Node.js e as variáveis dos gerenciadores (`NODE_ENV`, `NPM_CONFIG_*`…) são os do último build que terminou bem, e a pasta instalada existe, o painel pula a instalação e roda o resto do comando. O log diz `dependências iguais às do último deploy: pulando "…"`. Sem lockfile nunca pula; comandos escritos de outro jeito (`npm ci --ignore-scripts`, `;`, `||`) também não.
- **Refazer do zero.** Botão **Refazer do zero** na página da app ou `brpanel apps deploy NOME --clean`: apaga o código baixado, as dependências instaladas e os caches privados da app antes do build. Volumes e armazenamento não são tocados, nem o cache compartilhado. O site pode oscilar durante o build.
- **Ver e limpar o cache.** **Configurações > Cache de builds** mostra o tamanho por ferramenta, com **Limpar itens antigos** (arquivos sem uso há 30 dias; o último uso é o maior entre modificação e acesso) e **Esvaziar tudo**. Na CLI: `brpanel cache status`, `brpanel cache prune --days 7`, `brpanel cache clear --yes`; `brpanel status` mostra o total. A limpeza recusa enquanto há um deploy em andamento. Apagar demais só custa baixar de novo.

## Tráfego alto: instâncias e limites

Na etapa **Desempenho** do formulário da aplicação:

- **Instâncias (1 a 16):** o painel roda várias cópias do projeto como units systemd separadas (`brpanel-<app>.service`, `brpanelr1-<app>.service`…). A instância `k` escuta na porta `PORT + k`, então o projeto só precisa ler `$PORT`. O Nginx recebe um grupo `upstream` com `least_conn`, conexões persistentes e novas tentativas em outra instância quando uma falha (erro de conexão, timeout, 502, 503 ou 504; `POST` nunca é repetido). A cada deploy e a cada reinício, as instâncias são trocadas **uma por vez**, esperando cada uma aceitar conexões, então o site não sai do ar. O balanceamento só existe com domínio. As portas das instâncias ficam reservadas e não colidem com outras aplicações nem com bancos.
- **Memória e CPU por instância:** viram `MemoryMax` (com `MemoryHigh` em 90%, que freia antes de matar) e `CPUQuota` na unit. O limite vale por instância e só atinge aquela aplicação. Toda unit de aplicação também recebe `LimitNOFILE=65536`.
- **Limite de requisições por visitante:** `limit_req` do Nginx por IP, com rajada de 5 vezes o limite (mínimo 20) e erro 429 acima disso. Desligado por padrão.
- **Compressão:** com domínio, o vhost comprime texto (HTML, CSS, JavaScript, JSON, SVG, XML).

### Escalonamento automático

Ligado na mesma etapa, funciona como o escalonamento por **rastreamento de meta** da AWS (Application Auto Scaling, o mesmo modelo do ECS): você define o mínimo e o máximo de instâncias e uma meta de uso médio, e o painel ajusta o número de instâncias sozinho.

| Ideia na AWS | No painel |
|---|---|
| Capacidade mínima e máxima | Mínimo e máximo de instâncias (até 16). As portas até o máximo ficam reservadas para a aplicação. |
| Métrica e valor-alvo | Uso médio de CPU (padrão 60%) e, opcionalmente, de memória. A CPU é medida contra o limite de CPU de cada instância, ou contra um núcleo se não houver limite; a memória, contra o limite de memória. |
| Aumenta rápido | Com a métrica acima da meta por **3 minutos seguidos** (médias de 1 minuto), sobe de forma proporcional: `ceil(instâncias × média ÷ meta)`, até o máximo. |
| Reduz devagar | Só depois de **15 minutos seguidos** abaixo da meta, com a média mais de 10% abaixo dela, e nunca abaixo do mínimo. |
| Várias métricas | Sobe se qualquer uma pedir; desce só se todas permitirem. |
| Cooldown | Depois de aumentar, espera 60 s antes de aumentar de novo; antes de reduzir, espera 300 s desde a última mudança (ajustáveis). |
| Aquecimento | Por 1 minuto depois de uma mudança ou de um deploy, as métricas não contam, porque instâncias novas gastam mais CPU ao iniciar. |
| Sem dados | Se faltar um minuto de métrica (app parada, por exemplo), nada muda. |

Uma instância nova só entra no Nginx depois de aceitar conexões. Uma instância removida sai do Nginx primeiro e é parada 5 segundos depois, para as requisições em andamento terminarem. Cada mudança aparece no histórico de atividades. O painel não escala a aplicação durante um deploy, e escala no máximo uma vez por ciclo de 30 segundos.

O projeto precisa aguentar várias instâncias: nada de sessão, cache ou arquivos gravados só na memória ou no disco de um processo (use um banco ou o Redis). O painel continua sendo um servidor só; distribuir entre máquinas fica fora do escopo.

## Armazenamento (pastas e arquivos que sobrevivem ao deploy)

A aba **Armazenamento** da aplicação guarda o que não pode ser perdido a cada deploy. Cada montagem tem um nome, que vira a variável `VOLUME_<NOME>` com o caminho real, e um caminho dentro do projeto (`storage/uploads`) ou absoluto (`/srv/dados`):

- **Pasta do painel (`volume`):** criada em `<data>/volumes/<app>/<nome>`, pertence ao usuário das aplicações e é a mesma para todas as instâncias. É a opção para uploads, bancos de arquivo e qualquer coisa que não pode sumir no próximo deploy.
- **Pasta que já existe no servidor (`bind`):** liga uma pasta do servidor (por exemplo `/srv/midia`) na aplicação. O painel exige que ela exista, não cria nem apaga, e recusa `/etc`, `/proc`, `/sys`, `/dev`, `/boot`, `/root`, `/run` e o próprio diretório de dados.
- **Arquivo de texto (`file`):** o conteúdo fica no banco (até 256 KB), é gravado em `<data>/files/<app>/<id>` e montado **somente leitura**. Serve para uma configuração que o projeto lê de um arquivo e não altera.

Antes de subir, o painel cria o destino dentro da pasta do projeto e passa `BindPaths=`/`BindReadOnlyPaths=` em todas as instâncias (`ProtectSystem=full` não impede essas montagens). Mudar uma montagem vale no próximo deploy. Remover uma montagem não apaga a pasta; excluir a aplicação apaga volumes, arquivos e backups.

**Backups:** manual ou agendado (diário/semanal), um `.tar.gz` por volume em `<data>/backups/volumes/<app>/` (os 7 mais recentes), com download, restauração e exclusão. Restaurar para as instâncias, troca a pasta do volume e as inicia de novo.

## Templates: apps prontos com um clique, sem Docker

Em **Criar → Templates** (ou `brpanel templates install n8n` na CLI) o painel instala programas conhecidos como uma aplicação comum: baixa o programa oficial, prepara e roda como serviço systemd, com Nginx e SSL se você informar um domínio. Nada de contêineres. Os dados ficam numa pasta de armazenamento (aba **Armazenamento**) que sobrevive a atualizações, entra nos backups de volume e pode ser restaurada. Um novo deploy atualiza para a versão que estiver nas variáveis (`TPL_VERSION`).

| Template | O que é | Origem |
|---|---|---|
| **n8n** | automação de fluxos com editor visual | pacote npm oficial (versão `latest` ou a que você fixar) |
| **Uptime Kuma** | monitoramento de sites com alertas e página de status | tag do repositório oficial |
| **Gitea** | hospedagem de repositórios Git (SQLite) | binário oficial, com a soma SHA-256 publicada conferida antes de usar |

Cada instalação ganha segredos próprios gerados na hora (por exemplo a chave de criptografia do n8n), porta livre, e variáveis certas para o endereço: com domínio, os webhooks já saem com o `https://` correto; sem domínio, o n8n funciona por `http` na porta do servidor. O Node.js, quando falta, o painel instala com o nvm. O n8n precisa de uns 1 GB de memória livre na instalação.

**Criar um template novo** é uma entrada em `internal/templates/catalog.go`: um repositório Git (versão = tag) ou arquivos próprios, o comando de build e o de início (uma linha cada; scripts maiores vão em `Files`), variáveis (`Secret` gera um valor aleatório), e a pasta de armazenamento. Um teste valida o catálogo, e o template só deve ser listado depois de instalado num servidor de verdade. Binários baixados precisam de soma SHA-256 publicada pelo projeto.

## Site: outros endereços, senha, manutenção e limites

A aba **Site** da aplicação (precisa de um domínio principal) controla o que o Nginx faz na frente dela. Cada mudança é validada, testada com `nginx -t` e só então salva; se o Nginx recusar, a configuração anterior volta e nada é guardado.

- **Outros endereços:** domínios extras da mesma aplicação (por exemplo o `www`), cada um com o **próprio certificado** do Let's Encrypt, emitido em segundo plano (o andamento aparece nos Logs). Um endereço pode também **levar para outro endereço**, com redirecionamento permanente (301) ou temporário (302), por exemplo `www` para a raiz ou um domínio antigo para o novo. Até 10 endereços; um domínio não pode ser usado por duas aplicações.
- **Senha para entrar:** usuário e senha (de 8 a 72 caracteres) pela tela. O painel grava só o hash bcrypt, num arquivo `brpanel-<app>.htpasswd` ao lado do vhost, legível apenas pelo root e pelo grupo dos workers do Nginx quando o `user` do `nginx.conf` permite saber qual é. O hash nunca volta para a tela; o desafio do Let's Encrypt continua passando sem senha. Até 10 usuários; repetir o nome troca a senha.
- **Página de manutenção:** liga e desliga, com título e mensagem. Ligada, todos os endereços da aplicação respondem `503` com a página (o texto é sempre escapado) e `Retry-After`, e a aplicação continua rodando.
- **Limites:** tamanho máximo de upload em MB (vazio usa o padrão do Nginx, 1 MB) e tempo de espera pela resposta da aplicação (10 a 3600 s, padrão 300).

Sem Nginx na frente (aplicação sem domínio) nada disso vale; as opções ficam salvas e entram no próximo deploy.

## Bancos de dados (PostgreSQL, MySQL/MariaDB, MongoDB, Redis)

Em **Criar → Banco de dados** o painel provisiona uma instância **dedicada** por banco, como serviço systemd
(`brpaneldb-<nome>.service`) com diretório de dados, porta e senha próprios, rodando com um usuário sem privilégios
(`brdb`, configurável) e ouvindo só em `127.0.0.1`. Nada de Docker: usa os binários do próprio servidor.

- **Instalação:** se o motor não está instalado, a página de criação mostra o que falta e, em Debian/Ubuntu, instala
  com `apt-get` (`postgresql`, `mariadb-server`, `redis-server`) e desativa a instância padrão da distribuição.
  O MongoDB não está nos repositórios padrão: o botão **Instalar** adiciona o repositório oficial (Ubuntu/Debian) e instala a última versão principal (X.0) que existe para a sua distribuição; exige CPU com AVX.
- **Conectar:** URL privada, host, porta, usuário, banco e senha (mascarada, com copiar/mostrar), linha de comando
  pronta (`psql`, `mongosh`, `redis-cli`, `mariadb`) e **regenerar senha**.
- **Variáveis de referência:** em *Variáveis* da aplicação, `${{postgres.DATABASE_URL}}` é resolvido no deploy
  (`DATABASE_URL`/`MONGO_URL`/`REDIS_URL`, `URL`, `HOST`, `PORT`, `USER`, `PASSWORD`, `DATABASE`). Trocar a senha do banco
  não exige editar a aplicação, só um novo deploy. As referências aparecem como **setas** no canvas.
- **Dados:** navegador de tabelas/coleções/chaves (até 50 linhas por item) e criação de uma nova tabela (colunas por tipo), coleção (com documento JSON opcional) ou chave Redis.
- **Backups:** manual ou agendado (diário/semanal), os 14 mais recentes, download e **restauração**
  (`pg_dump -Fc`, `mariadb-dump`, `mongodump --archive`, `redis-cli --rdb`).
- **Acesso externo:** opcional (liga em `0.0.0.0`, ajusta o `pg_hba.conf` no PostgreSQL); libere a porta no firewall.
- Métricas de CPU/RAM, logs do serviço e do provisionamento, iniciar/parar/reiniciar e exclusão.

Validação: PostgreSQL, MariaDB e Redis foram exercitados de ponta a ponta contra servidores reais (criar, conectar,
dados, backup, restauração, senha, acesso externo); MongoDB só tem testes das linhas de comando geradas, pois não
foi possível instalá-lo no ambiente de desenvolvimento.

### Apps com banco ou porta fixos no código

Alguns projetos escrevem `host: "localhost"` (porta 3306) e a própria porta HTTP no código, sem ler variáveis de ambiente. Sem mexer no código:

- **Porta HTTP fixa** (ex.: `const port = 3090`): em **Editar** a aplicação, informe essa porta em **Porta**; o painel a usa no Nginx e no `PORT`.
- **Banco em `localhost:3306`** (ou 5432, 27017, 6379): cada banco do painel usa a própria porta (3307, 5433…), então em **Banco de dados > Configurações** use **Ativar repasse**. O painel cria uma unit de socket do systemd que ouve só em `127.0.0.1:<porta padrão>` e repassa (`systemd-socket-proxyd`) para a porta do banco: não muda o código, vale para qualquer linguagem, persiste no boot e liga o banco sob demanda. Se a porta padrão já estiver em uso (outro serviço, outro repasse), o painel recusa e diz por quê. Excluir o banco remove o repasse.

**Verificação de porta no deploy.** Depois de subir as instâncias, o painel confere (`internal/deploy/portcheck.go`) em que porta cada uma realmente escuta, lendo `/proc/net/tcp{,6}` dos processos do cgroup da unit, e se o systemd a reinicia sozinho (`NRestarts`/`auto-restart`). Só escreve **avisos** no log do deploy, nunca reprova o deploy (um worker sem porta é legítimo):

- **escuta só em outra porta:** diz em quais, procura o número no código (arquivos `.js .ts .py .go .rb .php .java…`, sem seguir links nem `node_modules`; linhas com URL ou palavras como `senha`/`token` ficam de fora) e no comando de início, e sugere `apps set --port N` quando a porta está livre;
- **cai em loop por `EADDRINUSE`/`Address already in use`:** diz quem segura a porta (a unit de outra aplicação, de um banco ou de outra instância do mesmo app). É o que acontece com **duas cópias do mesmo repositório** ou com réplicas de um código que fixa a porta;
- **cai por outro motivo:** mostra as últimas linhas do log do serviço.

O resultado fica em `apps/<app>/portcheck.json` e aparece em `apps show` (`aviso de porta`), na página do app e na saída de `apps deploy --wait`. Quando provado que o app **ignora `PORT`** (escuta só em outra porta, ou duas instâncias dele brigam), o autoscale e `Scale` recusam criar mais instâncias, em vez de criar unidades que só poderiam cair. A verificação espera até 25 s com domínio (o Nginx depende da porta) e 6 s sem; um app saudável a conclui assim que abre a porta.

O aviso se corrige sozinho: o relatório guarda cada instância que estava errada e, quando a página do app, `apps show` ou o autoscale o consultam, o painel confere de novo. Se todas já escutam onde devem (um app lento que abriu a porta depois do prazo, ou um app corrigido e reiniciado), o relatório é descartado e a trava do autoscale cai.

**Por que não há rede isolada por instância.** A porta fixa no código só some de verdade quando o código lê `PORT`. Isolar cada instância em um namespace de rede (como o Docker faz) deixaria rodar duas cópias na mesma porta sem mexer no código, e funciona: num protótipo descartável no servidor, duas cópias na porta 39191 responderam cada uma na sua rede e a porta continuou livre no host. Mas o protótipo também mostrou o custo, e ele recai sobre a produção:

- o app isolado **não alcança os bancos do painel**, que escutam só em `127.0.0.1` (nem pelo IP do host na veth); alcançá-los exigiria `route_localnet` com DNAT, que guias de hardening (CIS) classificam como risco por poder expor serviços de localhost à rede, ou mudar onde os bancos escutam;
- sem NAT o app **não tem saída para a internet**, e o servidor de teste tinha `net.ipv4.ip_forward=0`: seria preciso ligar o encaminhamento do kernel e criar regras de NAT, mudanças de sistema que o painel hoje não faz;
- Docker e UFW alteram a política `FORWARD` do firewall e quebram o roteamento de namespaces próprios; o Nomad, que faz isso sem Docker, depende dos plugins CNI `bridge`, `firewall` e `portmap` e trata portas estáticas em modo bridge como um caso problemático;
- o Nginx passaria a apontar para IPs de veth, e cada instância precisaria de sub-rede, ciclo de vida (criar e desfazer a rede, inclusive depois de queda e de reinício do servidor) e referências `${{db.VAR}}` reescritas.

Cada item é um jeito novo de errar em produção, e nenhum dá para validar sem um servidor de cada tipo (com e sem Docker, UFW, nftables). Por isso o painel **diagnostica** (com o arquivo, a linha e o dono da porta) e protege (sem instâncias extras), em vez de esconder o problema com uma rede por instância.

Crie no banco do painel o mesmo banco, usuário e senha que o código usa, limitados a `127.0.0.1`, `localhost` e `::1` (`CREATE USER 'u'@'127.0.0.1' …`): o painel gera credenciais próprias, e o código usa as dele.

## CLI e agentes de IA

O mesmo binário é uma linha de comando: `sudo brpanel apps list`, `sudo brpanel apps deploy loja --wait`, `sudo brpanel dbs create --kind postgres --name pg`… São 46 comandos (aplicações, variáveis, site/Nginx, bancos, status, eventos), listados na página **CLI** do painel e em `brpanel help`. Sem argumentos de comando, `brpanel` continua iniciando o servidor.

- **No servidor, sem senha nem token.** A CLI fala com o painel em execução por um socket Unix (`<data>/brpanel.sock`, modo 0600, só root), e cada pedido passa pelas mesmas rotas e validações da interface web. Se a pasta de dados não for a padrão, use `--data PASTA`.
- **De qualquer lugar (acesso remoto).** Instale só a CLI no seu computador e conecte com um token:

  ```sh
  curl -fsSL https://raw.githubusercontent.com/viniciusdev772/br_panel/main/scripts/install-cli.sh | sh   # Linux, macOS e Termux (Android arm64)
  ```
  ```powershell
  irm https://raw.githubusercontent.com/viniciusdev772/br_panel/main/scripts/install-cli.ps1 | iex       # Windows (PowerShell)
  ```

  **Download direto dos binários** (sempre a última release; confira com o `.sha256` ao lado de cada um):

  | Sistema | CLI (só a CLI) | SHA-256 |
  |---|---|---|
  | Linux x86_64 | [brpanel-cli-linux-amd64](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-linux-amd64) | [.sha256](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-linux-amd64.sha256) |
  | Linux arm64 | [brpanel-cli-linux-arm64](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-linux-arm64) | [.sha256](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-linux-arm64.sha256) |
  | **Termux (Android arm64)** | [brpanel-cli-android-arm64](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-android-arm64) | [.sha256](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-android-arm64.sha256) |
  | macOS Intel | [brpanel-cli-darwin-amd64](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-darwin-amd64) | [.sha256](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-darwin-amd64.sha256) |
  | macOS Apple Silicon | [brpanel-cli-darwin-arm64](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-darwin-arm64) | [.sha256](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-darwin-arm64.sha256) |
  | Windows x86_64 | [brpanel-cli-windows-amd64.exe](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-windows-amd64.exe) | [.sha256](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-windows-amd64.exe.sha256) |
  | Windows arm64 | [brpanel-cli-windows-arm64.exe](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-windows-arm64.exe) | [.sha256](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-cli-windows-arm64.exe.sha256) |

  Servidor do painel (Linux): [brpanel-linux-amd64](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-linux-amd64) · [brpanel-linux-arm64](https://github.com/viniciusdev772/br_panel/releases/latest/download/brpanel-linux-arm64). No Termux, baixe, rode `chmod +x` e mova para `$PREFIX/bin/brpanel` (o instalador acima já faz isso e ajusta o `~/.bashrc`).

  Depois crie um token na aba **CLI** do painel (ou `sudo brpanel tokens create --name notebook` no servidor) e rode `brpanel login painel.exemplo.com` (a CLI pede o token sem mostrá-lo; em scripts e agentes: `printf '%s' 'brp_…' | brpanel login ENDEREÇO --token-stdin`). `brpanel whoami` mostra o servidor ativo e `brpanel logout` volta ao socket local. O instalador baixa o binário da última release, confere o SHA-256 e instala sem administrador (`~/.local/bin` ou `%LOCALAPPDATA%\Programs\brpanel`). Pelo IP o painel responde em `http://IP:8080` sem SSL; a CLI avisa e exige confirmação (`--allow-http`), então prefira o domínio do painel com SSL.
  Os tokens (`brp_` + 256 bits) valem o mesmo que a tela: só o hash SHA-256 fica no banco, o segredo aparece uma única vez, há até 20, e revogar corta o acesso na hora. Tentativas com token errado bloqueiam o IP por um minuto.
- **Feita para agentes de IA, até os pequenos (4B).** Toda resposta começa com `OK:` ou `ERRO:` e traz linhas `DICA:`, `USO:` e `EXEMPLO:` com o próximo passo; códigos de saída 0 (certo), 1 (o painel recusou) e 2 (comando mal escrito). Erros de digitação sugerem o comando certo, plural/singular e sinônimos funcionam (`app ls`, `apps rm`, `apps env set`), opções desconhecidas listam as válidas e o que apaga dados exige `--yes`. Senhas nunca vão na linha de comando (`--password-stdin`). `--json` em qualquer comando; `--wait` espera o deploy e diz se deu certo.
- **Um catálogo só.** `internal/cli/catalog.go` gera o `--help`, a página `/cli` e o guia para agentes (`brpanel guide`, também em `/cli/guide.txt`), e um teste confere que todo exemplo documentado é aceito pelo parser. Para um agente, cole o bloco da página **CLI** no prompt do sistema ou salve o guia como `AGENTS.md`/`CLAUDE.md` do projeto.
- **Atualização pela própria CLI.** `brpanel version` mostra a versão (gravada no build com `-ldflags -X`; builds locais são `dev`). `brpanel update --check` só diz se há release nova; `brpanel update` pergunta `[s/N]` antes de baixar o binário certo da última release, conferir o `.sha256` e trocá-lo (o anterior fica em `.bak`; no servidor reinicia o `brpanel`). Sem terminal e sem `--yes` ele apenas informa. No terminal, a CLI avisa em uma linha no stderr quando há versão nova, consultando o GitHub no máximo uma vez por dia (2 s de limite), nunca com `--json`; `brpanel update --notice off` silencia. O estado fica em `update.json` na pasta de configuração do usuário.
- **Skills para agentes.** A pasta [`skills/`](../skills/README.md) traz sete skills no formato `SKILL.md` (`brpanel-cli`, `-deploy`, `-dados`, `-site`, `-templates`, `-remoto`, `-diagnostico`) com regras, receitas, uma tabela de erros e a referência de todos os comandos, escritas para funcionar até com modelos pequenos. Copie-as para `~/.claude/skills/` (ou para a pasta de skills do seu agente). Um teste (`internal/cli/skills_test.go`) passa todo comando citado por elas no parser da CLI e exige que cada comando e opção do catálogo esteja na referência, então elas não ensinam comando que não existe.

## Monitoramento e logs

- **CPU e RAM por aplicação:** a cada 15 s o painel lê o cgroup v2 do serviço
  (`/sys/fs/cgroup/system.slice/brpanel-<app>.service`: `cpu.stat` e `memory.current` sem o cache inativo) e guarda
  24 h no SQLite. A página da aplicação mostra gráficos de 1 h/6 h/24 h, uso atual, tempo no ar e reinícios;
  o dashboard mostra CPU/RAM de cada app e RAM, carga, disco e uptime do servidor, atualizados a cada 5 s.
  CPU é em % de um núcleo (200% = dois núcleos). Requer cgroup v2 (padrão nas distros atuais).
- **Logs:** página dedicada por aplicação com o journal do serviço e o log de deploy: 100–5000 linhas,
  filtro por texto, destaque de erros e avisos, acompanhamento ao vivo e download.

## Domínio com Nginx + SSL automático

Requer `nginx` e `certbot` e o DNS apontando para o servidor. Ao informar um **domínio** na aplicação
(com a **porta**), cada deploy:

1. grava `brpanel-<app>.conf` no diretório de vhosts (proxy reverso para `127.0.0.1:<porta>`, com WebSocket);
2. valida (`nginx -t`) e recarrega o Nginx — configuração inválida é revertida e o deploy falha;
3. com e-mail configurado, emite o certificado via `certbot certonly --webroot` e passa o site para HTTPS.
   A renovação fica com o timer do pacote do certbot; um `--deploy-hook` recarrega o Nginx.

Antes de pedir o certificado, o painel espera o DNS aparecer nos resolvedores públicos (até 2 min) e repete o certbot até 3 vezes. Se mesmo assim a emissão falhar, o site continua em HTTP e o próximo deploy tenta de novo; para o painel, a página **GitHub** mostra o motivo e o botão **Tentar de novo**.
O domínio do painel (Configurações) usa o mesmo mecanismo.

### DNS automático na Cloudflare (opcional)

Se o DNS do domínio está na Cloudflare, o painel pode criar o registro por você:

1. Na Cloudflare, escolha a credencial:
   - **Global API Key** (acesso a todos os domínios da conta): **Meu perfil > Tokens de API > Chaves de API > Global API Key**. No painel, preencha também o e-mail da conta. Ela dá acesso total à conta, então só use se aceitar esse risco.
   - **API Token restrito** (recomendado): **Criar token > modelo "Editar DNS da zona"**, com *Zone:Read* e *DNS:Edit* só nas zonas desejadas. Deixe o e-mail em branco.
2. No painel: **Configurações > Cloudflare**, cole a credencial e salve.
3. A cada deploy de uma app com domínio, antes do SSL, o painel procura a zona (o domínio ou um domínio pai) e cria o registro `A` apontando para o IP do servidor, ou o corrige se estiver diferente. O registro fica sem proxy; se você já o deixou com proxy (nuvem laranja), o proxy é mantido. Nada é apagado.

Se algo falhar (zona fora da conta, token sem permissão, servidor atrás de NAT), o deploy só registra um aviso no log e segue. A credencial fica no SQLite e nunca volta para o navegador.

## GitHub App: deploy automático

### Criação automática (recomendado)

Na página **GitHub** do painel:

1. **Domínio do painel.** O GitHub só entrega pushes a um endereço HTTPS público. Se a Cloudflare estiver configurada, informe um domínio (e o e-mail do Let's Encrypt, se ainda não salvo): o painel cria o registro DNS A, publica o painel com Nginx e emite o SSL. Sem a Cloudflare, defina o domínio em **Configurações**, com o DNS já apontando para o servidor.
2. Abra o painel pelo domínio (`https://<domínio>/github`; será preciso entrar de novo) e clique em **Criar GitHub App**. O painel envia ao GitHub o App já preenchido (webhook de push, *Contents: read-only*); você só confirma lá.
3. O GitHub devolve você ao painel, que guarda sozinho o App ID, a chave privada e o segredo do webhook. Depois, instale o App nos repositórios e marque **Deploy automático** na aplicação.

### Configuração manual

1. Crie um GitHub App (a página **GitHub** do painel mostra a URL do webhook e as permissões):
   webhook em `https://<domínio-do-painel>/webhooks/github`, content type JSON, evento **Push**,
   permissão **Contents: read-only**.
2. Em **Configurações**, salve o segredo do webhook; para repositórios **privados**, salve também o App ID e a
   chave privada (.pem). O painel gera um token de instalação de 1 hora, limitado ao repositório e somente
   leitura, entregue só ao `git` (nunca ao build nem à aplicação, e nunca gravado em `.git/config`).
3. Instale o App no repositório e marque **Deploy automático** na aplicação.

O webhook valida `X-Hub-Signature-256` (HMAC-SHA256, tempo constante). Pushes durante um deploy geram uma
nova execução ao final.

## Notificações e URL de deploy (CI)

**Canais** (`/integrations`, `brpanel notify ...`): `kind` = `discord`, `slack`, `telegram`, `ntfy` ou `webhook`. A configuração (endereço, token, chat) fica em `notify_channels.config`, JSON cifrado com `secretbox`. O `Store` entrega cada evento com assunto (`AddEventT`) a uma fila de envio de `server` (2 trabalhadores, 128 eventos; o excedente é descartado e continua no feed de atividades). Assuntos: `deploy_ok`, `deploy_fail`, `rollback`, `backup_fail`, `backup_ok`, `unhealthy`, `oom`, `crash`, `job_fail`, `disk_low`. Sem assuntos escolhidos o canal recebe todos menos `backup_ok`; o filtro de aplicações compara com o recurso do evento (app ou banco).

| Tipo | Endereço | Corpo / cabeçalhos |
|---|---|---|
| Discord | `https://discord.com/api/webhooks/…` | JSON `username`, `content`, `embeds[0]` (`title`, `description`, `color`, `timestamp`), `allowed_mentions` vazio |
| Slack | `https://hooks.slack.com/services/…` | JSON `{"text": "*Título* — app\nmensagem"}` |
| Telegram | token do bot + chat (número ou `@canal`) | `POST api.telegram.org/bot<token>/sendMessage` com `chat_id`, `text` |
| ntfy | `https://servidor/<tópico>` (+ token opcional) | corpo = mensagem; `Title`, `Priority` (high/default/low), `Tags`; `Authorization: Bearer` se houver token |
| Webhook | qualquer `https://…` | JSON `{"event","app","message","time"}` (RFC 3339 UTC) |

Cada tentativa tem 5 s e há uma repetição em erro de rede, 429 ou 5xx. A opção `--private` (ntfy e webhook) aceita `http` e endereços da rede interna.

**URL de deploy** (`brpanel apps hook NOME`, aba Configurações da app): `POST /hooks/deploy` com `Authorization: Bearer brd_…` (ou `POST /hooks/deploy/<segredo>`). Responde `202` com texto; `?clean=1` refaz do zero; se já há um deploy rodando, marca um deploy pendente para depois dele (como um push durante um deploy). Segredo errado, trocado ou desativado: `404`; 5 falhas do mesmo IP: `429` por 1 minuto (contador separado do login). Modelo de ameaça em `docs/security.md`.

### Tarefas agendadas (cron)

Tabelas `jobs` e `job_runs` (migração 13). `internal/cron` lê a agenda (`* , - /`, nomes de mês e dia, `@hourly`…`@yearly`; dia do mês e dia da semana juntos valem como "ou") e calcula a próxima batida em horário de parede do fuso do servidor: uma hora que não existe (salto de verão) roda uma vez logo depois do salto, uma hora repetida (volta do horário) roda só na primeira vez. `Deployer.RunJobScheduler` acorda a cada 30 s e dispara cada tarefa ligada que teve uma batida desde o tick anterior (uma vez, mesmo que o painel tenha ficado parado), a menos que a execução anterior ainda esteja em curso ou o app esteja em deploy. Execuções abertas por um painel que reiniciou são fechadas na partida. Runtime systemd: `runuser -u <usuário dos apps> -m -- sh -c <comando>` na pasta do projeto, com o ambiente do build (`PORT`, `HOST`, variáveis do app, `BRPANEL_APP`, `BRPANEL_JOB`), em grupo de processos próprio (o tempo limite mata a árvore). Runtime Docker: `exec` no contêiner em execução da versão ativa (rótulos `brpanel.app`, `brpanel.kind=app`, `brpanel.release`; menor `brpanel.instance`; no compose, `com.docker.compose.service`) com o ambiente do próprio contêiner; ao estourar o tempo o painel mata o processo pelo PID do exec (a imagem não precisa de `timeout`). A imagem precisa de `/bin/sh`. Código de saída 124 = tempo esgotado, -1 = não executou. Rotas: `GET /api/apps/{name}/jobs`, `POST /apps/{name}/jobs`, `POST /apps/{name}/jobs/{id}/{run|toggle|delete}`, `GET /apps/{name}/jobs/{id}/runs`. Limites: 20 tarefas por app, 50 execuções guardadas por tarefa, 16 KiB de saída por execução, comando até 2000 caracteres, tempo limite até 3600 s.

## Backups no S3

**Destinos** (`/integrations`, `brpanel backup-target ...`): tabela `backup_targets` (migração 14) com `endpoint`, `region`, `bucket`, `prefix` (pasta no bucket, sempre `a/b/`), `access_key`, `secret_key` (cifrada com `secretbox`), `path_style` e `keep` (padrão 14, de 1 a 365). `apps.backup_target` e `databases.backup_target` guardam o nome do destino de cada app ou banco (`''` = só local). Remover um destino desliga quem o usava e não apaga nada no bucket.

**Pacote `internal/s3`** (folha, só biblioteca padrão): assinatura SigV4 no cabeçalho (`Authorization`), testada com os vetores da documentação da AWS. Sobre `https` o corpo vai com `x-amz-content-sha256: UNSIGNED-PAYLOAD`; sobre `http` o painel calcula o SHA-256 real do arquivo (lendo-o duas vezes). Arquivos acima de 64 MiB sobem em partes de 64 MiB (`CreateMultipartUpload`, `UploadPart`, `Complete`; falha → `Abort`; a parte cresce se passaria de 10 000 partes). Há `List` (paginado), `Get`, `Delete` e `Check` (lista, grava e apaga `.brpanel-teste`). Estilo caminho (`https://host/bucket/chave`, padrão) ou subdomínio (`https://bucket.host/chave`). Redirecionamentos não são seguidos.

**Chaves no bucket** (relativas ao `prefix` do destino): volumes em `apps/<app>/<volume>-AAAAMMDD-HHMMSS.tar.gz`; bancos em `db/<banco>/AAAAMMDD-HHMMSS.<ext>`. `deploy` e `dbengine` não importam `s3`: recebem `Upload`/`Download` (funções injetadas por `server.New`, que resolvem o destino pelo nome). Depois de cada backup local bem-sucedido, `Deployer.BackupVolumes` e `Manager.Backup` chamam `Upload`; ao final do envio o servidor aplica a **retenção**: lista só `<prefix>apps/<app>/` (ou `db/<banco>/`), agrupa por série (um volume, ou o banco todo) e apaga os mais antigos além de `keep`; nomes que não são de backup do painel nunca são apagados e nada fora da pasta é tocado. Falha no envio: o arquivo local fica, o log da app/banco registra o erro e sai o evento `backup_fail` (aviso nos canais de notificação).

**Restaurar do S3**: `GET /api/backup-targets/files?app=NOME|db=NOME` lista o bucket (a página só consulta o bucket com `?remote=1`, para um destino fora do ar não travar a tela); `POST /apps/{name}/backup-fetch` e `POST /databases/{name}/backup-fetch` (`file=`) baixam o arquivo para a pasta local de backups, de onde a restauração normal (`volume-restore`, `restore`) faz o resto.

## Docker (runtime opcional): base em implementação

O painel está ganhando um segundo runtime por app e por banco, o **Docker**, ao lado do systemd (decisões em
[ADR 0008](adr/0008-docker-e-systemd.md)). Os pacotes de trabalho chegam em ordem; esta seção descreve só o que
já existe. **Nada disso muda o comportamento de apps e bancos atuais** e ainda não há tela nem comando novo.

**Configurações `docker_*`** (ficam na tabela `settings`; a tela `/docker`, que as edita, vem em um pacote seguinte).
Valor vazio vale o padrão; um valor presente fora da faixa é recusado.

| Chave | Padrão | Faixa / significado |
|---|---|---|
| `docker_socket` | `/var/run/docker.sock` | caminho absoluto simples; se existir e não for socket (fora do padrão), é recusado |
| `docker_keep_releases` | `5` | 1 a 20 versões (imagens) guardadas por app para reverter |
| `docker_image_prefix` | vazio | prefixo terminado em `/` (ex.: `mirror.gcr.io/library/`) aplicado só às imagens base de Dockerfiles gerados |
| `docker_health_timeout` | `120` | 10 a 900 s para o contêiner novo ficar saudável |
| `docker_drain_seconds` | `30` | 0 a 600 s que o bloco antigo continua de pé depois da troca no Nginx |
| `docker_pids_limit` | `512` | 32 a 32768 processos por contêiner |
| `docker_max_builds` | `1` | 1 a 8 builds de imagem ao mesmo tempo |
| `docker_prune` | `weekly` | `off`, `daily` ou `weekly` |
| `docker_prune_hours` | `168` | 1 a 8760: idade mínima do que a limpeza remove |
| `docker_host_subnet` | vazio | bloco privado (RFC 1918) de `/16` a `/24` para as redes dos bancos do servidor vistos por contêineres; vazio = escolhido na primeira vez |
| `docker_block_metadata` | `1` | `1` liga a regra que bloqueia o endereço de metadados da nuvem; vazio desliga |

`docker` aparece como item opcional na verificação do servidor (`/setup` e `/settings`).

**Blocos de construção** (todos testados, nenhum ligado a uma tela ainda): `internal/secretbox` (selo AES-256-GCM
e `<dados>/secret.key`), `internal/validate/docker.go` (referência de imagem com o prefixo `brpanel/` reservado,
nomes de contêiner e rede, capabilities permitidas, porta do contêiner, caminho de saúde, argumentos de build sem
nomes de segredo, comando em forma exec, destino de montagem, caminho relativo, origem de bind com resolução de
atalhos, servidor de registro, sub-rede privada e as listas de origem/estratégia/endurecimento),
`execx.RunOpts` (diretório, ambiente explícito, stdin e saída capturada) e, em `internal/volume`,
`ArchiveNumeric`/`ExtractNumeric`/`ChownTreeIDs`, que mantêm o uid/gid numérico dos arquivos de um volume (apps
Docker pertencem ao usuário da imagem, não a um usuário do servidor).

## Segurança

- Senha do admin com **Argon2id** (32 MiB, t=3; acima do mínimo da OWASP); entrada limitada a 128 caracteres.
  Login com tempo equivalente para usuário inexistente, bloqueio por IP após 5 falhas.
- Sessão por cookie `HttpOnly` + `SameSite=Strict` (`Secure` automático sob HTTPS), CSRF em todo POST,
  sessões encerradas ao trocar a senha. As sessões ficam no SQLite (só o hash do id) e sobrevivem a reinícios do painel. Até a configuração inicial, só `/setup` responde e exige o token.
- O socket da CLI (`brpanel.sock`) é 0600 e do root: quem consegue abri-lo já é root no servidor, então ele
  substitui a senha. Pela rede, a CLI usa tokens de acesso (`Authorization: Bearer brp_…`): só o SHA-256 é
  guardado, o segredo tem 256 bits aleatórios, o IP é bloqueado após 5 tokens errados e um token revogado
  deixa de valer no pedido seguinte. Um token não é um cookie (o navegador não o envia sozinho), por isso
  dispensa o campo CSRF. Use sempre o painel em HTTPS: pelo HTTP puro o token viaja sem criptografia.
- Banco e diretório de dados só para root (0600/0750). Segredos (chave do GitHub App, segredo do webhook)
  ficam em texto no banco: proteja backups e acesso ao servidor.
- URLs de repositório validadas (https/ssh, sem credenciais); `git`, `systemctl`, `nginx` e `certbot` são
  chamados com argumentos separados, nunca por shell. Domínios, e-mail e caminhos são validados antes de
  entrar em arquivos do Nginx/systemd.
- Comandos de build/início são definidos pelo admin e rodam via `sh -c`: proteja o acesso ao painel e use o
  usuário das aplicações. As units usam `NoNewPrivileges`, `PrivateTmp` e `ProtectSystem=full`.

## Desenvolvimento

```sh
make help     # lista os alvos
make check    # formatação + vet + testes com -race (rode antes de abrir o PR; não há CI)
make run      # executa localmente
```

Estrutura (layout padrão Go): `cmd/brpanel` (entrada), `internal/*` (um pacote por responsabilidade), `web/` (templates e
estáticos embutidos), `deployments/` (unit systemd), `docs/` (arquitetura, segurança e ADRs), `scripts/` (capturas de tela),
`.claude/` (regras do Claude Code). Veja [`docs/`](docs/README.md) e [`CONTRIBUTING.md`](CONTRIBUTING.md).
