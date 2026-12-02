---
name: brpanel-templates
description: Instalar apps prontos no BR Panel com um comando, como serviço do sistema ou contêiner Docker - n8n, Uptime Kuma, Gitea, Vaultwarden, Grafana, File Browser, IT Tools, Adminer, pgweb, MinIO, Umami, WordPress, Ghost - com `brpanel templates install`. Use quando a pessoa pedir um desses programas ou "um app pronto".
---

# Templates: apps prontos em um comando

Pré-requisito: leu o skill `brpanel-cli`.

Um template é um app normal já configurado: o painel baixa o programa oficial (ou a imagem Docker oficial), cria o serviço ou o contêiner,
a porta, os segredos próprios e (com domínio) o Nginx e o SSL. Os dados ficam numa pasta de
armazenamento que **sobrevive a deploys**.

## Passo a passo

1. Ver o que existe (use os `ID` da primeira coluna; **não invente**):

   ```sh
   brpanel templates list
   ```

2. Ler o que o template instala, o que precisa e o que fazer depois:

   ```sh
   brpanel templates show n8n
   ```

   Guarde as linhas `precisa de:`, `memória sugerida (MB):` e `Depois de instalar:`.

3. Instalar, esperando o fim:

   ```sh
   brpanel templates install n8n --domain flows.example.com --wait
   ```

   - `--domain` é opcional. Com ele: Nginx + SSL (o DNS já deve apontar para o servidor).
     Sem ele o app abre pela porta do servidor (`brpanel apps show n8n` mostra a porta).
   - `--name` troca o nome (padrão = id do template). Nome livre: se `n8n` já existe, use outro.
   - `--version` fixa a versão (a padrão aparece em `templates show`).
   - `--runtime docker` roda como contêiner (precisa do Docker instalado: `brpanel docker status`). Os templates só Docker (Vaultwarden, Grafana, File Browser, IT Tools, Adminer, pgweb, MinIO, Umami, WordPress, Ghost) já usam Docker sem a opção; n8n, Uptime Kuma e Gitea rodam em systemd por padrão e em Docker com a opção.
   - Atalho: `brpanel install gitea --name git --wait`.

4. A resposta traz **`PRÓXIMO PASSO:`**. Repasse esse texto à pessoa (em geral: abrir o endereço e
   criar a conta de administrador no primeiro acesso).

5. Conferir:

   ```sh
   brpanel apps show n8n
   ```

   Procure `estado: active` e `status do deploy: deployed`, e passe a `url:` para a pessoa.

## Cuidados por template

| Template | Lembrete |
|---|---|
| `n8n` | Precisa de uns **1 GB de memória livre** na instalação. Os webhooks já saem com `https://` quando há domínio. |
| `uptime-kuma` | Baixa de um repositório Git; precisa de `git`, `node` e `npm`. |
| `gitea` | Usa SQLite e fica sem SSH; clone por HTTPS. Precisa de `curl` e `git`. O binário é conferido por SHA-256. |
| `vaultwarden` | Docker. Os apps Bitwarden exigem HTTPS: use `--domain`. Depois de criar a conta, feche o cadastro com `SIGNUPS_ALLOWED=false` nas variáveis. |
| `grafana` | Docker. Usuário `admin`; a senha gerada está na variável `GF_SECURITY_ADMIN_PASSWORD` (`brpanel apps show`). |
| `filebrowser`, `it-tools` | Docker. File Browser: a senha inicial aparece nos logs da app. |
| `adminer`, `pgweb` | Docker. **Sem login próprio**: proteja com senha (Nginx) antes de expor. Para alcançar um banco do painel, ponha uma referência `${{banco.HOST}}` / `${{banco.URL}}` nas variáveis (veja `templates show`). |
| `minio` | Docker. Console no endereço da app; a API S3 (porta 9000) não é publicada. Usuário/senha em `MINIO_ROOT_USER`/`MINIO_ROOT_PASSWORD`. |
| `umami` | Docker. Cria junto um PostgreSQL em contêiner (`NOME-pg`); o deploy começa quando o banco fica pronto. Login inicial `admin`/`umami`: trocar. |
| `wordpress` | Docker Compose (WordPress + MariaDB). Senhas do banco em `DB_PASSWORD`/`DB_ROOT_PASSWORD`. |
| `ghost` | Docker, SQLite. Use `--domain` com SSL; o painel de administração fica em `/ghost`. |

Se faltar Node, o painel o instala sozinho com o nvm. Outros programas que faltem (`curl`, `git`):
peça à pessoa para instalar no servidor.

## Atualizar para a versão mais nova

```sh
brpanel apps deploy n8n --wait
```

Com a versão fixada em `--version`, o deploy mantém aquela versão. Para mudar a versão fixada, use
`brpanel apps env-set n8n TPL_VERSION=2.45.7 --deploy` (use um número que exista; erre e o deploy
falha com o motivo no log).

## Se falhar

```sh
brpanel apps logs n8n --kind deploy --lines 80
```

Causas comuns: pouca memória (`out of memory`: `brpanel apps set n8n --memory-mb 2048` e deploy),
programa faltando no servidor, versão que não existe, domínio sem DNS. Mais em `brpanel-diagnostico`.

## Apagar

`brpanel apps delete NOME --yes` **apaga também os dados do template** (a pasta de armazenamento e
os backups dela). Só com a confirmação da pessoa, depois de avisá-la.
