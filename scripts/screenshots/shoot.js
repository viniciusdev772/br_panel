// Drives the panel through every screen and saves PNGs. Configured by run.sh via environment:
//   PANEL_URL, WORK (temp dir with data/ stubs/ ...), OUT (output dir), SEED, SEED_DATA (python helpers)
// The interface is a static Next.js export (docs/adr/0009): pages are reached by URL, and the setup
// that has no screen of its own (system folders, databases, apps) goes through the same JSON
// routes the interface uses, with the session's CSRF token.
const { chromium } = require('playwright');
const fs = require('fs');
const { execFileSync } = require('child_process');

const { PANEL_URL: B, WORK, OUT, SEED, SEED_DATA } = process.env;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const PASSWORD = 'senha-muito-longa-123';

const T0 = Date.now();
(async () => {
  const browser = await chromium.launch();
  const ctx = await browser.newContext({ viewport: { width: 1360, height: 820 } });
  const page = await ctx.newPage();
  const problems = [];
  page.on('console', (m) => { if (m.type() === 'error') problems.push(m.text()); });
  page.setDefaultTimeout(8000); // a missing element means "not here": fail fast, never stall the run
  const shot = async (name, p = page, full = false) => {
    await sleep(400); // let charts and transitions finish drawing
    try {
      await p.screenshot({ path: `${OUT}/${name}.png`, fullPage: full, animations: 'disabled', timeout: 30000 });
      console.log('ok', name);
    } catch (e) { console.log('pulado:', name, '-', e.message.split('\n')[0]); }
  };
  const idle = () => page.waitForLoadState('networkidle');
  const soft = async (label, fn) => { try { await fn(); } catch (e) { console.log('pulado:', label, '-', e.message.split('\n')[0]); } };
  // act posts a form like the interface does (Accept: application/json + X-CSRF-Token).
  const act = (path, fields) => page.evaluate(async ([path, fields]) => {
    const s = await (await fetch('/api/v1/session')).json();
    const r = await fetch(path, { method: 'POST', headers: { Accept: 'application/json', 'X-CSRF-Token': s.csrf, 'Content-Type': 'application/x-www-form-urlencoded' }, body: new URLSearchParams(fields) });
    return { status: r.status, body: (await r.text()).slice(0, 300) };
  }, [path, fields]);

  // ---- first run: the link the panel prints carries the code ----
  const token = fs.readFileSync(`${WORK}/data/setup_token`, 'utf8').trim();
  await page.goto(`${B}/setup/?code=${token}`); await idle();
  await page.fill('[name=username]', 'admin');
  await page.fill('[name=password]', PASSWORD); await page.fill('[name=password2]', PASSWORD);
  await shot('01-setup');
  await page.click('button[type=submit]');
  await page.waitForURL((u) => !u.pathname.startsWith('/setup'));
  await idle();
  if (page.url().includes('/login')) { // setup may land on the login screen
    await page.fill('[name=username]', 'admin'); await page.fill('[name=password]', PASSWORD);
    await page.click('button[type=submit]'); await page.waitForURL(`${B}/`); await idle();
  }
  await shot('02-inicio-vazio');

  // ---- the system folders point at the temp area (the sandbox has no /etc/nginx) ----
  await soft('configurações', async () => {
    const cur = await (await ctx.request.get(B + '/api/v1/settings', { headers: { Accept: 'application/json' } })).json();
    const r = await act('/settings', {
      panel_domain: cur.panel_domain || '', acme_email: cur.acme_email || '', app_user: cur.app_user || '',
      nginx_dir: `${WORK}/nginx`, acme_root: `${WORK}/acme`, cert_dir: `${WORK}/certs`, unit_dir: `${WORK}/units`,
    });
    console.log('configurações:', r.status);
  });
  await page.goto(B + '/settings/'); await idle();
  await shot('03-configuracoes');

  // ---- login ----
  const anon = await browser.newContext({ viewport: { width: 1360, height: 820 } });
  const ap = await anon.newPage();
  await ap.goto(B + '/login/'); await ap.waitForLoadState('networkidle');
  await shot('04-login', ap);
  await anon.close();

  // ---- databases: submit every create first, then poll the API: provisioning runs in parallel ----
  await page.goto(B + '/new/'); await idle();
  await shot('05-novo-projeto');
  await page.goto(B + '/databases/new/'); await idle();
  await shot('05-novo-banco');
  const ready = new Set();
  const started = [];
  for (const [kind, name] of [['postgres', 'postgres'], ['redis', 'redis'], ['mysql', 'mysql']]) {
    const r = await act('/databases', { kind, name });
    if (r.status >= 400) { console.log('pulado: banco', name, '-', r.body); continue; }
    started.push(name);
  }
  const deadline = Date.now() + 75000;
  while (started.length && Date.now() < deadline) {
    const j = await (await ctx.request.get(B + '/api/databases')).json();
    const list = Array.isArray(j) ? j : (j.databases || []);
    for (const d of list) if (d.status === 'ready') ready.add(d.name);
    if (started.every((n) => ready.has(n))) break;
    await sleep(500);
  }
  console.log('bancos prontos:', [...ready].join(', ') || 'nenhum');
  execFileSync('python3', [SEED_DATA, `${WORK}/data/brpanel.db`]);

  // ---- apps that reference the databases ----
  const refs = (...l) => l.filter(([db]) => ready.has(db)).map(([db, v, k = v]) => `${v}=\${{${db}.${k}}}`).join('\n');
  const create = async (fields, env) => { const r = await act('/apps', { ...fields, ...(env ? { env } : {}) }); console.log('app', fields.name, r.status); };
  await create({ name: 'loja', repo: 'https://github.com/heroku/node-js-getting-started.git', build_cmd: 'echo instalando && sleep 1', start_cmd: 'sleep 100000', domain: 'loja.exemplo.com' },
    refs(['postgres', 'DATABASE_URL'], ['redis', 'REDIS_URL']));
  await create({ name: 'api', repo: 'https://github.com/octocat/Hello-World.git', branch: 'master', build_cmd: 'echo ok', start_cmd: 'sleep 100000', domain: 'api.exemplo.com' },
    refs(['postgres', 'DATABASE_URL'], ['mysql', 'MYSQL_URL', 'DATABASE_URL']));
  await create({ name: 'worker', repo: 'https://github.com/octocat/Hello-World.git', branch: 'master', build_cmd: 'echo ok', start_cmd: 'sleep 100000' },
    refs(['redis', 'REDIS_URL']));
  for (let i = 0; i < 60; i++) { // up to ~30 s for the git clones
    const j = await (await ctx.request.get(B + '/api/apps')).json();
    const apps = Array.isArray(j) ? j : (j.apps || []);
    if (apps.length === 3 && apps.every((x) => !x.deploying)) break;
    await sleep(500);
  }
  execFileSync('python3', [SEED, `${WORK}/data/brpanel.db`]);

  // ---- home: projects, databases and the server ----
  await page.goto(B + '/'); await idle(); await sleep(600);
  await shot('09-arquitetura');
  await page.evaluate(() => { localStorage.setItem('brp-theme', 'dark'); document.documentElement.classList.remove('light'); document.documentElement.classList.add('dark'); });
  await sleep(200);
  await shot('10-arquitetura-tema-escuro');
  await page.evaluate(() => { localStorage.setItem('brp-theme', 'light'); document.documentElement.classList.remove('dark'); document.documentElement.classList.add('light'); });

  // ---- databases ----
  await page.goto(B + '/databases/'); await idle();
  await shot('06-bancos');
  await soft('telas do banco', async () => {
    if (!ready.has('postgres')) throw new Error('PostgreSQL não ficou pronto neste ambiente');
    await page.goto(B + '/databases/postgres/'); await idle();
    await shot('11-banco-conectar');
    for (const [hash, name] of [['dados', '13-banco-dados'], ['backups', '14-banco-backups'], ['logs', '16-banco-logs'], ['configuracoes', '17-banco-configuracoes']]) {
      await page.goto(`${B}/databases/postgres/#${hash}`); await idle(); await sleep(500);
      await shot(name);
    }
  });

  // ---- app page ----
  await soft('telas do app', async () => {
    await page.goto(B + '/apps/loja/'); await idle();
    await shot('20-app-deploy');
    for (const [hash, name] of [['variaveis', '21-app-variaveis'], ['dominios', '21b-app-dominios'], ['arquivos', '21c-app-arquivos']]) {
      await page.goto(`${B}/apps/loja/#${hash}`); await idle(); await sleep(400);
      await shot(name);
    }
    await page.goto(B + '/apps/loja/'); await idle(); await sleep(1500); // the charts live on the overview
    await shot('22-app-metricas', page, true);
  });

  // ---- new project: the repository is detected for real (needs the network) ----
  await soft('novo projeto', async () => {
    await page.goto(B + '/new/?de=github'); await idle();
    await page.fill('input[placeholder="https://github.com/voce/projeto"]', 'https://github.com/heroku/node-js-getting-started.git');
    const detect = page.waitForResponse((r) => r.url().includes('/apps/detect'), { timeout: 90000 });
    await page.getByRole('button', { name: /Continuar/ }).first().click();
    await detect; await sleep(1500);
    await shot('23-nova-app-detectada');
  });

  // ---- the rest of the settings and the other screens ----
  for (const [path, name] of [['/settings/github/', '24-github'], ['/settings/integrations/', '26-integracoes'], ['/settings/docker/', '31-docker'], ['/settings/access/', '29-cli'], ['/servers/', '32-servidores'], ['/templates/', '28-templates'], ['/templates/n8n/', '33-modelo-n8n']]) {
    await page.goto(B + path); await idle(); await sleep(400);
    await shot(name);
  }

  // ---- mobile ----
  const m = await browser.newContext({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2 });
  await m.addCookies(await ctx.cookies());
  const mp = await m.newPage();
  for (const [name, path] of [['25-mobile-arquitetura', '/'], ['27-mobile-app', '/apps/loja/'], ['30-mobile-templates', '/templates/']]) {
    await mp.goto(B + path); await mp.waitForLoadState('networkidle'); await sleep(500);
    await shot(name, mp);
  }
  await browser.close();
  if (problems.length) console.log('erros no console:', [...new Set(problems)].join(' | '));
  console.log('tempo total:', Math.round((Date.now() - T0) / 1000), 's');
})().catch((e) => { console.error(e); process.exit(1); });
