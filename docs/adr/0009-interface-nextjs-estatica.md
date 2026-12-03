# ADR 0009 — Interface em Next.js exportada e embutida no binário

- **Status:** aceita (em implementação por pacotes). Substitui a interface em Material Web descrita em `DESIGN.md` até a versão anterior; a interface antiga continua servindo em `/` até a nova cobrir todas as telas.
- **Contexto:** a interface antiga (17 templates Go, Material Web, `app.js` de quase mil linhas) pede ao usuário dados que ele não entende (caminhos do Nginx, socket do Docker, tempos de espera, capabilities) e cada tela nova exige JavaScript solto escrito à mão. Queremos uma interface no nível de simplicidade da Hostinger, com componentes acessíveis prontos, sem abrir mão de três promessas do produto: **um binário só**, **nada de Node em produção** e **CSP estrita**.
- **Decisão:**

| Tema | Decisão | Por quê |
|---|---|---|
| Framework | Next.js (App Router, TypeScript) com `output: 'export'`, Tailwind CSS v4 e HeroUI v3 (React Aria, sem Framer Motion). Código em `frontend/`. | Componentes acessíveis prontos e tokens OKLCH; o export gera arquivos estáticos, sem servidor Node. |
| Entrega | `make ui` compila e copia `frontend/out` para `web/app/`, que é **commitado** (como já era `web/static/vendor/`) e embutido com `//go:embed all:app`. Um teste Go compara `web/app/.source-hash` com o hash das fontes do frontend. | `install.sh` e `make check` continuam sem Node; o teste pega build esquecido. |
| Dados | O frontend só lê e escreve pela API JSON do próprio painel (`Accept: application/json`), nos **mesmos handlers** da interface antiga, da CLI e da IA. CSRF pelo header `X-CSRF-Token`. Tempo real por um único fluxo SSE (`/api/v1/events`). | Uma porta de regra de negócio; nada existe só na tela. |
| Rotas dinâmicas | Uma página-modelo por recurso (`apps/_/index.html`); o Go a serve para qualquer `/app/apps/<nome>` e o cliente lê o nome da URL. Arquivo inexistente em `_next/` é 404 de verdade. | O export estático não gera rotas desconhecidas no build. |
| CSP | `script-src 'self'` continua. O App Router injeta `<script>` inline; ao iniciar, o Go lê cada HTML embutido, calcula o SHA-256 de cada script inline e manda uma CSP por arquivo com `'sha256-…'`. Se o HTML pré-renderizado trouxer atributos `style=`, libera-se **só** `style-src-attr 'unsafe-inline'`. | Nonce exige renderização por requisição; hash é determinístico para arquivos estáticos. |
| Migração | A nova interface sobe em `/app` (`basePath`) ao lado da antiga, tela por tela; quando cobrir tudo, passa a ser `/` e os templates, o Material Web e `scripts/vendor/` são apagados. | Entrega contínua sem uma branch longa. |
| Orçamento | Primeira carga ≤ 150 KB de JS gzip, ≤ 50 KB por rota; sem biblioteca de gráficos (canvas próprio), ícones com tree-shaking, fontes locais em woff2. | "Leve" é promessa do produto. |

- **Consequências:** + interface consistente e acessível, com menos JavaScript escrito à mão; + a API JSON passa a ser completa e serve também à CLI e a integrações. − quem mexe na tela precisa de Node 22+ na máquina de desenvolvimento; − o diretório `web/app/` gerado entra no Git e deve ser recompilado a cada mudança no frontend; − cada atualização do Next.js pode mudar os scripts inline (a CSP por hash se recalcula sozinha, mas o teste de violação de CSP no navegador precisa rodar).
- **Alternativas descartadas:** servidor Next.js ao lado do Go (150–300 MB de RAM, outro serviço para atualizar, mais superfície); nonce de CSP (exige renderização por requisição); Vite + React Router (resolveria a CSP sem hash, mas o pedido do dono é Next.js); afrouxar `script-src` com `'unsafe-inline'`.
