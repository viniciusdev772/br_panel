---
name: BR Panel
description: Painel de servidores em verde-Brasil profundo, simples como uma hospedagem, feito com HeroUI v3 sobre Tailwind v4 e servido do próprio binário.
colors:
  # Tema claro (OKLCH). Neutros sempre tingidos no matiz da marca (158).
  background: "oklch(0.985 0.004 158)"
  surface: "oklch(0.995 0.003 158)"
  surface-secondary: "oklch(0.965 0.007 158)"
  surface-tertiary: "oklch(0.94 0.009 158)"
  border: "oklch(0.90 0.010 158)"
  foreground: "oklch(0.23 0.020 158)"
  muted: "oklch(0.47 0.016 158)"
  accent: "oklch(0.44 0.110 158)"
  accent-foreground: "oklch(0.985 0.010 158)"
  accent-soft: "oklch(0.94 0.040 158)"
  gold: "oklch(0.84 0.150 88)"
  success: "oklch(0.52 0.130 140)"
  success-soft: "oklch(0.95 0.050 140)"
  warning: "oklch(0.58 0.150 55)"
  warning-soft: "oklch(0.96 0.045 75)"
  danger: "oklch(0.54 0.200 27)"
  danger-soft: "oklch(0.96 0.030 27)"
  # Tema escuro
  dark-background: "oklch(0.17 0.012 158)"
  dark-surface: "oklch(0.205 0.013 158)"
  dark-surface-secondary: "oklch(0.245 0.014 158)"
  dark-border: "oklch(0.32 0.015 158)"
  dark-foreground: "oklch(0.94 0.010 158)"
  dark-muted: "oklch(0.72 0.016 158)"
  dark-accent: "oklch(0.78 0.120 158)"
  dark-accent-foreground: "oklch(0.18 0.030 158)"
typography:
  display:
    fontFamily: "Figtree, system-ui, sans-serif"
    fontSize: "28px"
    fontWeight: 650
    lineHeight: "34px"
    letterSpacing: "-0.01em"
  headline:
    fontFamily: "Figtree, system-ui, sans-serif"
    fontSize: "20px"
    fontWeight: 600
    lineHeight: "28px"
  title:
    fontFamily: "Figtree, system-ui, sans-serif"
    fontSize: "15px"
    fontWeight: 600
    lineHeight: "22px"
  body:
    fontFamily: "Figtree, system-ui, sans-serif"
    fontSize: "14px"
    fontWeight: 400
    lineHeight: "21px"
  label:
    fontFamily: "Figtree, system-ui, sans-serif"
    fontSize: "12.5px"
    fontWeight: 550
    lineHeight: "16px"
  mono:
    fontFamily: "JetBrains Mono, ui-monospace, monospace"
    fontSize: "12.5px"
    lineHeight: "20px"
rounded:
  sm: "10px"
  md: "14px"
  lg: "20px"
  full: "999px"
spacing:
  xs: "4px"
  sm: "8px"
  md: "16px"
  lg: "24px"
  xl: "48px"
components:
  button-primary:
    backgroundColor: "{colors.accent}"
    textColor: "{colors.accent-foreground}"
    rounded: "{rounded.sm}"
    height: "40px"
    padding: "0 16px"
  button-secondary:
    backgroundColor: "{colors.surface-secondary}"
    textColor: "{colors.foreground}"
    rounded: "{rounded.sm}"
    height: "40px"
  button-ghost:
    backgroundColor: "transparent"
    textColor: "{colors.foreground}"
    rounded: "{rounded.sm}"
    height: "40px"
  card:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.foreground}"
    rounded: "{rounded.md}"
    padding: "20px"
  input:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.foreground}"
    rounded: "{rounded.sm}"
    height: "40px"
  sidebar:
    backgroundColor: "{colors.background}"
    textColor: "{colors.muted}"
    width: "240px"
---

# Design System: BR Panel

## Overview

**Creative North Star: "Simples como hospedagem"**

O painel tem que parecer uma boa hospedagem (a régua é a Hostinger), não um console de servidor. Cada tela responde a uma pergunta só ("o que você quer colocar no ar?", "como conectar no banco?", "qual servidor está com problema?") e tem uma ação principal. O que é técnico existe e é alcançável, mas fica dobrado em "Avançado". O painel detecta e o usuário confere: nenhuma tela pede um dado que o próprio painel consegue descobrir.

A base visual é HeroUI v3 (React Aria por baixo, animações só em CSS) sobre Tailwind v4, com os tokens trocados pelos da marca. A identidade vem do verde-Brasil profundo, da tipografia Figtree e da assinatura do mapa de serviços na tela Início.

Evitar (regras do Impeccable): gradientes decorativos, roxo, Inter, cartão dentro de cartão, tudo dentro de cartão, ícone colorido em quadrado acima de cada título, "sopa de chips", ponto pulsante, eyebrow acima do título, numeração "01 / 02" decorativa, placeholder no lugar de rótulo.

**Key Characteristics:**
- Uma pergunta e uma ação principal por tela; "Gerenciar" e "Avançado" para o resto.
- Verde profundo só para ação e seleção; verde-claro, laranja e vermelho só para estado.
- Superfícies planas e tingidas; sombra só como resposta (menu, popover, modal).
- Barra lateral de 240px no computador; barra inferior de 64px no celular.
- Tudo servido pelo próprio binário: JS, fontes, ícones; sem CDN.

## Colors

Paleta de uma cor de marca sobre neutros tingidos. Todos os valores em OKLCH; nenhum cinza puro, nenhum preto ou branco puro.

