# Funcionalidades do BR Panel

Este guia mostra o que o painel faz, em linguagem simples. Para instalar e começar, veja o [início da página principal](../README.md).

## Primeiro acesso

Na primeira vez, o painel pede só um usuário e uma senha de pelo menos 12 caracteres. Um código de instalação, que aparece no terminal na hora de instalar, garante que foi você mesmo quem configurou. Domínio, e-mail e conexão com o GitHub podem esperar: você preenche quando for usar.

![Tela de primeiro acesso](img/01-setup.png)

Nas visitas seguintes, a entrada é pela tela de login.

![Tela de login](img/04-login.png)

## Tela inicial

A tela inicial lista os seus projetos e serviços (aplicações e bancos de dados), avisa o que precisa de atenção, mostra com linhas quem usa quem e acompanha o uso de processador, memória e disco do servidor. Daí você abre qualquer item e vê se ele está funcionando.

![Tela inicial, com serviços, bancos de dados e o uso do servidor](img/09-arquitetura.png)

O botão **Novo serviço**, no alto do menu, abre um passo a passo para as coisas que você mais faz: publicar do GitHub, instalar um programa pronto, rodar uma imagem Docker ou criar um banco de dados.

![Passo a passo de novo serviço](img/05-novo-projeto.png)

O painel tem tema escuro e tema claro, e troca com um clique.

![Tela inicial no tema escuro](img/10-arquitetura-tema-escuro.png)

## Projetos: serviços agrupados

Cada aplicação e cada banco de dados é um **serviço**. Um **projeto** junta os serviços de um mesmo sistema, como no EasyPanel: por exemplo, o site, a API e o banco de uma loja. O projeto não muda como cada serviço roda, nem o endereço, nem as variáveis; o que ele acrescenta é a rede do projeto, abaixo.

- **Rede do projeto**: os serviços em contêiner (imagem, Dockerfile ou automático) do mesmo projeto e do mesmo servidor ficam numa rede só deles (`brpanel-proj-<projeto>`) e se encontram **pelo nome do serviço**, como no EasyPanel: a API chama `http://api:3000` de dentro do site, sem domínio e sem abrir porta. Entrar ou sair do projeto liga ou desliga isso na hora, sem publicar de novo. Bancos continuam pelas referências `${{banco.URL}}` nas Variáveis; serviços sem contêiner falam pelo `127.0.0.1` e a porta. A página do projeto mostra esses endereços em **Como os serviços se falam**. Pilhas Docker Compose têm a rede própria delas, e serviços em outro servidor não entram (uma rede Docker não atravessa máquinas).

- Na tela **Início**, o botão **Novo projeto** cria um projeto vazio, com um nome e, se quiser, título e descrição.
- A página do projeto mostra os serviços dele, quantos estão rodando e quantos com falha. Dali você cria um serviço novo já dentro do projeto (publicar do GitHub, programa pronto, imagem Docker ou banco) ou põe nele um serviço que já existe. Os bancos que um programa pronto cria junto entram no mesmo projeto.
- Cada serviço fica em no máximo um projeto. Pôr um serviço em outro projeto o tira do anterior; tirar do projeto não apaga nada. Nada é reiniciado; um serviço em contêiner só entra ou sai da rede do projeto.
- Um projeto só pode ser excluído quando estiver vazio: o painel nunca apaga serviços junto com o projeto.

Pela linha de comando: `brpanel projects list`, `show`, `create`, `edit`, `delete`, `add` e `remove`, e a opção `--project` em `apps create`, `dbs create` e `templates install`.

## Publicar um serviço

Você informa o endereço do repositório no GitHub. O painel baixa o código, descobre a linguagem em que ele foi escrito, escolhe uma porta livre e preenche os comandos necessários. Funciona com código feito em Node.js, Go, Rust, Python, Ruby e PHP, e com sites estáticos. Se o seu código é diferente, você pode escrever os comandos à mão.

![Novo serviço, com o código reconhecido](img/23-nova-app-detectada.png)

Se faltar algum programa no servidor, o painel avisa e, no caso do Node.js, instala para você.

Cada serviço tem a sua página: estado atual, histórico de publicações, variáveis de configuração, gráficos e registros.

![Página de um serviço](img/20-app-deploy.png)

## Várias partes no mesmo repositório

Alguns repositórios guardam mais de uma parte, como um site, uma API e bibliotecas em pastas separadas. O painel publica cada uma como um serviço próprio: você escolhe a **pasta do código**, e o botão de descoberta lista as que parecem aplicações. Cada serviço tem o seu endereço, as suas variáveis e os seus gráficos, e todos podem ficar no mesmo projeto.

O painel também reconhece o caso em que o código principal fica na raiz e há outras partes em pastas (por exemplo, uma API na raiz e `web/`, `video/` e `android/` ao lado). Ele avisa que o repositório é um monorepo, na tela de descoberta, na página do serviço e no registro do deploy, e mostra as pastas para você criar um serviço para cada uma.

## Variáveis que faltam

A cada publicação o painel lê, sem executar nada, o `.env.example` e o código (`process.env.NOME` em JavaScript e TypeScript, `os.environ`/`os.getenv` em Python, `os.Getenv` em Go) e compara com as variáveis da aplicação. O que o código lê sem valor padrão e você não definiu aparece como **obrigatório**: num aviso no topo da página da aplicação, na aba Variáveis, no registro do deploy e em `brpanel apps show`. O que tem valor padrão aparece como opcional. Ao salvar as variáveis, o aviso some sem nova publicação. É uma leitura do texto do código, então pode errar para mais ou para menos; trate como um alerta, não como garantia.

