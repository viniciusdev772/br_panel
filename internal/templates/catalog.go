package templates

// catalog is the list of one-click apps. To add one: pick the cheapest source (an npm package or a
// Git tag; a release binary only with a published SHA-256), keep Build and Start to one line each
// (longer logic goes into a script in Files), persist data in a Mount, and run it on a real server
// before listing it. Start must listen on $PORT and $HOST.

// amd64Only marks an option whose image exists only for Intel and AMD processors.
var amd64Only = []string{"amd64"}

var catalog = []Template{
	{
		ID: "n8n", Name: "n8n", Category: "Automação", Icon: "account_tree",
		Summary:     "Automação de fluxos de trabalho com editor visual (alternativa ao Zapier).",
		Description: "Instala o n8n a partir do pacote npm oficial e o roda como serviço. Os fluxos, credenciais e o banco SQLite ficam numa pasta de armazenamento que sobrevive a deploys. Um novo deploy atualiza para a versão escolhida (por padrão, a mais recente).",
		Docs:        "https://docs.n8n.io/",
		After:       "Abra o endereço da aplicação e crie a conta de administrador: o primeiro acesso define o dono. Com domínio e SSL os webhooks já saem com o endereço certo.",
		MainLabel:   "Editor de fluxos",
		MainUse:     "Webhooks de produção: {{url}}/webhook/… (os de teste ficam em {{url}}/webhook-test/…).",
		Fields: []Field{{Key: "GENERIC_TIMEZONE", Label: "Fuso horário", Default: "America/Sao_Paulo", Min: 3,
			Hint: "Usado pelos gatilhos de agenda (Schedule Trigger). Ex.: America/Sao_Paulo, America/Manaus, America/Fortaleza ou UTC."}},
		Credentials: []Credential{{Label: "Chave de criptografia (guarde: sem ela as credenciais salvas no n8n não abrem em outra instalação)", Key: "N8N_ENCRYPTION_KEY", Secret: true}},
		Version:     "latest", VersionHint: "latest ou um número, como 2.45.7",
		Files: map[string]string{
			"package.json": "{\n  \"name\": \"n8n-instance\",\n  \"private\": true,\n  \"version\": \"1.0.0\"\n}\n",
		},
		Requires: []string{"node", "npm"},
		Build:    `npm install --no-audit --no-fund --no-progress --loglevel=error "n8n@$TPL_VERSION"`,
		Start:    `N8N_PORT=$PORT N8N_LISTEN_ADDRESS=$HOST N8N_USER_FOLDER=$VOLUME_DATA ./node_modules/.bin/n8n start`,
		Env:      n8nEnv,
		Mounts:   []Mount{{Name: "data", Target: "data"}},
		MemoryMB: 1024,
		Docker: &DockerPreset{
			Image: "n8nio/n8n:{{version}}", Version: "2.50.6", VersionHint: "uma tag da imagem n8nio/n8n, como 2.50.6",
			Port: 5678, User: "1000:1000", HealthPath: "/healthz", Env: n8nDockerEnv,
			Mounts: []DockerMount{{Name: "data", Target: "/home/node/.n8n"}},
		},
	},
	{
		ID: "uptime-kuma", Name: "Uptime Kuma", Category: "Monitoramento", Icon: "monitor_heart",
		Summary:     "Monitoramento de sites e serviços com alertas e página de status.",
		Description: "Baixa a versão escolhida do repositório oficial, instala as dependências e roda o servidor. O banco e as configurações ficam numa pasta de armazenamento que sobrevive a deploys.",
		Docs:        "https://github.com/louislam/uptime-kuma/wiki",
		After:       "Abra o endereço da aplicação e crie o usuário administrador no primeiro acesso.",
		MainLabel:   "Painel de monitoramento",
		MainUse:     "As páginas de status públicas ficam em {{url}}/status/<nome-da-página>.",
		Repo:        "https://github.com/louislam/uptime-kuma.git",
		Version:     "2.5.9", VersionHint: "uma tag do repositório, como 2.5.9",
		Requires: []string{"node", "npm", "git"},
		Build:    `npm ci --omit dev --no-audit --no-fund --loglevel=error && npm run download-dist`,
		Start:    `UPTIME_KUMA_PORT=$PORT UPTIME_KUMA_HOST=$HOST DATA_DIR=$VOLUME_DATA/ node server/server.js`,
		Mounts:   []Mount{{Name: "data", Target: "data"}},
		MemoryMB: 512,
		Docker: &DockerPreset{
			Image: "louislam/uptime-kuma:{{version}}", Version: "2.5.13", VersionHint: "uma tag da imagem louislam/uptime-kuma, como 2.5.13",
			Port:   3001,
			Mounts: []DockerMount{{Name: "data", Target: "/app/data"}},
		},
	},
	{
		ID: "gitea", Name: "Gitea", Category: "Desenvolvimento", Icon: "merge_type",
		Summary:     "Hospedagem de repositórios Git própria, leve e com interface parecida com a do GitHub.",
		Description: "Baixa o binário oficial do Gitea (com a soma SHA-256 publicada, conferida antes de usar), usa SQLite e guarda repositórios e configuração numa pasta de armazenamento. O acesso por SSH do Gitea fica desligado: clone por HTTPS.",
		Docs:        "https://docs.gitea.com/",
		After:       "Abra o endereço da aplicação e conclua a instalação inicial (o banco SQLite já vem escolhido); crie a conta de administrador nessa tela.",
		MainLabel:   "Site do Gitea",
		MainUse:     "Clone por HTTPS: {{url}}/<usuário>/<repositório>.git (o acesso por SSH fica desligado).",
		Fields: []Field{{Key: "GITEA__service__DISABLE_REGISTRATION", Label: "Fechar o cadastro de novos usuários", Kind: FieldBool, Default: "true",
			Hint: "Ligado, só o administrador cria contas. Desligue para qualquer pessoa poder se cadastrar."}},
		Version: "28.3.0", VersionHint: "versão do Gitea, como 28.3.0",
		Files:    map[string]string{"install.sh": giteaInstall, "run.sh": giteaRun},
		Requires: []string{"curl", "git"},
		Build:    `sh install.sh`,
		Start:    `sh run.sh`,
		Env:      giteaEnv,
		Mounts:   []Mount{{Name: "data", Target: "data"}},
		MemoryMB: 512,
		Docker: &DockerPreset{
			// The rootless image runs as uid 1000 and keeps its own app.ini under /etc/gitea.
			Image: "gitea/gitea:{{version}}-rootless", Version: "28.3.0", VersionHint: "versão do Gitea, como 28.3.0",
			Port: 3000, HealthPath: "/api/healthz", Env: giteaEnv,
			Mounts: []DockerMount{{Name: "data", Target: "/var/lib/gitea"}, {Name: "config", Target: "/etc/gitea"}},
		},
	},
	{
		ID: "vaultwarden", Name: "Vaultwarden", Category: "Segurança", Icon: "key",
		Summary:     "Gerenciador de senhas compatível com o Bitwarden, leve e próprio.",
		Description: "Roda a imagem oficial do Vaultwarden como contêiner Docker. Os cofres ficam numa pasta de armazenamento que sobrevive a deploys.",
		Docs:        "https://github.com/dani-garcia/vaultwarden/wiki",
		After:       "Abra o endereço e crie a sua conta. Depois, para ninguém mais se cadastrar, troque SIGNUPS_ALLOWED para false na aba Variáveis e faça um deploy.",
		DomainHint:  "Obrigatório: os aplicativos e extensões do Bitwarden só aceitam servidor com HTTPS. Ex.: senhas.exemplo.com.br",
		NeedsDomain: true, NeedsHTTPS: true,
		MainLabel: "Cofre web",
		MainUse:   "Nos aplicativos e extensões do Bitwarden, escolha \"auto-hospedado\" e informe {{url}} como endereço do servidor.",
		Fields: []Field{{Key: "SIGNUPS_ALLOWED", Label: "Permitir criar contas novas", Kind: FieldBool, Default: "true",
			Hint: "Deixe ligado para criar a sua conta; depois desligue (aba Variáveis) para ninguém mais se cadastrar."}},
		Docker: &DockerPreset{
			Image: "vaultwarden/server:{{version}}", Version: "1.37.5", VersionHint: "uma tag da imagem vaultwarden/server, como 1.37.5",
			Port: 80, HealthPath: "/alive",
			Env: []EnvVar{
				{Key: "DOMAIN", Value: "https://{{domain}}", When: "domain"},
				{Key: "WEBSOCKET_ENABLED", Value: "true"},
			},
			Mounts: []DockerMount{{Name: "data", Target: "/data"}},
		},
		MemoryMB: 256,
	},
	{
		ID: "grafana", Name: "Grafana", Category: "Monitoramento", Icon: "monitoring",
		Summary:     "Painéis e alertas para métricas, logs e bancos de dados.",
		Description: "Roda a imagem oficial do Grafana OSS como contêiner Docker. Painéis, usuários e fontes de dados ficam numa pasta de armazenamento que sobrevive a deploys.",
		Docs:        "https://grafana.com/docs/grafana/latest/",
		After:       "Entre com o usuário e a senha mostrados em Como acessar. Eles só valem na primeira vez que o Grafana sobe: depois, troque a senha pela tela do Grafana (mudar a variável não muda mais a senha).",
		MainLabel:   "Painel do Grafana",
		Fields: []Field{
			{Key: "GF_SECURITY_ADMIN_USER", Label: "Usuário administrador", Default: "admin", Min: 3},
			{Key: "GF_SECURITY_ADMIN_PASSWORD", Label: "Senha do administrador", Kind: FieldPassword, Min: 8,
				Hint: "Em branco, o painel gera uma senha forte (ela aparece em Como acessar)."},
		},
		Credentials: []Credential{{Label: "Usuário", Key: "GF_SECURITY_ADMIN_USER"}, {Label: "Senha", Key: "GF_SECURITY_ADMIN_PASSWORD", Secret: true}},
		Docker: &DockerPreset{
			Image: "grafana/grafana:{{version}}", Version: "13.3.2", VersionHint: "uma tag da imagem grafana/grafana, como 13.3.2",
			Port: 3000, User: "472", HealthPath: "/api/health",
			Env: []EnvVar{
				{Key: "GF_USERS_ALLOW_SIGN_UP", Value: "false"},
				{Key: "GF_ANALYTICS_REPORTING_ENABLED", Value: "false"},
				{Key: "GF_SERVER_ROOT_URL", Value: "https://{{domain}}/", When: "domain"},
			},
			Mounts: []DockerMount{{Name: "data", Target: "/var/lib/grafana"}},
		},
		MemoryMB: 512,
	},
	{
		ID: "filebrowser", Name: "File Browser", Category: "Ferramentas", Icon: "folder",
		Summary:     "Gerenciador de arquivos pelo navegador: envia, baixa e organiza arquivos do servidor.",
		Description: "Roda a imagem oficial do File Browser como contêiner Docker. Ele enxerga só a pasta de armazenamento \"files\" da aplicação, não o resto do servidor.",
		Docs:        "https://filebrowser.org/",
		After:       "Abra o endereço da aplicação. Veja nos Logs da aplicação o usuário e a senha iniciais (se não houver, o usuário é admin) e troque a senha no primeiro acesso.",
		MainLabel:   "Gerenciador de arquivos",
		MainUse:     "Os arquivos ficam na pasta de armazenamento \"files\" (aba Armazenamento), que também entra nos backups.",
		Docker: &DockerPreset{
			Image: "filebrowser/filebrowser:{{version}}", Version: "v2.63.23", VersionHint: "uma tag da imagem filebrowser/filebrowser, como v2.63.23",
			Port: 80, HealthPath: "/health",
			Mounts: []DockerMount{{Name: "files", Target: "/srv"}, {Name: "database", Target: "/database"}},
		},
		MemoryMB: 128,
	},
	{
		ID: "it-tools", Name: "IT Tools", Category: "Ferramentas", Icon: "construction",
		Summary:     "Caixa de ferramentas para desenvolvedores: conversores, geradores, hashes, JWT e mais, tudo no navegador.",
		Description: "Roda a imagem oficial do IT Tools como contêiner Docker. É um site estático: não guarda dados.",
		Docs:        "https://it-tools.tech/",
		After:       "Abra o endereço da aplicação e use as ferramentas.",
		MainLabel:   "Ferramentas",
		Docker: &DockerPreset{
			Image: "corentinth/it-tools:{{version}}", Version: "2024.10.22-7ca5933", VersionHint: "uma tag da imagem corentinth/it-tools",
			Port: 80, HealthPath: "/",
		},
		MemoryMB: 64,
	},
	{
		ID: "adminer", Name: "Adminer", Category: "Bancos de dados", Icon: "storage",
		Summary:     "Interface web para PostgreSQL, MySQL/MariaDB, SQLite e outros bancos.",
		Description: "Roda a imagem oficial do Adminer como contêiner Docker. Ele não guarda dados; você informa o servidor (ou já o escolhe na instalação), o usuário e a senha do banco na tela de entrada.",
		Docs:        "https://www.adminer.org/",
		After:       "Na tela de entrada, escolha o sistema (PostgreSQL ou MySQL) e use o usuário, a senha e o nome do banco que aparecem na página do banco no painel. O Adminer em si não tem senha: proteja-o com a Senha para entrar da aba Site.",
		MainLabel:   "Painel do Adminer",
		Fields: []Field{{Key: "ADMINER_DEFAULT_SERVER", Label: "Banco do painel que ele abre (opcional)", Kind: FieldDatabase,
			DBKinds: []string{"postgres", "mysql"}, Format: "${{{{db}}.HOST}}:${{{{db}}.PORT}}",
			Hint: "Preenche o servidor na tela de entrada com o endereço certo desse banco (que muda conforme ele roda em systemd ou em Docker)."}},
		Docker: &DockerPreset{
			Image: "adminer:{{version}}", Version: "6.3.1-standalone", VersionHint: "uma tag da imagem adminer, como 6.3.1-standalone",
			// The image's own command listens on [::]:8080, which fails where IPv6 is off.
			Port: 8080, HealthPath: "/", Cmd: "php -S 0.0.0.0:8080 -t /var/www/html",
		},
		MemoryMB: 128,
	},
	{
		ID: "pgweb", Name: "pgweb", Category: "Bancos de dados", Icon: "table_chart",
		Summary:     "Cliente web leve para PostgreSQL: navegue pelas tabelas e rode consultas.",
		Description: "Roda a imagem oficial do pgweb como contêiner Docker, com usuário e senha. Ele não guarda dados: abre um banco PostgreSQL do painel escolhido na instalação ou a conexão que você informar na tela inicial.",
		Docs:        "https://github.com/sosedoff/pgweb",
		After:       "Entre com o usuário e a senha mostrados em Como acessar. Com um banco escolhido, o pgweb já abre conectado a ele; sem banco, informe a conexão na tela inicial.",
		MainLabel:   "Painel do pgweb",
		Fields: []Field{
			{Key: "PGWEB_DATABASE_URL", Label: "Banco PostgreSQL do painel que ele abre (opcional)", Kind: FieldDatabase,
				DBKinds: []string{"postgres"}, Format: "${{{{db}}.URL}}?sslmode=disable",
				Hint: "O pgweb conecta sozinho nesse banco (e só inicia com ele ligado). Em branco, você informa a conexão na tela inicial."},
			{Key: "PGWEB_AUTH_USER", Label: "Usuário para entrar no pgweb", Default: "admin", Min: 3},
			{Key: "PGWEB_AUTH_PASS", Label: "Senha para entrar no pgweb", Kind: FieldPassword, Min: 8,
				Hint: "Em branco, o painel gera uma senha forte. Sem login, quem abrir o endereço entraria direto no banco."},
		},
		Credentials: []Credential{{Label: "Usuário", Key: "PGWEB_AUTH_USER"}, {Label: "Senha", Key: "PGWEB_AUTH_PASS", Secret: true}},
		Docker: &DockerPreset{
			Image: "sosedoff/pgweb:{{version}}", Version: "0.17.0", VersionHint: "uma tag da imagem sosedoff/pgweb, como 0.17.0",
			Port: 8081,
		},
		MemoryMB: 128,
	},
	{
		ID: "minio", Name: "MinIO", Category: "Armazenamento", Icon: "sd_storage",
		Summary:     "Armazenamento de objetos compatível com o S3, com console web e API para SDKs.",
		Description: "Roda o MinIO como contêiner Docker, com a imagem pgsty/minio: a MinIO parou de publicar as imagens da edição comunitária (as do quay.io e do Docker Hub não estão mais disponíveis) e arquivou o projeto de código aberto; o fork da comunidade mantém o mesmo servidor, com correções de segurança e o console de administração. O MinIO tem duas portas: o console web (9001), onde você cria buckets e chaves pelo navegador, e a API S3 (9000), que os SDKs, o aws-cli, o rclone e as suas aplicações usam. Cada uma pode ter o próprio domínio, com SSL. Os objetos ficam numa pasta de armazenamento que sobrevive a deploys.",
		Docs:        "https://github.com/pgsty/minio",
		DomainLabel: "Domínio do console (opcional)",
		DomainHint:  "Onde você abre o painel web do MinIO no navegador, por exemplo minio.exemplo.com.br.",
		MainLabel:   "Console web",
		After:       "Entre no console com o usuário e a senha mostrados em Como acessar. Nos SDKs, use o domínio da API como endpoint e uma chave de acesso criada no console (Access Keys), em vez do usuário administrador.",
		Fields: []Field{
			{Key: "MINIO_ROOT_USER", Label: "Usuário administrador", Default: "admin", Min: 3},
			{Key: "MINIO_ROOT_PASSWORD", Label: "Senha do administrador", Kind: FieldPassword, Min: 8,
				Hint: "Em branco, o painel gera uma senha forte (ela aparece em Como acessar)."},
		},
		Credentials: []Credential{{Label: "Usuário", Key: "MINIO_ROOT_USER"}, {Label: "Senha", Key: "MINIO_ROOT_PASSWORD", Secret: true}},
		Docker: &DockerPreset{
			Image: "pgsty/minio:{{version}}", Version: "RELEASE.2026-08-04T00-00-00Z", VersionHint: "uma tag da imagem pgsty/minio, como RELEASE.2026-08-04T00-00-00Z",
			Port: 9001, Cmd: "server /data --console-address :9001", HealthPath: "/",
			Env: []EnvVar{
				{Key: "MINIO_BROWSER_REDIRECT_URL", Value: "https://{{domain}}", When: "domain"},
			},
			Mounts: []DockerMount{{Name: "data", Target: "/data"}},
			// No MINIO_SERVER_URL: the console would then reach the API through the public domain
			// (hairpin through nginx), and a DNS or certificate not ready yet would break the login.
			Endpoints: []Endpoint{{ID: "api", Label: "API S3", Port: 9000,
				Hint: "Endereço que os SDKs, o aws-cli e o rclone usam (o endpoint S3), por exemplo s3.exemplo.com.br. Em branco, a API só fica acessível dentro do servidor.",
				Use:  "Endpoint S3 para SDKs, aws-cli e rclone: região us-east-1 e endereçamento por caminho (path-style / forcePathStyle)."}},
		},
		MemoryMB: 512,
	},
	{
		ID: "umami", Name: "Umami", Category: "Monitoramento", Icon: "timeline",
		Summary:     "Estatísticas de acesso de sites, simples e que respeitam a privacidade (alternativa ao Google Analytics).",
		Description: "Roda a imagem oficial do Umami como contêiner Docker e cria, junto, um banco PostgreSQL em contêiner (nome <app>-pg) que a aplicação usa pela variável DATABASE_URL.",
		Docs:        "https://umami.is/docs",
		After:       "Aguarde o banco ficar pronto, entre com o usuário e a senha iniciais e troque a senha no primeiro acesso (Configurações > Perfil). Depois cadastre o site em Configurações > Sites para ter o código de rastreio.",
		MainLabel:   "Painel do Umami",
		MainUse:     "No site que vai medir, cole <script defer src=\"{{url}}/script.js\" data-website-id=\"…\"></script> (o id aparece em Configurações > Sites).",
		Credentials: []Credential{{Label: "Usuário inicial", Value: "admin"}, {Label: "Senha inicial (troque no primeiro acesso)", Value: "umami"}},
		Docker: &DockerPreset{
			Image: "ghcr.io/umami-software/umami:postgresql-v{{version}}", Version: "2.20.2", VersionHint: "versão do Umami, como 2.20.2",
			Port: 3000, HealthPath: "/api/heartbeat",
			Env:   []EnvVar{{Key: "APP_SECRET", Secret: true}, {Key: "DISABLE_TELEMETRY", Value: "1"}},
			Needs: []DBNeed{{Kind: "postgres", Var: "DATABASE_URL"}},
		},
		MemoryMB: 512,
	},
	{
		ID: "wordpress", Name: "WordPress", Category: "Sites", Icon: "language",
		Summary:     "O sistema de sites e blogs mais usado, com o banco MariaDB incluído.",
		Description: "Sobe o WordPress (Apache + PHP) e um MariaDB juntos, como uma pilha Docker Compose gerenciada pelo painel. Arquivos e banco ficam em pastas de armazenamento que sobrevivem a deploys. A senha do banco é gerada e fica na variável DB_PASSWORD.",
		Docs:        "https://developer.wordpress.org/advanced-administration/before-install/howto-install/",
		After:       "Abra o endereço da aplicação e conclua a instalação do WordPress (idioma, título do site e conta de administrador).",
		MainLabel:   "Site",
		MainUse:     "Painel de administração: {{url}}/wp-admin. Para enviar temas e plugins grandes, aumente o tamanho máximo de upload na aba Site.",
		Docker: &DockerPreset{
			Version: "6.9", VersionHint: "uma tag da imagem wordpress, como 6.9", Port: 80, ComposeService: "wordpress",
			Env:     []EnvVar{{Key: "DB_PASSWORD", Secret: true}, {Key: "DB_ROOT_PASSWORD", Secret: true}},
			Compose: wordpressCompose,
		},
		MemoryMB: 768,
	},
	{
		ID: "ghost", Name: "Ghost", Category: "Sites", Icon: "article",
		Summary:     "Plataforma de publicação para blogs e newsletters.",
		Description: "Roda a imagem oficial do Ghost como contêiner Docker, com o banco SQLite. Conteúdo e imagens ficam numa pasta de armazenamento que sobrevive a deploys.",
		Docs:        "https://ghost.org/docs/",
		After:       "Abra /ghost no endereço da aplicação para criar a conta de administrador.",
		DomainHint:  "Obrigatório: o Ghost monta todos os links do site e dos e-mails com esse endereço. Ex.: blog.exemplo.com.br",
		NeedsDomain: true,
		MainLabel:   "Site",
		MainUse:     "Painel de administração: {{url}}/ghost.",
		Docker: &DockerPreset{
			Image: "ghost:{{version}}-alpine", Version: "6.80.0", VersionHint: "uma tag da imagem ghost, como 6.80.0",
			Port: 2368, HealthPath: "/ghost/api/admin/site/",
			Env: []EnvVar{
				{Key: "database__client", Value: "sqlite3"},
				{Key: "database__connection__filename", Value: "/var/lib/ghost/content/data/ghost.db"},
				{Key: "url", Value: "https://{{domain}}", When: "domain"},
				// Ghost binds "::" by default and stops with Code -97 (EAFNOSUPPORT) where IPv6 is off.
				{Key: "server__host", Value: "0.0.0.0"},
			},
			Mounts: []DockerMount{{Name: "content", Target: "/var/lib/ghost/content"}},
		},
		MemoryMB: 512,
	},
	{
		ID: "stalwart", Name: "Servidor de e-mail", Category: "E-mail", Icon: "mail",
		Summary:     "Seu próprio servidor de e-mail (Stalwart), com antispam, DKIM e caixas de e-mail para o seu domínio.",
		Description: "Roda o Stalwart Mail Server como contêiner Docker. O painel emite o certificado do endereço do servidor, entrega-o ao contêiner e renova sozinho, configura o servidor pela API de gestão (domínio, DKIM com chave RSA de 2048 bits, porta 587, relatórios, MTA-STS em teste, backup diário) e mostra os registros de DNS prontos para copiar. As portas 25, 465, 587 e 993 ficam abertas para a internet. O que só você pode fazer (o PTR no provedor e, em alguns provedores, liberar a porta 25 de saída ou usar um relay) aparece na tela de e-mail da aplicação. Mensagens, configurações e backups ficam em pastas guardadas.",
		Docs:        "https://stalw.art/docs/",
		After:       "Abra a tela E-mail da aplicação: o painel configura o servidor, mostra os registros de DNS para criar no seu domínio e o que falta no provedor (PTR e porta 25). Depois crie as caixas de e-mail ali mesmo. O administrador entra em /admin com o usuário e a senha de Como acessar.",
		DomainLabel: "Endereço do servidor de e-mail",
		DomainHint:  "Obrigatório, com SSL: o nome que aparece nos registros MX e no certificado. Ex.: mail.exemplo.com.br",
		NeedsDomain: true, NeedsHTTPS: true,
		MainLabel: "Administração do servidor",
		MainUse:   "Administração em {{url}}/admin e webmail JMAP no mesmo endereço. Nos programas de e-mail use este endereço como servidor, IMAP 993 (SSL) e SMTP 465 (SSL) ou 587 (STARTTLS).",
		Fields: []Field{
			{Key: "MAIL_DOMAIN", Label: "Domínio dos endereços", FromDomain: true,
				Hint: "O que vem depois do @ nos endereços (ex.: exemplo.com.br). Em branco, usa o endereço do servidor sem o primeiro pedaço (mail.exemplo.com.br vira exemplo.com.br)."},
			{Key: "MAIL_RELAY_HOST", Label: "Relay de saída: servidor (opcional)", Optional: true,
				Hint: "Só se o seu provedor bloqueia a porta 25 de saída. Ex.: smtp.sendgrid.net, email-smtp.sa-east-1.amazonaws.com. Em branco, o servidor entrega direto."},
			{Key: "MAIL_RELAY_PORT", Label: "Relay de saída: porta (em branco, 587)", Optional: true},
			{Key: "MAIL_RELAY_USER", Label: "Relay de saída: usuário", Optional: true},
			{Key: "MAIL_RELAY_PASSWORD", Label: "Relay de saída: senha", Kind: FieldPassword, Optional: true,
				Hint: "Fica só nas variáveis do contêiner. Não use aspas, $ nem barra invertida."},
			{Key: "PUBLISH_CONFIRM", Label: "Abrir as portas de e-mail (25, 465, 587 e 993) para a internet", Kind: FieldBool, Default: "false", Confirm: true,
				Hint: "Um servidor de e-mail precisa receber conexões de qualquer lugar. O Docker ignora o firewall (UFW) nas portas publicadas, então elas ficam abertas para o mundo todo; a proteção é a senha de cada caixa e o antispam do Stalwart."},
		},
		Credentials: []Credential{{Label: "Administrador (usuário:senha)", Key: "STALWART_RECOVERY_ADMIN", Secret: true}},
		Docker: &DockerPreset{
			// Tag pinned after checking it exists on Docker Hub (v1.2.3 of 2026-12-03).
			Image: "stalwartlabs/stalwart:{{version}}", Version: "v1.2.3", VersionHint: "uma tag da imagem stalwartlabs/stalwart, como v1.2.3",
			Port: 8080, HealthPath: "/healthz/live",
			Env: []EnvVar{
				{Key: "STALWART_RECOVERY_ADMIN", Value: "admin:{{secret}}"},
				{Key: "STALWART_PUBLIC_URL", Value: "https://{{domain}}", When: "domain"},
			},
			Mounts: []DockerMount{
				{Name: "etc", Target: "/etc/stalwart"},
				{Name: "data", Target: "/var/lib/stalwart"},
				{Name: "backup", Target: "/var/backups/stalwart"},
				// With this file the server starts normally (with its default listeners) on an
				// empty RocksDB instead of waiting for the setup wizard.
				{Name: "config", Target: "/etc/stalwart/config.json", Content: "{\"@type\":\"RocksDb\",\"path\":\"/var/lib/stalwart/\"}\n"},
			},
			Publish:  []PublishPort{{25, 25}, {465, 465}, {587, 587}, {993, 993}},
			TLSFiles: &TLSFiles{Dir: "/etc/stalwart/tls", Reload: ReloadHUP},
		},
		MemoryMB: 1024,
	},
	{
		ID: "bulwark", Name: "Webmail Bulwark", Category: "E-mail", Icon: "forward_to_inbox",
		Summary:     "Webmail moderno (JMAP) para usar com o servidor de e-mail Stalwart.",
		Description: "Roda o Bulwark Webmail como contêiner Docker. Ele conversa com o servidor de e-mail pelo endereço JMAP informado (por padrão, o do servidor de e-mail instalado pelo painel) e não guarda mensagens.",
		Docs:        "https://bulwarkmail.org/docs/",
		After:       "Abra o endereço e entre com um endereço de e-mail e a senha de uma caixa criada na tela E-mail do servidor de e-mail.",
		DomainHint:  "Ex.: webmail.exemplo.com.br",
		MainLabel:   "Webmail",
		Fields: []Field{{Key: "JMAP_SERVER_URL", Label: "Endereço do servidor de e-mail", Min: 10,
			Hint: "O endereço com https:// do servidor de e-mail, por exemplo https://mail.exemplo.com.br. Em branco, o painel usa o do servidor de e-mail que ele instalou."}},
		Docker: &DockerPreset{
			// Stalwart 1.x needs Bulwark 1.18.0 or newer (bulwarkmail.org, "Stalwart setup"); 1.22.2
			// is the latest release (2026-12-02), published on ghcr.io as both 1.22.2 and v1.22.2.
			Image: "ghcr.io/bulwarkmail/webmail:{{version}}", Version: "1.22.2", VersionHint: "uma tag da imagem ghcr.io/bulwarkmail/webmail, como 1.22.2 (o Stalwart 1.x precisa da 1.18.0 ou mais nova)",
			Port: 3000,
			Env:  []EnvVar{{Key: "APP_NAME", Value: "Webmail"}},
		},
		MemoryMB: 256,
	},

	// ---- Emulators and remote desktops: a screen in the browser, shown inside the panel ----
	// MemMB, Cores and Arch on the options let the install form recommend what fits the chosen
	// server (and refuse what cannot work there): see templates.CheckFit.
	// None runs privileged and none gets NET_ADMIN: the only extra is /dev/kvm (validate.AllowedDevices).
	{
		ID: "android", Name: "Celular Android (emulador)", Category: "Emuladores", Icon: "android",
		Summary:     "Um celular Android de verdade rodando no servidor, com a tela dentro do painel.",
		Description: "Roda o emulador oficial do Android (imagem budtmo/docker-android) num contêiner Docker e mostra a tela dele no navegador, pela aba Tela do serviço: você clica e digita como num celular. Precisa que o servidor tenha virtualização de hardware (KVM); o painel confere antes de instalar e explica o que fazer quando falta. O celular começa limpo a cada publicação (é como o emulador funciona); o que precisar guardar, guarde fora dele.",
		Docs:        "https://github.com/budtmo/docker-android",
		After:       "Abra a aba Tela do serviço. O Android leva de 2 a 5 minutos para ligar na primeira vez. Se a tela pedir senha, use a Senha da tela, em Como acessar.",
		MainLabel:   "Tela do celular (noVNC)",
		Fields: []Field{
			// The free images of the README (checked on Docker Hub, 2026-12): emulator_11.0 to
			// emulator_14.0 and the same with the Google Play Store. The 9.0 and 10.0 tags are older
			// releases that the README no longer lists, so they stay out.
			{Key: "ANDROID_VERSION", Label: "Versão do Android", Kind: FieldChoice, Default: "emulator_14.0", Version: true,
				Hint: "Com Google Play dá para instalar apps da loja (entre com uma conta Google no celular). As versões mais novas pedem mais memória.",
				Choices: []Choice{
					{Value: "emulator_14.0", Label: "Android 14", MemMB: 4096},
					{Value: "emulator_13.0", Label: "Android 13", MemMB: 4096},
					{Value: "emulator_12.0", Label: "Android 12 (mais leve)", MemMB: 3584},
					{Value: "emulator_11.0", Label: "Android 11 (o mais leve)", MemMB: 3072},
					{Value: "emulator_playstore_14.0", Label: "Android 14 com Google Play", MemMB: 4096},
					{Value: "emulator_playstore_13.0", Label: "Android 13 com Google Play", MemMB: 4096},
					{Value: "emulator_playstore_12.0", Label: "Android 12 com Google Play", MemMB: 3584},
					{Value: "emulator_playstore_11.0", Label: "Android 11 com Google Play (o mais leve)", MemMB: 3072},
				}},
			{Key: "EMULATOR_DEVICE", Label: "Modelo do celular", Kind: FieldChoice, Default: "Samsung Galaxy S10",
				Hint: "Só muda o tamanho e o formato da tela.",
				Choices: []Choice{
					{Value: "Samsung Galaxy S10", Label: "Samsung Galaxy S10"}, {Value: "Samsung Galaxy S9", Label: "Samsung Galaxy S9"},
					{Value: "Samsung Galaxy S8", Label: "Samsung Galaxy S8"}, {Value: "Samsung Galaxy S7 Edge", Label: "Samsung Galaxy S7 Edge"},
					{Value: "Samsung Galaxy S7", Label: "Samsung Galaxy S7"}, {Value: "Samsung Galaxy S6", Label: "Samsung Galaxy S6"},
					{Value: "Nexus 5", Label: "Nexus 5 (tela menor, mais leve)"}, {Value: "Nexus 4", Label: "Nexus 4 (tela pequena)"},
					{Value: "Nexus S", Label: "Nexus S (tela bem pequena)"}, {Value: "Nexus One", Label: "Nexus One (tela bem pequena)"},
					{Value: "Nexus 7", Label: "Nexus 7 (tablet)"}, {Value: "Pixel C", Label: "Pixel C (tablet grande)"},
				}},
			// EMULATOR_DATA_PARTITION is the image's own setting (default 550m, documented as "900m").
			{Key: "EMULATOR_DATA_PARTITION", Label: "Espaço para apps no celular", Kind: FieldChoice, Default: "2048m",
				Hint: "O armazenamento interno do celular, onde ficam os apps instalados. Ocupa o disco do servidor.",
				Choices: []Choice{{Value: "550m", Label: "550 MB (o padrão da imagem, cabem poucos apps)"}, {Value: "2048m", Label: "2 GB"},
					{Value: "4096m", Label: "4 GB"}, {Value: "8192m", Label: "8 GB"}}},
			{Key: "VNC_PASSWORD", Label: "Senha da tela", Kind: FieldPassword, Min: 6,
				Hint: "Pedida ao abrir a tela. Em branco, o painel gera uma (ela aparece em Como acessar)."},
		},
		Credentials: []Credential{{Label: "Senha da tela", Key: "VNC_PASSWORD", Secret: true}},
		Docker: &DockerPreset{
			// The version comes from the ANDROID_VERSION question (its answer is the image tag).
			Image: "budtmo/docker-android:{{version}}", Version: "emulator_14.0",
			VersionHint: "emulator_11.0 a emulator_14.0 (versão do Android); com a Play Store: emulator_playstore_14.0",
			Port:        6080,
			// Before launching the emulator the image runs `sudo chown 1300:1301 /dev/kvm` and then
			// `sudo sed -i '1d' /etc/passwd` (it deletes root's line, so the next start's sudo fails
			// too: upstream PR #606). Every container of the panel runs with no-new-privileges, so
			// that sudo fails, the "device" program exits and is never retried: noVNC shows only
			// the DOCKERANDROID wallpaper (seen on a real server). The image's entrypoint is
			// `sh -c`; this command puts a no-op sudo first in PATH and runs the image's own
			// run.sh. The user (androidusr) opens /dev/kvm through the server's kvm group instead
			// (deploy.deviceGroups, docker --group-add). Tried with the image: no sudo error, the
			// emulator launches, and again after a container restart.
			Cmd:     `'mkdir -p /tmp/brpanel-bin && printf "#!/bin/sh\nexit 0\n" > /tmp/brpanel-bin/sudo && chmod 755 /tmp/brpanel-bin/sudo && export PATH=/tmp/brpanel-bin:$PATH && exec "$APP_PATH/mixins/scripts/run.sh"'`,
			Env:     []EnvVar{{Key: "WEB_VNC", Value: "true"}},
			Devices: []string{KVMDevice},
			Arch:    []string{"amd64"},
		},
		Screen:   &Screen{Path: "vnc.html?autoconnect=true&resize=scale&reconnect=true&path={{base}}websockify", Hint: "Clique na tela para usar o mouse e o teclado. Enquanto o celular liga (2 a 5 minutos na primeira vez), aparece só o fundo DOCKERANDROID. Para voltar, use os botões do próprio Android.", PasswordKey: "VNC_PASSWORD"},
		MemoryMB: 4096,
		DiskGB:   20,
	},
	{
		ID: "windows", Name: "Windows (máquina virtual)", Category: "Emuladores", Icon: "desktop_windows",
		Summary:     "Um computador Windows completo (do 2000 ao 11, Windows Server, Tiny11 e ReactOS) rodando no servidor, com a tela dentro do painel.",
		Description: "Roda o Windows numa máquina virtual dentro de um contêiner Docker (imagem dockurr/windows; em servidor ARM, dockurr/windows-arm, com o Windows 11 e 10 para ARM): na primeira vez, o próprio contêiner baixa o Windows e instala sozinho, sem você clicar em nada. A tela aparece no navegador, pela aba Tela do serviço. Precisa de virtualização de hardware (KVM) no servidor; o painel confere antes de instalar e sugere a versão, a memória e os núcleos que cabem no servidor escolhido. A rede do Windows sai pela do contêiner (modo usuário): a internet funciona, mas o Windows não recebe conexões de fora. O disco do Windows fica numa pasta guardada e sobrevive às publicações. A licença do Windows é sua responsabilidade.",
		Docs:        "https://github.com/dockur/windows",
		After:       "Abra a aba Tela do serviço e acompanhe: o download e a instalação levam de 15 a 40 minutos. Depois o Windows entra sozinho com o usuário e a senha mostrados em Como acessar.",
		MainLabel:   "Tela do Windows",
		Fields: []Field{
			// The VERSION values of dockur/windows (readme, v6.06): every one boots the same way. MemMB
			// is the whole server: the guest's minimum plus about 1 GB for the rest. The amd64-only
			// ones do not exist in dockurr/windows-arm (its readme lists the 11, 10 and Tiny11 ones).
			{Key: "VERSION", Label: "Qual Windows", Kind: FieldChoice, Default: "11",
				Hint: "Baixado direto da Microsoft na primeira vez (o Tiny11, o Tiny10 e o ReactOS vêm dos próprios projetos). Num servidor com pouca memória, prefira o Tiny11, o Windows 10 LTSC ou um Windows antigo.",
				Choices: []Choice{
					{Value: "11", Label: "Windows 11 Pro", MemMB: 5120},
					{Value: "11l", Label: "Windows 11 LTSC (sem apps da loja, mais leve)", MemMB: 5120},
					{Value: "11e", Label: "Windows 11 Enterprise", MemMB: 5120},
					{Value: "tiny11", Label: "Tiny11 (Windows 11 enxuto, pede menos memória)", MemMB: 3072},
					{Value: "core11", Label: "Tiny11 Core (o Windows 11 mínimo, sem atualizações)", MemMB: 3072},
					{Value: "10", Label: "Windows 10 Pro", MemMB: 3072},
					{Value: "10l", Label: "Windows 10 LTSC (mais leve)", MemMB: 3072},
					{Value: "10e", Label: "Windows 10 Enterprise", MemMB: 3072},
					{Value: "tiny10", Label: "Tiny10 (Windows 10 enxuto)", MemMB: 2048, Arch: amd64Only},
					{Value: "8e", Label: "Windows 8.1 Enterprise", MemMB: 3072, Arch: amd64Only},
					{Value: "7u", Label: "Windows 7 Ultimate", MemMB: 2048, Arch: amd64Only},
					{Value: "vu", Label: "Windows Vista Ultimate", MemMB: 2048, Arch: amd64Only},
					{Value: "xp", Label: "Windows XP Professional (bem leve)", MemMB: 2048, Arch: amd64Only},
					{Value: "2k", Label: "Windows 2000 Professional (bem leve)", MemMB: 2048, Arch: amd64Only},
					{Value: "2025", Label: "Windows Server 2025", MemMB: 5120, Arch: amd64Only},
					{Value: "2022", Label: "Windows Server 2022", MemMB: 5120, Arch: amd64Only},
					{Value: "2019", Label: "Windows Server 2019", MemMB: 4096, Arch: amd64Only},
					{Value: "2016", Label: "Windows Server 2016", MemMB: 4096, Arch: amd64Only},
					{Value: "2012", Label: "Windows Server 2012", MemMB: 3072, Arch: amd64Only},
					{Value: "2008", Label: "Windows Server 2008", MemMB: 3072, Arch: amd64Only},
					{Value: "2003", Label: "Windows Server 2003 (bem leve)", MemMB: 2048, Arch: amd64Only},
					{Value: "reactos", Label: "ReactOS (livre e gratuito, parecido com o Windows, o mais leve)", MemMB: 2048, Arch: amd64Only},
				}},
			{Key: "RAM_SIZE", Label: "Memória para o Windows", Kind: FieldChoice, Default: "4G", Largest: true,
				Hint: "Sai da memória do servidor. O painel sugere o máximo que cabe deixando o resto respirar.",
				Choices: []Choice{
					{Value: "1G", Label: "1 GB (só para Windows antigos)", MemMB: 2048}, {Value: "2G", Label: "2 GB", MemMB: 3072},
					{Value: "3G", Label: "3 GB", MemMB: 4096}, {Value: "4G", Label: "4 GB (mínimo para o Windows 11)", MemMB: 5120},
					{Value: "6G", Label: "6 GB", MemMB: 7168}, {Value: "8G", Label: "8 GB", MemMB: 9216}, {Value: "12G", Label: "12 GB", MemMB: 13312},
					{Value: "16G", Label: "16 GB", MemMB: 17408}, {Value: "24G", Label: "24 GB", MemMB: 25600}, {Value: "32G", Label: "32 GB", MemMB: 33792},
				}},
			{Key: "CPU_CORES", Label: "Núcleos do processador", Kind: FieldChoice, Default: "2", Largest: true,
				Hint: "Os núcleos são divididos com o resto do servidor, não ficam presos ao Windows.",
				Choices: []Choice{
					{Value: "1", Label: "1 núcleo", Cores: 1}, {Value: "2", Label: "2 núcleos", Cores: 2}, {Value: "4", Label: "4 núcleos", Cores: 4},
					{Value: "6", Label: "6 núcleos", Cores: 6}, {Value: "8", Label: "8 núcleos", Cores: 8}, {Value: "12", Label: "12 núcleos", Cores: 12},
					{Value: "16", Label: "16 núcleos", Cores: 16},
				}},
			{Key: "DISK_SIZE", Label: "Tamanho do disco C:", Kind: FieldChoice, Default: "64G",
				Hint: "Ocupa espaço no servidor só conforme o Windows usa.",
				Choices: []Choice{{Value: "32G", Label: "32 GB (bom para Windows antigos e Tiny)"}, {Value: "64G", Label: "64 GB"},
					{Value: "96G", Label: "96 GB"}, {Value: "128G", Label: "128 GB"}, {Value: "256G", Label: "256 GB"}, {Value: "512G", Label: "512 GB"}}},
			{Key: "USERNAME", Label: "Usuário do Windows", Default: "usuario", Min: 3},
			{Key: "PASSWORD", Label: "Senha do Windows", Kind: FieldPassword, Min: 8,
				Hint: "Em branco, o painel gera uma senha forte (ela aparece em Como acessar)."},
			{Key: "LANGUAGE", Label: "Idioma do Windows (opcional)", Optional: true,
				Hint: "O nome do idioma em inglês, como French ou Spanish (veja a lista na documentação). Em branco, o Windows vem em inglês e você muda depois nas configurações dele."},
		},
		Credentials: []Credential{{Label: "Usuário do Windows", Key: "USERNAME"}, {Label: "Senha do Windows", Key: "PASSWORD", Secret: true}},
		Docker: &DockerPreset{
			// v6.06 is the latest release (2026-10). The container asks for NET_ADMIN and /dev/net/tun only
			// for bridged networking; without them it falls back to user-mode networking (passt).
			// On an ARM server the same setup runs dockurr/windows-arm, released with the same tags.
			Image: "dockurr/windows:{{version}}", Version: "6.06", VersionHint: "uma tag da imagem dockurr/windows, como 6.06",
			ImageByArch: map[string]string{"arm64": "dockurr/windows-arm:{{version}}"},
			Port:        8006,
			Mounts:      []DockerMount{{Name: "disco", Target: "/storage"}},
			// The image takes HOST as the computer name (letters, digits and hyphens) and stops on the
			// panel's "0.0.0.0" ("The HOST variable may only contain letters…", seen on a real server).
			Env:         []EnvVar{{Key: "HOST", Value: "windows"}},
			Devices:     []string{KVMDevice},
			StopTimeout: 120, // the guest gets time to shut down cleanly (the image asks for 2 minutes)
			Arch:        []string{"amd64", "arm64"},
		},
		Screen:   &Screen{Hint: "Clique na tela para usar o mouse e o teclado. Para colar texto, use a barra lateral do visualizador."},
		MemoryMB: 5120,
		DiskGB:   70,
	},
	{
		ID: "desktop-linux", Name: "Desktop Linux no navegador", Category: "Emuladores", Icon: "computer",
		Summary:     "Uma área de trabalho Ubuntu ou Debian, com Firefox, Chromium ou sem navegador, com a tela dentro do painel. Funciona em qualquer VPS.",
		Description: "Roda uma área de trabalho Linux (Xfce) num contêiner Docker (imagens accetto/*-vnc-xfce-*-g3) e mostra a tela pela aba Tela do serviço. Você escolhe o sistema (Ubuntu 24.04 ou Debian 13) e o navegador (Firefox, Chromium ou nenhum, que é a opção mais leve). Não usa máquina virtual, por isso não precisa de KVM: é a opção para VPS sem virtualização aninhada. Os arquivos da pasta \"arquivos\" (dentro da pasta pessoal) sobrevivem às publicações; o resto volta ao original.",
		Docs:        "https://github.com/accetto/ubuntu-vnc-xfce-g3",
		After:       "Abra a aba Tela do serviço e entre com a Senha da tela, mostrada em Como acessar. Guarde o que for importante na pasta \"arquivos\".",
		MainLabel:   "Área de trabalho",
		Fields: []Field{
			// Each option is another image of the same family (same startup, port and home folder),
			// all amd64 only. Tags checked on Docker Hub (2026-12); Debian+Chromium tried with the
			// panel's container settings: the desktop comes up and Chromium opens from its desktop
			// icon (which passes --no-sandbox, needed as root).
			{Key: "DESKTOP", Label: "Sistema e navegador", Kind: FieldChoice, Default: "ubuntu-vnc-xfce-firefox-g3:24.04",
				Hint: "Sem navegador é o mais leve. No Chromium, abra o navegador pelo ícone da área de trabalho.",
				Choices: []Choice{
					{Value: "ubuntu-vnc-xfce-firefox-g3:24.04", Label: "Ubuntu 24.04 com Firefox", MemMB: 2048},
					{Value: "ubuntu-vnc-xfce-chromium-g3:24.04", Label: "Ubuntu 24.04 com Chromium", MemMB: 2048},
					{Value: "debian-vnc-xfce-firefox-g3:13", Label: "Debian 13 com Firefox", MemMB: 2048},
					{Value: "debian-vnc-xfce-chromium-g3:13", Label: "Debian 13 com Chromium", MemMB: 2048},
					{Value: "ubuntu-vnc-xfce-g3:24.04", Label: "Ubuntu 24.04 sem navegador (mais leve)", MemMB: 1024},
					{Value: "debian-vnc-xfce-g3:13", Label: "Debian 13 sem navegador (mais leve)", MemMB: 1024},
				}},
			{Key: "VNC_RESOLUTION", Label: "Tamanho da tela", Kind: FieldChoice, Default: "1360x768",
				Choices: []Choice{{Value: "1024x768", Label: "1024 × 768 (tela pequena)"}, {Value: "1280x720", Label: "1280 × 720"},
					{Value: "1360x768", Label: "1360 × 768"}, {Value: "1600x900", Label: "1600 × 900"}, {Value: "1920x1080", Label: "1920 × 1080 (Full HD)"}}},
			{Key: "VNC_PW", Label: "Senha da tela", Kind: FieldPassword, Min: 6,
				Hint: "Pedida ao abrir a tela. Em branco, o painel gera uma (ela aparece em Como acessar)."},
		},
		Credentials: []Credential{{Label: "Senha da tela", Key: "VNC_PW", Secret: true}},
		Docker: &DockerPreset{
			// The image is the DESKTOP answer (name and tag); there is no separate version.
			Image: "accetto/{{image}}", ImageField: "DESKTOP",
			Port: 6901,
			// Root, on purpose. The image's startup ("user generator") makes /dockerstartup and the home
			// folder its user's with `sudo chown`, and every container of the panel runs with
			// no-new-privileges: as the default user 1001, sudo cannot become root, the generator fails
			// and the script exits before the VNC server starts (a restart loop, seen on a real
			// server). Started as root, sudo has nothing to gain and works; the container keeps the
			// standard capabilities and no-new-privileges. Skipping the generator is not enough: the
			// VNC startup then cannot write its logs in /dockerstartup (tried with the image itself).
			User:   "0:0",
			Mounts: []DockerMount{{Name: "arquivos", Target: "/home/headless/arquivos"}},
			// docker-init is PID 1; the image's tini then reaps zombies as a subreaper.
			Env:   []EnvVar{{Key: "TINI_SUBREAPER", Value: "1"}},
			ShmMB: 512, // Firefox crashes tabs with Docker's 64 MiB /dev/shm
			Arch:  []string{"amd64"},
		},
		Screen:   &Screen{Path: "vnc.html?autoconnect=true&resize=scale&reconnect=true&path={{base}}websockify", Hint: "Clique na tela para usar o mouse e o teclado. O navegador abre pelo ícone da área de trabalho.", PasswordKey: "VNC_PW"},
		MemoryMB: 1024,
		DiskGB:   4,
	},
}

