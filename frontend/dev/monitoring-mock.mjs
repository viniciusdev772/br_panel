// Simulated monitoring API for developing and screenshotting the monitoring screens before the
// backend exists. Development only: it lives outside src/ so it never reaches the bundle.
//
//   import { installMonitoringMock } from "./monitoring-mock.mjs";
//   await installMonitoringMock(page);   // Playwright page; answers the routes of the contract
//
// Data is deterministic (a hash of the timestamp), shaped like the real thing: a daily rhythm,
// noisy neighbour (CPU steal) bursts, an outage gap, a disk that fills, containers.

const RANGE = { "1h": 3600, "6h": 21600, "24h": 86400, "7d": 604800, "30d": 2592000, "1y": 31536000 };
const STEP = { "1h": 15, "6h": 60, "24h": 120, "7d": 900, "30d": 3600, "1y": 43200 };

function rnd(n) {
  let x = Math.imul(n | 0, 0x9e3779b1) ^ 0x85ebca6b;
  x = Math.imul(x ^ (x >>> 15), 0x2c1b3c6d);
  x = Math.imul(x ^ (x >>> 12), 0x297a2d39);
  return ((x ^ (x >>> 15)) >>> 0) / 4294967296;
}
const wave = (t, period, phase = 0) => 0.5 + 0.5 * Math.sin(((t + phase) / period) * Math.PI * 2);
const clamp = (v, a, b) => Math.max(a, Math.min(b, v));
const GB = 1024 ** 3;
const MB = 1024 ** 2;

export const hosts = [
  { id: "host:local", name: "Este servidor", server: "local", cores: 4, mem: 8 * GB, load: 0.9, steal: 0.3, seed: 1, online: true, mounts: { "/": [80 * GB, 0.31], "/boot/efi": [512 * MB, 0.06] } },
  { id: "host:web-02", name: "web-02", server: "web-02", cores: 2, mem: 4 * GB, load: 1.4, steal: 9, seed: 2, online: true, mounts: { "/": [40 * GB, 0.52], "/data": [200 * GB, 0.84, 45e3] } },
  { id: "host:db-01", name: "db-01", server: "db-01", cores: 8, mem: 32 * GB, load: 0.5, steal: 0.1, seed: 3, online: true, mounts: { "/": [100 * GB, 0.22] } },
];

const apps = [
  { id: "app:loja", name: "loja", kind: "app", server: "local", cpu: 38, mem: 420 * MB, limit: 512 * MB, seed: 11 },
  { id: "app:api", name: "api", kind: "app", server: "local", cpu: 21, mem: 260 * MB, limit: 0, seed: 12 },
  { id: "app:blog", name: "blog", kind: "app", server: "web-02", cpu: 6, mem: 120 * MB, limit: 256 * MB, seed: 13 },
  { id: "app:n8n", name: "n8n", kind: "app", server: "web-02", cpu: 14, mem: 380 * MB, limit: 0, seed: 14 },
  { id: "app:painel-b", name: "painel-b", kind: "app", server: "web-02", cpu: 3, mem: 90 * MB, limit: 0, seed: 15 },
  { id: "db:pg-loja", name: "pg-loja", kind: "db", server: "db-01", cpu: 17, mem: 1.4 * GB, limit: 0, seed: 16 },
  { id: "db:redis", name: "redis", kind: "db", server: "local", cpu: 4, mem: 60 * MB, limit: 0, seed: 17 },
];

// The outage of web-02, in seconds before "now": a hole in the series, never zeros.
const outage = (t, now) => t > now - 5400 && t < now - 4800;