Quando você envia uma mudança ao GitHub, só as aplicações afetadas são publicadas de novo. Uma mudança em `apps/web` publica a aplicação do site e deixa a API quieta. Mudanças em arquivos que todos usam, como o arquivo de versões das dependências, publicam todas. Para uma aplicação que usa um pacote de outra pasta, você lista essa pasta nos caminhos extras, e pode pedir para ignorar arquivos como os de documentação.

## Publicações mais rápidas

O painel guarda o que já baixou. Na segunda publicação de um serviço, só chegam as mudanças do código, e os pacotes que ele usa vêm de uma pasta de cache que todos os serviços dividem. Se as dependências não mudaram desde a última vez, o painel nem as instala de novo.

Na tela de Configurações, o cartão Cache de builds mostra quanto espaço esse cache ocupa, com botões para apagar o que ninguém usa há 30 dias ou para esvaziar tudo. Se um serviço se comportar de um jeito estranho depois de uma atualização, o botão Refazer do zero, na página dele, apaga o código baixado e as dependências e reconstrói tudo. Os arquivos guardados em Armazenamento não são apagados.

## Quando o código escolhe a própria porta

O painel dá a cada aplicação uma porta (a variável `PORT`), e o código precisa usá-la. Muitos programas escrevem o número no código (por exemplo `const port = 3090`). Funciona com uma cópia só, mas se você publicar **duas cópias do mesmo código**, ou tiver **mais de uma instância**, elas brigam pela mesma porta e a segunda cai sem parar.

Depois de cada publicação, o painel confere se a aplicação realmente escuta na porta que ele deu. Se não, ele avisa no log do deploy, em `apps show`, na página da aplicação e na resposta de `apps deploy --wait`: diz qual porta o código usa, **quem já está usando essa porta**, e em que arquivo e linha ela está escrita. A correção é o código ler a porta da variável `PORT`. Enquanto isso não for feito, o painel não cria instâncias extras desse serviço (nem pelo autoscale), porque elas só poderiam cair.

## Endereço próprio e cadeado

