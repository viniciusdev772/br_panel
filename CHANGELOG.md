# Changelog

Formato baseado em [Keep a Changelog](https://keepachangelog.com/pt-BR/1.1.0/). Versões numeradas seguem o [SemVer](https://semver.org/lang/pt-BR/); veja `.claude/rules/releases.md`.

## [Não lançado]

### Adicionado
- **Perguntas próprias em cada template** (no estilo do EasyPanel): a instalação pergunta só o que aquele programa precisa, como usuário e senha do Grafana, do pgweb e do MinIO, se o cadastro do Vaultwarden e do Gitea fica aberto, o fuso horário do n8n e qual banco do painel o pgweb e o Adminer abrem. Senha em branco é gerada pelo painel. Cada resposta vira uma variável da app, editável depois. CLI: `brpanel templates install grafana --field GF_SECURITY_ADMIN_USER=ana`; `brpanel templates show ID` lista as perguntas.
- **Login na página da app** (no estilo do Coolify): o quadro **Como acessar** mostra o usuário e a senha do programa instalado (senha escondida, com mostrar e copiar), lidos das variáveis da app, e para que serve cada endereço (URL dos webhooks do n8n, o `<script>` do Umami, o `/wp-admin` do WordPress, o `/ghost` do Ghost).
- **Busca e categorias na lista de templates**, com etiquetas em cada cartão (Docker, mostra o login, domínio da API, pede domínio, banco criado junto).
- **MinIO com domínio do console e domínio da API**: a instalação do MinIO pede dois domínios, o do **console web** (onde se criam buckets e chaves) e o da **API S3** (o endpoint que SDKs, aws-cli e rclone usam), cada um com o próprio SSL. A API passa a ser publicada só em `127.0.0.1` e o Nginx a entrega pelo domínio dela, sem senha do site, sem limite de upload e sem guardar o arquivo em disco no meio do caminho. CLI: `brpanel templates install minio --domain minio.example.com --api-domain s3.example.com`.
- **Domínio para outra porta do contêiner**: na aba **Site**, "Adicionar endereço" ganhou a opção **Abre outra porta do contêiner** (apps Docker), para qualquer app com API ou painel extra numa segunda porta. Serve também para o MinIO que já está instalado: `brpanel apps domain-add arquivos s3.example.com --port 9000 --label "API S3"` e depois um deploy.
- **Quadro "Como acessar"** na aba Deploy de cada aplicação: mostra cada endereço (console, API, portas só do servidor), para que serve, botão de copiar e o que fazer depois de instalar um template.

### Mudado
- **Vaultwarden e Ghost exigem domínio** na instalação: sem HTTPS os apps Bitwarden não conectam e o Ghost grava o endereço errado nos links. O pgweb passa a ter usuário e senha próprios (antes abria sem login).
- **Tela de instalação de templates em passos** (Nome, Endereços, Como rodar): mostra quais portas o app tem e para que serve cada uma, rótulos próprios por template ("Domínio do console") e o "depois de instalar" antes de clicar em Instalar. A imagem aparece com a versão padrão em vez de `{{version}}`.

### Corrigido
- **Templates em Docker que não subiam**: o MinIO falhava com `401 UNAUTHORIZED` porque a MinIO retirou as imagens da edição comunitária do quay.io e do Docker Hub; o template agora usa o fork da comunidade `pgsty/minio` (RELEASE.2026-08-04). n8n, Adminer e Ghost paravam ao iniciar em servidores com IPv6 desligado (tentavam escutar em `::`); agora escutam em `0.0.0.0`. Todos os 13 templates foram rodados num Docker real com o endurecimento do painel. Um app MinIO já criado precisa trocar a imagem para `pgsty/minio:RELEASE.2026-08-04T00-00-00Z` (ou ser reinstalado).

### Mudado
- **Instalador compila do código-fonte**: `scripts/install.sh` não baixa mais o binário da release. Ele clona o repositório inteiro em `/opt/brpanel/src`, instala o Go oficial só para o painel em `/opt/brpanel/go` (SHA-256 conferido com a lista de `go.dev`), cria swap temporário em servidor com pouca memória e compila. Rodar de novo atualiza e recompila usando o cache. `--ref` escolhe tag, branch ou commit (`--version` continua aceito).

### Adicionado
- **Docker como runtime opcional (base, sem tela ainda)**: [ADR 0008](docs/adr/0008-docker-e-systemd.md) registra a decisão de rodar apps e bancos também em contêineres, mantendo o systemd como padrão. Nesta etapa entram só os blocos de construção, sem mudar nenhum comportamento atual: `internal/secretbox` (AES-256-GCM com chave em `<dados>/secret.key`, modo 0600), os validadores de `internal/validate/docker.go` (imagem, nomes, capabilities, montagens, comando sem shell, origem de bind com resolução de atalhos, sub-rede privada), `execx.RunOpts` (diretório, ambiente explícito, stdin, saída capturada), as chaves `docker_*` das configurações (socket, versões mantidas, tempos de saúde e escoamento, limite de processos, builds simultâneos, limpeza, rede dos bancos, bloqueio de metadados) e as opções de uid/gid numérico em `volume`. `docker` aparece como item opcional na verificação do servidor.
- **Templates também em Docker**: n8n, Uptime Kuma e Gitea podem ser instalados como contêiner (`brpanel templates install n8n --runtime docker`, ou "Como rodar" no formulário) e entram 10 templates novos que só existem em Docker: Vaultwarden, Grafana, File Browser, IT Tools, Adminer, pgweb, MinIO (console), Umami (cria um PostgreSQL em contêiner junto e espera ele ficar pronto), WordPress (pilha compose com MariaDB) e Ghost. Imagens fixadas por tag, segredos gerados por instalação, volumes com destino dentro do contêiner, estratégia `recreate` sem domínio, e as mesmas validações do formulário de app; se o armazenamento ou um banco falhar, nada fica pela metade. `brpanel templates list` mostra como cada um roda.
- **Tela Docker** (menu Docker, `/docker`): estado do Docker (versão, buildx, compose, contêineres, avisos como "Docker anterior ao 28"), instalação pelo repositório oficial com conferência da chave (Ubuntu/Debian; "Usar o Docker existente" quando já há um, sem remover nada), registros de imagens com senha criptografada, ajustes `docker_*` e o `daemon.json` (acrescenta só o que falta, mostra as mudanças, valida com `dockerd --validate`, guarda cópia, reinício confirmado). CLI: `brpanel docker status|install|registry-list|registry-add|registry-remove`. Ainda não há apps nem bancos em contêiner.
- **Apps em Docker (imagem pronta)**: ao criar uma aplicação dá para escolher **Docker** em vez de systemd (formulário, `brpanel apps create --runtime docker --image nginx:1.27 …`, a escolha não muda depois). O painel baixa a imagem, sobe o contêiner (publicado só em `127.0.0.1`, o Nginx na frente) e **troca de versão sem parada**: a versão nova sobe ao lado da antiga numa segunda faixa de portas, só entra no ar depois de passar na verificação de saúde (conexão ou caminho HTTP dentro do contêiner, mais o `HEALTHCHECK` da imagem) e, se falhar, a antiga continua servindo; a estratégia `recreate` troca no lugar e volta sozinha à versão anterior se a nova falhar. Cada deploy é uma versão (`v1`, `v2`…, imagem `brpanel/<app>:rN`, as últimas 5 ficam). Contêineres endurecidos por padrão (sem privilégios extras, capabilities reduzidas, limite de processos, memória e CPU do app, logs com rotação), armazenamento com destino dentro do contêiner, várias instâncias e autoscale sem deploy, estado, logs, reinício e exclusão pelo painel, e reconciliação dos contêineres depois de reiniciar o painel ou o servidor. Opções novas da CLI: `--runtime`, `--image`, `--registry`, `--container-port`, `--cmd`, `--health-path`, `--health-host`, `--health-any`, `--strategy`, `--hardening`, `--cap-add`, `--read-only`.
- **Apps Docker construídos de um Dockerfile**: no formulário, **Docker: Dockerfile** (ou `brpanel apps create --runtime docker --dockerfile Dockerfile --repo URL …`). O painel baixa o repositório, constrói a imagem com BuildKit (`--dockerfile`, `--context`, `--target`, `--build-arg`, `--platform`, `--pull`) e a troca de versão segue igual à de imagem pronta; também aceita um Dockerfile colado no painel (sem repositório). **Segredos de build** (`--build-secret NOME`) chegam ao `RUN --mount=type=secret` sem aparecer no histórico da imagem, nos argumentos do comando nem no log do deploy; argumentos de build com nome de segredo (SENHA, SECRET, TOKEN, KEY) são recusados. Os builds rodam um por vez, recusam disco quase cheio e traduzem "sem memória" e o limite de downloads do Docker Hub. Os gráficos de CPU e memória agora cobrem os contêineres (cgroup v1 ou v2, com a API de estatísticas como alternativa).
- **Detecção automática gera o Dockerfile (Docker: automático)**: para repositórios sem Dockerfile, no formulário **Docker: automático** (ou `brpanel apps create --runtime docker --source auto --repo URL …`). O painel olha o checkout (gerenciador e lockfile, versão do Node/Go/Python/Ruby/PHP, binário do Go e do Rust, raiz do workspace, pasta estática) e escreve um Dockerfile em vários estágios com usuário sem privilégios, cache de dependências do BuildKit e camada de dependências antes do código; Node (npm, pnpm, yarn, bun), Go, Python (venv), Rust (inclusive workspace Cargo), Ruby, PHP e site estático (Nginx sem privilégios; SPAs Vite/CRA são construídas e servidas por ele). O app lê `$PORT`/`$HOST` como sempre; em monorepo o build usa o repositório inteiro com o `WORKDIR` na pasta do app. As imagens base seguem o prefixo `docker_image_prefix` (Docker > Configuração). A detecção do formulário sugere `runtime=docker` quando o repositório já tem um Dockerfile ou um arquivo Compose. O Dockerfile gerado fica em `Dockerfile.brpanel` no checkout e é refeito a cada deploy.
- **Apps Docker Compose**: no formulário, **Docker: compose** (ou `brpanel apps create --runtime docker --compose-file deploy/compose.yaml --repo URL …` / `--compose-inline-file ./compose.yaml --name NOME`, com `--compose-service` e `--compose-port` para o serviço de entrada). O painel lê o arquivo com `docker compose config`, confere **cada chave contra uma lista do que é permitido** (desconhecido é erro: `privileged`, `use_api_socket`, `post_start`, binds de pastas do servidor, redes e volumes externos, `host`/`container:` na rede, `build` com URL, `ssh`, `cache_to`… voltam com uma mensagem por regra), grava a cópia conferida (`model-<versão>.json`, 0600) e roda **ela**, nunca o arquivo do usuário. Os arquivos do repositório que o modelo monta ou lê (binds somente leitura, `env_file`, `secrets`/`configs` com `file:`) são copiados para uma pasta da versão (`files-<versão>`, sem atalhos, até 256 MiB), então um commit posterior não muda o que uma versão já no ar monta, nem num reinício ou rollback. Só o serviço de entrada é publicado, em `127.0.0.1` atrás do domínio; todo serviço ganha limites de memória e processos, `init`, `no-new-privileges`, `cap_drop ALL` e logs rotacionados; volumes nomeados viram pastas em Armazenamento (com backup e restauração). O deploy faz `pull`, `build` (um por vez) e `up --wait`, confere o serviço de entrada e que nenhum serviço fica reiniciando em loop; se falhar, a versão anterior sobe de novo. Versões, reverter, logs (com o nome do serviço), console (`apps exec --service`), iniciar/parar e remover valem para o projeto inteiro. Uma instância de cada serviço: sem réplicas nem autoscale.
- **Versões, rollback e console nos apps Docker**: a aba **Versões** lista as versões de cada app (`brpanel apps releases`) e **Reverter** (`brpanel apps rollback NOME [VERSAO] --yes`) sobe a imagem antiga com as variáveis e limites que ela tinha, sem baixar nem construir nada e com a mesma troca sem parada: se a antiga não ficar saudável, a atual continua no ar. Dá para remover a imagem de versões antigas. A aba **Console** (`brpanel apps exec NOME -- 'comando'`) roda um comando dentro do contêiner e mostra a saída (100 s e 256 KiB no máximo; o processo é encerrado no limite); o uso fica no histórico com valores sensíveis mascarados.
- **Portas TCP/UDP cruas em apps Docker (opcional)**: para imagens que não são HTTP (SMTP, MQTT, TURN, jogos), o formulário (**Portas TCP/UDP**) e `brpanel apps set NOME --publish 2525:25` (`/udp` para UDP, repetível, `--unpublish` remove) publicam portas fixas do servidor. Por padrão só em `127.0.0.1`; `0.0.0.0:PORTA:PORTA` com a confirmação `--publish-public` abre ao mundo, portas abaixo de 1024 pedem `--publish-low`, e 22, 80 e 443 nunca. O Docker publica antes do UFW, então `ufw deny` **não** protege uma porta aberta: o deploy avisa no log e a tela Docker ganha a lista **Portas expostas ao mundo** (com faixa vermelha quando o UFW está ativo). O app passa à estratégia `recreate` e a uma instância; conflito com portas de outros apps, bancos e portas publicadas é recusado. Em apps compose, só entradas de `ports` que casam com a lista sobrevivem.
- **Tarefas agendadas (cron) por aplicação**: a nova aba **Tarefas** da aplicação cria comandos que rodam sozinhos num horário (cron de 5 campos, `@daily` e afins, na hora do servidor). Em app systemd o comando roda na pasta do projeto com as variáveis do app, como o usuário dos apps; em app Docker roda dentro do contêiner (ou do serviço do compose). Cada tarefa tem tempo limite (padrão 600 s; passado ele o processo é encerrado), não roda duas vezes ao mesmo tempo, guarda as últimas execuções com código de saída e os últimos 16 KiB de saída, e uma falha gera o aviso `job_fail` nos canais de Integrações. É possível rodar na hora, ligar/desligar e remover. CLI `brpanel apps jobs|job-add|job-run|job-remove`; skills atualizadas.
- **Backups copiados para um bucket S3**: na tela **Integrações** você cadastra destinos compatíveis com S3 (AWS S3, MinIO, Backblaze B2, Cloudflare R2…), testa o acesso e escolhe, em cada aplicação (volumes) e em cada banco, para onde os backups também vão. Cada backup manual ou agendado é enviado depois de gravado no servidor (assinatura SigV4 própria, envio em partes acima de 64 MiB); o bucket guarda só os mais recentes de cada volume ou banco, sem tocar em nada fora de `apps/NOME/` e `db/NOME/`. Se o envio falhar, o backup local fica e sai um aviso de backup falho. É possível listar o que está no bucket e baixar um arquivo de volta para a lista local para restaurá-lo. A chave secreta é guardada cifrada e nunca aparece. CLI `brpanel backup-target list|add|test|remove|use|files|fetch`; skills atualizadas.
- **Notificações e URL de deploy para CI**: tela **Integrações** com canais Discord, Slack, Telegram, ntfy e webhook JSON, que recebem avisos de deploy concluído/falho, backup falho, queda, falta de memória e outros (filtro por assunto e por aplicação, teste, liga/desliga; endereço e token cifrados e nunca mostrados). Cada aplicação ganha uma URL de deploy secreta (`POST /hooks/deploy` com `Authorization: Bearer`, ou `/hooks/deploy/<segredo>`) para o fim de um pipeline de CI: o segredo aparece uma vez, é guardado como SHA-256, tem bloqueio de falhas próprio e responde 404 para qualquer segredo inválido. CLI `brpanel notify list|add|test|remove` e `brpanel apps hook`; skills atualizadas.
- **Bancos PostgreSQL e Redis em contêiner Docker** (`Criar → Banco de dados → Contêiner Docker`, `brpanel dbs create --runtime docker [--version TAG]`): o banco roda da imagem oficial, sem instalar nada no servidor, com reinício automático, rede própria `brpanel-db-<nome>` (apelido = nome do banco, só os apps que o citam entram nela) e a porta também publicada em `127.0.0.1:<porta>`, então apps nativos, backups e a CLI usam o banco do mesmo jeito. Senha, dados, backup/restauração, acesso externo (recria o contêiner; o Docker ignora o UFW nessa porta, a tela avisa), iniciar/parar, logs e exclusão (recusada enquanto há apps ligados à rede) funcionam como nos bancos do servidor, e `${{banco.VAR}}` aponta para o endereço certo em cada combinação de app e banco.
- **Tela Docker: contêineres, imagens, volumes, redes e limpeza** (`/docker`, abas novas): tabelas dos objetos do Docker (sem variáveis, comandos nem rótulos), parar/iniciar/remover o que não é do painel (contêineres, imagens, volumes e redes de apps e bancos são recusados e geridos pela página do app), medição de disco guardada por 1 minuto, "Portas abertas para a internet" (inclui contêineres de fora do painel e avisa que o Docker ignora o UFW) e **Limpeza** feita pelo painel: nunca apaga as versões dos apps (`brpanel/<app>:rN`) nem as imagens que uma versão guardada usa, só mexe em contêineres parados do painel (nunca bancos) e volumes só por pedido confirmado. A limpeza automática (diária ou semanal) espera enquanto há deploy em andamento e, com pouco espaço em disco, roda na hora e avisa (`disk_low`). Novos eventos `oom`, `crash` e `unhealthy`: o Docker não reinicia contêiner que falha no teste de saúde, então o painel espera 60 s, confere de novo e reinicia (até 3 vezes por hora, esperando mais a cada vez) e avisa. CLI: `brpanel docker ps|images|df|prune`.
- **Bancos MySQL/MariaDB e MongoDB em contêiner Docker** (`brpanel dbs create --kind mysql|mongodb --runtime docker [--version TAG]`): MySQL roda a imagem oficial do MariaDB (padrão 11.8) e MongoDB a `mongo` (padrão 8), com tudo que PostgreSQL e Redis já tinham em contêiner. Cópias de segurança e restauração agora funcionam nos quatro motores em contêiner (o dump é transmitido pelo `exec`, senhas só por ambiente, stdin ou arquivo 0600); a restauração do MongoDB não traz de volta as contas do dump antigo.
- Regras no repositório contra force-push na `main` e contra apagar ou mover tags `v*`; squash como único método de merge, com apagar branch ao mergear e auto-merge liberados; Dependabot agrupa as atualizações de Go e usa as labels `dependencies`/`go`.

### Adicionado
- CI no GitHub Actions (`make check`, compilação para Linux/Windows/macOS/Android, `govulncheck` e revisão de dependências nos PRs), CodeQL para Go e Dependabot também para as actions. Regras no repositório contra force-push na `main` e contra apagar ou mover tags `v*`; squash como único método de merge, com apagar branch ao mergear e auto-merge liberados.

### Alterado
- Um app Docker reserva o **dobro de portas** (duas faixas para a troca sem parada); os apps systemd continuam reservando o que reservavam. O assistente de IA, o guia da CLI e a tela de programas prontos deixaram de dizer que o painel é "sem Docker".
- Documentação alinhada ao Docker opcional: ADR 0001 e 0006 marcadas como parcialmente alteradas, `PRODUCT.md`, modelos de issue, `CLAUDE.md`, regras de arquitetura (novas dependências permitidas) e `docs/architecture.md`, `docs/security.md` e `docs/referencia-tecnica.md`.

## [0.12.1] - 2026-11-07

### Adicionado
- **Descobrir com IA** no formulário de nova aplicação (aparece quando a IA está configurada, e como "Tentar com IA" quando o detector comum não reconhece o projeto). O modelo recebe a árvore de arquivos e os arquivos principais do projeto (nunca `.env` nem chaves) e devolve os comandos de preparação e de início, as variáveis de ambiente que o código lê e avisos, num prompt geral que cobre Node, Python, Go, PHP, Ruby, Rust, Java, .NET e sites estáticos. A resposta só preenche o formulário, é limpa (uma linha, tamanho limitado, nomes válidos) e avisa quando o comando não usa `$PORT`.
- **Ajuda flutuante com IA** em todas as telas: botão extensível (FAB) que abre um painel lateral do Material 3 (no celular, uma folha de baixo para cima) com sugestões por tela em chips, barra de progresso enquanto o assistente trabalha, cartão de aprovação para ações que alteram o servidor e conversa que continua ao navegar.
- **Prompt de sistema completo** do assistente (como o painel funciona, ferramentas, roteiros de diagnóstico, regras de segurança e formato) e o contexto da tela em que o usuário está.
- **Seis ferramentas de leitura** para o assistente: `repo_tree` e `repo_read` (código do app, sem segredos), `app_probe` (requisição local ao app), `ports` (portas em uso e quem as segura), `dns_lookup` e `repo_detect` (analisar um repositório antes de criar o app).

- **`scripts/install-toolchains.sh`**: prepara um servidor Debian/Ubuntu para os deploys funcionarem de primeira. Instala ferramentas de compilação e bibliotecas de desenvolvimento, Python (`pip`, `venv`, `pipx`, `uv`, `poetry`, `pipenv`), Go, Rust, PHP com Composer, Ruby com Bundler, Java com Maven e Bun, sem reiniciar serviços e conferindo o SHA-256 do que baixa. As dicas de "falta instalar" do formulário de nova aplicação apontam para ele.

### Corrigido
- Os botões do assistente de nova aplicação ("Continuar", "Voltar", "Descobrir automaticamente") e outros botões de página dentro de formulários enviavam o formulário ao serem clicados, porque os botões do Material Web são do tipo enviar por padrão. Agora só enviam os que pedem. Na 0.12.0 isso podia criar a aplicação no primeiro "Continuar".

## [0.12.0] - 2026-11-07

### Alterado
- **Interface refeita em Material 3** (Material Web), com identidade própria: azul-petróleo como cor-semente, tema claro e escuro que segue o sistema (com botão para escolher), navegação lateral no computador e barra inferior no celular, botões, campos, abas, menus e diálogos do Material 3. A tela inicial agora se chama **Servidor**: o canvas mostra as ligações entre aplicações e bancos como linhas de mapa de metrô, cada cartão lista de quem depende (`usa postgres, redis`, também no celular, onde as linhas somem), e o servidor ganhou barras de uso de memória, carga e disco.
- A tela do Servidor avisa quando perde a conexão com o painel (em vez de congelar), atualiza ao voltar à aba e recarrega sozinha quando um recurso é criado ou removido por outra via (CLI, outra aba).
- Confirmações de ações destrutivas abrem um diálogo do próprio painel, e o menu **Criar** passou a ter foco e setas de teclado.
- **Tudo é servido pelo próprio painel**: o JS do Material Web, as fontes (Roboto) e os ícones (Material Symbols, só os usados) agora ficam embutidos no binário. A política de segurança (CSP) passou a aceitar apenas a própria origem, sem cdnjs nem Google Fonts, e o painel funciona sem acesso à internet. `scripts/vendor/build.sh` reconstrói esses arquivos.

## [0.11.0] - 2026-11-06

### Adicionado
- **Verificação de porta depois de cada deploy.** Muito projeto escreve a porta no código (`const port = 3090`) e ignora a variável `PORT`; duas cópias dele, ou duas instâncias, brigavam pela porta e o systemd reiniciava a perdedora sem parar, enquanto o deploy dizia "concluído". Agora o painel confere em que porta cada instância escuta (lendo `/proc` do cgroup da unit) e se ela cai sozinha, e escreve no log do deploy o que achou: em que outra porta o app escuta, **quem segura a porta** em uso (outra aplicação, banco ou instância do mesmo app), em que arquivo e linha o número aparece no código e como corrigir. O resumo aparece em `apps show` (`aviso de porta`), na página do app, na saída de `apps deploy --wait` e é entendido pelo assistente de IA. Só avisa: o deploy não é reprovado (um worker sem porta é legítimo), e apps saudáveis não mudam nada nem demoram mais.
- Um app que comprovadamente ignora `PORT` não ganha instâncias extras: o autoscale e o escalonamento recusam com a explicação, em vez de criar units que só poderiam cair.

- O aviso de porta **se corrige sozinho**: se o app só abriu a porta depois do prazo da verificação (aplicação lenta), ou foi corrigido e reiniciado, o painel percebe, descarta o aviso e libera o autoscale, em vez de manter um alarme que já não é verdade.

### Corrigido
- Os testes `TestPickPort*` do pacote `deploy` dependiam das portas 3001 a 3003 do computador onde rodavam e falhavam em um servidor com aplicações nessas portas. "Porta ocupada" agora é injetável e os testes são herméticos (a sondagem real continua testada à parte).

### Alterado
- O pacote `sysinfo` ganhou a leitura de portas em escuta e de quem as segura (`/proc/net/tcp` e `tcp6`, ligando pelo inode dos descritores de arquivo).

## [0.10.0] - 2026-11-06

### Alterado
- **Interface mais bonita**: barra superior translúcida com desfoque e aba ativa em destaque, cards que sobem e ganham brilho ao passar o mouse, botões principais com degradê e sombra, anel de foco visível para quem usa o teclado, indicador pulsante nos deploys em andamento, rolagem fina nas caixas de log e de chat, entrada suave das páginas e respeito a `prefers-reduced-motion`. As mensagens simples de confirmação somem sozinhas depois de alguns segundos (erros e tokens ficam). No celular a barra mostra só o ícone da marca.
- **Assistente de IA mais agradável**: respostas aparecem com Markdown (negrito, `código` e blocos), cursor piscando enquanto o modelo trabalha e bolhas diferentes para você e para o assistente. O comando pedido para aprovação aparece sem o separador `--` quando ele não é necessário.
- **Mais rápido**: os arquivos estáticos (CSS e JS) agora são servidos com versão no endereço, `ETag`, compressão gzip e cache de um ano. No primeiro acesso saem de 79,6 KB para 21 KB e, nos seguintes, não baixam de novo (antes eram baixados inteiros a cada página, sem compressão). Os scripts carregam com `defer`, as conexões com a CDN e o Google Fonts são abertas antes (`preconnect`) e os ícones não piscam mais como texto antes da fonte chegar. A página para de consultar o servidor enquanto a aba está escondida.

### Corrigido
- A validação dos caminhos das Configurações (Nginx, ACME, certificados, units) usava as regras de caminho do sistema onde o painel foi compilado e recusava `/etc/nginx/conf.d` no Windows. Agora usa regras de caminho Linux em qualquer sistema (no servidor o resultado é o mesmo).

### Interno
- O painel passa a compilar também no Windows e no macOS (as chamadas exclusivas do Linux ficaram em arquivos por plataforma: `sysinfo`, `buildcache`, `deploy`). Isso permite rodar a suíte do pacote `server` e ver a interface localmente; em produção nada muda.

## [0.9.0] - 2026-11-06

### Adicionado
- **Assistente de IA** na aba nova **IA**: um chat que opera o painel pelos comandos da CLI. Funciona com OpenRouter, OpenAI, Anthropic ou um servidor local (Ollama) e fala os três formatos de API, **Chat Completions**, **Responses** e **Messages**, com a resposta chegando aos poucos. Consultas (estado, logs, bancos) rodam sozinhas; o que altera o servidor aparece como comando e só roda depois da sua aprovação, e fica registrado nos eventos. Variáveis de ambiente, senhas e tokens não são oferecidos ao modelo. Configurado em Configurações (formato, endereço, modelo e chave, guardados no SQLite). Veja `docs/adr/0007-assistente-de-ia-sobre-a-cli.md`.

## [0.8.0] - 2026-11-06

### Adicionado
- **`brpanel version` e `brpanel update`**: a CLI sabe a própria versão (os binários da release passam a levá-la) e consegue ver se há uma release nova. `update --check` só informa; `update` pergunta antes de atualizar, baixa o binário da plataforma, confere o SHA-256 e troca o programa (guarda o anterior em `.bak`; no servidor reinicia o painel). `--yes` atualiza sem perguntar. Em terminal, a CLI mostra um aviso de versão nova no máximo uma vez por dia (nunca com `--json`); `update --notice off` desliga. Binários anteriores à 0.8.0 não têm versão: reinstale uma vez para ganhar o comando.

## [0.7.0] - 2026-11-06

### Adicionado
- **`brpanel skills install [--dir PASTA]`**: grava os skills para agentes de IA em `~/.claude/skills` (ou na pasta dada), sem precisar clonar o repositório. Os skills passam a ir embutidos nos binários (`skills/embed.go`); rodar o comando de novo atualiza só as pastas `brpanel-*`.

## [0.6.0] - 2026-11-06

### Adicionado
- **Skills para agentes de IA que usam a CLI** (`skills/`): sete skills em `SKILL.md` — `brpanel-cli` (comece aqui: regras, leitura de `OK:`/`ERRO:`/`DICA:`, referência dos 47 comandos, tabela de erros e um `verificar.sh`), `brpanel-deploy`, `brpanel-dados`, `brpanel-site`, `brpanel-templates`, `brpanel-remoto` e `brpanel-diagnostico`. Escritos em passos curtos e com exemplos concretos para funcionarem até com modelos pequenos. Um teste novo (`internal/cli/skills_test.go`) confere que todo comando dos skills é aceito pelo parser da CLI, que o que apaga dados traz `--yes`, que os links existem e que cada comando e opção do catálogo está na referência.

### Corrigido
- O texto de `brpanel apps delete` (e o guia para agentes, que o repete) dizia que as pastas de armazenamento não eram apagadas, mas a exclusão remove também os volumes, os arquivos guardados e os backups de volume da aplicação; só os bancos ficam. Um agente que confiasse no texto perderia dados. A ajuda de `--replicas` dizia "1 a 8", mas o limite é 16.

### Alterado
- Removidos os workflows do GitHub Actions (CI e release) e a atualização do Dependabot para actions. A verificação é `make check` local e a release sai de `scripts/release.sh`. `CONTRIBUTING.md` e README explicam o novo fluxo para quem quer contribuir.

## [0.5.0] - 2026-11-03

### Adicionado
- **Detecção de monorepo com projeto na raiz**: um repositório com um projeto na raiz e outros em pastas (por exemplo `web/`, `video/`, `android/`) agora é reconhecido como monorepo, além dos `workspaces` declarados. Pastas de testes, exemplos e documentação não contam; projetos Android/Gradle/Flutter aparecem como não publicáveis. O aviso sai na descoberta do formulário, na página da aplicação, no registro do deploy e em `brpanel apps show` / `/api/apps` (`monorepo`, `monorepo_apps`).
- **Aviso de variáveis de ambiente faltando**: a cada deploy o painel lê o `.env.example` e o código (JavaScript/TypeScript, Python e Go) e compara com as variáveis da aplicação. As obrigatórias (sem valor padrão) que não estão definidas aparecem num aviso na página da aplicação e na aba Variáveis, no registro do deploy, na descoberta do formulário e em `brpanel apps show` / `/api/apps` (`missing_env`, `optional_env`). O resultado fica em `apps/<app>/scan.json`; salvar as variáveis tira o aviso sem novo deploy.

## [0.4.1] - 2026-11-03

### Corrigido
- Aplicações que usam Corepack/pnpm/npm ao iniciar entravam em loop de reinício com `EACCES: mkdir '/home/<usuário>/.cache/...'`: o serviço não definia `HOME`, e o systemd usava a pasta do usuário do sistema, que não existe. O arquivo de ambiente passa a gravar `HOME` apontando para a pasta da app (como já era no build); uma variável `HOME` da própria app ainda prevalece. Vale a partir do próximo deploy.

## [0.4.0] - 2026-11-03

### Adicionado
- **Monorepo**: várias aplicações do painel no mesmo repositório, cada uma com a sua **Pasta do projeto no repositório** (`RootDir`, `--root` na CLI). O build, a detecção, as montagens de armazenamento e o serviço usam essa pasta; `brpanel.json` e `Procfile` são lidos dela. A pasta é validada (relativa, sem `..`, `.git` ou caracteres de shell) e conferida depois do clone, sem links simbólicos no caminho. Migração nova: colunas `root_dir` e `watch_paths`.
- **Descoberta de apps do monorepo**: o botão de detecção lista as pastas que parecem aplicações (`workspaces` do package.json, `pnpm-workspace.yaml`, `go.work`, `[workspace]` do Cargo ou pastas com manifesto; bibliotecas em separado) e preenche pasta, nome e comandos ao escolher uma. Nada é criado sozinho.
- **Builds de workspaces JavaScript**: o lockfile vem da raiz do workspace e o build é `cd ../.. && <instalação> && <build filtrado>` para pnpm, npm, Yarn 1 e 2+, Bun, Turborepo e Nx. Yarn 2+ passa a usar `yarn install --immutable`. Membros de workspace Cargo iniciam pelo `target` da raiz. A instalação pulada entende o `cd ../..`.
- **Webhook por arquivos alterados**: um push só publica as aplicações afetadas (pasta do app e arquivos globais da raiz, mais os **caminhos extras** `WatchPaths`, com `**`, `*`, `?` e `!`, o último que casa vence). Push forçado, branch nova, sem lista de arquivos ou com 20 commits ou mais publica tudo. A resposta do webhook diz quantos deploys foram ignorados.
- **Fila por repositório**: apps com pasta do mesmo repositório publicam um de cada vez.
- `brpanel apps create|set --root PASTA --watch PADROES`; `apps show` mostra os dois campos; `/api/apps` devolve `root_dir` e `watch_paths`.
- **Cache de builds compartilhado** em `<data>/cache`: npm, pnpm, Yarn, Bun, pip, Go, Cargo e Composer baixam cada pacote uma vez para todas as aplicações (antes cada app tinha o seu cache). As ferramentas são apontadas para ele por variáveis de ambiente só durante o build; as variáveis da própria app podem sobrescrevê-las.
- **Instalação de dependências pulada** quando nada mudou: se o build começa com `npm ci`, `npm install`, `pnpm install --frozen-lockfile`, `yarn install --frozen-lockfile`, `bun install` ou `composer install`, e o manifesto, o lockfile, a versão do Node.js e as variáveis dos gerenciadores são os mesmos do último build que passou (e a pasta instalada existe), o painel pula a instalação e roda o resto. Sem lockfile, nunca pula.
- **Deploy do zero**: botão **Refazer do zero** na página da aplicação e `brpanel apps deploy NOME --clean`. Apaga o código baixado, as dependências e o cache privado da app antes do build; volumes e armazenamento ficam.
- **Tamanho do cache e limpeza**: card **Cache de builds** em Configurações (tamanho por ferramenta, **Limpar itens antigos** e **Esvaziar tudo**), `brpanel cache status|prune|clear`, linha de cache em `brpanel status` e rotas `GET /api/cache`, `POST /cache/prune` e `POST /cache/clear`. A limpeza recusa enquanto há deploy em andamento.
- `scripts/release.sh vX.Y.Z`: publica a release à mão, sem GitHub Actions.

### Alterado
- README: seção sobre publicações mais rápidas (cache e Refazer do zero), em linguagem simples.
- README reescrito para quem não é técnico, com imagens do painel; o texto técnico anterior (com a tabela de downloads dos binários) está em `docs/referencia-tecnica.md`. Novo guia `docs/funcionalidades.md`.
- O script de capturas (`make screenshots`) roda em cerca de 40 s: bancos sobem em paralelo, esperas por condição no lugar de pausas fixas, e telas de bancos não instalados são puladas.

### Corrigido
- A CLI não instalava no Termux (Android): o binário Linux estático falhava com `unexpected e_type: 2`, porque o Android só executa binários PIE. A release agora publica `brpanel-cli-android-arm64` (compilado com `GOOS=android`), o `install-cli.sh` detecta o Termux e instala em `$PREFIX/bin`, e a CLI usa os DNS do Termux (não há `/etc/resolv.conf` no Android). O instalador também acrescenta o PATH ao `~/.bashrc` e ao `~/.profile` (uma vez só) quando a pasta não está no PATH.

## [0.3.0] - 2026-11-03

### Corrigido
- Excluir uma aplicação não espera mais o deploy terminar (antes respondia "Aguarde o deploy terminar antes de excluir"): o deploy em andamento é cancelado, com toda a árvore de processos do build (o `runuser` os põe em outra sessão, e o `npm` ficava órfão), a repetição pendente é descartada e as pastas são só renomeadas e apagadas em segundo plano. Apagar o `node_modules` de 2,5 GB do n8n levava mais de um minuto; agora a exclusão responde em cerca de 3 s e o nome já pode ser reutilizado.
- A pasta `volumes/<app>` era criada `root:root 0750`, então a aplicação não conseguia abrir seu armazenamento pelo caminho real (`$VOLUME_<NOME>`) e falhava com EACCES. Agora fica 0711 em todo deploy, o que também conserta volumes já existentes.

### Adicionado
- **Templates de um clique, sem Docker**: página **Templates** (menu Criar), rotas `/templates` e `/api/templates` e, na CLI, `brpanel templates list|show|install` (atalho `brpanel install n8n`). Primeiros templates: **n8n** (pacote npm oficial), **Uptime Kuma** (tag do repositório oficial) e **Gitea** (binário oficial com SHA-256 conferido). Cada instalação cria uma aplicação comum com armazenamento persistente, segredos aleatórios próprios, variáveis certas para o domínio (webhooks do n8n, cookie seguro) e instalação automática do Node.js; um novo deploy atualiza para a versão escolhida. Apps de template usam `template:<id>` como repositório, aceito pela validação.

## [0.2.0] - 2026-11-02

### Adicionado
- **CLI do BR Panel** (`brpanel apps list`, `apps deploy NOME --wait`, `apps env-set`, `dbs create`, `status`…): 40 comandos para aplicações, variáveis, domínios e manutenção, bancos e eventos, falando com o painel por um socket Unix só do root (sem senha nem token) e passando pelas mesmas validações da tela. Pensada para agentes de IA, até modelos pequenos: respostas `OK:`/`ERRO:` com `DICA:`, `USO:` e `EXEMPLO:`, sugestão do comando certo para erros de digitação, sinônimos e plural/singular, `--json`, `--wait`, `--yes` obrigatório para apagar e senhas só por entrada padrão. Nova página **CLI** no painel com todos os comandos, exemplos para copiar e o prompt pronto para agentes; o guia completo também sai por `brpanel guide` e `/cli/guide.txt`. Novas rotas JSON de leitura: `/api/apps`, `/api/apps/{name}`, `/api/databases`.
- **CLI remota**: controle o painel de qualquer computador (Linux, macOS, Windows). Instalação por `curl … install-cli.sh | sh` ou `irm … install-cli.ps1 | iex` (binário só da CLI, com SHA-256 conferido, sem administrador), `brpanel login ENDEREÇO` com um token, `whoami`, `logout` e `tokens list|create|revoke`. Tokens de acesso (`brp_…`) criados na aba **CLI** do painel ou pelo comando: só o hash fica no banco (migração nova), o segredo aparece uma vez, até 20, revogação imediata e bloqueio do IP após tentativas erradas. A release passa a publicar também `brpanel-cli-<os>-<arch>` (linux, darwin, windows × amd64, arm64) com `.sha256`.
- Escalonamento automático por rastreamento de meta, nos moldes do Application Auto Scaling da AWS: mínimo e máximo de instâncias, meta de uso médio de CPU (e de memória, opcional), aumento proporcional depois de 3 minutos acima da meta, redução só depois de 15 minutos bem abaixo, tempos de espera, aquecimento depois de mudanças e deploys, e histórico de cada mudança. Instâncias novas só entram no Nginx depois de responder; as removidas saem antes de parar.
- Instâncias por aplicação (1 a 16): cada uma é uma unit systemd com a própria porta (`PORT + k`); o Nginx balanceia entre elas (`least_conn`, conexões persistentes, nova tentativa em 502/503/504 e erros de conexão) e o deploy e o reinício trocam uma instância por vez, sem tirar o site do ar. As portas das instâncias ficam reservadas.
- Limites por instância de memória (`MemoryMax`, com `MemoryHigh` em 90%) e CPU (`CPUQuota`), `LimitNOFILE=65536` nas apps, limite de requisições por visitante (`limit_req`, erro 429) e compressão gzip nos vhosts das aplicações. CPU e memória do monitor somam as instâncias; logs mostram todas.
- Backups dos volumes: manual ou agendado (diário/semanal), um `.tar.gz` por volume em `backups/volumes/<app>` (7 por volume), com download, restauração e exclusão no mesmo padrão dos backups de banco. Excluir a aplicação apaga volumes, arquivos e backups.

- Aba **Site** na aplicação: outros domínios (cada um com o próprio certificado), redirecionamentos (permanentes ou temporários, por exemplo `www` para a raiz), senha de acesso com usuário e senha pela tela (hash bcrypt em arquivo htpasswd, que nunca volta à tela), página de manutenção com título e mensagem (liga e desliga, responde 503), tamanho máximo de upload e tempo de espera pela resposta. Tudo é validado e testado com `nginx -t` antes de ser salvo.

### Corrigido
- Atualizar ou reiniciar o painel desconectava o administrador, porque as sessões viviam só na memória. Agora ficam no SQLite (com o hash do id, nunca o cookie) e continuam valendo depois do reinício; trocar a senha e sair continuam encerrando as sessões.

### Alterado
- A tela de criar e editar aplicação agora é feita em quatro etapas (Código, Execução, Endereço, Ajustes), com textos mais simples e os campos técnicos (build, comando de início, porta) recolhidos em "Ajustar à mão". Sem JavaScript, todas as etapas aparecem juntas.

## [0.1.0] - 2026-11-02

### Adicionado
- Script de instalação `scripts/install.sh` (uma linha com `curl | sudo sh`; instala e atualiza) e workflow de release que publica os binários linux amd64/arm64 com soma SHA-256 a cada tag `v*`.
- Instalação automática do MongoDB: adiciona o repositório oficial e instala a última versão principal disponível para a distribuição (hoje 9.0), com a chave PGP verificada pelo apt. Recusa CPUs sem AVX e distribuições sem repositório oficial.
- Aba **Dados** do banco permite criar: tabela (PostgreSQL/MySQL, colunas por tipo), coleção (MongoDB, com documento JSON opcional) ou chave de texto (Redis). Itens existentes não são sobrescritos.

### Alterado
- Configurações: os caminhos do sistema (Nginx, ACME, certificados, units) e o usuário dos bancos ficam recolhidos em "Avançado"; os padrões já servem para Ubuntu/Debian.

### Corrigido
- Aplicações com comando de início `VAR=valor comando` (ex.: `NODE_ENV=production npm start`, o que a detecção gera) entravam em loop de reinício com `exec: NODE_ENV=production: not found`. A unit usa `exec env VAR=valor comando` nesse caso e não usa `exec` em comandos compostos (`a && b`), onde o `b` nunca rodava.
- O build das aplicações (`npm ci`, `pip`, `cargo`…) falhava com `EACCES: mkdir '/home/brapps'`: o `runuser` trocava o `HOME` pela pasta pessoal do usuário das aplicações, que não existe. Agora usa `runuser -m`, e o build recebe o `HOME`, `PORT` e `HOST` definidos pelo deploy.
- "Detectar automaticamente" e o primeiro deploy de qualquer aplicação falhavam com `chown: exit status 1` quando o usuário das aplicações estava configurado (o padrão do primeiro início): o `chown` rodava como esse usuário, sem privilégio. Agora roda como o painel, e o erro mostra a mensagem do comando. A pasta `tmp` (clones de detecção) passou de 0750 para 0711 para o usuário das aplicações conseguir entrar na subpasta dele.

### Alterado
- A versão do Node.js instalada pelo nvm é configurável (Configurações > Node.js) e o padrão passou de `lts/*` para 24: o Node 25+ removeu APIs (como `buffer.SlowBuffer`) que dependências antigas, como o `jsonwebtoken`, ainda usam. Salvar outra versão com o Node.js já instalado troca o `node`/`npm` do servidor em segundo plano.
- Emissão do SSL mais confiável: antes de chamar o certbot o painel espera o DNS do domínio aparecer nos resolvedores públicos (até 2 min) e repete o certbot até 3 vezes, em vez de falhar na primeira consulta com `NXDOMAIN` logo após criar o registro. Vale para o painel e para as aplicações.
- A página GitHub mostra o motivo real quando o SSL do painel não é emitido e tem o botão **Tentar de novo**, que repete a publicação (antes só recarregava a página). Enquanto publica, ela atualiza sozinha.
- Integração com a Cloudflare (opcional): com um API Token (ou a Global API Key e o e-mail da conta) em Configurações, o deploy cria ou corrige o registro DNS A do domínio da aplicação apontando para o servidor, antes de emitir o SSL.
- Primeiro início simplificado (o log imprime o link pronto, com o IP do servidor e o código: `/setup?code=…`): pede apenas código de instalação, usuário e senha; domínio, SSL e GitHub passaram para Configurações e o usuário das aplicações é criado automaticamente.

### Adicionado
- Repasse da porta padrão por banco (**Banco de dados > Configurações > Ativar repasse**): para projetos que fixam `localhost:3306` (ou 5432, 27017, 6379) no código, o painel ouve em `127.0.0.1:<porta padrão>` e repassa para a porta do banco, com um socket do systemd e `systemd-socket-proxyd`. Persiste no boot, liga o banco sob demanda e é removido junto com o banco.
- Node.js pelo nvm: botão **Instalar Node.js com nvm** na detecção da nova aplicação (com andamento ao vivo) e instalação automática no deploy quando um projeto Node.js precisa de `node`/`npm`/`pnpm`/`yarn` e eles faltam. O nvm (versão fixa) vive em `<data>/nvm` e os executáveis são ligados em `/usr/local/bin`.
- Nova aplicação: campo de busca com a lista de repositórios do GitHub App (todas as instalações, públicos e privados). Escolher um preenche repositório e branch padrão e dispara a detecção do projeto.
- Criação do GitHub App em um clique (fluxo de manifest do GitHub): a página **GitHub** pede um domínio para o painel (com a Cloudflare configurada, cria o registro DNS A, publica o painel e emite o SSL), envia o App já preenchido ao GitHub e, na volta, guarda App ID, chave privada e segredo do webhook sozinha.
- Painel web em Go para clonar repositórios Git e subir aplicações como serviços systemd, com interface Material Design 2.
- Domínio com Nginx e SSL automático (Let's Encrypt via certbot, renovação pelo timer do pacote).
- GitHub App: deploy automático por push (webhook assinado) e clone de repositórios privados com token de instalação restrito.
- Página de primeiro início com token de instalação; configurações em SQLite e tela de Configurações (sem variáveis de ambiente).
- Monitoramento de CPU e RAM por aplicação (cgroup v2, 24 h) e resumo do servidor no dashboard.
- Página de logs (journal e deploy) com filtro, acompanhamento e download.
- Detecção automática de Node.js, Go, Rust, Python, Ruby, PHP e sites estáticos; suporte a `Procfile` e `brpanel.json`.
- Regras do Claude Code (`.claude/rules/`), Makefile, CI, documentação e ADRs.

- Bancos de dados (PostgreSQL, MySQL/MariaDB, MongoDB, Redis) como instâncias dedicadas: criação com um clique, instalação via apt, conexão, variáveis de referência `${{db.VAR}}`, navegador de dados, backups/restauração, acesso externo opcional, métricas e logs.
- Interface inspirada em canvas de arquitetura: cards de recursos com setas entre aplicações e bancos, painel de atividade, abas por recurso, tema escuro/claro.

### Alterado
- Código reorganizado no layout padrão Go (`cmd/`, `internal/`, `web/`, `deployments/`).

### Corrigido
- Conteúdo das páginas ficava sob a barra superior; layout mobile do dashboard.
- Binário de 12 MB commitado por engano removido do repositório (permanece no histórico antigo).
