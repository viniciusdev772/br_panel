// Gzip size of the JS each route loads (the budget of docs/adr/0009: <= 280 KB per route, <= 200 KB for Início).
//   node dev/js-budget.mjs out
import { readFileSync, readdirSync } from "node:fs";
import { gzipSync } from "node:zlib";
import { join } from "node:path";

const out = process.argv[2] ?? "out";
const gz = new Map();
const size = (f) => {
  if (!gz.has(f)) gz.set(f, gzipSync(readFileSync(join(out, f))).length);
  return gz.get(f);
};
const routes = ["index.html", "monitoring/index.html", "monitoring/alerts/index.html", "servers/_/index.html", "apps/_/index.html", "settings/integrations/index.html", "servers/index.html"];
for (const r of routes) {
  const html = readFileSync(join(out, r), "utf8");
  const files = [...new Set([...html.matchAll(/\/_next\/static\/[^"'\\ ]+\.js/g)].map((m) => m[0].slice(1)))];
  const total = files.reduce((s, f) => s + size(f), 0);
  console.log(`${r.padEnd(40)} ${(total / 1024).toFixed(0).padStart(4)} KB gzip (${files.length} files)`);
}
void readdirSync;
