# Desenvolvimento

## Requisitos
- Go 1.26+ (definido pelo driver SQLite `modernc.org/sqlite`; sem CGO)
- Para as capturas de tela: Node com `playwright` (Chromium), `python3`, `git`, rede
- Só para mudar a interface nova (`frontend/`): Node 22+ e npm

## Comandos (`make help`)

| Alvo | O que faz |
|---|---|
| `make build` | Compila para `bin/brpanel` (sempre com `-o`) |
| `make run` | Compila e executa (`DATA=./data ADDR=127.0.0.1:8080`) |
| `make check` | Formatação + vet + testes com `-race` (o mesmo que o CI) |
| `make test` / `make race` | Testes |
| `make cover` | Cobertura dos pacotes de `internal/` |
| `make vuln` | `govulncheck` |
| `make screenshots` | Capturas de todas as telas |
| `make ui` | Compila a interface (`frontend/`, Node 22+) para `web/app/` e grava `web/app/.source-hash` |
| `make ui-dev` | A interface com recarga ao salvar em `http://localhost:3000`, falando com o painel de `make run` |

Um teste isolado: `go test -run TestDetectNode ./internal/detect`.

### Interface (`frontend/`)
Next.js exportado + Tailwind v4 + HeroUI v3 ([ADR 0009](adr/0009-interface-nextjs-estatica.md)). Só quem mexe na tela precisa de Node: o resultado do build fica commitado em `web/app/` e o `go test ./web` falha se ele estiver velho em relação a `frontend/` (rode `make ui` e commite os dois juntos). Em desenvolvimento, `make run` num terminal e `make ui-dev` no outro: o `next dev` repassa para `127.0.0.1:8080` tudo o que a interface pede com `Accept: application/json` (a API e as ações). A interface fala só JSON com os handlers de sempre (`Accept: application/json`, CSRF no header `X-CSRF-Token`; veja `frontend/src/lib/api.ts`). O Go serve cada HTML com uma CSP que lista o SHA-256 dos scripts inline do próprio Next (`internal/server/appui.go`); confira no navegador que não aparece nenhuma violação de CSP no console. O `npm run build` roda antes `scripts/heroui-css.mjs` (gera `src/app/heroui.css` só com os componentes HeroUI importados; commite o resultado) e depois `scripts/brotli.mjs` (grava os `.br` que o Go serve a quem aceita brotli).

## Windows
- O painel **só compila para Linux** (systemd, cgroups, `syscall`). No Windows, desenvolva no **WSL2** (recomendado) ou verifique a compilação com `GOOS=linux go build ./... && GOOS=linux go vet ./...`; os testes precisam rodar no Linux/WSL.
- `make` e `scripts/screenshots/run.sh` exigem WSL ou Git Bash. Sem `make`, use os comandos Go equivalentes: `gofmt -l cmd internal web`, `go vet ./...`, `go test -race ./...`, `go build -o bin/brpanel ./cmd/brpanel`.
- `.gitattributes` força final de linha LF nos scripts.

## Rodando localmente
```sh
make run          # o primeiro início imprime o token de instalação
```
Abra `http://127.0.0.1:8080/setup/`. Sem root, o painel funciona até o deploy chamar `systemctl`/`nginx`; para desenvolver a interface isso basta.

## Testes
Não exigem root, systemd, nginx, certbot nem rede (veja `.claude/rules/testing.md`). Há testes ponta a ponta do servidor em `internal/server/server_test.go` (setup, login, CSRF, aplicações, webhook).

### Docker (`internal/docker`)
Os testes do pacote `docker` e dos que dependem dele têm duas camadas:
- **Daemon falso** (`internal/docker/dockertest`): API do Engine em memória num socket unix de um diretório temporário. Roda em qualquer máquina, sem Docker. Cada método de `docker.Client` tem um comportamento ali.
- **Daemon real**: os testes que chamam `dockertest.RequireDaemon(t)` pulam sem daemon (`docker info` falha; no contêiner de desenvolvimento suba com `nohup dockerd >/tmp/dockerd.log 2>&1 &`). `TestContractFake` e `TestContractReal` rodam o **mesmo cenário** (`contract_test.go`) contra o falso e o real, então qualquer desvio do falso aparece onde há Docker. Os demais (`integration_test.go`: nginx publicado numa porta de loopback, exec morto pelo PID ao cancelar, build com `--secret`, `compose config`) só existem para o real.
- Regras: só as imagens `mirror.gcr.io/library/alpine:3.20` e `public.ecr.aws/docker/library/nginx:alpine` (o Docker Hub limita pulls: erro 429); todo nome leva sufixo aleatório (`dockertest.Unique`) e todo objeto o rótulo `brpanel.test=<teste>` (`dockertest.Labels`); portas vêm de `dockertest.FreePort` (nunca a faixa 3001-3999 dos apps); `dockertest.Cleanup` remove tudo ao fim; o daemon de desenvolvimento é cgroup v1, então nada de supor arquivos do v2; testes lentos checam `testing.Short()`.
- Exemplos: `go test -race ./internal/docker/...`, `go test -run TestContractReal -v ./internal/docker`, `go test -short ./internal/docker` (pula o build real).

## Convenções
- Layout, dependências entre pacotes e estilo: `.claude/rules/`.
- Interface em português (pt-BR); código e comentários em inglês.
- Mudança de esquema: nova migração append-only (`.claude/rules/database.md`).
- Nova linguagem na detecção: novo `detectXxx` em `internal/detect`, com testes, entrada em `requireHints` e linha na tabela do README.

## Claude Code
`.claude/rules/` guarda as regras do projeto (algumas carregam só ao tocar em arquivos de certos caminhos). Não há agentes, skills, comandos nem hooks. Preferências pessoais: `.claude/settings.local.json` e `CLAUDE.local.md` (ignorados pelo Git).
