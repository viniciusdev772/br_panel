// Types and helpers of the monitoring API (GET /api/v1/metrics, /metrics/targets, /alerts).

import { bytes } from "./format";

export type Unit = "%" | "bytes" | "bytes/s" | "count";

export const ranges = [
  ["1h", "1 h", 3600],
  ["6h", "6 h", 6 * 3600],
  ["24h", "24 h", 24 * 3600],
  ["7d", "7 dias", 7 * 86400],
  ["30d", "30 dias", 30 * 86400],
  ["1y", "1 ano", 365 * 86400],
] as const;
export type RangeId = (typeof ranges)[number][0];
/** liveRanges refresh on their own every 15 s; longer ones change too slowly to matter. */
export const liveRanges: RangeId[] = ["1h", "6h", "24h"];

export type SeriesPoint = [ts: number, avg: number, max: number];
export type SeriesData = { name: string; label: string; unit: Unit; points: SeriesPoint[] };
export type MetricsResponse = { target: string; from: number; to: number; step: number; series: SeriesData[] | null };

export type TargetNow = Record<string, number>;
export type MonitorTarget = { id: string; kind: "host" | "app" | "db"; name: string; server?: string; online: boolean; now?: TargetNow };
/** FleetTotals is the `fleet` object of GET /api/v1/metrics/targets: every server added up by the panel. */
export type FleetTotals = {
  servers_online: number;
  servers_total: number;
  cpu_avg: number | null;
  mem_used: number;
  mem_total: number;
  disk_used: number;
  disk_total: number;
  net_rx: number;
  net_tx: number;
  containers: number;
  hottest: { id: string; name: string; cpu: number } | null;
};
export const emptyFleet: FleetTotals = { servers_online: 0, servers_total: 0, cpu_avg: null, mem_used: 0, mem_total: 0, disk_used: 0, disk_total: 0, net_rx: 0, net_tx: 0, containers: 0, hottest: null };
export type TargetsResponse = { targets: MonitorTarget[] | null; fleet?: FleetTotals };

export type AlertItem = {
  id: number | string;
  rule_id: number | string;
  rule_name: string;
  severity: "warn" | "critical";
  target: string;
  metric: string;
  label?: string;
  value: number;
  threshold: number;
  started: number | string;
  resolved?: number | string | null;
  message: string;
};
export type AlertsResponse = { active: AlertItem[] | null; history: AlertItem[] | null };

export type AlertRule = {
  id: number | string;
  name: string;
  kind: "threshold" | "disk_fill" | "offline" | "cert" | "restart_loop" | "oom";
  target_kind: "host" | "app" | "db";
  target: string;
  metric: string;
  label?: string;
  op: ">" | "<";
  threshold: number;
  for_seconds: number;
  severity: "warn" | "critical";
  channels: number[] | null;
  enabled: boolean;
  builtin: boolean;
};

/** secs reads a timestamp that may come as Unix seconds or as an ISO date. */
export function secs(v: number | string | null | undefined): number {
  if (v == null || v === "") return 0;
  if (typeof v === "number") return v > 1e12 ? v / 1000 : v;
  const t = Date.parse(v);
  return Number.isNaN(t) ? 0 : t / 1000;
}

const nf = (v: number, max: number) => v.toLocaleString("pt-BR", { maximumFractionDigits: max });

/** fmt writes a value with its unit the way the axis, the legend and the tooltip show it. */
export function fmt(v: number | null | undefined, unit: Unit): string {
  if (v == null || Number.isNaN(v)) return "—";
  switch (unit) {
    case "%":
      return `${nf(v, Math.abs(v) < 10 ? 1 : 0)}%`;
    case "bytes":
      return bytes(v);
    case "bytes/s":
      return `${bytes(v)}/s`;
    default:
      return nf(v, Math.abs(v) < 10 ? 1 : 0);
  }
}

/** niceStep rounds a raw step up to 1, 2, 2.5 or 5 times a power of ten. */
function niceStep(raw: number): number {
  const p = Math.pow(10, Math.floor(Math.log10(raw)));
  const f = raw / p;
  return (f <= 1 ? 1 : f <= 2 ? 2 : f <= 5 ? 5 : 10) * p;
}