// n8nEnv and giteaEnv are shared by the systemd and the Docker form of the template.
var n8nEnv = []EnvVar{
	{Key: "N8N_ENCRYPTION_KEY", Secret: true},
	{Key: "N8N_DIAGNOSTICS_ENABLED", Value: "false"},
	{Key: "N8N_PROXY_HOPS", Value: "1", When: "domain"},
	{Key: "N8N_EDITOR_BASE_URL", Value: "https://{{domain}}/", When: "domain"},
	{Key: "WEBHOOK_URL", Value: "https://{{domain}}/", When: "domain"},
	{Key: "N8N_SECURE_COOKIE", Value: "false", When: "nodomain"}, // plain http by IP:port has no HTTPS for the cookie
}

// n8nDockerEnv adds the listen address for the container: n8n binds "::" by default and exits
// ("address '::' is not available") where the kernel has IPv6 off; the systemd form already
// passes N8N_LISTEN_ADDRESS=$HOST on its start command.
var n8nDockerEnv = append(append([]EnvVar{}, n8nEnv...), EnvVar{Key: "N8N_LISTEN_ADDRESS", Value: "0.0.0.0"})

var giteaEnv = []EnvVar{
	{Key: "GITEA__server__DISABLE_SSH", Value: "true"},
	{Key: "GITEA__database__DB_TYPE", Value: "sqlite3"},
	{Key: "GITEA__server__DOMAIN", Value: "{{domain}}", When: "domain"},
	{Key: "GITEA__server__ROOT_URL", Value: "https://{{domain}}/", When: "domain"},
	{Key: "GITEA__security__SECRET_KEY", Secret: true},
}

