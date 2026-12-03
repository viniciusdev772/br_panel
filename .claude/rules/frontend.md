---
paths:
  - "web/**"
  - "frontend/**"
---

# Frontend

Há duas interfaces durante a migração ([ADR 0009](../../docs/adr/0009-interface-nextjs-estatica.md)): a **nova** em `frontend/` (Next.js + HeroUI, servida em `/app`) e a **antiga** em `web/templates` + `web/static` (Material Web, servida em `/`). Tela nova entra só na nova; na antiga, só correção.

## Interface nova (`frontend/`)

- Next.js (App Router, TypeScript) com `output: 'export'` e `basePath: '/app'`; Tailwind CSS v4; **HeroUI v3** como única biblioteca de componentes; ícones `lucide-react`; dados com SWR. Não adicione outra biblioteca de UI, de gráficos ou de estado sem discutir antes (orçamento: ≤ 150 KB gzip de JS na primeira carga, ≤ 50 KB por rota).
- Sem servidor Node: nada de Server Actions, `proxy.ts`/middleware, `headers()`, `cookies()` nem rota de API do Next. Todo dado vem da API JSON do painel (`frontend/src/lib/api.ts`), que manda `Accept: application/json` e o header `X-CSRF-Token`.
- Rotas por recurso usam a página-modelo `_` (`app/apps/[name]` com `generateStaticParams → [{name:'_'}]`) e leem o nome com `usePathname`; o Go serve essa página para qualquer nome.
- Cores, raios e fontes vêm só de `frontend/src/app/theme.css` (tokens OKLCH de `DESIGN.md`). Nenhum hexadecimal ou `oklch()` solto em componente.
- Textos em pt-BR, curtos e diretos, seguindo o glossário do `DESIGN.md`/`PRODUCT.md` ("publicar", "cópias", "servidor"…). Campo técnico vai em "Avançado".
- CSP: não use `<Script>` inline, `dangerouslySetInnerHTML` com script nem atributos de evento em HTML. O Go calcula os hashes dos scripts que o próprio Next injeta; qualquer outro inline quebra a página.
- Depois de mudar `frontend/`, rode `make ui` (gera `web/app/` e `web/app/.source-hash`) e commite o resultado junto: um teste Go falha se o build estiver velho. `make check` não precisa de Node.
- Confira a tela a 360px, nos temas claro e escuro, e sem violação de CSP (`make ui-check`).

## Interface antiga (`web/templates`, `web/static`)

- Material Web 2.x em `web/static/vendor/`, cores de `web/static/tokens.css` (gerado por `scripts/vendor/`). Sem `style=`, `<script>` inline nem `onclick=`.
- Cada página = `layout.html` + um arquivo em `web/templates/`, registrada em `loadTemplates`; formulários POST com `csrf`; ação destrutiva com `data-confirm`.
- Depois de editar, recompile (`make build`): os arquivos são embutidos.
