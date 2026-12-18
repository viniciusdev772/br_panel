# BR Panel: referência técnica

Painel web leve (Go) para VPS Linux — uma alternativa ao EasyPanel focada em **serviços nativos do
Linux (systemd)**, com Docker como runtime opcional por app.

Informe um repositório Git, branch, comando de build e de início: o painel clona, compila, cria uma
unit `brpanel-<app>.service` e sobe a aplicação. Opcionalmente publica um domínio com Nginx + SSL
automático e faz deploy a cada push via GitHub App. Interface em Next.js exportado (HeroUI), com todos os arquivos embutidos no binário (sem CDN).

## Instalação e primeiro início

### Instalação rápida (Ubuntu/Debian, root)

```sh
curl -fsSL https://raw.githubusercontent.com/viniciusdev772/br_panel/main/scripts/install.sh | sudo sh
```

O script **compila o painel no próprio servidor**, sem depender de binário publicado:

1. clona o repositório inteiro (com histórico e tags) em `/opt/brpanel/src`; numa atualização, só busca as mudanças;
2. instala o Go oficial mais recente em `/opt/brpanel/go`, só para o painel, conferindo o SHA-256 do arquivo
   (baixado de `dl.google.com`) com a lista publicada em `go.dev`. Um Go já instalado ali é reaproveitado se atender
   ao `go.mod`; outro Go do servidor não é tocado;
3. se houver menos de 1,5 GB livres (RAM + swap), cria 2 GB de swap temporário para compilar e apaga no fim;
4. compila (`CGO_ENABLED=0`, `-trimpath`, versão de `git describe`), com cache em `/opt/brpanel/cache`, e instala em
   `/usr/local/bin/brpanel`;
5. cria a unit systemd (só na primeira vez), inicia o serviço e imprime o link de configuração.

Instala `git` e `curl` se faltarem (amd64 ou arm64). Opções: `sh -s -- --with-nginx` (instala também nginx e
certbot, para domínios e SSL) e `sh -s -- --ref v0.13.0` (uma tag, branch ou commit em vez da `main`; `--version`
continua aceito). Rodar de novo **atualiza** o código e recompila (o binário anterior fica em `brpanel.bak`) e
preserva a unit e os dados. Prefere ler antes de executar? O script é [`scripts/install.sh`](scripts/install.sh).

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

Abra `http://<IP-do-servidor>:8080/setup/`. A tela pede só três coisas:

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

Com o GitHub App configurado, a tela **Nova aplicação** mostra um campo para buscar entre os repositórios em que o App está instalado (públicos e privados, de todas as instalações). Ao escolher um, o painel preenche a URL e a branch padrão e detecta o código. Se o App ainda não está instalado em nenhum repositório, a tela avisa; você também pode digitar a URL na mão. A lista usa um token de instalação com a permissão mínima (*Metadata: read*), usado só para listar.

## Node.js pelo nvm