/** yTicks returns round tick values from 0 to a round maximum >= max (bytes use 1024 steps). */
export function yTicks(max: number, unit: Unit, want = 4): { ticks: number[]; top: number } {
  if (!(max > 0)) max = 1;
  let scale = 1;
  if (unit === "bytes" || unit === "bytes/s") {
    while (max / scale >= 1024 && scale < 1024 ** 5) scale *= 1024;
  }
  const step = niceStep(max / scale / want) * scale;
  const n = Math.ceil(max / step - 1e-9);
  const ticks: number[] = [];
  for (let i = 0; i <= n; i++) ticks.push(i * step);
  return { ticks, top: n * step };
}

const MIN = 60;
const steps = [MIN, 5 * MIN, 10 * MIN, 15 * MIN, 30 * MIN, 3600, 3 * 3600, 6 * 3600, 12 * 3600, 86400, 2 * 86400, 7 * 86400, 14 * 86400, 30 * 86400, 91 * 86400];

/** xTicks returns round clock times inside [from, to], at most about `want` of them. */
export function xTicks(from: number, to: number, want: number): { ts: number; label: string }[] {
  const span = Math.max(1, to - from);
  const step = steps.find((s) => span / s <= want) ?? steps[steps.length - 1];
  const tz = new Date(from * 1000).getTimezoneOffset() * 60;
  const out: { ts: number; label: string }[] = [];
  const first = Math.ceil((from - tz) / step) * step + tz;
  for (let t = first; t <= to; t += step) out.push({ ts: t, label: clock(t, step) });
  return out;
}

const hm = new Intl.DateTimeFormat("pt-BR", { hour: "2-digit", minute: "2-digit" });
const dm = new Intl.DateTimeFormat("pt-BR", { day: "2-digit", month: "2-digit" });
const dmhm = new Intl.DateTimeFormat("pt-BR", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit" });
const my = new Intl.DateTimeFormat("pt-BR", { month: "short", year: "2-digit" });

function clock(ts: number, step: number): string {
  const d = new Date(ts * 1000);
  if (step < 86400) return step >= 6 * 3600 && d.getHours() === 0 ? dm.format(d) : hm.format(d);
  if (step >= 30 * 86400) return my.format(d);
  return dm.format(d);
}

/** when writes the full date and time shown in the tooltip. */
export function when(ts: number, seconds = false): string {
  const d = new Date(ts * 1000);
  return seconds ? `${dmhm.format(d)}:${String(d.getSeconds()).padStart(2, "0")}` : dmhm.format(d);
}

/** nearest finds the index of the point closest to ts in an ascending series (or -1). */
export function nearest(points: SeriesPoint[], ts: number): number {
  let lo = 0;
  let hi = points.length - 1;
  if (hi < 0) return -1;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (points[mid][0] < ts) lo = mid + 1;
    else hi = mid;
  }
  if (lo > 0 && ts - points[lo - 1][0] < points[lo][0] - ts) lo--;
  return lo;
}

/** fillForecast estimates in how many seconds a disk gets full, by a straight line through the points (null: not growing). */
export function fillForecast(points: SeriesPoint[], total: number): number | null {
  const n = points.length;
  if (n < 8 || !(total > 0)) return null;
  let sx = 0, sy = 0, sxx = 0, sxy = 0;
  const t0 = points[0][0];
  for (const [ts, v] of points) {
    const x = ts - t0;
    sx += x;
    sy += v;
    sxx += x * x;
    sxy += x * v;
  }
  const den = n * sxx - sx * sx;
  if (den === 0) return null;
  const slope = (n * sxy - sx * sy) / den; // bytes per second
  const last = points[n - 1][1];
  // Ignore noise: less than 1 MB a day is not growth.
  if (slope * 86400 < 1 << 20) return null;
  const left = total - last;
  return left <= 0 ? 0 : left / slope;
}

/** eta says "em 12 dias" / "em 5 horas" for a number of seconds. */
export function eta(s: number): string {
  if (s < 3600) return "em menos de 1 hora";
  if (s < 86400) return `em ${Math.round(s / 3600)} h`;
  const d = Math.round(s / 86400);
  return d === 1 ? "em 1 dia" : `em ${d} dias`;
}

