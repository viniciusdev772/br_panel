# BR Panel

O BR Panel é um painel para colocar o seu site ou sistema na internet sem precisar decorar comandos. Você aponta para o seu código, clica em publicar, e ele fica no ar, com endereço próprio e cadeado de segurança. Depois, quando você atualiza o código, o site se atualiza sozinho.

Ele foi pensado para quem tem um servidor (uma VPS) e quer cuidar dele sem virar especialista. Tudo acontece numa tela web, em português.

![Tela inicial do painel, com as aplicações e bancos de dados de um servidor](docs/img/09-arquitetura.png)

## O que você consegue fazer

- Publicar um serviço a partir do GitHub, sem preencher formulário comprido. O painel olha o código e descobre sozinho como ele funciona.
- Organizar os serviços (apps e bancos) em projetos, como no EasyPanel: cada projeto agrupa o site, a API e o banco de um mesmo sistema, mostra quantos estão rodando e quantos com falha, e aceita serviços novos ou já existentes. Os serviços em contêiner do mesmo projeto (e do mesmo servidor) se encontram pelo nome, numa rede só deles (`http://api:3000`).
- Ter um endereço próprio (como `loja.seusite.com.br`) com cadeado de segurança, emitido e renovado sem você pedir.
- Atualizar o site a cada vez que você salva uma mudança no GitHub.
- Publicar várias partes de um mesmo repositório, cada uma como um serviço, e atualizar só as que mudaram.
- Publicar de novo em menos tempo: o painel guarda o que já baixou e não repete trabalho quando nada mudou.
- Acompanhar o servidor, os serviços, os bancos e os contêineres (processador, roubo de CPU, memória, disco e rede) em gráficos de 1 hora a 1 ano, e receber avisos por e-mail, Telegram e outros canais quando algo passar do limite, sem Prometheus nem Grafana.
- Instalar programas prontos com um clique, como serviço do sistema ou contêiner Docker: n8n, Uptime Kuma, Gitea, Vaultwarden, Grafana, File Browser, IT Tools, Adminer, pgweb, MinIO, Umami, WordPress e Ghost.
- Criar bancos de dados (PostgreSQL, MySQL, MongoDB e Redis) e ligá-los aos seus serviços; os quatro também em contêiner Docker, sem instalar nada no servidor. Escolha a versão (PostgreSQL 14 a 18, Valkey ou Redis), ligue extensões (pgvector, PostGIS…), crie usuários extras, clone um banco, libere o acesso externo só para certos IPs, use pooler de conexões (PgBouncer) e recupere um PostgreSQL até uma data e hora.
- Guardar arquivos importantes e fazer cópias de segurança, manuais ou agendadas.
- Aguentar mais visitantes: o painel liga várias cópias do serviço e reparte o movimento entre elas.
- Instalar o Docker em Configurações > Docker e guardar o login de registros de imagens privados.
- Publicar uma imagem Docker pronta ("Docker ou systemd, você escolhe"): a versão nova sobe ao lado da antiga e o site só troca quando ela está saudável, sem tirar nada do ar.
- Construir um app Docker a partir de um Dockerfile do repositório (ou colado no painel), com segredos de build que não ficam na imagem, e ver CPU e memória dos contêineres nos gráficos.
- Publicar um repositório sem Dockerfile em Docker: o painel reconhece o tipo do código (Node.js, Go, Python, Rust, Ruby, PHP ou site estático), gera o Dockerfile e constrói a imagem.
- Rodar uma pilha Docker Compose como um app: o painel confere o arquivo contra uma lista do que é permitido, roda a cópia conferida e publica só o serviço de entrada atrás do domínio, com volumes em Armazenamento, versões e rollback.
- Publicar portas TCP/UDP cruas (SMTP, MQTT, TURN) de um app Docker, só em 127.0.0.1 por padrão e abertas ao mundo apenas com confirmação explícita (o Docker ignora o UFW nelas).
- Instalar o Docker em Configurações > Docker e guardar o login de registros de imagens privados (a base para apps em contêiner, opcional); ver contêineres, imagens, volumes e redes, as portas abertas para a internet e limpar o Docker sem perder as versões dos apps.
- Ter o seu próprio servidor de e-mail (modelo Stalwart) com uma aba que leva até a nota 10 no mail-tester: configura o servidor, mostra e cria na Cloudflare os registros de DNS (SPF, DKIM, DMARC, MTA-STS), confere o certificado e a porta 25 de saída e cria as caixas. O painel não cria o DNS reverso (PTR) nem libera a porta 25 no provedor: ele mostra o texto do pedido e, se preciso, o caminho do relay.
- Instalar emuladores com a tela dentro do painel: um celular Android (11 a 14, com ou sem Google Play), um Windows completo (22 versões, do 2000 ao 11, Server, Tiny11 e ReactOS; também em servidor ARM) ou um desktop Linux no navegador (Ubuntu ou Debian, com Firefox, Chromium ou sem navegador). O painel confere se a VPS tem virtualização (KVM), explica o que fazer quando não tem e já escolhe a versão, a memória e os núcleos que mais funcionam no servidor; a tela passa pelo próprio painel, isolada, sem abrir porta.
- Ligar outras VPS ao painel e publicar um serviço num servidor escolhido: o código é baixado e construído lá, e o endereço com cadeado continua no servidor principal, que fala com os outros por uma rede privada cifrada (WireGuard). Os outros servidores têm os mesmos recursos do principal (apps systemd e Docker, modelos, pastas guardadas e bancos), e dá para mover uma app ou um banco de um servidor para outro.
- Controlar tudo também pelo celular, pelo computador ou por uma ferramenta de inteligência artificial.

