// Walks the monitoring screens against a running panel with the simulated API (dev/monitoring-mock.mjs),
// checks CSP violations and console errors and saves screenshots (1440 and 360 px, light and dark).
//
//   BASE=http://127.0.0.1:18431 CODE=<setup code> OUT=/tmp/shots NODE_PATH=$(npm root -g) node dev/shoot-monitoring.mjs
import { createRequire } from "node:module";
import { installMonitoringMock } from "./monitoring-mock.mjs";
const require = createRequire(import.meta.url);
const { chromium } = require("playwright");

const BASE = process.env.BASE ?? "http://127.0.0.1:18431";
const OUT = process.env.OUT ?? "/tmp/shots";
const USER = "admin";
const PASS = "senha-de-exemplo-123";

const browser = await chromium.launch();
const problems = [];

async function session(width, scheme) {
  const ctx = await browser.newContext({ viewport: { width, height: width > 600 ? 900 : 780 }, colorScheme: scheme, deviceScaleFactor: 1 });
  const page = await ctx.newPage();
  page.on("console", (m) => {
    if (m.type() === "error") problems.push(`[${width}/${scheme}] console: ${m.text()}`);
    if (/Content Security Policy|Refused to/.test(m.text())) problems.push(`[${width}/${scheme}] CSP: ${m.text()}`);
  });
  page.on("response", (r) => {
    if (r.status() >= 400) problems.push(`[${width}/${scheme}] HTTP ${r.status()} ${r.url()}`);
  });
  page.on("pageerror", (e) => problems.push(`[${width}/${scheme}] pageerror: ${e.message}`));
  await page.addInitScript(() => {
    document.addEventListener("securitypolicyviolation", (e) => console.error("CSP violation: " + e.violatedDirective + " " + e.blockedURI));
  });
  return { ctx, page };
}

let setupDone = false;
async function login(page) {
  if (process.env.CODE && !setupDone) {
    setupDone = true;
    await page.goto(`${BASE}/setup/?code=${process.env.CODE}`);
    await page.fill('input[name="username"]', USER);
    await page.fill('input[name="password"]', PASS);
    await page.fill('input[name="password2"]', PASS);
    await page.click('button[type="submit"]');
    await page.waitForTimeout(1500);
  } else {
    await page.goto(`${BASE}/login/`);
    await page.fill('input[name="username"]', USER);
    await page.fill('input[name="password"]', PASS);
    await page.click('button[type="submit"]');
    await page.waitForTimeout(1500);
  }
}

const pages = [
  ["overview", "/monitoring/"],
  ["server", "/servers/web-02/"],
  ["alerts", "/monitoring/alerts/"],
  ["app", "/apps/loja/#monitoramento"],
];

let first = true;
for (const [width, scheme] of [[1440, "light"], [1440, "dark"], [360, "light"], [360, "dark"]]) {
  const { ctx, page } = await session(width, scheme);
  await installMonitoringMock(page);
  await login(page);
  console.log("after login:", page.url());
  for (const [id, path] of pages) {
    await page.goto(BASE + path);
    await page.waitForTimeout(1800);
    if (id === "server" && first) {
      // hover for the crosshair + tooltip, then drag to zoom
      const box = await page.locator('section[aria-label="Processador por tipo de uso"] [role="img"]').boundingBox();
      if (box) {
        await page.mouse.move(box.x + box.width * 0.6, box.y + 60);
        await page.waitForTimeout(300);
        await page.screenshot({ path: `${OUT}/${id}-hover-${width}-${scheme}.png`, fullPage: false });
      }
    }
    if (id === "alerts") {
      await page.getByRole("tab", { name: "Regras" }).click();
      await page.waitForTimeout(500);
    }
    await page.screenshot({ path: `${OUT}/${id}-${width}-${scheme}.png`, fullPage: true });
    if (id === "alerts" && width === 1440 && scheme === "light") {
      await page.getByRole("button", { name: "Editar" }).first().click();
      await page.waitForTimeout(400);
      await page.screenshot({ path: `${OUT}/alerts-edit-${width}-${scheme}.png` });
      await page.keyboard.press("Escape");
    }
  }
  if (width === 1440 && scheme === "light") {
    // zoom by dragging, then back with a double click
    await page.goto(BASE + "/servers/web-02/");
    await page.waitForTimeout(1500);
    const box = await page.locator('section[aria-label="Processador por tipo de uso"] [role="img"]').boundingBox();
    await page.mouse.move(box.x + box.width * 0.3, box.y + 80);
    await page.mouse.down();
    await page.mouse.move(box.x + box.width * 0.55, box.y + 80, { steps: 8 });
    await page.screenshot({ path: `${OUT}/server-dragging-${width}-${scheme}.png` });
    await page.mouse.up();
    await page.waitForTimeout(1200);
    await page.screenshot({ path: `${OUT}/server-zoomed-${width}-${scheme}.png` });
    await page.mouse.dblclick(box.x + box.width * 0.5, box.y + 80);
    await page.waitForTimeout(800);
    // settings: e-mail channel dialog
    await page.goto(BASE + "/settings/integrations/");
    await page.waitForTimeout(1200);
    await page.getByRole("button", { name: "Adicionar canal" }).click();
    await page.waitForTimeout(400);
    await page.getByRole("button", { name: /Onde enviar|Discord/ }).first().click().catch(() => {});
    await page.waitForTimeout(300);
    await page.screenshot({ path: `${OUT}/channel-kind-${width}-${scheme}.png` });
    await page.getByRole("option", { name: /E-mail/ }).click().catch(() => {});
    await page.waitForTimeout(300);
    await page.screenshot({ path: `${OUT}/channel-email-${width}-${scheme}.png` });
  }
  first = false;
  await ctx.close();
}

await browser.close();
console.log(problems.length ? "PROBLEMS:\n" + [...new Set(problems)].join("\n") : "no console errors, no CSP violations");