/** Friendly names of the metrics a person can pick for a rule. */
export type RuleMetric = { id: string; label: string; unit: Unit; hint?: string; op?: ">" | "<" };
const workloadMetrics: RuleMetric[] = [
  { id: "cpu", label: "Processador (% de um núcleo)", unit: "%" },
  { id: "mem.limit_pct", label: "Memória em relação ao limite", unit: "%", hint: "Só vale para quem tem limite de memória." },
  { id: "cpu.throttled", label: "Estrangulado pelo limite", unit: "%" },
];
export const ruleMetrics: Record<"host" | "app" | "db", RuleMetric[]> = {
  host: [
    { id: "cpu.used", label: "Processador usado", unit: "%" },
    { id: "cpu.steal", label: "Roubo de CPU", unit: "%", hint: "Tempo em que o provedor deu o processador a outra VPS." },
    { id: "cpu.iowait", label: "Espera de disco", unit: "%" },
    { id: "mem.avail_pct", label: "Memória disponível", unit: "%", op: "<" },
    { id: "swap.pct", label: "Swap em uso", unit: "%" },
    { id: "fs.pct", label: "Disco usado (cada pasta montada)", unit: "%" },
    { id: "load.5", label: "Carga (média de 5 min)", unit: "count" },
    { id: "psi.mem.full", label: "Pressão de memória", unit: "%" },
    { id: "psi.io.full", label: "Pressão de disco", unit: "%" },
  ],
  app: workloadMetrics,
  db: workloadMetrics,
};

/**
 * The rule metric that is a percentage of a total or a limit, for the chart metric drawn in bytes
 * (memory, swap, disk): the alert line is that share of the chart's total or limit.
 */
export const derivedPct: Record<string, string> = {
  "mem.available": "mem.avail_pct",
  "swap.used": "swap.pct",
  "mem.used": "mem.limit_pct",
  "fs.used": "fs.pct",
};

const metricNames: Record<string, string> = {
  "mem.avail_pct": "Memória disponível",
  "swap.pct": "Swap em uso",
  "fs.pct": "Disco usado",
  "mem.limit_pct": "Memória em relação ao limite",
  "mem.available": "Memória disponível",
  "mem.used": "Memória usada",
  "swap.used": "Swap em uso",
  "fs.used": "Disco usado",
  "cpu.used": "Processador usado",
  "cpu.steal": "Roubo de CPU",
  "cpu.iowait": "Espera de disco",
  "psi.mem.full": "Pressão de memória",
  "psi.io.full": "Pressão de disco",
  cpu: "Processador",
  "cpu.throttled": "Estrangulamento",
  "load.5": "Carga (5 min)",
  "load.1": "Carga (1 min)",
};
const metricUnits: Record<string, Unit> = {
  "net.rx": "bytes/s",
  "net.tx": "bytes/s",
};
export function metricUnit(metric: string): Unit {
  if (metricUnits[metric]) return metricUnits[metric];
  if (metric.startsWith("load.") || metric === "pids" || metric === "restarts") return "count";
  return "%";
}

export function duration(s: number): string {
  if (s % 86400 === 0 && s >= 86400) return `${s / 86400} d`;
  if (s % 3600 === 0 && s >= 3600) return `${s / 3600} h`;
  if (s >= 60) return `${Math.round(s / 60)} min`;
  return `${s} s`;
}

/** describeRule writes the condition of a rule in one plain sentence. */
export function describeRule(r: AlertRule): string {
  const who = r.target ? r.target.replace(/^(host|app|db):/, "") : { host: "qualquer servidor", app: "qualquer serviço", db: "qualquer banco" }[r.target_kind];
  const waits = r.for_seconds > 0 ? ` por ${duration(r.for_seconds)}` : "";
  switch (r.kind) {
    case "disk_fill":
      return `Um disco vai encher em menos de ${r.threshold} horas, pelo ritmo das últimas 24 horas`;
    case "offline":
      return `${who} fica sem contato${waits}`;
    case "cert":
      return `O certificado vence em menos de ${r.threshold} dias`;
    case "restart_loop":
      return `Um serviço reinicia mais de ${r.threshold} vezes${r.for_seconds ? ` em ${duration(r.for_seconds)}` : ""}`;
    case "oom":
      return "Um serviço é encerrado por falta de memória";
    default: {
      const m = ruleMetrics[r.target_kind]?.find((x) => x.id === r.metric);
      const name = m?.label ?? metricNames[r.metric] ?? r.metric;
      const u = metricUnit(r.metric);
      const v = u === "%" ? `${r.threshold}%` : fmt(r.threshold, u);
      return `${name} em ${who} ${r.op === ">" ? "acima de" : "abaixo de"} ${v}${waits}`;
    }
  }
}