function hostValue(h, name, label, t, now) {
  const day = wave(t, 86400, -14 * 3600);
  const n = (k) => rnd(Math.floor(t / 15) * 31 + h.seed * 7 + k);
  const user = clamp(6 + 22 * day * (h.load) + 5 * n(1), 1, 85);
  const system = clamp(2 + 5 * day + 2 * n(2), 0.5, 30);
  const iowait = clamp(0.3 + (n(3) > 0.97 ? 14 : 1.2 * n(4)), 0, 40);
  // noisy neighbour: bursts of steal, strong on the host configured with a high base
  const burst = wave(t, 5400, h.seed * 900) > 0.82 ? 1 : 0;
  const steal = clamp(h.steal * (0.25 + 0.5 * n(5)) + burst * h.steal * 1.3, 0, 40);
  const irq = 0.4 + 0.3 * n(6);
  const softirq = 0.6 + 0.8 * day + 0.3 * n(7);
  const nice = 0.2 * n(8);
  const used = user + system + nice + irq + softirq;
  const memUsed = h.mem * clamp(0.33 + 0.1 * wave(t, 43200) + 0.02 * n(9) + ((t % 7200) / 7200) * 0.03, 0, 0.92);
  const cache = h.mem * 0.22;
  const ifaces = ["", "eth0", "brpanel"];
  const iface = ifaces.indexOf(label);
  switch (name) {
    case "cpu.user": return user;
    case "cpu.system": return system;
    case "cpu.nice": return nice;
    case "cpu.iowait": return iowait;
    case "cpu.irq": return irq;
    case "cpu.softirq": return softirq;
    case "cpu.steal": return steal;
    case "cpu.idle": return Math.max(0, 100 - used - iowait - steal);
    case "cpu.used": return used;
    case "cpu.cores": return h.cores;
    case "load.1": return (used / 100) * h.cores * (1 + 0.5 * n(10)) + 0.1;
    case "load.5": return (used / 100) * h.cores * 1.1 + 0.15;
    case "load.15": return (used / 100) * h.cores * 1.05 + 0.2;
    case "mem.total": return h.mem;
    case "mem.used": return memUsed;
    case "mem.cache": return cache;
    case "mem.available": return h.mem - memUsed - cache * 0.3;
    case "swap.total": return h.seed === 2 ? 2 * GB : 0;
    case "swap.used": return h.seed === 2 ? 2 * GB * clamp(0.18 + 0.2 * wave(t, 36000), 0, 1) : 0;
    case "psi.cpu": return clamp((used - 30) / 12 + steal / 4, 0, 60);
    case "psi.mem": return clamp(0.3 * n(11) + (h.seed === 2 ? 3 * day : 0), 0, 30);
    case "psi.io": return clamp(iowait / 3, 0, 40);
    case "psi.mem.full": return clamp(0.1 * n(12) + (h.seed === 2 ? 1.5 * day : 0), 0, 30);
    case "psi.io.full": return clamp(iowait / 5, 0, 30);
    case "net.rx": return [1, 0.82, 0.18][iface] * (300e3 + 900e3 * day + 200e3 * n(13)) * h.load;
    case "net.tx": return [1, 0.9, 0.1][iface] * (500e3 + 1500e3 * day + 400e3 * n(14)) * h.load;
    case "disk.read": return [1, 1][label === "vda" ? 1 : 0] * (n(15) > 0.9 ? 3e6 : 120e3 * n(16));
    case "disk.write": return 400e3 + 900e3 * day + (n(17) > 0.95 ? 6e6 : 0);
    case "disk.busy": return clamp(2 + 10 * day + iowait * 1.5, 0, 100);
    case "procs": return 2 + Math.round(3 * n(18));
    case "fs.total": return h.mounts[label]?.[0] ?? null;
    case "fs.used": {
      const m = h.mounts[label];
      if (!m) return null;
      return m[0] * m[1] + (m[2] ?? 0) * (t - now) + (m[2] ? 0 : 20e6 * (rnd(Math.floor(t / 3600)) - 0.5));
    }
    default: return null;
  }
}

function labelsFor(name) {
  if (name === "net.rx" || name === "net.tx") return ["", "eth0", "brpanel"];
  if (name === "disk.read" || name === "disk.write") return ["", "vda"];
  return [""];
}

function appValue(a, name, t) {
  const day = wave(t, 86400, -14 * 3600);
  const n = (k) => rnd(Math.floor(t / 15) * 17 + a.seed * 5 + k);
  const cpu = clamp(a.cpu * (0.5 + 0.7 * day) + 0.25 * a.cpu * n(1), 0, 300);
  switch (name) {
    case "cpu": return cpu;
    case "cpu.throttled": return a.limit && cpu > 40 ? clamp((cpu - 35) * 0.6 * n(2) * 2, 0, 90) : 0;
    case "mem.used": return a.mem * (0.85 + 0.12 * wave(t, 21600, a.seed * 100) + 0.02 * n(3));
    case "mem.limit": return a.limit || null;
    case "io.read": return 20e3 * n(4);
    case "io.write": return 80e3 + 120e3 * day * n(5);
    case "net.rx": return a.kind === "app" ? 40e3 + 200e3 * day * n(6) : null;
    case "net.tx": return a.kind === "app" ? 90e3 + 500e3 * day * n(7) : null;
    case "pids": return 8 + Math.round(6 * n(8));
    default: return null;
  }
}