Serviços Node.js precisam de `node` e `npm` no servidor. O painel instala os dois com o [nvm](https://github.com/nvm-sh/nvm), sem usar os pacotes da distribuição:

- Em **Nova aplicação**, quando a detecção avisa que faltam `node`/`npm`, aparece o botão **Instalar Node.js com nvm**, com o andamento ao vivo; ao terminar, a detecção roda de novo.
- No **deploy**, se um serviço Node.js precisa de `node`/`npm`/`pnpm`/`yarn` e eles não existem, o painel instala sozinho antes de seguir.

O nvm (versão fixa, clonada do GitHub, sem `curl | bash`) fica em `<data>/nvm`. A versão do Node.js é a de **Configurações > Node.js** (padrão **24**; aceita `22`, `20.18.1`, `lts/*`…): evite `lts/*` com dependências antigas, porque o Node 25+ removeu APIs que elas usam. Trocar a versão depois, com o Node.js já instalado, reinstala em segundo plano e religa `node`/`npm`. O corepack é habilitado (`pnpm` e `yarn`). `node`, `npm`, `npx`, `corepack`, `pnpm` e `yarn` são ligados em `/usr/local/bin`, então builds e serviços systemd os encontram. Um `node` que já exista ali (pacote da distribuição) nunca é sobrescrito. Ao terminar, o painel confere que o usuário das aplicações consegue executá-los. Requer `git`, `bash` e `curl` ou `wget`.

## Configuração automática do serviço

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

Crie um serviço para cada parte publicável do repositório e informe, em **Pasta do código** (`--root` na CLI), o caminho dele, como `apps/web`. O botão **Descobrir automaticamente** lista as pastas que parecem aplicações (a partir de `workspaces` do package.json, `pnpm-workspace.yaml`, `go.work`, `[workspace]` do Cargo ou das pastas com manifesto) e, ao escolher uma, preenche pasta, nome (`repo-pasta`) e comandos. Bibliotecas aparecem em separado. Nada é criado sozinho.

- **Onde roda.** O build, a detecção e o serviço usam a pasta do código (`<data>/apps/<app>/src/<pasta>`); o repositório inteiro é clonado, porque workspaces precisam dos pacotes irmãos. Cada app ocupa o seu próprio clone.
- **Workspaces JavaScript.** O lockfile fica na raiz do workspace, então o comando de build começa com `cd ../..`, instala uma vez para o workspace e constrói só o pacote e os pacotes internos de que ele depende: pnpm `pnpm --filter '<nome>...' run build`, Yarn `workspace` (1) ou `workspaces foreach -Rt --from` (2+), Bun `--filter`, Turborepo `turbo run build --filter='<nome>...'` e Nx `nx build`. Com npm o build usa `--workspace` e **não** constrói os pacotes internos sozinho: use o Turborepo se o app depende de pacotes que precisam de build. A instalação pulada (veja abaixo) vale também aqui.
- **Go, Rust, Python, PHP e Ruby.** O código roda na pasta como se fosse um repositório. Em Go, `go.work` na raiz é encontrado automaticamente; membros de um workspace Cargo iniciam por `../../target/release/<binário>`.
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

- **Instâncias (1 a 16):** o painel roda várias cópias do serviço como units systemd separadas (`brpanel-<app>.service`, `brpanelr1-<app>.service`…). A instância `k` escuta na porta `PORT + k`, então o código só precisa ler `$PORT`. O Nginx recebe um grupo `upstream` com `least_conn`, conexões persistentes e novas tentativas em outra instância quando uma falha (erro de conexão, timeout, 502, 503 ou 504; `POST` nunca é repetido). A cada deploy e a cada reinício, as instâncias são trocadas **uma por vez**, esperando cada uma aceitar conexões, então o site não sai do ar. O balanceamento só existe com domínio. As portas das instâncias ficam reservadas e não colidem com outras aplicações nem com bancos.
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

O código precisa aguentar várias instâncias: nada de sessão, cache ou arquivos gravados só na memória ou no disco de um processo (use um banco ou o Redis). O painel continua sendo um servidor só; distribuir entre máquinas fica fora do escopo.

## Armazenamento (pastas e arquivos que sobrevivem ao deploy)

A aba **Armazenamento** da aplicação guarda o que não pode ser perdido a cada deploy. Cada montagem tem um nome, que vira a variável `VOLUME_<NOME>` com o caminho real, e um caminho dentro da pasta do código (`storage/uploads`) ou absoluto (`/srv/dados`):

- **Pasta do painel (`volume`):** criada em `<data>/volumes/<app>/<nome>`, pertence ao usuário das aplicações e é a mesma para todas as instâncias. É a opção para uploads, bancos de arquivo e qualquer coisa que não pode sumir no próximo deploy.
- **Pasta que já existe no servidor (`bind`):** liga uma pasta do servidor (por exemplo `/srv/midia`) na aplicação. O painel exige que ela exista, não cria nem apaga, e recusa `/etc`, `/proc`, `/sys`, `/dev`, `/boot`, `/root`, `/run` e o próprio diretório de dados.
- **Arquivo de texto (`file`):** o conteúdo fica no banco (até 256 KB), é gravado em `<data>/files/<app>/<id>` e montado **somente leitura**. Serve para uma configuração que o código lê de um arquivo e não altera.

Antes de subir, o painel cria o destino dentro da pasta do código e passa `BindPaths=`/`BindReadOnlyPaths=` em todas as instâncias (`ProtectSystem=full` não impede essas montagens). Mudar uma montagem vale no próximo deploy. Remover uma montagem não apaga a pasta; excluir a aplicação apaga volumes, arquivos e backups.

**Backups:** manual ou agendado (diário/semanal), um `.tar.gz` por volume em `<data>/backups/volumes/<app>/` (os 7 mais recentes), com download, restauração e exclusão. Restaurar para as instâncias, troca a pasta do volume e as inicia de novo.

## Templates: apps prontos com um clique

Em **Criar → Templates** (ou `brpanel templates install n8n` na CLI) o painel instala programas conhecidos como uma aplicação comum: baixa o programa oficial, prepara e roda como serviço systemd (padrão) ou, com `--runtime docker` / a escolha "Como rodar", como contêiner Docker, com Nginx e SSL se você informar um domínio. Os dados ficam numa pasta de armazenamento (aba **Armazenamento**) que sobrevive a atualizações, entra nos backups de volume e pode ser restaurada. Um novo deploy atualiza para a versão que estiver nas variáveis (`TPL_VERSION`).

| Template | O que é | Origem |
|---|---|---|
| **n8n** | automação de fluxos com editor visual | pacote npm oficial (versão `latest` ou a que você fixar) |
| **Uptime Kuma** | monitoramento de sites com alertas e página de status | tag do repositório oficial |
| **Gitea** | hospedagem de repositórios Git (SQLite) | binário oficial, com a soma SHA-256 publicada conferida antes de usar |

Cada instalação ganha segredos próprios gerados na hora (por exemplo a chave de criptografia do n8n), porta livre, e variáveis certas para o endereço: com domínio, os webhooks já saem com o `https://` correto; sem domínio, o n8n funciona por `http` na porta do servidor. O Node.js, quando falta, o painel instala com o nvm. O n8n precisa de uns 1 GB de memória livre na instalação.

### Templates em Docker

n8n, Uptime Kuma e Gitea têm as duas formas; os demais só existem como contêiner. A instalação em Docker cria um app comum de runtime Docker (`source=image`, ou `compose` para o WordPress), com as mesmas validações do formulário de app: imagem fixada por tag (`validate.ImageRef`), porta do contêiner, usuário, caminho de saúde, comando sem shell, capabilities só da lista permitida. Sem domínio a estratégia é `recreate` (não há Nginx para trocar de versão); com domínio vale a troca sem parada. O armazenamento vira montagens `volume` com destino absoluto dentro do contêiner (`validate.ContainerMount`; o socket do Docker é recusado) e, para arquivos de configuração, montagens `file` somente leitura. A versão escolhida substitui `{{version}}` na imagem (ou no compose); a versão padrão da forma Docker é independente da forma systemd e a caixa de versão em branco usa a padrão do runtime escolhido.

| Template | Imagem (tag fixada) | Observação |
|---|---|---|
| n8n / Uptime Kuma / Gitea | `n8nio/n8n`, `louislam/uptime-kuma`, `gitea/gitea:…-rootless` | as duas formas, mesmos segredos e variáveis |
| Vaultwarden | `vaultwarden/server` | HTTPS obrigatório para os apps Bitwarden |
| Grafana | `grafana/grafana` | usuário e senha de admin perguntados na instalação (`GF_SECURITY_ADMIN_USER`/`_PASSWORD`; só valem no primeiro início) |
| File Browser, IT Tools | `filebrowser/filebrowser`, `corentinth/it-tools` | |
| Adminer | `adminer` | sem login próprio: proteger com senha no Nginx. Pergunta opcional de banco preenche `ADMINER_DEFAULT_SERVER` com `${{banco.HOST}}:${{banco.PORT}}` |
| pgweb | `sosedoff/pgweb` | login próprio (`PGWEB_AUTH_USER`/`PGWEB_AUTH_PASS`); pergunta opcional de banco grava `PGWEB_DATABASE_URL=${{banco.URL}}?sslmode=disable` (os bancos do painel não têm TLS). Com banco escolhido, o pgweb só inicia se ele responder |
| MinIO | `pgsty/minio` (fork da comunidade) | dois domínios: o do console (porta 9001, domínio principal) e, opcional, o da **API S3** (porta 9000, campo `domain_api` / `--api-domain`), que os SDKs usam como endpoint. A porta 9000 é sempre publicada só em `127.0.0.1` logo depois da faixa do app; sem domínio da API, ela só é acessível dentro do servidor. Estratégia `recreate` (dois MinIO na mesma pasta de dados não podem rodar juntos). `MINIO_SERVER_URL` não é definido de propósito: o console passaria a falar com a API pelo domínio público e o login quebraria enquanto o DNS ou o certificado não estão prontos. A MinIO retirou as imagens da edição comunitária (`quay.io/minio/minio` responde 401) e arquivou o projeto de código aberto; o fork mantém o mesmo servidor e comando |
| Umami | `ghcr.io/umami-software/umami:postgresql-v…` | cria um PostgreSQL em contêiner `<app>-pg` e põe `DATABASE_URL=${{<app>-pg.URL}}`; o primeiro deploy espera o banco ficar pronto |
| WordPress | compose (`wordpress:…-apache` + `mariadb`) | senhas em `DB_PASSWORD` / `DB_ROOT_PASSWORD`, interpoladas no compose |
| Ghost | `ghost:…-alpine` (SQLite) | exige domínio para os links |

n8n, Adminer e Ghost escutam em `::` por padrão e param em servidores com IPv6 desligado no kernel; por isso as receitas fixam `0.0.0.0` (`N8N_LISTEN_ADDRESS`, comando `php -S 0.0.0.0:8080` e `server__host`). Todas as receitas foram rodadas num daemon real com o endurecimento do painel (capabilities do preset `standard`, `no-new-privileges`, `init`, usuário e pastas montadas com o dono da imagem). As tags foram conferidas nos registros no dia da escrita; o resumo da imagem (digest) não é fixado porque nem todo autor de imagem o publica. Se a criação do banco ou do armazenamento falhar, o app e os bancos já criados são removidos.

### Perguntas, login e endereços (todos os templates)

Inspirado nos formulários por template do EasyPanel e nas variáveis mágicas do Coolify, cada template descreve o que a pessoa precisa decidir e o que ela vai precisar depois:

- **Perguntas** (`Template.Fields`, `internal/templates/fields.go`): cada uma vira uma variável da app, editável depois na aba Variáveis. Tipos: `text` (com padrão e tamanho mínimo), `password` (em branco o painel gera 48 caracteres hexadecimais), `bool` (caixa; grava `true`/`false`) e `database` (escolhe um banco do painel dos tipos aceitos e grava uma referência como `${{banco.URL}}`, resolvida no deploy para o runtime da app). Os valores são recusados com aspas, crase, `$`, barra invertida, quebras de linha ou espaços nas pontas, e com mais de 200 caracteres. No formulário, o campo oculto `fields_form` indica que uma caixa ausente é "desmarcada"; pela CLI (`--field CHAVE=VALOR`, repetível) vale o padrão do que não foi informado. O servidor confere que o banco escolhido existe e é de um tipo aceito.
- **Login** (`Template.Credentials`): o quadro **Como acessar** da app mostra usuário e senha lidos das variáveis da app (senha oculta, com botões mostrar e copiar), ou um valor fixo quando o próprio programa define o login inicial (Umami `admin`/`umami`).
- **Uso de cada endereço** (`MainLabel`, `MainUse` com `{{url}}`): por exemplo a URL de webhooks do n8n, o `<script>` do Umami ou o `/wp-admin` do WordPress.
- **Domínio obrigatório** (`NeedsDomain`): Vaultwarden (os apps Bitwarden exigem HTTPS) e Ghost (grava o endereço nos links) recusam a instalação sem domínio.
- **Catálogo** (`/templates/`): busca por nome (ignora acentos) e filtro por categoria, e etiquetas em cada cartão (Docker, systemd, mostra o login, domínio da API, pede domínio, banco criado junto). `brpanel templates show ID` lista as perguntas com o padrão de cada uma.

Testado com contêineres reais: pgweb recusa sem login (401) e abre conectado ao PostgreSQL com a URL gerada; Grafana aceita o usuário escolhido e recusa `admin`/`admin`; Adminer mostra o servidor escolhido já preenchido.

**Criar um template novo** é uma entrada em `internal/templates/catalog.go`: um repositório Git (versão = tag) ou arquivos próprios, o comando de build e o de início (uma linha cada; scripts maiores vão em `Files`), variáveis (`Secret` gera um valor aleatório), perguntas (`Fields`), login (`Credentials`) e a pasta de armazenamento. Um teste valida o catálogo, e o template só deve ser listado depois de instalado num servidor de verdade. Binários baixados precisam de soma SHA-256 publicada pelos autores do programa.

## Site: outros endereços, senha, manutenção e limites

A aba **Site** da aplicação (precisa de um domínio principal) controla o que o Nginx faz na frente dela. Cada mudança é validada, testada com `nginx -t` e só então salva; se o Nginx recusar, a configuração anterior volta e nada é guardado.

- **Outros endereços:** domínios extras da mesma aplicação (por exemplo o `www`), cada um com o **próprio certificado** do Let's Encrypt, emitido em segundo plano (o andamento aparece nos Logs). Um endereço pode também **levar para outro endereço**, com redirecionamento permanente (301) ou temporário (302), por exemplo `www` para a raiz ou um domínio antigo para o novo. Até 10 endereços; um domínio não pode ser usado por duas aplicações.
- **Outra porta do contêiner** (apps Docker): um endereço pode abrir uma porta diferente da principal, por exemplo a API S3 do MinIO ao lado do console (`brpanel apps domain-add arquivos s3.example.com --port 9000 --label "API S3"`). O painel publica essa porta só em `127.0.0.1` (reaproveita uma publicação que já existe) e o app passa à estratégia `recreate` com uma instância; se a porta era nova, é preciso um deploy. O vhost desse endereço é feito para programas: sem senha do site (os SDKs assinam as requisições e não respondem a basic auth), sem limite de taxa nem de upload (`client_max_body_size 0`), com `proxy_request_buffering off`/`proxy_buffering off` e `Host $http_host` (a assinatura S3 cobre o cabeçalho Host exatamente como o cliente escreveu). Remover a porta publicada no formulário do app é recusado enquanto um endereço a usa. Testado com Nginx e MinIO reais e o SDK boto3: upload e download de 40 MB, URL pré-assinada e listagem.
- **Como acessar** (aba Deploy): lista o endereço principal, os endereços de outras portas (com o uso, como "Endpoint S3 para SDKs…") e as portas publicadas só no servidor, com botão de copiar, e o texto "depois de instalar" do template de origem.
- **Senha para entrar:** usuário e senha (de 8 a 72 caracteres) pela tela. O painel grava só o hash bcrypt, num arquivo `brpanel-<app>.htpasswd` ao lado do vhost, legível apenas pelo root e pelo grupo dos workers do Nginx quando o `user` do `nginx.conf` permite saber qual é. O hash nunca volta para a tela; o desafio do Let's Encrypt continua passando sem senha. Até 10 usuários; repetir o nome troca a senha.
- **Página de manutenção:** liga e desliga, com título e mensagem. Ligada, todos os endereços da aplicação respondem `503` com a página (o texto é sempre escapado) e `Retry-After`, e a aplicação continua rodando.
- **Limites:** tamanho máximo de upload em MB (vazio usa o padrão do Nginx, 1 MB) e tempo de espera pela resposta da aplicação (10 a 3600 s, padrão 300).

Sem Nginx na frente (aplicação sem domínio) nada disso vale; as opções ficam salvas e entram no próximo deploy.

## Bancos de dados (PostgreSQL, MySQL/MariaDB, MongoDB, Redis)

Em **Criar → Banco de dados** o painel provisiona uma instância **dedicada** por banco, como serviço systemd
(`brpaneldb-<nome>.service`) com diretório de dados, porta e senha próprios, rodando com um usuário sem privilégios
(`brdb`, configurável) e ouvindo só em `127.0.0.1`. Por padrão usa os binários do próprio servidor; o runtime
**contêiner** está descrito em [Bancos em contêiner Docker](#bancos-em-contêiner-docker).

### Bancos em contêiner Docker

`dbs create --runtime docker [--version TAG]` (PostgreSQL, MySQL/MariaDB, MongoDB e Redis)
grava `databases.runtime = docker` e `databases.image` (`postgres:<v>`, `mariadb:<v>`, `mongo:<v>`, `redis:<v>-alpine`; versão validada como tag).
Não há unit systemd: o Docker é o supervisor (`restart: unless-stopped`) e o painel reconcilia pelo nome
`brpaneldb-<nome>` e pelos rótulos `brpanel.managed=1`, `brpanel.kind=db`, `brpanel.db=<nome>`.

- **Provisionamento** (`dbengine/dockerdb.go`): pastas `<dados>/databases/<nome>/{data,backups,conf,run}` (mesma árvore dos
  bancos do servidor) → baixa a imagem se faltar → descobre o **uid:gid da imagem** (o `Config.User` numérico, ou um
  contêiner descartável que roda `id -u/-g` da conta do motor: postgres é 999 na imagem Debian e 70 na Alpine) e entrega
  `data`/`conf`/`run` a ele → grava a configuração (`redis.conf` 0600 com a senha; nada de senha em argv) → rede
  `brpanel-db-<nome>` → contêiner → espera `healthy` (até 180 s) → `postStart` (cria o banco). Estado `ready` ou `failed`
  com o motivo no log de provisionamento.
- **Contêiner** (`containerSpec`): porta do motor publicada em `<BindAddr>:<Porta>` com IPv4 explícito (`127.0.0.1`, ou
  `0.0.0.0` com `Public` quando o acesso externo está ligado), rede `brpanel-db-<nome>` com apelido `<nome>`,
  `cap_drop ALL` + `CHOWN DAC_OVERRIDE FOWNER SETGID SETUID KILL NET_BIND_SERVICE`, `no-new-privileges`, init, limite de
  processos (`docker_pids_limit`), logs `local` rotacionados, `StopTimeout` 60 s e healthcheck. `data` vai no caminho da
  imagem (postgres usa `PGDATA=.../data/pgdata`); `backups` e `run` são montados **no mesmo caminho absoluto** dentro do
  contêiner, então o arquivo que o motor grava lá é o arquivo do host.
- **Clientes por `exec`:** `psql`, `pg_dump`, `pg_restore`, `redis-cli` rodam dentro do contêiner (`runner.ct`,
  `containerRunner`) com a mesma lógica dos motores do servidor, na porta do motor dentro da rede. Segredos vão no
  ambiente do exec (`PGPASSWORD`, `REDISCLI_AUTH`) ou no stdin (troca de senha, valor de chave); nunca na linha de comando.
  A restauração do Redis é offline (para o contêiner, troca `dump.rdb`, religa).
- **MySQL (imagem `mariadb:<v>`, padrão 11.8) e MongoDB (`mongo:<v>`, padrão 8)** (`dbengine/docker.go`,
  `dockerdump.go`): o entrypoint da imagem cria a conta e o banco a partir do ambiente (`MARIADB_ROOT_PASSWORD`/
  `MARIADB_DATABASE`, `MONGO_INITDB_ROOT_USERNAME/PASSWORD`), então não há `postStart`; o healthcheck é
  `healthcheck.sh --connect --innodb_initialized` (MariaDB) e um `mongosh ping` no endereço do próprio contêiner (o servidor
  temporário da inicialização só escuta no loopback, então não conta como saudável). O MongoDB monta `conf/` em
  `/data/configdb` (sem volume anônimo para sobrar). Dados em `/var/lib/mysql` e `/data/db`, com o uid da conta `mysql`/
  `mongodb` da imagem.
- **Backup e restauração em contêiner (os quatro motores):** PostgreSQL (um `pg_dump` por banco, saída pelo stdout do
  exec, ver "Todos os bancos" abaixo) e Redis (`--rdb`/
  troca do `dump.rdb`) como acima. MariaDB: `mariadb-dump --single-transaction --routines --triggers --databases …` e `mariadb` rodam por
  `exec` e o painel comprime (`.sql.gz`) e lê o arquivo do lado do host por **stdout/stdin do exec**, sem depender de
  caminho compartilhado nem do usuário do exec; a senha vai em `MYSQL_PWD`. MongoDB: `mongodump --archive --gzip`
  (`.archive.gz`) e `mongorestore --archive --gzip --drop` pelo mesmo caminho; a URI com a senha fica num arquivo 0600 de
  `run/` passado em `--config` (apagado em seguida). Essa URI **não** traz o nome do banco: um banco ali vale como `--db`
  e o dump guardava só ele, enquanto muitas apps escolhem o banco no código; sem ele o dump leva todos os bancos (menos
  `local`), em contêiner ou systemd. A restauração do Mongo **não** traz de volta `admin.system.users`,
  `roles` e `version` (`--nsExclude`, também no systemd): um dump antigo restauraria a senha antiga e trancaria o painel para fora. Trocar a
  senha: `ALTER USER` em `root@'%'` e `root@localhost` pelo stdin (MariaDB) ou `changeUserPassword` num script 0600 (Mongo).
- **Todos os bancos (`dbengine/alldbs.go`):** o backup leva todos os bancos de usuário do servidor, não só o da conexão
  (apps escolhem o banco no código, e os usuários de banco podem ter um banco próprio). PostgreSQL: lista `pg_database`
  (menos modelos) e grava um script `psql` comprimido (`.sql.gz`): para cada banco, um cabeçalho que cria o banco se
  faltar (`\gexec`) e faz `\connect`, seguido de `pg_dump --clean --if-exists --no-owner`; em systemd isso é um `sh`
  fixo com os valores como argumentos, em contêiner o painel monta o arquivo com a saída de cada `pg_dump`. A
  restauração confere o gzip inteiro e roda o script com `psql -d postgres -v ON_ERROR_STOP=1`; backups `.dump`
  antigos (`pg_dump -Fc` de um banco) seguem pelo `pg_restore`. MariaDB: `--databases` com os bancos de
  `information_schema.schemata` (menos `mysql`, `sys` e os de sistema), que grava `CREATE DATABASE IF NOT EXISTS` e
  `USE` antes de cada um. Nomes vindos do servidor passam por `dbNameRe`; um nome fora dele fica de fora com aviso no
  log. A aba Dados lista as tabelas dos outros bancos como `banco/tabela` (MongoDB: `banco/coleção`).
- **Ciclo de vida:** `Control` (um contêiner que sumiu é recriado do registro), `SetPublic` (recria com o novo `HostIP`: a
  publicação não muda em contêiner existente), `RegeneratePassword`, `Delete` (recusa e lista os apps ligados à rede
  `brpanel-db-<nome>`; `DeleteForce` os desconecta antes). `Manager.State/Status/Logs` leem o contêiner (daemon parado =
  `unknown`, nunca `inactive`); o painel, o canvas, a CLI e as métricas usam essas funções nos dois runtimes.
- **Alcance:** app nativo → `127.0.0.1:<Porta>` (publicada); app em contêiner → `<nome>:<porta do motor>` pela rede
  `brpanel-db-<nome>` (`EnsureDBNetwork` recria a rede e religa o banco a ela antes do app subir). Um banco do servidor
  visto por contêiner continua pela rede `brpanel-hostdb-*` descrita abaixo.
- **Limites conhecidos:** sem `ulimit nofile` próprio (herda o padrão do daemon, normalmente ≥ 65536); as métricas de
  CPU/RAM de um banco em contêiner só existem a partir do pacote de métricas de contêineres.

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
  (`pg_dump` de cada banco num script `.sql.gz`, `mariadb-dump --databases`, `mongodump --archive`, `redis-cli --rdb`),
  sempre com todos os bancos do servidor.
- **Acesso externo:** opcional (liga em `0.0.0.0`, ajusta o `pg_hba.conf` no PostgreSQL); libere a porta no firewall.
- Métricas de CPU/RAM, logs do serviço e do provisionamento, iniciar/parar/reiniciar e exclusão.

Validação: PostgreSQL, MariaDB e Redis foram exercitados de ponta a ponta contra servidores reais (criar, conectar,
dados, backup, restauração, senha, acesso externo); MongoDB só tem testes das linhas de comando geradas, pois não
foi possível instalá-lo no ambiente de desenvolvimento.

### Apps com banco ou porta fixos no código

Alguns códigos escrevem `host: "localhost"` (porta 3306) e a própria porta HTTP no código, sem ler variáveis de ambiente. Sem mexer no código:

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
- **Um catálogo só.** `internal/cli/catalog.go` gera o `--help`, a tela Configurações > Acesso remoto e o guia para agentes (`brpanel guide`, também em `/cli/guide.txt`), e um teste confere que todo exemplo documentado é aceito pelo parser. Para um agente, cole o bloco da página **CLI** no prompt do sistema ou salve o guia como `AGENTS.md`/`CLAUDE.md` do seu repositório.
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

### Endereço automático sem domínio (sslip.io)

Para testar sem comprar domínio nem mexer em DNS, o botão **Usar endereço automático** (formulário da app e de cada template) ou `--domain auto` na CLI gera `NOME.A-B-C-D.sslip.io`. O serviço público [sslip.io](https://sslip.io) responde esse nome com o IP escrito nele, então o endereço já aponta para o servidor. Nos templates com API separada, `--api-domain auto` gera `NOME-api.A-B-C-D.sslip.io`. O IP vem de **Configurações > IP público do servidor** ou, em branco, do IP da placa de rede quando ele é público (a maioria das VPS); em nuvens atrás de NAT (AWS, Google Cloud, Oracle) a placa tem IP privado e o campo precisa ser preenchido. IPs privados, de loopback e de CGNAT são recusados.

Esses endereços ficam **só em HTTP**: o painel não chama o certbot para eles. O `sslip.io` não está na [Public Suffix List](https://publicsuffix.org/list/), então o Let's Encrypt conta todos os nomes `*.sslip.io` do mundo como um único domínio registrado no [limite de 50 certificados por semana](https://letsencrypt.org/docs/rate-limits/), e a emissão falharia quase sempre (o Coolify também usa sslip.io em HTTP). Nos templates, as URLs gravadas nas variáveis (webhooks do n8n, URL do Grafana, do Ghost…) saem com `http://`; o Vaultwarden recusa o endereço automático porque o cofre web só funciona com HTTPS. O DNS automático da Cloudflare também é pulado. Para passar a HTTPS, troque o domínio da app por um próprio (Editar ou `apps set --domain`) e faça um deploy; as variáveis com o endereço antigo de um template precisam ser ajustadas na aba Variáveis.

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

**Canais** (Configurações > Integrações, `brpanel notify ...`): `kind` = `discord`, `slack`, `telegram`, `ntfy` ou `webhook`. A configuração (endereço, token, chat) fica em `notify_channels.config`, JSON cifrado com `secretbox`. O `Store` entrega cada evento com assunto (`AddEventT`) a uma fila de envio de `server` (2 trabalhadores, 128 eventos; o excedente é descartado e continua no feed de atividades). Assuntos: `deploy_ok`, `deploy_fail`, `rollback`, `backup_fail`, `backup_ok`, `unhealthy`, `oom`, `crash`, `job_fail`, `disk_low`. Sem assuntos escolhidos o canal recebe todos menos `backup_ok`; o filtro de aplicações compara com o recurso do evento (app ou banco).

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

Tabelas `jobs` e `job_runs` (migração 13). `internal/cron` lê a agenda (`* , - /`, nomes de mês e dia, `@hourly`…`@yearly`; dia do mês e dia da semana juntos valem como "ou") e calcula a próxima batida em horário de parede do fuso do servidor: uma hora que não existe (salto de verão) roda uma vez logo depois do salto, uma hora repetida (volta do horário) roda só na primeira vez. `Deployer.RunJobScheduler` acorda a cada 30 s e dispara cada tarefa ligada que teve uma batida desde o tick anterior (uma vez, mesmo que o painel tenha ficado parado), a menos que a execução anterior ainda esteja em curso ou o app esteja em deploy. Execuções abertas por um painel que reiniciou são fechadas na partida. Runtime systemd: `runuser -u <usuário dos apps> -m -- sh -c <comando>` na pasta do código, com o ambiente do build (`PORT`, `HOST`, variáveis do app, `BRPANEL_APP`, `BRPANEL_JOB`), em grupo de processos próprio (o tempo limite mata a árvore). Runtime Docker: `exec` no contêiner em execução da versão ativa (rótulos `brpanel.app`, `brpanel.kind=app`, `brpanel.release`; menor `brpanel.instance`; no compose, `com.docker.compose.service`) com o ambiente do próprio contêiner; ao estourar o tempo o painel mata o processo pelo PID do exec (a imagem não precisa de `timeout`). A imagem precisa de `/bin/sh`. Código de saída 124 = tempo esgotado, -1 = não executou. Rotas: `GET /api/apps/{name}/jobs`, `POST /apps/{name}/jobs`, `POST /apps/{name}/jobs/{id}/{run|toggle|delete}`, `GET /apps/{name}/jobs/{id}/runs`. Limites: 20 tarefas por app, 50 execuções guardadas por tarefa, 16 KiB de saída por execução, comando até 2000 caracteres, tempo limite até 3600 s.

## Backups no S3

**Destinos** (Configurações > Integrações, `brpanel backup-target ...`): tabela `backup_targets` (migração 14) com `endpoint`, `region`, `bucket`, `prefix` (pasta no bucket, sempre `a/b/`), `access_key`, `secret_key` (cifrada com `secretbox`), `path_style` e `keep` (padrão 14, de 1 a 365). `apps.backup_target` e `databases.backup_target` guardam o nome do destino de cada app ou banco (`''` = só local). Remover um destino desliga quem o usava e não apaga nada no bucket.

**Pacote `internal/s3`** (folha, só biblioteca padrão): assinatura SigV4 no cabeçalho (`Authorization`), testada com os vetores da documentação da AWS. Sobre `https` o corpo vai com `x-amz-content-sha256: UNSIGNED-PAYLOAD`; sobre `http` o painel calcula o SHA-256 real do arquivo (lendo-o duas vezes). Arquivos acima de 64 MiB sobem em partes de 64 MiB (`CreateMultipartUpload`, `UploadPart`, `Complete`; falha → `Abort`; a parte cresce se passaria de 10 000 partes). Há `List` (paginado), `Get`, `Delete` e `Check` (lista, grava e apaga `.brpanel-teste`). Estilo caminho (`https://host/bucket/chave`, padrão) ou subdomínio (`https://bucket.host/chave`). Redirecionamentos não são seguidos.

**Chaves no bucket** (relativas ao `prefix` do destino): volumes em `apps/<app>/<volume>-AAAAMMDD-HHMMSS.tar.gz`; bancos em `db/<banco>/AAAAMMDD-HHMMSS.<ext>`. `deploy` e `dbengine` não importam `s3`: recebem `Upload`/`Download` (funções injetadas por `server.New`, que resolvem o destino pelo nome). Depois de cada backup local bem-sucedido, `Deployer.BackupVolumes` e `Manager.Backup` chamam `Upload`; ao final do envio o servidor aplica a **retenção**: lista só `<prefix>apps/<app>/` (ou `db/<banco>/`), agrupa por série (um volume, ou o banco todo) e apaga os mais antigos além de `keep`; nomes que não são de backup do painel nunca são apagados e nada fora da pasta é tocado. Falha no envio: o arquivo local fica, o log da app/banco registra o erro e sai o evento `backup_fail` (aviso nos canais de notificação).

**Restaurar do S3**: `GET /api/backup-targets/files?app=NOME|db=NOME` lista o bucket (a página só consulta o bucket com `?remote=1`, para um destino fora do ar não travar a tela); `POST /apps/{name}/backup-fetch` e `POST /databases/{name}/backup-fetch` (`file=`) baixam o arquivo para a pasta local de backups, de onde a restauração normal (`volume-restore`, `restore`) faz o resto.

## Docker (runtime opcional): base em implementação

O painel está ganhando um segundo runtime por app e por banco, o **Docker**, ao lado do systemd (decisões em
[ADR 0008](adr/0008-docker-e-systemd.md)). Os pacotes de trabalho chegam em ordem; esta seção descreve só o que
já existe. **Nada disso muda o comportamento de apps e bancos atuais.**

**Configurações `docker_*`** (ficam na tabela `settings`; a aba Configuração de Configurações > Docker as edita).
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

`docker` aparece como item opcional na verificação do servidor (`/setup/` e Configurações).

**Blocos de construção** (todos testados, nenhum ligado a uma tela ainda): `internal/secretbox` (selo AES-256-GCM
e `<dados>/secret.key`), `internal/validate/docker.go` (referência de imagem com o prefixo `brpanel/` reservado,
nomes de contêiner e rede, capabilities permitidas, porta do contêiner, caminho de saúde, argumentos de build sem
nomes de segredo, comando em forma exec, destino de montagem, caminho relativo, origem de bind com resolução de
atalhos, servidor de registro, sub-rede privada e as listas de origem/estratégia/endurecimento),
`execx.RunOpts` (diretório, ambiente explícito, stdin e saída capturada) e, em `internal/volume`,
`ArchiveNumeric`/`ExtractNumeric`/`ChownTreeIDs`/`ChownRootOwnedIDs`, que mantêm o uid/gid numérico dos arquivos de
um volume (apps Docker pertencem ao usuário da imagem, não a um usuário do servidor). O backup de volume de um app
Docker guarda os donos numéricos; a restauração os devolve e só entrega ao usuário da imagem o que veio como root
(backups antigos). `ChownTreeIDs` passa por um `os.Root`: um atalho trocado pelo contêiner durante a varredura nunca
leva o `chown` para fora da pasta.

### Contêineres alcançando bancos do servidor (`${{db.VAR}}`)

Dentro de um contêiner `127.0.0.1` é o próprio contêiner. Por isso `${{banco.VAR}}` é resolvido para o runtime de
quem lê (`dbengine.ResolveFor`; `Resolve` continua valendo para processos do servidor). Hoje só existem bancos
systemd; a linha "contêiner → contêiner" vale quando os bancos em Docker chegarem.

| App | Banco | `HOST` | `PORT` | Como funciona |
|---|---|---|---|---|
| systemd | systemd | `127.0.0.1` | porta do banco | como sempre |
| systemd | Docker | `127.0.0.1` | porta do banco | o contêiner publica em `127.0.0.1:<porta>` |
| Docker | Docker | nome do banco | porta padrão do motor (5432…) | o app entra na rede `brpanel-db-<banco>` |
| Docker | systemd | gateway de `brpanel-hostdb-<banco>` | porta do banco | repasse na rede de host, abaixo |

Para um banco **systemd** citado por um app em contêiner, o painel cria uma rede Docker própria
`brpanel-hostdb-<banco>` (uma sub-rede `/29` tirada de um bloco privado `/20`, escolhido uma vez entre
`10.250.0.0/20`, `10.251.0.0/20`… o primeiro que não encontra rota, interface nem rede Docker, e gravado em
`docker_host_subnet`) e um repasse `brpanelfwdh-<banco>.socket`/`.service` que escuta no **gateway** dessa rede
(`FreeBind=true`, `After=docker.service`) e encaminha para o banco em `127.0.0.1` via `systemd-socket-proxyd`
(o mesmo mecanismo do repasse de porta padrão). O socket só aceita conexões vindas da `/29`
(`IPAddressDeny=any`, `IPAddressAllow=<sub-rede>` no `.socket`: o gateway é um endereço do próprio servidor, que
um contêiner de qualquer outra rede também alcança, e a lista do serviço não vale para o socket recebido por
ativação) e o serviço do repasse só fala com a `/29` e com loopback (`IPAddressDeny=any`,
`IPAddressAllow=<sub-rede> 127.0.0.0/8` no `.service`). O app entra **só** nas redes dos bancos que cita.
Se o `ufw` estiver ativo, o painel acrescenta `ufw allow from <sub-rede> to <gateway> port <porta> proto tcp
comment brpanel` (melhor esforço; falha vira linha no histórico). Recriar a rede (limpeza do Docker) devolve o
mesmo endereço, lido da unit do repasse. Excluir o banco remove repasse, regra do ufw e rede. As units são
`brpanelfwdh-*`, distintas das `brpanelfwd-*` do repasse de porta padrão em loopback; para um banco em Docker esse
repasse não depende de `brpaneldb-<banco>.service`.

### Tela Docker, instalador e daemon.json

A tela Configurações > Docker (`/settings/docker/`; os handlers estão em `internal/server/docker.go`) tem três abas: Visão geral, Registros e
Configuração. Aqui o painel **não** cria nenhum app ou banco em contêiner ainda.

- **`GET /api/docker`** (`cli.DockerInfo`): instalado, rodando, versões (Engine, API, buildx, compose), driver de
  armazenamento, cgroup, live-restore, contagens, estado da instalação, registros (id, nome, servidor, usuário,
  quantos apps usam; **nunca a senha**) e avisos. Sem o socket, devolve `installed: false` e o aviso "Docker não
  instalado". Docker anterior ao 28 avisa que portas publicadas em `127.0.0.1` ainda podem ser alcançadas pela rede
  local, e abaixo do 28.3.3 recomenda atualizar (número vindo das notas de versão do Docker; confira antes de
  prometer o isolamento em documentação pública).
- **Instalador** (`docker.Installer`, em segundo plano, log em `<dados>/logs/docker-install.log`): se há um
  `docker` ou um socket que responde, só confere versão (mínimo 20.10), buildx e compose e relata o que falta. Senão,
  em Ubuntu/Debian (e derivados por `ID_LIKE`): `apt-get update`, `ca-certificates curl`, baixa a chave de
  `download.docker.com`, **confere a impressão digital** `9DC8 5822 9FC7 DD38 854A E2D8 8D81 803C 0EBF CD88` (aborta
  e apaga a chave se diferir), grava `/etc/apt/sources.list.d/docker.sources` (deb822), instala
  `docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin`, grava o `daemon.json` e roda
  `systemctl enable --now docker`. Pacotes em conflito (`docker.io`, `containerd`, `podman-docker`…) interrompem a
  instalação com a explicação; **nunca há `apt-get remove`**.
- **`daemon.json`** (`docker.MergeDaemonConfig`): só **acrescenta** chaves ausentes (`live-restore`, `log-driver
  local` com `max-size 10m`/`max-file 3`, `default-ulimits nofile 65536`, `builder.gc`, opcionalmente
  `default-address-pools` com o primeiro `/16` de `10.200.0.0/16` a `10.239.0.0/16` que não colide com rotas ou
  interfaces do servidor, e `registry-mirrors` com `mirror.gcr.io`). Nunca troca o que o admin definiu; JSON inválido
  é erro e o arquivo fica intacto. Aplicar = cópia `daemon.json.brpanel-<data>`, `dockerd --validate` num arquivo
  temporário e só então grava (0644). Só `live-restore`, `registry-mirrors`, `insecure-registries`, `labels`, `debug`
  e poucas outras chaves recarregam com SIGHUP; as demais ficam "pendentes até a próxima reinicialização do Docker",
  que tem botão próprio com confirmação (com `live-restore` ligado os contêineres sobrevivem).
- **Bloqueio de metadados** (`docker_block_metadata`): uma unit oneshot `brpanel-docker-metadata.service` mantém uma
  regra `DOCKER-USER` que descarta o tráfego para `169.254.169.254`; falhas viram aviso.
- **Registros**: nome `[a-z][a-z0-9-]{1,31}`, servidor só host (`validate.RegistryHost`), senha selada com `secretbox`.
  Apagar é recusado enquanto um app usa o registro.
- **CLI**: `docker status`, `docker install [--wait]`, `docker registry-list`, `docker registry-add NOME --server
  --user --password-stdin`, `docker registry-remove NOME --yes`, `docker ps [--all]`, `docker images`,
  `docker df [--refresh]`, `docker prune --images|--cache|--containers|--all-images|--volumes --yes`.

### Tela Docker: objetos, limpeza e eventos

- **Listas** (`server/dockerobjects.go`, DTOs em `cli/wire_dockerobjects.go`): contêineres, imagens, volumes, redes, `df`
  e `exposure`. Os DTOs são de lista branca (um teste por reflexão recusa campos de env/cmd/rótulo/montagem); os
  rótulos só servem para o painel saber de quem é o objeto (`brpanel.managed/kind/app/db`). `df` usa o cache de 60 s
  de `docker.Client.DiskUsage`; a lista de volumes lê só esse cache.
- **Ações** (`POST /docker/{kind}/{id}/{action}`): o id passa por regexp e o objeto é inspecionado antes. São recusados
  contêineres com `brpanel.managed=1`, imagens com tag `brpanel/…`, volumes com `brpanel.app`/`brpanel.managed` ou de um
  projeto do Compose `brp-<app>`, redes `brpanel.managed=1` e `bridge`/`host`/`none`.
- **Limpeza panel-side** (`docker/prune.go`, `Client.Prune`): o `images/prune` do Engine com `dangling=false` apagaria
  as imagens `brpanel/<app>:rN` aposentadas (uma tag sem contêiner), que são os alvos de reversão, e um filtro de
  rótulo não protege uma imagem `image` reetiquetada (ela traz os rótulos do upstream). Por isso o painel lista e
  apaga um a um: imagens (`dangling` por padrão; `AllImages` apaga as que ninguém usa), exceto tag `brpanel/…`, as que o
  chamador protege (`Deployer.dockerKeep`: imagem e ID de toda release não podada e a referência `image` dos apps),
  as que têm contêiner e as mais novas que `docker_prune_hours`; contêineres parados com `brpanel.managed=1`, nunca
  `kind=db` nem os da release ativa; cache de build com `POST /build/prune` (`until` e `keep-storage` =
  min(20 GB, 20% do disco)); volumes só por pedido manual confirmado, sem os do painel. Um 409 (em uso) deixa o objeto
  em paz. `Deployer.PruneDocker` recusa com `ErrDockerBusy` enquanto há deploy.
- **Faxineiro** (`Deployer.RunDockerJanitor`, iniciado em `Server.Run`): a cada 15 min, se `docker_prune` é `daily` ou
  `weekly` e a última limpeza (evento `docker`/`prune`) é mais antiga que o período, roda o escopo seguro (imagens sem
  nome, contêineres parados, cache; nunca volumes nem `AllImages`). Com menos de 10% ou 2 GiB livres no disco do Docker
  roda na hora, sem esperar a idade mínima (no máximo uma vez por hora) e registra `disk_low` (no máximo a cada 6 h).
  Sem Docker não faz nada.
- **Vigia de eventos** (`docker.Watch`, `Deployer.RunDockerWatcher`): fluxo de eventos de contêineres `brpanel.managed=1`
  com reconexão (pausa 15 s crescendo até 2 min, `since` = último evento + 1 ns, sem repetir nem perder). `oom`, `crash`
  (`die` com código diferente de 0/137/143 sem `stop`/`kill` nos 5 min anteriores; no máximo um por 10 min por
  contêiner) e `unhealthy`. Como o Docker emite `health_status` só na mudança e nunca reinicia, em `unhealthy` o painel
  espera 60 s (dobra a cada reinício da última hora, até 10 min), inspeciona de novo e reinicia se continuar
  `unhealthy` e rodando, no máximo 3 por hora por app/banco; o contador vem dos eventos do feed (persiste entre
  reinícios do painel); o primeiro reinício da hora e a desistência notificam (`unhealthy`).

### Apps em contêiner: imagem pronta (`runtime = docker`, `source = image`)

- **Runtime**: `store.App.Runtime` (`""` = systemd, `"docker"`), escolhido na criação e imutável (um `runtime` postado numa
  edição é ignorado; `apps set --runtime` falha). A edição parte do `DockerSpec` guardado e sobrepõe só o que o formulário
  enviou, então `Keep`, `StopTimeout`, `PidsLimit`, `Platform`, `BuildSecrets`, `Stride` e `Publish` sobrevivem. Origens
  `auto` e `compose` são recusadas até os pacotes que as implementam (`dockerfile`, abaixo).
- **Portas** (o dobro): o app reserva `Port .. Port+Slots()-1`; `Slots() = 2*Stride` em bluegreen (dois blocos) e `Stride`
  em recreate, com `Stride = max(instâncias, máximo do autoscale, 1)` fixado na criação (só cresce). A instância `k` do
  bloco vivo escuta em `Port + PortOff + k`; `idleOffset` escolhe o bloco ocioso (0 ou `Stride`) que não toca o vivo, ou
  manda aquele deploy para recreate. Publicação sempre `127.0.0.1:<porta do servidor>:<porta do contêiner>`. A "Porta no
  servidor" é a faixa do painel; a "Porta no contêiner" é onde o app escuta (`PORT` no ambiente, `HOST=0.0.0.0`, sem `HOME`).
- **Deploy** (`deploy/docker_backend.go`): baixa a imagem (um deploy sempre baixa de novo; se o registro falhar e a imagem
  já estiver aqui, segue), etiqueta `brpanel/<app>:r<seq>`, lê porta exposta, `VOLUME`s, `HEALTHCHECK` e usuário da imagem,
  cria e inicia os contêineres na rede `brpanel-app-<app>`, espera o portão de saúde (`docker_gate.go`), grava a release
  como ativa **antes** de publicar no Nginx, espera o escoamento (`docker_drain_seconds`) e remove os antigos. O portão
  testa o **IP do contêiner** (o docker-proxy aceita conexões na porta publicada mesmo sem nada escutando), dois sucessos
  seguidos, e confirma o mapeamento pela porta publicada; só depois do portão o contêiner entra na rede do projeto
  (`brpanel-proj-<projeto>`, apelido = nome do app; `docker_project.go`). Worker (sem porta): precisa ficar de pé e estável. Falha: log do
  contêiner no log do deploy, candidatos removidos, release `failed`, a versão anterior segue no ar (em recreate, a anterior
  é restaurada).
- **Endurecimento** de cada contêiner: `restart unless-stopped`, `no-new-privileges`, `Init`, `cap_drop ALL` + `cap_add`
  do preset (`standard`: `CHOWN DAC_OVERRIDE FOWNER SETGID SETUID KILL NET_BIND_SERVICE`; `strict`: nenhuma; `permissive`:
  as do Docker) mais as extras da lista permitida, memória (sem swap) e CPU do app, `docker_pids_limit`, log `local`
  10 MB x 3, rede por app; nunca `privileged`, `host` nem o socket. Sem `ulimit` explícito (vale o `default-ulimits` do
  daemon, que o painel acrescenta ao `daemon.json`): forçar um valor falha em hospedagens que não deixam subir o limite.
- **Armazenamento** (`prepareDockerMounts`): destino = caminho absoluto no contêiner (`validate.ContainerMount`; `/etc/...`
  é permitido, o destino nunca é criado no host); origem de pasta do servidor passa por `validate.DockerBindSource`;
  volumes e arquivos nascem em `volumes/<app>` e `files/<app>` com dono numérico `uid:gid` do usuário da imagem (nome
  resolvido por um contêiner descartável `id -u`, sem rede nem capabilities; sem o comando `id`, fica root). `VOLUME_<NOME>`
  vale o caminho no contêiner. `VOLUME` da imagem sem armazenamento vira volume anônimo e o deploy avisa que os dados se perdem.
- **Versões**: tabela `releases` (uma linha por deploy; status `building`, `failed`, `active`, `retired`, `pruned`). A
  retenção mantém as últimas `docker_keep_releases` (ou `Keep` do app) e remove a etiqueta de imagem só quando nenhuma
  linha restante a usa.
- **Escala, reinício, controle**: `Scale` sobe/remove instâncias da release ativa sem deploy, recusa acima do `Stride` da
  release e durante um deploy; reinício e `stop/start` agem nos contêineres da release ativa, um por vez quando há várias.
- **Reconciliação** (`Deployer.Reconcile`, no `Server.Run`): espera o daemon responder (com recuo; daemon fora = estado
  `unknown`, nunca "sem contêineres"), recria os contêineres que sumiram de apps `deployed`, remove o que pertence a
  versões antigas ou a apps que não existem mais (contêineres, redes `brpanel-app-*`, redes `brpanel-proj-*` de projetos
  excluídos e imagens `brpanel/*`); um contêiner
  parado pelo usuário continua parado.
- **Estado/logs**: `Status` vem de uma lista de contêineres em cache de 2 s (o painel consulta todos os apps de uma vez);
  logs juntam os contêineres da release ativa por horário, com prefixo `[k]` quando há mais de um.
- **Campos do formulário/CLI**: `runtime`, `image`, `registry`, `container_port`, `docker_cmd`, `docker_user`,
  `health_path`, `health_host`, `health_any`, `strategy`, `hardening`, `cap_add`, `read_only` (CLI: `--runtime --image
  --registry --container-port --cmd --health-path --health-host --health-any --strategy --hardening --cap-add --read-only`).
  Sem domínio, um app com porta precisa de `strategy=recreate`. Campos de build, abaixo.

### Apps em contêiner: Dockerfile (`source = dockerfile`)

- **Entradas**: `Dockerfile` (relativo à raiz do repositório, padrão `Dockerfile`), `Context` (padrão `.`), `Target`, `Platform`
  (`linux/amd64`…), `BuildArgs` (linhas `CHAVE=valor`), `BuildSecrets` (nomes de variáveis do app), `Pull`, ou
  `DockerfileInline` (até 64 KiB; escrito em `<dados>/apps/<app>/inline/Dockerfile.brpanel`, contexto vazio, sem `git clone`).
  Validação no formulário (`validate.RelPath`, `BuildTarget`, `BuildPlatform`, `BuildArgs`, `BuildSecretNames`, que exige a
  variável em `env`) e de novo no deploy.
- **O checkout é hostil** (`deploy/docker_build.go`): `noSymlinks` do Dockerfile, do contexto, do `.dockerignore` e do
  `<Dockerfile>.dockerignore` (um atalho para `brpanel.db` seria lido como root), e `docker.Build` ainda confere por
  `EvalSymlinks` que o Dockerfile está dentro do contexto. Dockerfile fora do contexto é recusado.
- **Build**: `docker buildx build --progress=plain --load --provenance=false --sbom=false` (ou `docker build` com BuildKit se
  não houver buildx e a CLI for anterior ao Docker 23; da 23 em diante, sem o plugin buildx, o build para com a instrução de
  instalar `docker-buildx-plugin`), com `-t brpanel/<app>:r<seq>`, rótulos `brpanel.app` e `brpanel.release`. `--pull` só quando
  `Pull` está marcado ou algum `FROM` é `latest`/sem versão (o Docker Hub limita downloads); `deploy --clean` usa `--no-cache`.
  O ambiente do processo é uma lista fixa (`PATH`, `HOME`, `DOCKER_HOST`, `DOCKER_CONFIG` temporário só com o registro
  escolhido) mais os valores dos segredos, que o CLI lê com `--secret id=NOME,env=NOME`: nunca vão para o argv. A saída do
  build passa por um filtro que troca o valor de cada segredo (4 bytes ou mais) por `***` antes de chegar ao log.
- **Fila e pré-checagens**: semáforo `docker_max_builds` (padrão 1; builds rodam no cgroup do `dockerd`). Antes de construir,
  recusa com menos de ~2 GB ou 10% livres no `DockerRootDir` (evento `disk_low`) e avisa se a memória disponível é menor que 1 GB.
  A saída é traduzida: `exit code: 137`/`signal: killed` vira "ficou sem memória", `toomanyrequests` vira o aviso do limite do Hub.
- **Depois do build**: mesma leitura de imagem do `source = image` (porta do `EXPOSE`, `VOLUME`s, `HEALTHCHECK`, dono).
- **Builder dedicado (avaliado, não adotado)**: no buildx 0.39 um builder `docker-container` aceita
  `--driver-opt memory=1g,memory-swap=1g` (conferido: o contêiner do BuildKit nasce com `Memory`/`MemorySwap` de 1 GiB) e
  limitaria o OOM ao build, mas o contêiner do BuildKit é `privileged`, exige baixar `moby/buildkit` e usa a rede e as
  autoridades de certificado dele (em ambientes com proxy/espelho próprios o build falha por TLS). O padrão continua o driver
  `docker` com fila e pré-checagens (o ambiente do build é uma lista fixa: variáveis `BUILDX_*` do servidor não são repassadas).

### Apps em contêiner: origem automática (`source = auto`)

`detect.PlanDockerfile(dir, rootDir, DockerfileOptions{BaseImagePrefix, Port, Build, Start})` relê o checkout (não usa só as strings de `Detection`) e devolve o Dockerfile, o tipo, a porta e notas. Ordem de reconhecimento: `package.json`, `go.mod`, `Cargo.toml`, `requirements.txt`/`pyproject.toml`/`Pipfile`, `Gemfile`, `composer.json`, `index.html`. `Procfile` e `brpanel.json` valem como na detecção nativa; `Start`/`Build` do app vencem.

| Tipo | Base (com o prefixo) | Execução | Observações |
|---|---|---|---|
| Node.js | `node:<major>-slim` (`.nvmrc`, `.node-version`, `engines.node`; padrão 22) | usuário `node`; `RUN --mount=type=cache` do npm/pnpm/yarn/bun; `package.json`+lockfile antes do código | workspace: `COPY . /app/` e o build de `detect.workspaceBuild` na raiz; pnpm e Yarn 2+ por `corepack enable`; bun por `npm i -g bun` |
| SPA (Vite, react-scripts, sem dependência de servidor) | estágio `node` + `nginx:1.27-alpine` | Nginx sem privilégios, `try_files … /index.html`, porta 8080 | |
| Go | `golang:<go.mod>-alpine` → `alpine:3.20` | usuário `app` (10001), `CGO_ENABLED=0`, caches de módulos e de build | alvo `.` ou o único `cmd/<x>`; sem camada de dependências com `replace` local ou `go.work` |
| Rust | `rust:1-slim-bookworm` → `debian:bookworm-slim` | usuário `app`; `CARGO_TARGET_DIR=/target` num cache mount, `-p <pacote>` em workspace, `--locked` com `Cargo.lock` | falha com mensagem se não houver `[package]` |
| Python | `python:<3.x>-slim` (`.python-version`, `runtime.txt`; padrão 3.12) | venv em `/opt/venv`, usuário `app`, cache do pip | início como na detecção nativa sem o `.venv/bin/` |
| Ruby | `ruby:<x.y>-slim` (`.ruby-version`, `Gemfile`) | usuário `app`, gems em `/app/vendor/bundle` | Rails: `assets:precompile` com `SECRET_KEY_BASE_DUMMY` |
| PHP | `php:<x.y>-cli` (`composer.json`) | usuário `www-data`, `composer install` antes do código | sem extensões extras: use um Dockerfile próprio |
| Estático | `nginx:1.27-alpine` | `nginx.conf` próprio, usuário `nginx`, porta 8080 | `index.html` na raiz ou em `public/` |

- **Comando de início**: `CMD ["sh","-c","exec <início>"]` (atribuições `VAR=x` viram `exec env VAR=x …`), para `$PORT`/`$HOST` expandirem e o app ser o PID 1. Nunca em imagens distroless.
- **O que chega a uma linha `RUN`**: comandos fixos, o nome do pacote só se casar com `pkgNameRe` (entre aspas simples), o alvo do Go e o binário do Rust (`shellQuote`/regex) e os comandos informados pelo admin ou pelo repositório (`Start`/`Build`), recusados se tiverem quebra de linha ou NUL. `rootDir` passa por `safeRel`.
- **Contexto**: a pasta do código; com `RootDir`, a raiz do repositório e `WORKDIR /app/<RootDir>`. O Dockerfile vai para `<contexto>/Dockerfile.brpanel` (recriado a cada deploy, um atalho no lugar é removido, nunca seguido) e, sem `.dockerignore` no repositório, `Dockerfile.brpanel.dockerignore` com `detect.DefaultDockerignore`. Antes de gerar, `checkAutoFiles` recusa atalhos nos arquivos que a detecção lê.
- **`autoConfigure`** (docker, `source = auto`): grava só o tipo (`Kind`) e a porta do contêiner quando está vazia; os comandos não são salvos (viraria uma substituição permanente).
- **Detecção do formulário** (`POST /apps/detect`): devolve `docker` (`runtime`, `source` = `dockerfile` ou `compose`, `file`, `message`) quando a pasta tem `Dockerfile` ou `compose.y(a)ml`/`docker-compose.y(a)ml` (arquivos comuns, não atalhos), e repete a frase em `notes`.
- **Testes**: goldens em `internal/detect/testdata/dockerfile/*.golden` (`go test ./internal/detect -update` reescreve); `deploy/docker_auto_test.go` (daemon falso); no daemon real `TestRealAutoStaticSite` e `TestRealAutoGoHello` (só se as imagens base já estiverem no servidor).

### Apps em contêiner: Docker Compose (`source = compose`)

Campos do app (`store.DockerSpec`): `ComposeFile` (relativo à raiz do repositório; em branco procura `compose.yaml`, `compose.yml`, `docker-compose.yaml`, `docker-compose.yml`), `ComposeInline` (texto colado, até 256 KiB; vence o arquivo), `ComposeService` e `ComposePort` (serviço de entrada e porta dentro do contêiner). O formulário e a CLI forçam `Replicas = 1` e `strategy = recreate` e recusam autoscale. Versão mínima do Compose: **2.24**; a partir da **5.8** (mais nova que a testada, 5.7) o sanitizador roda em modo estrito (chaves desconhecidas sem valor também são erro) e o log avisa.

Fluxo (`deploy/docker_compose.go`):

1. Localiza o arquivo (`validate.RelPath` + `noSymlinks`) ou grava o texto colado em `<app>/compose/inline.yaml` (0600). **Antes** de o Compose rodar, uma leitura linha a linha do YAML recusa `include:`/`extends:` remotos (`oci://`, `git@`, `http`, `github.com`), com `..` ou absolutos, e confere os arquivos locais incluídos.
2. Grava `<dados>/env/<app>.compose.env` (0600): `BRPANEL_PORT` e as variáveis do app com `${{db.VAR}}` resolvido; valores entre aspas simples (`\'` para a aspa), então um `$` literal sobrevive; `COMPOSE_*`, `DOCKER_*` e `BUILDX_*` não entram. Valor com `\` antes de aspa ou no fim é recusado. O arquivo alimenta só a interpolação (`--env-file`): nunca vai no argv.
3. `docker compose -p brp-<app> --project-directory <dir> --env-file … -f <arquivo> config --format json --no-env-resolution`. O ambiente do filho é uma lista fixa (`PATH`, `HOME`, `DOCKER_HOST`, `DOCKER_CONFIG` temporário) e o `.env` do repositório é ignorado.
4. `docker.SanitizeCompose` (lista de permitidos, `internal/docker/composesan.go`) devolve o modelo conferido, avisos, o serviço de entrada, os serviços com `build`, as imagens e os volumes; ou **todos** os problemas de uma vez. Os caminhos do modelo que caem no checkout (origens de bind, `env_file`, `file:` de `secrets`/`configs`; não o contexto do build, que só o build desta versão lê, porque o `up` roda com `--no-build`) são copiados para `<app>/compose/files-<versão>/` (mesma estrutura relativa a `src`, permissões e dono numérico preservados, sem setuid), por um `os.Root` e com `Lstat` em cada item: atalho, FIFO ou dispositivo é erro, e acima de 256 MiB ou 20 000 itens também. O modelo passa a apontar para a cópia (um caminho ausente também, para nunca ser criado no checkout), então o checkout, reescrito por todo deploy seguinte, nunca mais é lido pela versão. Pastas de volumes e montagens de arquivo do painel e o texto colado ficam onde estão. O modelo vai para `<app>/compose/model-<versão>.json` (0600) com um `model-<versão>.meta.json`.
5. `compose pull --ignore-buildable` (credencial só do registro escolhido) e `compose build` (fila `docker_max_builds`, checagem de disco). Serviços com `build` ganham a imagem `brpanel/<app>/<serviço>:r<versão>`.
6. Pastas dos volumes nomeados (`<dados>/volumes/<app>/<nome>`, nome em `a-z0-9-`) são criadas e entregues ao usuário numérico do serviço (`user:` do arquivo, senão o da imagem); entram em Armazenamento.
7. `compose up -d --remove-orphans --no-build --pull never --wait --wait-timeout <tempo de saúde>`; depois o portão do serviço de entrada (responde no endereço do contêiner e na porta publicada), a janela de estabilidade (nenhum serviço reiniciando em loop nem saindo com erro; saída 0 vale) e a publicação no Nginx. Falhou: últimas 80 linhas de cada serviço no log e `up` com o modelo anterior (ou `down`, se não havia anterior).
8. Rollback: o modelo da versão escolhida é copiado para a nova versão e roda de novo, lendo o `files-<versão>` da versão escolhida (as imagens e essas pastas ficam retidas enquanto algum modelo as usar; a poda apaga `model-`, `.meta.json` e `files-` juntos). Iniciar, parar e reiniciar são `compose start|stop|restart` do projeto do Compose; estado, logs e métricas vêm da API do Docker pelo rótulo `com.docker.compose.project=brp-<app>` (as métricas somam os serviços pelo rótulo `brpanel.app`). Remover faz `compose down --volumes` e varre por rótulo o que sobrar.

**O que o sanitizador aceita** (qualquer outra chave é erro; a lista fica em `serviceKeys` e um teste compara com o que o Compose instalado emite): `image build command entrypoint environment env_file working_dir user hostname domainname labels ports expose volumes depends_on healthcheck restart init stop_signal stop_grace_period read_only tmpfs networks links extra_hosts dns dns_search dns_opt cap_add cap_drop security_opt sysctls ulimits logging mem_limit memswap_limit mem_reservation cpus cpu_shares cpu_quota cpu_period pids_limit shm_size tty stdin_open group_add platform pull_policy profiles scale deploy configs secrets container_name annotations volumes_from network_mode ipc oom_score_adj`.

| Regra | Efeito |
|---|---|
| `privileged`, `pid`, `uts`, `userns_mode`, `cgroup`, `cgroup_parent`, `devices`, `gpus`, `runtime`, `storage_opt`, `use_api_socket`, `post_start`, `pre_stop`, `develop`, `models`, `provider`, `external_links`, `oom_kill_disable`, `oom_score_adj < 0` | recusado, com o motivo |
| `cap_add` fora de `validate.AllowedCaps`; `security_opt` além de `no-new-privileges`; `network_mode` `host`/`container:*`/outro além de `none`/`service:*`; `ipc` além de `private`/`shareable`; `volumes_from container:`; `sysctls` fora de `net.core.somaxconn`, `net.ipv4.ip_local_port_range`, `net.ipv4.tcp_*`; `extra_hosts` com `host-gateway`; `shm_size` > 1 GiB; `scale`/`deploy.replicas` ≠ 1; `deploy` além de `resources.limits` | recusado |
| `image` | `validate.ImageRef` (o prefixo `brpanel/` só vale para o próprio app) |
| `build` | só `context dockerfile dockerfile_inline args target labels cache_from (type=local) platforms (do servidor) secrets pull no_cache`; contexto dentro da pasta do projeto do Compose, sem atalhos e sem URL; `ssh network privileged entitlements cache_to tags additional_contexts extra_hosts isolation` recusados |
| volumes | tipo `volume` vira bind em `<dados>/volumes/<app>/<nome>`; `bind` só de pasta do projeto do Compose **somente leitura** (sem atalhos no caminho) ou de uma raiz de volume do app (as de pasta do projeto do Compose passam a apontar para a cópia em `files-<versão>`, as de volume ficam em `<dados>/volumes/<app>`); nenhuma origem dentro de uma origem gravável (troca por atalho); `image`, `npipe`, `cluster`, `subpath` e `bind.propagation` ≠ `rprivate` recusados; até 64 montagens |
| `volumes:` do topo | `external`, `driver_opts`, `driver` ≠ `local` e `name:` próprio recusados |
| `networks:` do topo | `external` só para as redes de bancos que o painel injeta; `name:` próprio, `driver` ≠ `bridge`, `driver_opts` e `ipam` com conteúdo recusados |
| `secrets:`/`configs:` | `external` e `file:` fora da pasta do projeto do Compose recusados |
| `ports` | removidas (aviso); só o serviço de entrada é publicado, `127.0.0.1:<porta do app>` |
| `labels` | `brpanel.*`, `traefik.*` e `com.docker.compose.*` do usuário são descartados; o painel injeta `brpanel.managed/kind/app/service` |
| injetado em todo serviço | `restart: unless-stopped` (se não for `no`), `init`, `no-new-privileges`, `cap_drop` e `cap_add` do preset, `mem_limit` (512 MB, ou o do app no serviço de entrada) com `memswap_limit` no mesmo valor, `pids_limit`, `logging: local` 10m×3, as redes dos bancos referenciados |
| limites | até 20 serviços, 256 KiB (já resolvido), profundidade 32 |

Limites conhecidos: o Docker não copia o conteúdo da imagem para um volume vazio quando ele vira bind; todos os serviços entram nas redes dos bancos que o app referencia; `profiles` não são ativados; `docker compose` precisa do plugin instalado (a tela Docker avisa).

### Versões, rollback e console (apps em contêiner)

- **Rollback** (`POST /apps/{name}/rollback`, campo `seq`): `Deployer.Rollback` passa por `start()` com `startOpts{rollbackTo}`, então usa o mesmo `BeginDeploy` (recusado durante um deploy), log, limite de tempo e eventos. `deploy()` chama `rollback()` como primeira instrução: sem `git`, sem build, sem pull. A versão alvo precisa estar `retired` e com a imagem presente (`CheckRollback`); vira uma **nova** release (seq seguinte) que reaproveita a tag `brpanel/<app>:rN` do alvo e o retrato (`snapshot`) dela, ativada pelo mesmo `activate` do deploy (bluegreen, porta ociosa, gate de saúde, troca do Nginx). A linha do app não muda. Falha no gate = a versão atual continua e a tentativa fica `failed`. A retenção conta referências à tag, então a imagem compartilhada não some.
- **Remover versão** (`POST /apps/{name}/release-delete`): `Store.DropRelease` vira a linha em `pruned` (histórico) e a imagem só é removida se nenhuma release a usa. A versão no ar e as em construção são recusadas.
- **Console** (`POST /apps/{name}/exec`: `cmd` até 2000 caracteres sem NUL, `instance`, `argv`): `Deployer.Exec` acha o contêiner `running` da instância na release ativa e chama `docker.Client.Exec` (`sh -c cmd`, ou as palavras direto com `argv`). A resposta é `text/plain` enviada por pedaço, cortada em 256 KiB, com `[exit N]` na última linha (124 = tempo esgotado em 100 s, 126 = não executou). O `WriteTimeout` global de 30 s é estendido com `ResponseController`. Ao estourar o tempo ou o cliente sair, `docker.Client.Exec` mata o processo pelo `Pid` do host (o `timeout` da imagem não é usado). O evento `console` guarda app, instância, código de saída e os 40 primeiros caracteres do comando com `CHAVE=valor` e `://usuário:senha@` mascarados.
- **API e CLI**: `GET /api/apps/{name}/releases` (`cli.ReleaseInfo`, sem o env do retrato); `apps releases` (leitura livre para a IA), `apps rollback` (precisa `--yes`; aprovação na IA) e `apps exec` (retida da IA: comandos arbitrários e saída com segredos). `apps exec` lê o corpo de texto e sai com 1 quando o código do processo não é 0.

### Portas TCP/UDP cruas (apps em contêiner, opcional)

Exceção explícita à regra "só `127.0.0.1`", para imagens que não falam HTTP (SMTP, MQTT, TURN, servidores de jogo).

- **Campo**: `DockerSpec.Publish []PublishedPort{Host, Container, Proto, HostIP}`. Texto `[0.0.0.0:]SERVIDOR:CONTÊINER[/udp]` (`validate.ParsePublish`; formulário: textarea `publish`; CLI: `--publish`, repetível). `HostIP` vazio = `127.0.0.1`; `0.0.0.0` exige `publish_public=on` (CLI `--publish-public`), porta do servidor abaixo de 1024 exige `publish_low=on`; 22, 80 e 443 são sempre recusadas; até 16 entradas; a mesma porta+protocolo duas vezes é recusada. Uma entrada já salva não pede a confirmação de novo ao editar outro campo.
- **Efeito**: o app passa à estratégia `recreate` (uma porta fixa não pode estar em dois contêineres), uma instância e sem autoscale (`validate.PublishWith`). Só a instância 0 recebe as ligações (`PortBindings` exatos, UDP incluído, com `ExposedPorts` correspondente). Em compose, uma entrada de `ports` de um serviço só sobrevive se a porta do contêiner e o protocolo casam com a lista; ela é reescrita com o endereço e a porta escolhidos, as demais continuam removidas com aviso.
- **Conflitos** (`Deployer.PortConflict` → `publishConflict`): porta usada pelas instâncias de outro app, publicada por outro app (mesmo protocolo), de um banco ou da faixa do próprio app; e o inverso (um app novo cuja faixa cobre uma porta publicada). `Store.UsedPorts` inclui as portas publicadas, então a escolha automática de portas as evita. A porta do próprio painel e processos fora do painel não são conferidos: o Docker recusa a criação e o deploy falha com a mensagem dele.
- **Aviso do UFW**: o Docker publica por NAT antes das regras do UFW; o log do deploy diz isso para cada porta `0.0.0.0` e a tela Docker lista **Portas abertas para a internet** (`GET /api/docker/exposure`: toda porta publicada em `0.0.0.0`/`::` de contêineres em execução, inclusive os que não são do painel) com o estado do UFW e um aviso de que ele não as protege. Para fechar uma porta use uma regra na cadeia `DOCKER-USER` (ex.: `iptables -I DOCKER-USER -i eth0 -p udp --dport 3478 ! -s 192.0.2.0/24 -j DROP`); o painel não grava regras de firewall para isso.

### Métricas de contêiner

`monitor.Run(ctx, st, docker)` lista os contêineres `brpanel.managed=1` em execução uma vez por rodada e agrupa por
`brpanel.app` (ou `db:<nome>` para `brpanel.db`; compose soma o projeto do Compose). O cgroup de cada contêiner é resolvido uma vez a
partir de `/proc/<pid>/cgroup` (`docker.CgroupDir`: linha `0::` no cgroup v2; linhas `memory:` e `cpuacct:` no v1),
guardado **por ID do contêiner** e resolvido de novo quando a leitura falha (o PID muda no reinício). Se o cgroup não pode
ser lido, usa-se `Stats` (uma amostra, em paralelo, com prazo de 9 s por rodada) e o contêiner só volta a tentar o cgroup a
cada 20 rodadas. Contêiner parado ou daemon fora = buraco no gráfico, nunca erro. A chave das métricas continua o nome do app.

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