### Brand
- **Verde-Brasil** (`oklch(0.44 0.11 158)` claro / `oklch(0.78 0.12 158)` escuro): botão principal, link, item ativo da navegação, foco, barras de uso, linhas do mapa.
- **Verde suave** (`oklch(0.94 0.04 158)`): fundo do item selecionado e da opção "Recomendado".
- **Ouro** (`oklch(0.84 0.15 88)`): só no símbolo da marca e num destaque raro (novidade). Nunca como estado e nunca como fundo grande.

### Neutral
- **Fundo** (`0.985` / `0.17`), **Superfície** (`0.995` / `0.205`), **Superfície 2 e 3** (`0.965`, `0.94` / `0.245`): página, cartões, campos de valor, linhas alternadas.
- **Texto** (`0.23` / `0.94`) e **Texto secundário** (`0.47` / `0.72`), ambos no matiz 158 com croma baixo.
- **Contorno** (`0.90` / `0.32`): divisores e cartões de 1px.

### Semantic
- **No ar** (`oklch(0.52 0.13 140)`), **Atenção** (`oklch(0.58 0.15 55)`), **Erro** (`oklch(0.54 0.20 27)`) e as versões suaves para fundo de aviso. Estado sempre vem com ícone e texto, nunca só com cor (o verde de "no ar" é próximo do verde da marca).

### Named Rules
**A Regra do Token.** Toda cor sai de uma variável do tema (`--accent`, `--surface`, `--success`…), definida uma vez em `frontend/src/app/theme.css`. Nenhum valor solto em componente.

**A Regra da Cor com Significado.** Verde profundo marca ação e seleção; verde-claro, laranja e vermelho dizem estado. Ouro é marca.

## Typography

**Fonte:** Figtree variável (400–700), local em woff2. **Mono:** JetBrains Mono para comandos, endereços, variáveis e logs. Ícones: Lucide, um traço de 1,75px.

### Hierarchy
- **Display** (650, 28/34): título da página.
- **Headline** (600, 20/28): título de passo e de seção grande.
- **Title** (600, 15/22): nome de projeto, título de cartão.
- **Body** (400, 14/21): texto, formulários.
- **Label** (550, 12.5/16): rótulos de campo, navegação, legendas.
- **Mono** (12.5/20): o que se copia.

### Named Rules
**A Regra do Literal.** O que o usuário copia (comando, URL, variável, log) vai em mono, com botão de copiar.
**A Regra do Número Alinhado.** Métricas usam `tabular-nums`.
**A Regra do Rótulo Visível.** Todo campo tem rótulo acima; placeholder só mostra um exemplo.

## Layout

Barra lateral de 240px (≥1024px) com a marca, os destinos (Início, Projetos, Bancos de dados, Servidores, Modelos prontos, Configurações) e o botão "Novo projeto"; abaixo de 1024px, barra superior com o título e barra inferior de 64px com quatro destinos e "Mais". O conteúdo fica numa coluna de até 1120px; formulários e assistentes em até 640px. Ritmo de 16/24px; 48px entre blocos grandes. Largura mínima de 360px.

## Elevation & Depth

Plano em repouso: profundidade por tom de superfície e contorno de 1px. Sombra suave (duas camadas, tingidas) só em popover, menu, modal e gaveta.

## Shapes

10px em botões e campos, 14px em cartões e avisos, 20px em modal e gaveta; pílula só em indicadores de estado.

## Motion

150–160ms, `ease-out` na entrada e `ease-in` na saída; sem bounce, sem elástico, sem pulsar. Com `prefers-reduced-motion`, só troca de opacidade.

## Components

### Buttons
`primary` (verde) para a ação principal da tela, uma só; `secondary` para apoio; `ghost` para cancelar e voltar; `danger` (contorno vermelho) para destrutivo, sempre com confirmação.

### Cards
Superfície, contorno de 1px, raio 14px, padding 20px. Nunca um cartão dentro de outro: dentro de cartão, use divisores e listas.

### Status
Ícone + texto na cor do estado: "No ar", "Publicando…", "Falhou", "Parado", "Sem contato". Publicando usa um anel girando discreto, não ponto pulsante.

### Escolha com recomendação
Lista de opções grandes (rádio em cartão) com título, uma linha de explicação e a marca "Recomendado" em verde suave na opção indicada.

### Assistente (passos)
Um passo por tela, barra de progresso fina no topo, "Voltar" à esquerda e a ação principal à direita. O último passo mostra um resumo antes de publicar.

### Gaveta do assistente de IA
Gaveta lateral de 420px (folha inferior no celular). Ação que altera o servidor vira um cartão de aprovação com "Recusar" e "Aprovar e executar".

### Mapa de serviços (assinatura)
Na tela Início, projetos e bancos ligados por linhas ortogonais finas no verde da marca misturado ao contorno, com uma estação em cada ponta. No celular as linhas somem e o cartão mostra "usa postgres".

## Do's and Don'ts

### Do:
- **Do** usar os componentes HeroUI com os tokens do tema; conferir claro e escuro.
- **Do** escrever títulos como perguntas ou resultados ("Seu site está no ar").
- **Do** dar estado por ícone, texto e cor; manter foco visível e `prefers-reduced-motion`.
- **Do** detectar e pré-preencher; deixar o usuário só conferir.
- **Do** conferir a tela a 360px e sem violações de CSP.

### Don't:
- **Don't** carregar nada de CDN nem afrouxar a CSP além do que a ADR 0009 permite.
- **Don't** usar gradiente, brilho, roxo, Inter ou cinza puro.
- **Don't** pedir caminho de arquivo, socket, porta ou tempo de espera no caminho principal.
- **Don't** usar verde, laranja ou vermelho como enfeite, nem o verde da marca como fundo grande.
- **Don't** pôr cartão dentro de cartão nem ícone decorativo acima de cada título.
