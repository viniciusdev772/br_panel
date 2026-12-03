---
paths:
  - "web/**"
  - "frontend/**"
---

# Frontend

A interface é uma só ([ADR 0009](../../docs/adr/0009-interface-nextjs-estatica.md)): `frontend/` (Next.js + HeroUI), servida em `/` pelo binário. Não há mais templates Go nem Material Web.

## `frontend/`

- Next.js (App Router, TypeScript) com `output: 'export'` (sem `basePath`: as páginas ficam na raiz); Tailwind CSS v4; **HeroUI v3** como única biblioteca de componentes; ícones `lucide-react`; dados com SWR. Não adicione outra biblioteca de UI, de gráficos ou de estado sem discutir antes (orçamento na ADR 0009: ≤ 280 KB gzip de JS por rota e ≤ 200 KB no Início; o assistente e a busca carregam sob demanda).
- Sem servidor Node: nada de Server Actions, `proxy.ts`/middleware, `headers()`, `cookies()` nem rota de API do Next. Todo dado vem da API JSON do painel (`frontend/src/lib/api.ts`), que manda `Accept: application/json` e o header `X-CSRF-Token`.
- Rotas por recurso usam a página-modelo `_` (`app/apps/[name]` com `generateStaticParams → [{name:'_'}]`) e leem o nome com `usePathname`; o Go serve essa página para qualquer nome (`/apps/<nome>/`).
- Cores, raios e fontes vêm só de `frontend/src/app/theme.css` (tokens OKLCH de `DESIGN.md`). Nenhum hexadecimal ou `oklch()` solto em componente.
- Textos em pt-BR, curtos e diretos, seguindo o glossário do `DESIGN.md`/`PRODUCT.md` ("publicar", "cópias", "servidor"…). Campo técnico vai em "Avançado".
- CSP: não use `<Script>` inline, `dangerouslySetInnerHTML` com script nem atributos de evento em HTML. O Go calcula os hashes dos scripts que o próprio Next injeta; qualquer outro inline quebra a página.
- Depois de mudar `frontend/`, rode `make ui` (gera `web/app/` e `web/app/.source-hash`) e commite o resultado junto: um teste Go falha se o build estiver velho. `make check` não precisa de Node.
- Confira a tela a 360px, nos temas claro e escuro, e sem violação de CSP nem erro no console (um Playwright rápido contra `make run` basta).