// wordpressCompose is the stack of the wordpress template. Variables of the app reach it through
// ${NAME}; {{version}} is the WordPress image tag. Only the wordpress service publishes a port.
const wordpressCompose = `services:
  wordpress:
    image: wordpress:{{version}}-apache
    depends_on:
      - db
    ports:
      - "80"
    environment:
      WORDPRESS_DB_HOST: db
      WORDPRESS_DB_USER: wordpress
      WORDPRESS_DB_PASSWORD: ${DB_PASSWORD}
      WORDPRESS_DB_NAME: wordpress
    volumes:
      - html:/var/www/html
  db:
    image: mariadb:11.8
    environment:
      MARIADB_DATABASE: wordpress
      MARIADB_USER: wordpress
      MARIADB_PASSWORD: ${DB_PASSWORD}
      MARIADB_ROOT_PASSWORD: ${DB_ROOT_PASSWORD}
    volumes:
      - dbdata:/var/lib/mysql
volumes:
  html:
  dbdata:
`

// giteaInstall downloads the release binary and refuses it unless it matches the published SHA-256.
const giteaInstall = `set -eu
case "$(uname -m)" in
x86_64 | amd64) A=amd64 ;;
aarch64 | arm64) A=arm64 ;;
*) echo "arquitetura não suportada: $(uname -m)" >&2; exit 1 ;;
esac
V="$TPL_VERSION"
URL="https://dl.gitea.com/gitea/$V/gitea-$V-linux-$A"
curl -fsSL -o gitea.new "$URL"
curl -fsSL -o gitea.sha256 "$URL.sha256"
echo "$(cut -d' ' -f1 gitea.sha256)  gitea.new" | sha256sum -c -
chmod 755 gitea.new
mv -f gitea.new gitea
`

// giteaRun writes the settings from the GITEA__ variables into app.ini (the plain binary does not
// read them by itself) and then starts the server in the foreground.
const giteaRun = `set -eu
export GITEA_WORK_DIR="$VOLUME_DATA"
export GITEA__server__HTTP_PORT="$PORT"
export GITEA__server__HTTP_ADDR="$HOST"
export GITEA__server__APP_DATA_PATH="$VOLUME_DATA/data"
mkdir -p "$VOLUME_DATA/custom/conf"
CONF="$VOLUME_DATA/custom/conf/app.ini"
./gitea config edit-ini --apply-env --in-place --config "$CONF"
exec ./gitea web --config "$CONF"
`
