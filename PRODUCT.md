# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

Dois perfis, ambos brasileiros e donos de uma ou mais VPS:

- **Quem não é especialista em servidor** (dev autônomo, pequena agência, dono de projeto): quer colocar um site ou sistema no ar sem decorar comandos e sem responder perguntas que não entende. A régua é a Hostinger: escolhe o objetivo, confere o que o painel detectou e publica.
- **Quem é avançado**: quer evitar Nginx/systemd/Let's Encrypt manuais, espalhar apps por vários servidores e operar o painel também pela CLI (`brpanel`), pela API com token e pelo assistente de IA.

A interface precisa servir aos dois: simples para quem só clica, sem esconder o controle de quem automatiza. O detalhe técnico existe, mas fica em "Avançado".

## Product Purpose

Publicar repositórios Git, imagens e modelos prontos em uma ou várias VPS, com endereço próprio e HTTPS, atualização a cada push no GitHub, gráficos de CPU e memória, bancos de dados, cópias de segurança, várias cópias da app e ajuste automático. Sucesso: o usuário aponta para o código, publica, e o projeto fica no ar e se mantém sozinho; quando precisa de mais máquina, adiciona um servidor com a senha dele ou com um comando.

## Positioning

Três pontos que um vizinho (Coolify, CapRover, Dokploy) não junta:

- **Leve de verdade**: um binário Go, apps como serviços systemd nativos por padrão, Docker só para quem quer; o agente dos outros servidores é um binário pequeno, sem contêiner obrigatório.
- **Simples como hospedagem**: tudo em português, uma pergunta por vez, detecção automática, nada de campo técnico no caminho principal.
- **Operável por IA e CLI**: assistente agêntico e CLI cujo contrato de saída serve até a modelos fracos, sobre as mesmas rotas e validações da interface web.

## Operating Context

O painel roda no próprio servidor do usuário (o "servidor principal"), atrás de Nginx; os outros servidores rodam só o agente, que liga para o principal. Primeiro acesso por um assistente (`/setup`) protegido por token de uso único impresso no log. Uso diário: ver projetos e pendências, acompanhar publicações, olhar gráficos, instalar modelos, adicionar servidores. Fora da tela, via CLI no socket Unix local ou com token remoto.

## Capabilities and Constraints

- Interface e mensagens em pt-BR; código e comentários em inglês.
- Frontend novo: Next.js exportado (sem servidor Node), Tailwind CSS v4 e HeroUI v3, embutido no binário Go e servido em `/app` durante a migração ([ADR 0009](docs/adr/0009-interface-nextjs-estatica.md)). A interface antiga (Material Web) continua em `/` até ser substituída.
- CSP estrita: `script-src 'self'` mais os hashes dos scripts do próprio build; nada de CDN.
- Toda mudança de estado é POST com proteção CSRF; a UI, a CLI e a IA compartilham os mesmos handlers, e a UI nova fala só JSON.
- Docker é opcional e por app (o systemd continua o padrão); sem variáveis de ambiente, só as flags `-addr` e `-data`.
- Vários servidores por agente com mTLS e WireGuard ([ADR 0010](docs/adr/0010-varios-servidores.md)).

## Brand Commitments

Nome "BR Panel". Voz em português simples e direto, para quem não é especialista ("sem precisar decorar comandos"). Identidade nova: verde-Brasil profundo como cor de marca, ouro só em destaque raro, neutros levemente esverdeados (detalhes em `DESIGN.md`).

## Evidence on Hand

- README, `docs/` (arquitetura, segurança, ADRs) e capturas de tela em `docs/img/` (geradas por `scripts/screenshots/`).
- Pesquisa de referência: fluxo "Push your code, we host it" e painel de VPS da Hostinger; servidores remotos do Coolify, Dokploy, Komodo e Portainer.
- Não há depoimentos, clientes, números de uso nem benchmarks para citar; não invente.

## Product Principles

- Quem não é especialista conclui a tarefa sem ler documentação; quem é avançado nunca é impedido de ver ou controlar o detalhe.
- Detectar e confirmar, em vez de perguntar: o painel preenche, o usuário confere.
- Uma ação principal por tela; o resto em "Gerenciar" ou "Avançado".
- Sempre há um "fazer depois" (endereço temporário, backup depois, servidor automático).
- A tela, a CLI e a IA são três portas para as mesmas ações: nada existe só em uma delas.
- Leveza é promessa de produto: poucas dependências, pouco JavaScript, o Docker e os outros servidores só pesam para quem os usa.
- Linguagem clara em português; erros dizem o que aconteceu e o que fazer.
- Ações que alteram o servidor são explícitas e reversíveis ou confirmadas.

## Accessibility & Inclusion

Sem padrão formal exigido. Piso: contraste WCAG AA nos dois temas, foco visível, tudo por teclado (os componentes HeroUI usam React Aria), `prefers-reduced-motion`, largura mínima de 360px.
