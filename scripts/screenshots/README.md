# Capturas de tela automáticas

`run.sh` sobe um painel descartável, conduz o navegador (Playwright) pelo fluxo completo da interface e grava um PNG de
cada tela (desktop 1360 px e mobile 390 px). O primeiro acesso usa o link `/setup/?code=…` como o painel o imprime;
bancos e projetos de exemplo são criados pelas mesmas rotas JSON que a interface usa.

```sh
make build
scripts/screenshots/run.sh /tmp/brpanel-shots
```

- `systemctl`, `journalctl`, `nginx` e `certbot` são **simulados** (o ambiente de capturas não precisa de systemd).
- Os gráficos de CPU/RAM usam **dados sintéticos** (`seed.py`).
- Dois repositórios públicos do GitHub são clonados de verdade (`octocat/Hello-World`, `heroku/node-js-getting-started`).
- Requer Node com o módulo `playwright` (Chromium instalado), `python3` e acesso à rede.
- As imagens do README e de `docs/img/` vêm daqui: copie as que mudaram (`01-setup`, `03-configuracoes`, `04-login`,
  `05-novo-projeto`, `05-novo-banco`, `09-arquitetura`, `10-arquitetura-tema-escuro`, `20-app-deploy`, `22-app-metricas`,
  `23-nova-app-detectada`, `24-github`, `25-mobile-arquitetura`, `28-templates`, `29-cli`). PostgreSQL, MariaDB e Redis
  só aparecem se estiverem instalados na máquina que gera as capturas.