function points(now, range, from, to, fn) {
  const r = from && to ? "x" : range;
  const span = from && to ? to - from : RANGE[range] ?? 3600;
  const step = from && to ? (span <= 3600 * 2 ? 15 : span <= 86400 ? 60 : 300) : STEP[r] ?? 60;
  const t1 = to ?? now;
  const t0 = from ?? t1 - span;
  const out = [];
  for (let t = Math.ceil(t0 / step) * step; t <= t1; t += step) {
    const v = fn(t);
    if (v === null || v === undefined) continue;
    out.push([t, +v.toFixed(4), +(v * (1.05 + 0.1 * rnd(t))).toFixed(4)]);
  }
  return { points: out, from: t0, to: t1, step };
}

function unitOf(name) {
  if (/^(mem|swap|fs)\./.test(name) && !name.startsWith("mem.limit") || name === "mem.limit") return "bytes";
  if (/^(net|disk\.(read|write)|io)\./.test(name)) return "bytes/s";
  if (/^(load|pids|procs|cpu\.cores)/.test(name)) return "count";
  return "%";
}

export function metricsResponse(url, now = Math.floor(Date.now() / 1000)) {
  const q = url.searchParams;
  const target = q.get("target") ?? "";
  const names = (q.get("names") ?? "").split(",").filter(Boolean);
  const range = q.get("range") ?? "1h";
  const from = q.get("from") ? +q.get("from") : undefined;
  const to = q.get("to") ? +q.get("to") : undefined;
  const series = [];
  let meta = { from: now - 3600, to: now, step: 15 };
  const host = hosts.find((h) => h.id === target);
  const app = apps.find((a) => a.id === target);
  for (const name of names) {
    const labels = host ? (name.startsWith("fs.") ? Object.keys(host.mounts) : labelsFor(name)) : [""];
    for (const label of labels) {
      const pts = points(now, range, from, to, (t) => {
        if (host?.seed === 2 && outage(t, now)) return null;
        const v = host ? hostValue(host, name, label, t, now) : app ? appValue(app, name, t) : null;
        return v;
      });
      meta = { from: pts.from, to: pts.to, step: pts.step };
      if (pts.points.length === 0) continue;
      series.push({ name, label, unit: unitOf(name), points: pts.points });
    }
  }
  return { target, ...meta, series };
}

export function compareResponse(url, now = Math.floor(Date.now() / 1000)) {
  const q = url.searchParams;
  const kind = q.get("kind") ?? "host";
  const name = q.get("name") ?? "cpu.used";
  const server = q.get("server");
  const range = q.get("range") ?? "1h";
  const from = q.get("from") ? +q.get("from") : undefined;
  const to = q.get("to") ? +q.get("to") : undefined;
  const list = kind === "host" ? hosts : apps.filter((a) => a.kind === kind && (!server || a.server === server));
  const label = name.startsWith("fs.") ? "/" : (q.get("label") ?? "");
  let meta = { from: now - 3600, to: now, step: 15 };
  const series = list.map((x) => {
    const pts = points(now, range, from, to, (t) => {
      if (kind === "host" && x.seed === 2 && outage(t, now)) return null;
      return kind === "host" ? hostValue(x, name, label, t, now) : appValue(x, name, t);
    });
    meta = { from: pts.from, to: pts.to, step: pts.step };
    return { target: x.id, name: x.name, points: pts.points };
  });
  return { ...meta, unit: unitOf(name), series };
}