Ao informar um domínio, o painel liga o endereço ao serviço e pede o certificado de segurança gratuito (Let's Encrypt). Ele renova o certificado sozinho. Se o seu domínio está na Cloudflare, o painel também cria a entrada de DNS por você, para não precisar mexer em outro site.

Cada serviço aceita endereços extras, redirecionamentos (por exemplo, `www` para o endereço principal), senha para entrar no site, página de manutenção e limites de tamanho de envio de arquivos.

## Atualização automática pelo GitHub

Com o aplicativo do GitHub conectado, cada vez que você envia uma mudança ao repositório o painel publica a nova versão. A tela do GitHub explica cada passo, e a conexão pode ser criada com poucos cliques.

![Tela de conexão com o GitHub](img/24-github.png)

Repositórios privados também funcionam. O painel só recebe uma permissão de leitura, que expira em uma hora.

## Avisos e publicação pelo CI

Na tela **Integrações** você cria canais para receber um aviso quando um deploy termina ou falha, um backup não conclui, uma aplicação cai, fica sem memória ou sem saúde: Discord, Slack, Telegram, ntfy ou qualquer sistema que aceite um webhook. Cada canal pode escolher os assuntos e as aplicações que lhe interessam, tem botão de teste e pode ser desligado sem apagar. Os endereços e tokens ficam guardados cifrados e não aparecem de novo.

Na aba **Configurações** de cada aplicação há a **URL de deploy**: um segredo que publica a aplicação quando recebe um `POST`, para usar no fim de um pipeline de CI (GitHub Actions, GitLab CI…). O segredo aparece uma única vez; dá para trocá-lo ou desativá-lo a qualquer momento.

## Tarefas agendadas

Na aba **Tarefas** de cada aplicação você agenda comandos que rodam sozinhos, no estilo cron: limpeza de arquivos, relatórios, migrações, envio de e-mails. A agenda tem cinco campos (`minuto hora dia mês dia-da-semana`; por exemplo `0 3 * * *` é todo dia às 3h, `*/15 * * * *` a cada 15 minutos) ou um atalho como `@daily`, sempre na hora do servidor. O comando roda na pasta do código, com as variáveis da aplicação (ou dentro do contêiner, nas apps Docker), tem um tempo limite (600 segundos por padrão; passado ele o processo é encerrado) e nunca roda duas vezes ao mesmo tempo. O histórico guarda as últimas execuções com o código de saída e o fim da saída; se uma execução falha, o painel avisa pelos canais de **Integrações**. Dá para rodar uma tarefa na hora, desligá-la sem apagar ou removê-la. Pela linha de comando: `brpanel apps jobs`, `job-add`, `job-run` e `job-remove`.

## Programas prontos

Em Templates você instala programas conhecidos sem configurar nada:

- n8n, para automatizar tarefas entre sistemas;
- Uptime Kuma, que avisa quando um site sai do ar;
- Gitea, para guardar os seus próprios repositórios de código.

Esses três rodam como serviço do sistema ou como contêiner Docker (você escolhe ao instalar). Com o Docker instalado pelo painel, há ainda programas que só existem como contêiner: Vaultwarden (senhas), Grafana (painéis de métricas), File Browser (arquivos pelo navegador), IT Tools (ferramentas de desenvolvedor), Adminer e pgweb (bancos de dados pelo navegador), MinIO (armazenamento compatível com S3), Umami (estatísticas de sites, com um PostgreSQL criado junto), WordPress (com MariaDB) e Ghost (blogs).

Cada um recebe senhas geradas na hora, um lugar protegido para guardar os dados e o endereço certo. Para atualizar, basta publicar de novo.

![Lista de programas prontos](img/28-templates.png)

### Emuladores e telas no navegador

Na categoria **Emuladores**, três modelos mostram uma tela inteira dentro do painel, na aba **Tela** do serviço (com tela cheia e "abrir em outra aba"):

- **Celular Android (emulador)**: o emulador oficial do Android (imagem `budtmo/docker-android`). Você escolhe a versão (Android 11, 12, 13 ou 14, com ou sem Google Play), o modelo do celular (12 opções, de celulares pequenos a tablets) e o espaço para apps (550 MB a 8 GB). O celular começa limpo a cada publicação. Roda como usuário comum: o painel troca o `sudo` que a imagem usa ao ligar por um que não faz nada e dá acesso ao `/dev/kvm` pelo grupo dele no servidor.
- **Windows (máquina virtual)**: 22 versões (imagem `dockurr/windows`): Windows 11, 10, 8.1, 7, Vista, XP e 2000, as edições LTSC e Enterprise, Windows Server de 2003 a 2025, o Tiny11, o Tiny10 e o ReactOS. Baixado e instalado sozinho na primeira vez (15 a 40 minutos). Em servidor ARM, o mesmo modelo usa a imagem `dockurr/windows-arm` (Windows 11, 10 e Tiny11 para ARM). Você escolhe memória, núcleos e tamanho do disco; o disco fica numa pasta guardada. A rede sai em modo usuário: a internet funciona, mas o Windows não recebe conexões de fora. A licença do Windows é sua responsabilidade.
- **Desktop Linux no navegador**: Ubuntu 24.04 ou Debian 13 com Xfce, com Firefox, Chromium ou sem navegador (o mais leve), das imagens `accetto/*-vnc-xfce-*-g3`. No Chromium, o navegador abre pelo ícone da área de trabalho (que já passa o `--no-sandbox` que ele exige como root). Não usa máquina virtual e funciona em qualquer VPS. Roda como root dentro do contêiner (o início da imagem precisa disso), ainda com as capabilities reduzidas e o `no-new-privileges` de todo contêiner do painel.

**Virtualização (KVM).** Android e Windows ligam uma máquina virtual e precisam da virtualização do processador, que chega ao contêiner pelo `/dev/kvm`. Se ela existe depende de onde o servidor roda: um servidor dedicado com VT-x/AMD-V ligado tem; uma VPS só tem se o provedor liberar a "virtualização aninhada" (muitos não liberam). O painel confere o servidor escolhido antes de instalar e explica o que fazer: carregar o módulo (`modprobe kvm_intel`/`kvm_amd`), pedir ao provedor ou ligar na BIOS. A tela Servidores mostra, em cada servidor, se os emuladores funcionam ali. O Android e o Desktop Linux só existem para processadores Intel/AMD (amd64); o Windows roda também em ARM.

**O que mais funciona no seu servidor.** Cada opção diz do que precisa (memória do servidor, núcleos, processador). Ao instalar, o painel lê o servidor escolhido e já deixa marcado o que mais funciona nele: troca uma versão que não cabe pela primeira que cabe (num servidor de 4 GB, o Windows 11 vira Tiny11), sugere a maior memória e o maior número de núcleos que cabem e ainda cobrem a versão escolhida, e deixa apagadas, com o motivo, as opções que não funcionam ali. O que você mudar à mão fica como você escolheu. A instalação confere o mesmo, também pela CLI: uma opção que não cabe é recusada antes de criar qualquer coisa, com a sugestão de uma mais leve. Na lista de modelos, cada emulador diz se funciona neste servidor.

**Segurança da tela.** O contêiner não ganha modo privilegiado nem `NET_ADMIN`: o único extra é o `/dev/kvm`. A tela não abre porta nenhuma para a internet: ela passa pelo próprio painel (`/tela/<app>/<link assinado>/`), só para quem entrou no painel, e a página do visualizador roda isolada (sandbox), sem conseguir agir como o painel. O painel entrega a senha da tela ao visualizador, então você não precisa digitá-la; ela continua valendo para quem abrir a tela pelo domínio do serviço. macOS e o Redroid (Android sem KVM) ficaram de fora: o primeiro pela licença da Apple, o segundo porque exige contêiner privilegiado e módulos do kernel.

## Servidor de e-mail

O modelo **Servidor de e-mail** (em Modelos prontos, categoria E-mail) instala o Stalwart como contêiner Docker e liga as portas 25, 465, 587 e 993 para a internet; por isso o formulário pede uma confirmação marcada à mão. O endereço do servidor (por exemplo `mail.exemplo.com.br`) é obrigatório e com cadeado; o domínio dos endereços já vem preenchido (`exemplo.com.br`) e as perguntas do relay ficam em "Avançado". O painel emite o certificado do endereço do servidor, entrega ao contêiner e renova sozinho.

Na página do serviço aparece a aba **E-mail**, que leva até a nota 10 no [mail-tester.com](https://www.mail-tester.com/), em ordem:

1. **Configurar o servidor.** Um botão cria o domínio, a assinatura DKIM (RSA 2048), a porta 587, os relatórios, o MTA-STS em teste e o backup, e mostra a senha de `postmaster@` uma vez. Pode ser repetido sem estragar nada. Pela CLI: `brpanel mail provision`.
2. **Registros de DNS.** A tela lista cada registro (A, MX, SPF, DKIM, DMARC, MTA-STS, TLS-RPT, SRV, autoconfig) com um botão de copiar por linha; o DKIM longo mostra também os pedaços de 255 caracteres para painéis que pedem assim. Com a integração da Cloudflare ligada, **Criar na Cloudflare** cria ou atualiza tudo sem apagar registros de outros serviços (o SPF existente é mesclado, nunca duplicado). Sem a Cloudflare, copie um a um ou use **Baixar como arquivo de zona** (formato BIND). Deixe a nuvem laranja desligada no registro do servidor de e-mail.
3. **DNS reverso (PTR).** Só o provedor do servidor pode criá-lo. A tela mostra o texto pronto do pedido (em inglês, para colar no chamado) e o link do lugar certo no provedor detectado (AWS, Google, Azure, Oracle, DigitalOcean, Hetzner, Vultr, Linode, Contabo, OVH, Hostinger, Locaweb, Magalu). Crie o registro A antes de pedir.
4. **Porta 25 de saída.** O painel testa, no servidor da app (também em outro servidor), se a porta 25 abre para o Gmail e o Outlook. Se estiver bloqueada, peça a liberação ao provedor ou use um **relay** (serviço de envio) pela porta 587: preencha `MAIL_RELAY_HOST`, `MAIL_RELAY_PORT`, `MAIL_RELAY_USER` e `MAIL_RELAY_PASSWORD` nas variáveis, publique de novo e use "Conferir de novo". O recebimento continua direto no servidor.
5. **Certificado, MTA-STS e configuração automática.** O botão **Adicionar à aplicação** acrescenta `mta-sts.exemplo.com.br` (e, se quiser, `autoconfig` e `autodiscover`) como domínios extras, com certificado, apontando para o Stalwart, que serve a política MTA-STS e o arquivo de configuração dos aplicativos. Os CNAME desses nomes estão na lista de registros.
6. **Caixas de e-mail.** Crie e apague caixas na própria aba; a senha aparece uma vez ("Guarde agora"). A tela também mostra os dados para o celular ou o Outlook: servidor, IMAP 993, SMTP 465 ou 587 e o usuário, que é o e-mail completo.
7. **Teste final.** Mande uma mensagem de texto de verdade para o endereço do mail-tester.com e veja a nota; para SPF, DKIM e DMARC, mande para `check-auth@verifier.port25.com`. Com IP novo, aqueça aos poucos: poucas dezenas de mensagens por dia, para quem costuma responder, dobrando a cada 2 ou 3 dias.

O topo da aba diz "Pronto para enviar e receber" quando nada obrigatório falta, ou quantas coisas faltam, com o que fazer em cada uma; **Conferir de novo** repete a conferência (sem isso, vale o resultado de até 1 minuto atrás). O painel **não** cria o PTR nem libera a porta 25 no provedor, e não consulta blacklists (resolvedores públicos dão "limpo" falso): confira o IP em `check.spamhaus.org`. Pela linha de comando: `brpanel mail status`, `provision`, `accounts`, `account-add`, `account-remove`, `dns` e `extras`.

## Bancos de dados

O painel cria bancos PostgreSQL, MySQL (ou MariaDB), MongoDB e Redis. Cada banco é separado dos outros e só aceita conexões do próprio servidor, a menos que você libere acesso externo.

- A senha e os dados de conexão aparecem prontos para copiar.
- Você pode olhar as tabelas e os dados direto na tela.
- Os serviços usam o banco por uma variável. Se você trocar a senha, basta publicar o serviço de novo.
- As cópias de segurança são manuais ou agendadas, com opção de baixar e de restaurar.
- **No servidor ou em contêiner Docker.** Ao criar o banco você escolhe como ele roda. Em contêiner (os quatro motores; o MySQL roda como MariaDB oficial) não é preciso instalar nada no servidor, só ter o Docker rodando; você pode escolher a versão da imagem. O banco reinicia sozinho com o servidor e tem rede própria: só os serviços que citam o banco enxergam o contêiner dele. O resto (senha, cópias, tabelas, acesso externo) funciona igual. Atenção: com acesso externo ligado, o firewall do servidor (UFW) não bloqueia a porta de um banco em contêiner.

![Criação de banco de dados](img/05-novo-banco.png)

## Docker (opcional)

A tela **Docker** do menu mostra se o Docker está instalado e rodando (versão, buildx, compose, contêineres e imagens) e avisa o que merece atenção, como um Docker anterior ao 28 ou o `live-restore` desligado. O Docker só é necessário para apps e bancos em contêiner; o resto do painel funciona sem ele.

- **Instalar o Docker**: o botão instala o Docker Engine com o script oficial da Docker (`get.docker.com`); se ele falhar, pelo repositório oficial, conferindo a impressão digital da chave (Ubuntu, Debian, Fedora, RHEL, Rocky, AlmaLinux, CentOS; no Amazon Linux, o pacote da própria distribuição). Vale também em outro servidor. Se já existe um Docker, o botão vira "Usar o Docker existente": ele só confere versão e plugins e diz o que falta. O painel nunca remove pacotes nem mexe no grupo `docker`.
- **Live-restore**: com ele ligado, reiniciar ou atualizar o Docker não derruba os contêineres. A tela Docker mostra o estado e tem **Ligar o live-restore** (e desligar), que grava a chave no `daemon.json` com cópia de segurança e recarrega o Docker sem parar nada. CLI: `brpanel docker live-restore on`.
- **Registros**: salve o login de ghcr.io, Docker Hub ou de um registro privado. A senha fica criptografada e nunca volta para a tela nem para a CLI.
- **Configuração**: ajustes do painel para o Docker (socket, versões guardadas, tempos, limpeza) e o `daemon.json`: o painel só acrescenta o que falta (`live-restore`, rotação de logs, limite de arquivos, uma faixa de rede privada livre, o espelho `mirror.gcr.io` se você marcar), mostra as mudanças antes, valida com `dockerd --validate` e guarda uma cópia do arquivo antigo.

- **Contêineres, Imagens, Volumes e Redes**: tabelas do que existe no Docker, inclusive o que não é do painel. Parar, iniciar e remover vale só para o que é de fora: contêineres, volumes e redes de apps e bancos do painel e as imagens `brpanel/…` (as versões usadas para reverter) são geridos pela página do app ou do banco. A tela nunca mostra variáveis de ambiente, comandos nem rótulos dos contêineres.
- **Portas abertas para a internet** (Visão geral): lista os contêineres, do painel ou não, que publicam porta em todas as interfaces, e o estado do UFW. O Docker publica no iptables antes do UFW, então o firewall não protege essas portas: publique só em `127.0.0.1` ou restrinja pela cadeia `DOCKER-USER`.
- **Limpeza**: uso de disco (guardado por 1 minuto; o botão mede de novo) e "Limpar agora" por escopo: imagens sem nome, cache de build, contêineres parados do painel e, à parte, imagens que nenhum contêiner usa e volumes sem uso (com confirmação). O painel faz a limpeza objeto por objeto: **nunca** apaga uma imagem `brpanel/…` nem uma imagem que uma versão guardada usa, nem contêineres de bancos, nem volumes de apps. Recusa durante um deploy. A limpeza automática (Configuração: diária ou semanal) faz só o escopo seguro do que tem mais de N horas, nunca mexe em volumes, espera deploys e, com pouco espaço em disco (menos de 10% ou 2 GiB livres), roda na hora e avisa. Rodar `docker system prune -a` por fora do painel apaga as versões de reversão dos apps.
- **Eventos de contêiner**: o painel acompanha o fluxo de eventos do Docker e registra `oom` (sem memória), `crash` (saiu com erro sem ter sido parado) e `unhealthy`. Como o Docker nunca reinicia sozinho um contêiner que falha no teste de saúde, o painel espera 60 s, confere de novo e, se continuar sem responder, reinicia (no máximo 3 vezes por hora, esperando o dobro a cada vez); depois disso só avisa. Só age em contêineres do painel que têm teste de saúde.

Pela linha de comando: `brpanel docker status`, `docker install --wait`, `docker registry-list`, `docker registry-add`, `docker registry-remove`, `docker ps [--all]`, `docker images`, `docker df [--refresh]` e `docker prune --images --cache --containers --all-images --volumes --yes`.

### Apps em Docker: uma imagem pronta, sem parada na troca

Ao criar uma aplicação, escolha **Docker** em vez de **Nativo (systemd)** (a escolha não muda depois). Informe a imagem (`nginx:1.27`, `ghcr.io/dono/app:v1`), a porta em que o app escuta **dentro** do contêiner e, se a imagem for privada, o registro cadastrado. O painel baixa a imagem, sobe o contêiner (publicado só em `127.0.0.1`, o Nginx é a porta de entrada) e confere se ele está de pé antes de tocar no site.

- **Troca sem parada (bluegreen, o padrão)**: a versão nova sobe numa segunda faixa de portas ao lado da antiga, precisa passar na verificação de saúde (a porta responde dentro do contêiner, ou o caminho HTTP escolhido devolve 2xx/3xx, e o `HEALTHCHECK` da imagem, se houver) e só então o Nginx passa a apontar para ela; a antiga fica no ar alguns segundos para terminar as requisições e some. Se a nova não ficar saudável, a antiga continua no ar e o deploy falha com o log do contêiner. Por isso um app Docker **reserva o dobro de portas** e, com porta, exige domínio. Sem domínio, ou quando você prefere gastar menos memória, use **recreate**: troca no lugar e, se a versão nova falhar, volta sozinho para a anterior.
- **Versões**: cada deploy é uma versão (`v1`, `v2`…) com a imagem guardada como `brpanel/<app>:rN` e uma cópia da configuração; o painel mantém as últimas 5 (ajuste em Docker > Configuração).
- **Versões e rollback**: a aba **Versões** do app lista cada versão (hora, motivo, commit, imagem). **Reverter** sobe de novo a imagem antiga ao lado da atual, sem baixar nem construir nada, com as variáveis e os limites que ela tinha; a versão atual só sai do ar depois que a antiga fica saudável (se não ficar, nada muda). A configuração do app não é alterada: o próximo deploy usa a configuração de hoje. **Remover** apaga a imagem de uma versão; versões além das guardadas ou sem imagem não podem voltar. Pela CLI: `brpanel apps releases NOME` e `brpanel apps rollback NOME [VERSAO] --yes`.
- **Console**: a aba **Console** roda um comando dentro do contêiner (`ls /app`, `node scripts/migrar.js`) e mostra a saída, até 100 s e 256 KiB; passou do tempo, o processo é encerrado. Não é um terminal interativo. "Sem shell" executa as palavras direto, para imagens sem `sh`. Pela CLI: `brpanel apps exec NOME -- 'comando'` (sai com erro se o código não for 0). Cada uso fica no histórico, com valores `CHAVE=valor` e senhas em URLs mascarados.
- **Instâncias**: várias instâncias e o ajuste automático funcionam como nos apps nativos, sem deploy; o número máximo vem da reserva de portas feita ao criar (aumente-o e faça um deploy).
- **Proteção por padrão**: o contêiner roda sem privilégios extras (sem `privileged`, sem socket do Docker, `no-new-privileges`, capabilities reduzidas ao que as imagens oficiais precisam, limite de processos, logs com rotação), com memória e CPU nos limites que você definir. Em "Troca de versão e proteção" dá para endurecer (estrita), afrouxar (permissiva), liberar capabilities da lista permitida e deixar o sistema de arquivos só leitura.
- **Armazenamento (aba Arquivos → "Pastas guardadas (volumes)")**: o destino é um caminho absoluto dentro do contêiner; as pastas ficam em `volumes/<app>` no servidor, entram nos backups e pertencem ao usuário que a imagem usa. Cada pasta mostra onde aparece no contêiner, onde está no servidor e a variável `$VOLUME_<NOME>`; o formulário traz exemplos clicáveis dos caminhos de imagens comuns (`/data`, PostgreSQL, MySQL, MongoDB, n8n, WordPress). Pastas do servidor e arquivos de configuração não entram nas cópias de segurança. Uma pasta do servidor nunca pode ser `/`, `/etc`, o socket do Docker ou os dados do painel.
- **Configurações → Contêiner (Docker)**: depois de criado, tudo do contêiner se muda ali, em seis perguntas: o que roda (imagem e login do registro, ou Dockerfile e pasta do build, ou arquivo Compose e serviço de entrada; valores e senhas da construção), como liga (porta dentro do contêiner, comando, usuário), teste de saúde, troca de versão, portas extras e segurança (nível de proteção, arquivos trancados, permissões especiais). Vale na próxima publicação. O topo da aba tem "Onde fica cada coisa", com atalhos para Arquivos, Variáveis, Domínios, Publicações e Logs.
- **Depois de reiniciar o servidor ou o painel**, o painel confere os contêineres e recria os que sumiram (um app parado por você continua parado). Excluir o app remove contêineres, imagens e rede.

Pela CLI: `brpanel apps create --runtime docker --image nginx:1.27 --name site --domain site.example.com --container-port 80 --wait`; veja as opções `--strategy`, `--health-path`, `--hardening`, `--cap-add` e `--read-only` em `brpanel help apps create`. Histórico e reversão de versões chegam nos próximos pacotes.

### Apps em Docker construídos de um Dockerfile

Em **Docker: Dockerfile** o painel baixa o repositório, constrói a imagem do seu `Dockerfile` e a coloca no ar com a mesma troca sem parada. Dá para escolher o caminho do Dockerfile, o contexto, o estágio final (`--target`), a plataforma, argumentos de build e se as imagens base são buscadas de novo a cada build (imagens `latest` ou sem versão sempre são). Também dá para **colar o Dockerfile** no painel, sem repositório (o contexto fica vazio).

- **Segredos de build**: marque variáveis do app como "segredos de build" e use `RUN --mount=type=secret,id=NOME ...` no Dockerfile. O valor chega ao build pelo BuildKit: não entra na imagem, no `docker history`, na linha de comando nem no log do deploy. **Argumentos de build** (`ARG`) ficam visíveis no histórico da imagem; por isso nomes com SENHA, SECRET, TOKEN ou KEY são recusados.
- **Um build por vez** (ajuste em Docker > Configuração), com conferência de espaço em disco e aviso de pouca memória; "sem memória" e o limite de downloads do Docker Hub viram mensagens claras. Um registro privado cadastrado serve também para as imagens base.
- **Gráficos**: CPU e memória dos contêineres aparecem como os dos apps nativos, somando as instâncias.

### Detecção automática gera o Dockerfile

Em **Docker: automático** o repositório não precisa ter Dockerfile: o painel reconhece o tipo do código, escreve o Dockerfile e constrói a imagem, com a mesma troca sem parada dos outros apps Docker. A tela mostra no log o tipo detectado e a porta no contêiner (se você deixar em branco, ela vem do tipo: 3000 para Node e Ruby, 8000 para Python e PHP, 8080 para Go, Rust e sites estáticos). O app continua lendo `$PORT` e `$HOST`. Se o código precisar de algo que a detecção não sabe, mude para a origem **Dockerfile** e escreva o seu.

- **Node.js** (npm, pnpm, yarn, bun): o painel copia só `package.json` e o lockfile antes do código, para o cache das dependências sobreviver a mudanças no código. A versão vem de `.nvmrc`/`.node-version` ou `engines.node` (padrão 22). Em monorepo, a instalação roda na raiz do workspace. Código Vite ou Create React App vira um site estático.
- **Go**, **Rust** (com workspace Cargo), **Python** (venv; instala gunicorn ou uvicorn se faltar), **Ruby** (Rails compila os assets), **PHP** (servidor embutido, Composer) e **site estático** (Nginx sem privilégios).
- **Comandos opcionais**: "Comando para iniciar" (roda dentro do contêiner) e, só para Node.js, "Comando de build". `Procfile` e `brpanel.json` também valem. Em branco, tudo vem dos arquivos do repositório a cada deploy.
- **Um `.dockerignore` padrão** (sem `.git`, `.env`, `node_modules`...) é usado quando o repositório não tem o seu.

### Apps Docker Compose

Em **Docker: compose** você aponta um arquivo compose do repositório (ou cola o texto no formulário) e o painel roda a pilha inteira como um app: um domínio, uma versão no ar, o mesmo rollback.

- **Conferência por lista de permitidos**: o painel resolve o arquivo (`docker compose config`) e só roda o que reconhece como seguro. Recusa `privileged`, `use_api_socket`, `post_start`/`pre_stop`, `pid`/`devices`/`cgroup_parent`, rede `host`, `volumes_from` de contêiner, binds de pastas do servidor, redes e volumes `external`, `build` por URL, `ssh`, `cache_to`, `tags`, `include`/`extends` remotos e qualquer chave que o painel não conhece. Cada regra tem uma mensagem própria e o deploy lista todos os problemas de uma vez.
- **O que roda é a cópia conferida**, não o seu arquivo. Os serviços ganham limite de memória (512 MB se o arquivo não disser; o serviço de entrada usa o limite do app) e de processos, `init`, `no-new-privileges`, `cap_drop ALL` com as capabilities do preset, logs rotacionados e rótulos do painel.
- **Portas**: as `ports:` do arquivo são ignoradas (com aviso); só o serviço de entrada (`--compose-service`/`--compose-port`, ou o único serviço que declara uma porta) é publicado, em `127.0.0.1`, e o Nginx faz o resto.
- **Dados**: volumes nomeados viram pastas em `volumes/<app>/<nome>` e aparecem em Armazenamento, com backup e restauração do painel. Binds do repositório só valem somente leitura (arquivos de configuração). Limite: o Docker não copia o conteúdo da imagem para um volume vazio, como faz com volumes nomeados comuns.
- **Variáveis**: as variáveis do app (com `${{banco.VAR}}`) alimentam a interpolação do arquivo (`${VAR}`) por um arquivo `.env` 0600; `BRPANEL_PORT` traz a porta do serviço de entrada. Variáveis `COMPOSE_*`, `DOCKER_*` e `BUILDX_*` não são repassadas.
- **Deploy**: `pull`, `build`, `up --wait` e a mesma checagem do serviço de entrada dos outros apps Docker. Um serviço que reinicia em loop faz o deploy falhar e a versão anterior volta sozinha. Só o que mudou é recriado.

## Monitoramento e alertas

O painel mede, a cada 15 segundos e sem instalar Prometheus nem Grafana, o servidor (processador por tipo, inclusive o roubo de CPU, carga, memória, swap, pressão, disco por dispositivo e por pasta montada, rede por interface), cada serviço (processador, memória e limite, disco, rede e reinícios) e os contêineres. Os outros servidores entram pelo agente. O histórico é compactado: 15 segundos por 24 horas, 1 minuto por 7 dias, 5 minutos por 30 dias e 1 hora por 1 ano.

- **Monitoramento** (menu): visão da frota (servidores no ar, processador, memória, disco, rede e contêineres, com o servidor mais quente), comparação entre servidores e quem mais gasta. Os gráficos têm cursor sincronizado, zoom arrastando e períodos de 1 hora a 1 ano.
- **Página de cada servidor** (`/servers/<nome>/`; `local` é este): números grandes, processador por tipo, carga, memória, disco, rede e contêineres. A aba Monitoramento de cada serviço usa o mesmo gráfico.
- **Alertas** (`/monitoring/alerts/`): ativos, histórico e regras. Vêm 15 regras prontas (processador, roubo de CPU, espera de disco, memória, swap, disco cheio e previsão de disco cheio em menos de 48 horas, pressão de memória, servidor sem contato, serviço reiniciando, falta de memória, certificado perto de vencer e memória de serviço perto do limite). Podem ser editadas, desligadas e restauradas. O aviso sai ao disparar e ao resolver, repete a cada 6 horas (1 hora nos críticos) e leva o link da tela.
- **Onde chega o aviso**: Telegram, Discord, Slack, ntfy, webhook e e-mail (SMTP, com STARTTLS ou TLS direto e botão Testar), em Configurações, Integrações. Cada regra escolhe os canais; sem escolha vai para todos. Os "assuntos" de um canal não filtram os alertas, e a falta de memória (OOM) avisa pelo assunto próprio.
- **Grafana, se você quiser**: `GET /metrics` no formato Prometheus, só com um token de acesso (`brp_…`).
- **Linha de comando**: `brpanel alerts`, `alerts rules`, `alerts rule-set`, `alerts rule-toggle` e `alerts defaults`; `brpanel notify add NOME --type email … --password-stdin`.

## Gráficos de uso

O painel mede o processador e a memória de cada serviço a cada 15 segundos (histórico em "Monitoramento e alertas", acima). A aba Monitoramento do serviço mostra os gráficos de 1 hora a 1 ano. Você vê rápido qual serviço está pesado e em que horário.

![Gráficos de um serviço](img/22-app-metricas.png)

Os registros do sistema também ficam numa tela só: dá para filtrar por texto, ver erros e avisos em destaque, acompanhar ao vivo e baixar o arquivo.

## Mais visitantes, sem tirar o site do ar

Em Desempenho, você escolhe quantas cópias do serviço devem rodar (de 1 a 16). O painel reparte as visitas entre elas e, a cada publicação, troca uma cópia por vez, então o site continua no ar.

Dá para ligar o ajuste automático: você define um mínimo, um máximo e quanto de uso considera normal. Se o movimento sobe, o painel liga mais cópias. Se o movimento cai, ele desliga o que sobrou, devagar, para não correr o risco de faltar. Também é possível limitar a memória e o processador de cada serviço e o número de pedidos por visitante.

## Arquivos que não se perdem

A cada publicação, o código do serviço é trocado por inteiro. Por isso existe a aba Armazenamento, para o que precisa ficar: fotos enviadas pelos usuários, arquivos de dados, configurações. Você escolhe a pasta, e ela passa a ser a mesma em todas as publicações. Há cópias de segurança manuais ou agendadas, com até sete guardadas por pasta.

### Cópia dos backups num bucket S3

Na tela **Integrações** você cadastra um destino S3 (AWS S3, MinIO, Backblaze B2, Cloudflare R2, Wasabi…) com o endereço, o bucket e as chaves de acesso, e confere com **Testar**. Depois, na aba de armazenamento de cada aplicação (e na aba Backups de cada banco), escolha esse destino em **Cópia no S3**: a cada backup, manual ou agendado, o arquivo também é enviado ao bucket, que guarda só os mais recentes de cada volume ou banco (14 por padrão, configurável). O backup local não muda: se o envio falhar, ele fica no servidor e você recebe um aviso. Para recuperar, **Ver backups no S3** lista o que está no bucket e **Baixar para o servidor** traz o arquivo de volta para a lista local, de onde ele é restaurado como qualquer outro. A cópia cobre as pastas de armazenamento criadas pelo painel (e os volumes nomeados de um compose, que o painel converte em pastas), mas não os volumes anônimos que algumas imagens declaram.

## Controle por linha de comando e por inteligência artificial

O painel também responde a comandos escritos, como `brpanel apps list`. Dá para controlar um servidor de longe, a partir do notebook, do celular (no Termux, no Android) ou de um computador com Windows ou macOS. A tela Configurações > Acesso remoto lista todos os comandos, com exemplos.

![Página de comandos](img/29-cli.png)

As respostas são escritas de forma simples, com dicas do próximo passo, e funcionam bem com assistentes de inteligência artificial. Você pode copiar o guia da página e colar no seu assistente, para ele cuidar do servidor por você. Comandos que apagam dados sempre pedem confirmação.

## Assistente de IA dentro do painel

A aba IA é um chat que cuida do servidor por você: "por que o deploy da loja falhou?", "aumenta para 2 instâncias". O assistente usa os mesmos comandos da linha de comando. Consultas (estado, logs, bancos) ele faz sozinho; qualquer coisa que altere o servidor aparece na tela como um comando, e só roda depois que você aprova. Variáveis de ambiente, senhas e tokens não são mostrados a ele.

Além dos comandos, ele tem ferramentas só de leitura para diagnosticar: listar e ler arquivos do código de uma aplicação (sem segredos como `.env` e chaves), testar se o app responde na porta dele, ver quais portas estão em uso e por quem, conferir para onde um domínio aponta e analisar um repositório antes de criar o app. O prompt de sistema traz o que o painel faz e roteiros de diagnóstico (deploy que falha, porta fixa no código, erro 502, SSL que não emite, conexão com banco).

**Ajuda flutuante.** Em qualquer tela há um botão "Ajuda com IA" no canto: abre um painel lateral (no celular, uma folha que sobe de baixo) que sabe em que tela você está e sugere perguntas, como "Por que o deploy falhou?" na página de uma aplicação. A conversa continua enquanto você navega.

**Descobrir com IA.** No formulário de nova aplicação, ao lado de "Descobrir automaticamente", o botão "Descobrir com IA" (só aparece se a IA estiver configurada) manda ao modelo a árvore de arquivos e os arquivos principais do repositório (nunca `.env` nem chaves) e preenche os comandos de preparação e de início, as variáveis que o código lê e avisos. É só uma sugestão: você revisa antes de criar, e nada roda até o deploy. Quando o detector comum não reconhece o código, a tela oferece "Tentar com IA".

Em Configurações você escolhe o provedor: OpenRouter (um só acesso a vários modelos), OpenAI, Anthropic ou um servidor local como o Ollama. O painel fala os três formatos de API (Chat Completions, Responses e Messages), então basta informar o formato, o endereço, o modelo e a chave. O modelo precisa suportar chamada de ferramentas. O que você escreve, incluindo trechos de logs que ele leia, vai para o provedor escolhido.

## No celular

Todas as telas se ajustam ao celular.

![Painel no celular](img/25-mobile-arquitetura.png)

## Configurações

Em Configurações você ajusta o domínio do painel, o e-mail usado para os certificados, a conexão com a Cloudflare e a versão do Node.js. Tudo fica guardado no próprio painel, sem arquivos de configuração para editar.

![Tela de configurações](img/03-configuracoes.png)

## Segurança, em resumo

- Senha forte e bloqueio de quem erra a senha várias vezes.
- Todas as ações que mudam algo exigem uma confirmação interna, que impede que outro site faça pedidos em seu nome.
- Senhas e chaves nunca aparecem em registros nem nos comandos.
- As aplicações rodam com um usuário comum, sem poderes de administrador.

Os detalhes para quem quer entender o funcionamento por dentro estão em [Referência técnica](referencia-tecnica.md).