Cada item está explicado, com imagens, em [Funcionalidades](docs/funcionalidades.md).

## Como funciona na prática

1. Você instala o painel no servidor com um comando, uma vez só.
2. Abre o link que aparece e cria o seu usuário e a sua senha.
3. Escolhe o repositório do GitHub que quer publicar.
4. Clica em publicar e espera. O andamento aparece na tela.

![Tela de novo serviço, com o código já reconhecido pelo painel](docs/img/23-nova-app-detectada.png)

## Como instalar

Você precisa de um servidor com Ubuntu ou Debian e acesso de administrador. Cole este comando no terminal do servidor:

```sh
curl -fsSL https://raw.githubusercontent.com/viniciusdev772/br_panel/main/scripts/install.sh | sudo sh
```

O comando baixa o código do painel e o compila no próprio servidor (leva de 1 a 5 minutos na primeira vez). No final, ele mostra um link. Abra esse link no navegador, crie o seu usuário e pronto. Para atualizar o painel mais tarde, rode o mesmo comando de novo: ele baixa só as mudanças e recompila. Os seus serviços e dados ficam como estão.

Quer ler o comando antes de executar? Ele está em [`scripts/install.sh`](scripts/install.sh).

### Para os deploys funcionarem de primeira

Um servidor novo não tem compilador, `pip`, Go, PHP nem Ruby, e códigos que precisam deles falham no primeiro build. Este comando instala o que as linguagens mais comuns precisam: ferramentas de compilação e bibliotecas, Python (`pip`, `venv`, `uv`, `poetry`, `pipenv`), Go, Rust, PHP com Composer, Ruby com Bundler, Java com Maven e Bun. O Node.js o painel já instala sozinho.

```sh
curl -fsSL https://raw.githubusercontent.com/viniciusdev772/br_panel/main/scripts/install-toolchains.sh | sudo sh
```

Ele não reinicia nem altera os serviços e bancos que já rodam, e confere o SHA-256 de tudo o que baixa. Pode rodar de novo quando quiser. Veja o que ele faz em [`scripts/install-toolchains.sh`](scripts/install-toolchains.sh).

## Várias partes no mesmo repositório

Se o seu repositório guarda um site, uma API e outras partes em pastas separadas, crie um serviço para cada parte e escolha a pasta do código dele. O painel mostra as pastas que parecem aplicações e já sugere nome e configuração. Quando você envia uma mudança ao GitHub, só os serviços que mudaram são atualizados. Para ver essas partes juntas, ponha-as no mesmo projeto.

## Publicações mais rápidas

Na primeira vez, o painel baixa o código e tudo o que ele usa. Nas seguintes, só chegam as mudanças. Os pacotes dos serviços ficam numa pasta comum a todos eles, então cada um é baixado uma única vez. Se as dependências continuam as mesmas, o painel nem as instala de novo.

Em Configurações, o cartão Cache de builds mostra quanto espaço isso ocupa e deixa apagar o que ninguém usa há 30 dias. Se um serviço se comportar de um jeito estranho depois de uma atualização, o botão Refazer do zero, na página dele, reconstrói tudo. Os arquivos que o serviço guarda em Armazenamento não são apagados.

## Um painel para o dia a dia

Cada serviço tem a sua página, com o estado atual, o histórico de publicações, os gráficos de uso e os registros do que o sistema escreveu enquanto rodava. Se algo der errado, a mensagem diz o que aconteceu e o que fazer. Cada projeto também tem a sua, com os serviços dele e quantos estão rodando.

![Página de um serviço, com o estado da publicação](docs/img/20-app-deploy.png)

![Gráficos de uso de processador e memória de um serviço](docs/img/22-app-metricas.png)

Dá para usar o painel no celular. As telas se ajustam ao tamanho da tela.

![O painel no celular](docs/img/25-mobile-arquitetura.png)

## Segurança

O acesso é protegido por usuário e senha, e o painel bloqueia quem erra a senha várias vezes seguidas. A senha fica guardada de um jeito que nem o próprio painel consegue ler. Dados sensíveis, como senhas de banco de dados, aparecem escondidos e só se mostram quando você pede. Para usar o painel pela internet, o ideal é abri-lo por um endereço com cadeado.

## Precisa de ajuda ou quer contribuir?

- Encontrou uma falha de segurança? Leia o [`SECURITY.md`](SECURITY.md) antes de contar a alguém.
- Dúvidas de uso: comece por [Funcionalidades](docs/funcionalidades.md) e pela [Referência técnica](docs/referencia-tecnica.md). Bugs, ideias, serviços que não sobem e sugestões de programas de um clique: abra uma issue na aba Issues e escolha o formulário que combina com o caso (lembre de remover senhas, domínios e IPs reais: o repositório é público).
- Quem programa e quer mexer no painel encontra tudo em [Documentação técnica](docs/README.md) e em [`CONTRIBUTING.md`](CONTRIBUTING.md). Não há verificação automática: rode `make check` antes de abrir o PR.