export function targetsResponse(now = Math.floor(Date.now() / 1000)) {
  const t = [];
  for (const h of hosts) {
    const v = (n, l = "") => hostValue(h, n, l, now, now);
    const used = v("mem.used");
    t.push({
      id: h.id, kind: "host", name: h.name, server: h.server, online: h.online,
      now: {
        "cpu.used": v("cpu.used"), "cpu.steal": v("cpu.steal"), "cpu.iowait": v("cpu.iowait"), "mem.used": used, "mem.total": h.mem,
        "fs.used": v("fs.used", "/"), "fs.total": v("fs.total", "/"), "net.rx": v("net.rx"), "net.tx": v("net.tx"),
        "load.percore": v("load.5") / h.cores, uptime: 86400 * (h.seed === 2 ? 3 : 19) + 5000,
        "containers.total": h.seed === 3 ? 4 : h.seed === 1 ? 15 : 8, "containers.unhealthy": h.seed === 2 ? 1 : 0, "containers.nohealth": h.seed === 1 ? 2 : 0, "containers.restarted1h": h.seed === 2 ? 2 : 0,
      },
    });
  }
  for (const a of apps) {
    t.push({ id: a.id, kind: a.kind, name: a.name, server: a.server, online: true, now: { cpu: appValue(a, "cpu", now), "mem.used": appValue(a, "mem.used", now), "mem.limit": a.limit || undefined } });
  }
  return { targets: t };
}

const ago = (s, now = Math.floor(Date.now() / 1000)) => now - s;
export function alertsResponse(now = Math.floor(Date.now() / 1000)) {
  return {
    active: [
      { id: 1, rule_id: 2, rule_name: "Roubo de CPU alto", severity: "critical", target: "host:web-02", metric: "cpu.steal", value: 12.4, threshold: 10, started: ago(2400, now), resolved: null, message: "O provedor está dando 12% do processador de web-02 a outra VPS (limite 10%)." },
      { id: 2, rule_id: 6, rule_name: "Disco cheio (aviso)", severity: "warn", target: "host:web-02", metric: "fs.used", label: "/data", value: 86, threshold: 85, started: ago(7200, now), resolved: null, message: "/data está 86% cheio em web-02." },
    ],
    history: [
      { id: 3, rule_id: 1, rule_name: "Processador alto", severity: "warn", target: "host:local", metric: "cpu.used", value: 93, threshold: 90, started: ago(86400 + 3600, now), resolved: ago(86400, now), message: "Processador em 93% por 5 minutos." },
      { id: 4, rule_id: 12, rule_name: "Projeto reiniciando", severity: "critical", target: "app:n8n", metric: "restarts", value: 4, threshold: 3, started: ago(3 * 86400, now), resolved: ago(3 * 86400 - 1500, now), message: "n8n reiniciou 4 vezes em 10 minutos." },
      { id: 5, rule_id: 2, rule_name: "Roubo de CPU alto", severity: "critical", target: "host:web-02", metric: "cpu.steal", value: 14, threshold: 10, started: ago(5 * 86400, now), resolved: ago(5 * 86400 - 3600, now), message: "Roubo de CPU em 14%." },
    ],
  };
}

export const rules = [
  { id: 1, name: "Processador alto", kind: "threshold", target_kind: "host", target: "", metric: "cpu.used", op: ">", threshold: 90, for_seconds: 300, severity: "warn", channels: [], enabled: true, builtin: true },
  { id: 2, name: "Roubo de CPU alto", kind: "threshold", target_kind: "host", target: "", metric: "cpu.steal", op: ">", threshold: 10, for_seconds: 300, severity: "critical", channels: [], enabled: true, builtin: true },
  { id: 3, name: "Espera de disco alta", kind: "threshold", target_kind: "host", target: "", metric: "cpu.iowait", op: ">", threshold: 30, for_seconds: 600, severity: "warn", channels: [], enabled: true, builtin: true },
  { id: 4, name: "Pouca memória disponível", kind: "threshold", target_kind: "host", target: "", metric: "mem.available", op: "<", threshold: 10, for_seconds: 300, severity: "warn", channels: [], enabled: true, builtin: true },
  { id: 5, name: "Swap em uso", kind: "threshold", target_kind: "host", target: "", metric: "swap.used", op: ">", threshold: 50, for_seconds: 600, severity: "warn", channels: [], enabled: false, builtin: true },
  { id: 6, name: "Disco cheio (aviso)", kind: "threshold", target_kind: "host", target: "", metric: "fs.used", op: ">", threshold: 85, for_seconds: 0, severity: "warn", channels: [], enabled: true, builtin: true },
  { id: 7, name: "Disco cheio (crítico)", kind: "threshold", target_kind: "host", target: "", metric: "fs.used", op: ">", threshold: 95, for_seconds: 0, severity: "critical", channels: [], enabled: true, builtin: true },
  { id: 8, name: "Disco enche em breve", kind: "disk_fill", target_kind: "host", target: "", metric: "fs.used", op: ">", threshold: 48, for_seconds: 0, severity: "warn", channels: [], enabled: true, builtin: true },
  { id: 9, name: "Pressão de memória", kind: "threshold", target_kind: "host", target: "", metric: "psi.mem.full", op: ">", threshold: 10, for_seconds: 300, severity: "warn", channels: [], enabled: true, builtin: true },
  { id: 10, name: "Servidor sem contato", kind: "offline", target_kind: "host", target: "", metric: "", op: ">", threshold: 3, for_seconds: 180, severity: "critical", channels: [], enabled: true, builtin: true },
  { id: 11, name: "Certificado perto de vencer", kind: "cert", target_kind: "app", target: "", metric: "", op: "<", threshold: 14, for_seconds: 0, severity: "warn", channels: [], enabled: true, builtin: true },
  { id: 12, name: "Projeto reiniciando", kind: "restart_loop", target_kind: "app", target: "", metric: "restarts", op: ">", threshold: 3, for_seconds: 600, severity: "critical", channels: [], enabled: true, builtin: true },
  { id: 13, name: "Projeto sem memória (OOM)", kind: "oom", target_kind: "app", target: "", metric: "", op: ">", threshold: 0, for_seconds: 0, severity: "critical", channels: [], enabled: true, builtin: true },
  { id: 14, name: "Memória perto do limite", kind: "threshold", target_kind: "app", target: "", metric: "mem.used", op: ">", threshold: 90, for_seconds: 300, severity: "warn", channels: [], enabled: true, builtin: true },
  { id: 15, name: "Loja lenta (processador)", kind: "threshold", target_kind: "app", target: "app:loja", metric: "cpu", op: ">", threshold: 80, for_seconds: 600, severity: "warn", channels: [1], enabled: true, builtin: false },
];

export const channels = [
  { id: 1, name: "equipe-email", kind: "email", target: "equipe@exemplo.com", topics: [], apps: [], enabled: true },
  { id: 2, name: "telegram-dono", kind: "telegram", target: "@exemplo", topics: [], apps: [], enabled: true },
];

export const appDetail = {
  name: "loja", state: "active", status: "running", kind: "app", runtime: "systemd", repo: "https://github.com/exemplo/loja.git", branch: "main", port: 3000,
  root_dir: "", watch_paths: "", build_cmd: "npm run build", start_cmd: "npm start", auto_deploy: true, memory_mb: 512, cpu_percent: 0, rate_limit: 0,
  monorepo: false, auth_users: [], maintenance: false, upload_mb: 1, read_timeout: 60, replicas: 1,
  autoscale: { enabled: false, min: 1, max: 1, cpu: 70, mem: 70, out_cd: 0, in_cd: 0 }, badge: "Node", ssl: true, address: "loja.exemplo.com", auto_address: false,
  service: { state: "active", restarts: 1, uptime: 86400 * 3 }, env_keys: [], access: [], logins: [], db_vars: [], mounts: [], volume_backups: [], volume_schedule: "off",
  backup_target: "", targets: [], site_domains: [], releases: [], hook_on: false, hook_base: "", tasks: [], last_deploy: new Date(Date.now() - 3600e3).toISOString(),
};

/** installMonitoringMock answers the monitoring routes of a Playwright page. `extra` can add app detail. */
export async function installMonitoringMock(page, opts = {}) {
  const json = (route, body, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  await page.route(/\/api\/v1\/metrics\/targets/, (r) => json(r, targetsResponse()));
  await page.route(/\/api\/v1\/metrics\/compare/, (r) => json(r, compareResponse(new URL(r.request().url()))));
  await page.route(/\/api\/v1\/metrics\?/, (r) => json(r, metricsResponse(new URL(r.request().url()))));
  await page.route(/\/api\/v1\/alerts\/rules/, (r) => json(r, { rules }));
  await page.route(/\/api\/v1\/alerts$/, (r) => json(r, alertsResponse()));
  await page.route(/\/alerts\/rules(\/.*)?$/, (r) => (r.request().method() === "POST" ? json(r, { ok: true, message: "Salvo." }) : r.fallback()));
  await page.route(/\/api\/notify$/, (r) => (r.request().method() === "GET" ? json(r, channels) : r.fallback()));
  if (opts.app !== false) {
    await page.route(/\/api\/v1\/apps\/loja$/, (r) => json(r, appDetail));
  }
}
