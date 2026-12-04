"use client";

import { Skeleton } from "@heroui/react";
import { BellRing, WifiOff } from "lucide-react";
import Link from "next/link";
import { useState } from "react";
import useSWR from "swr";
import { MetricChart } from "@/components/chart/time-chart";
import { Compare, Monitor, useMonitor } from "@/components/chart/monitor";
import { compareLines } from "@/components/chart/lines";
import { PeriodPicker } from "@/components/chart/period";
import { Sparkline } from "@/components/chart/sparkline";
import { getJSON } from "@/lib/api";
import { useCombined, useCompare, useSumOf } from "@/lib/fleet";
import { bytes } from "@/lib/format";
import { fmt, type AlertsResponse, type MonitorTarget, type TargetsResponse } from "@/lib/metrics";
import { ActiveAlerts, BarRank } from "./parts";

const hostHref = (t: MonitorTarget) => `/servers/${encodeURIComponent(t.id.replace(/^host:/, ""))}/`;
const hostName = (t: MonitorTarget) => (t.id === "host:local" ? "Este servidor" : t.name);

export default function MonitoringPage() {
  const targets = useSWR("/api/v1/metrics/targets", getJSON<TargetsResponse>, { refreshInterval: 15000 });
  const alerts = useSWR("/api/v1/alerts", getJSON<AlertsResponse>, { refreshInterval: 30000, shouldRetryOnError: false });
  const list = targets.data?.targets ?? [];
  const active = alerts.data?.active ?? [];

  return (
    <Monitor target="" names={[]}>
      <div className="flex flex-col gap-8">
        <header className="flex flex-wrap items-end justify-between gap-4">
          <div>
            <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Monitoramento</h1>
            <p className="mt-1 max-w-[600px] text-muted">Como estão seus servidores e projetos agora e nas últimas semanas. O painel mesmo anota tudo: não precisa instalar mais nada.</p>
          </div>
          <Link href="/monitoring/alerts/" className="inline-flex items-center gap-2 rounded-[10px] bg-default px-3.5 py-2 font-medium no-underline hover:bg-surface-tertiary">
            <BellRing className="size-4" aria-hidden="true" />
            Alertas e regras
          </Link>
        </header>

        <ActiveAlerts alerts={active} loading={!alerts.data && !alerts.error} />

        {!targets.data ? (
          <Skeleton className="h-40 rounded-[14px]" />
        ) : (
          <>
            <PeriodPicker />
            <Fleet hosts={list.filter((t) => t.kind === "host")} workloads={list.filter((t) => t.kind !== "host")} />
            <Servers hosts={list.filter((t) => t.kind === "host")} />
            <Comparison hosts={list.filter((t) => t.kind === "host")} />
            <TopSpenders items={list.filter((t) => t.kind !== "host")} />
          </>
        )}
      </div>
    </Monitor>
  );
}

function num(t: MonitorTarget, k: string): number {
  return t.now?.[k] ?? 0;
}

/** Fleet is the strip at the top: every server together, one number and one tiny line each. */
function Fleet({ hosts, workloads }: { hosts: MonitorTarget[]; workloads: MonitorTarget[] }) {
  const m = useMonitor();
  const online = hosts.filter((h) => h.online);
  const cpu = useCompare("cpu.used", m.range, m.zoom?.from, m.zoom?.to);
  const mem = useCompare("mem.used", m.range, m.zoom?.from, m.zoom?.to);
  const fs = useCompare("fs.used", m.range, m.zoom?.from, m.zoom?.to);
  const rx = useCompare("net.rx", m.range, m.zoom?.from, m.zoom?.to);
  const tx = useCompare("net.tx", m.range, m.zoom?.from, m.zoom?.to);
  const cpuPts = useCombined(cpu, "mean");
  const memPts = useCombined(mem, "sum");
  const fsPts = useCombined(fs, "sum");
  const netPts = useSumOf(rx, tx);

  const avg = (k: string) => (online.length ? online.reduce((s, h) => s + num(h, k), 0) / online.length : 0);
  const sum = (k: string) => online.reduce((s, h) => s + num(h, k), 0);
  const memTotal = sum("mem.total");
  const fsTotal = sum("fs.total");
  const hottest = [...online].sort((a, b) => num(b, "cpu.used") - num(a, "cpu.used"))[0];
  const containers = online.reduce((s, h) => s + num(h, "containers.total"), 0) || workloads.length;
  const frac = hosts.length ? (online.length / hosts.length) * 100 : 0;

  const cell = "min-w-0 rounded-[14px] border border-border bg-surface px-4 py-3.5";
  const label = "text-[13px] text-muted";
  const big = "num mt-1 text-[24px] leading-[30px] font-semibold";
  return (
    <section aria-label="Resumo de todos os servidores" className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-6">
      <div className={cell}>
        <p className={label}>Servidores no ar</p>
        <p className={big}>
          {online.length}
          <span className="text-muted">/{hosts.length}</span>
        </p>
        <div className="mt-3 h-1.5 overflow-hidden rounded-full bg-default" role="meter" aria-label="Servidores no ar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(frac)}>
          <div className={`h-full rounded-full ${frac === 100 ? "bg-accent" : "bg-warning"}`} style={{ width: `${frac}%` }} />
        </div>
        <p className="mt-1.5 text-[12.5px] text-muted">{online.length === hosts.length ? "todos respondem" : `${hosts.length - online.length} sem contato`}</p>
      </div>
      <div className={cell}>
        <p className={label}>Processador</p>
        <p className={big}>{fmt(avg("cpu.used"), "%")}</p>
        <div className="mt-2"><Sparkline points={cpuPts} color="--chart-2" label="Processador de todos os servidores no período" /></div>
      </div>
      <div className={cell}>
        <p className={label}>Memória</p>
        <p className={big}>{fmt(memTotal ? (sum("mem.used") / memTotal) * 100 : 0, "%")}</p>
        <div className="mt-2"><Sparkline points={memPts} color="--chart-4" label="Memória de todos os servidores no período" /></div>
      </div>
      <div className={cell}>
        <p className={label}>Disco</p>
        <p className={big}>{fmt(fsTotal ? (sum("fs.used") / fsTotal) * 100 : 0, "%")}</p>
        <div className="mt-2"><Sparkline points={fsPts} color="--chart-5" label="Disco de todos os servidores no período" /></div>
      </div>
      <div className={cell}>
        <p className={label}>Rede</p>
        <p className={big}>{bytes(sum("net.rx") + sum("net.tx"))}/s</p>
        <div className="mt-2"><Sparkline points={netPts} color="--chart-6" label="Rede de todos os servidores no período" /></div>
      </div>
      <div className={cell}>
        <p className={label}>Contêineres</p>
        <p className={big}>{containers}</p>
        {hottest && (
          <p className="mt-3 text-[12.5px] text-muted">
            mais quente:{" "}
            <a href={hostHref(hottest)} className="font-medium text-foreground hover:underline">
              {hostName(hottest)}
            </a>
            , <span className="num">{fmt(num(hottest, "cpu.used"), "%")}</span>
          </p>
        )}
      </div>
    </section>
  );
}

/** Servers has one card per server; a steal above 5% is shown loud because it is not your code's fault. */
function Servers({ hosts }: { hosts: MonitorTarget[] }) {
  const m = useMonitor();
  const cpu = useCompare("cpu.used", m.range, m.zoom?.from, m.zoom?.to);
  return (
    <section aria-labelledby="servidores" className="flex flex-col gap-3">
      <h2 id="servidores" className="text-[17px] leading-6 font-semibold">
        Servidores
      </h2>
      <ul className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
        {hosts.map((h) => (
          <li key={h.id}>
            <HostCard h={h} points={cpu?.find((s) => s.target === h.id)?.points} />
          </li>
        ))}
      </ul>
    </section>
  );
}

function HostCard({ h, points }: { h: MonitorTarget; points?: [number, number, number][] }) {
  const steal = num(h, "cpu.steal");
  const stealHigh = steal > 5;
  const pts = useCombined(points ? [{ target: h.id, name: h.name, points }] : null, "sum");
  const memPct = num(h, "mem.total") ? (num(h, "mem.used") / num(h, "mem.total")) * 100 : 0;
  const fsPct = num(h, "fs.total") ? (num(h, "fs.used") / num(h, "fs.total")) * 100 : 0;
  return (
    <a href={hostHref(h)} className="block h-full rounded-[14px] border border-border bg-surface p-4 no-underline transition-colors hover:border-accent">
      <div className="flex items-start justify-between gap-3">
        <h3 className="truncate text-[15px] font-semibold">{hostName(h)}</h3>
        {h.online ? (
          <span className="shrink-0 text-[13px] font-medium text-success">No ar</span>
        ) : (
          <span className="inline-flex shrink-0 items-center gap-1.5 text-[13px] font-medium text-warning">
            <WifiOff className="size-4" aria-hidden="true" />
            Sem contato
          </span>
        )}
      </div>
      {h.online ? (
        <>
          <dl className="mt-3 grid grid-cols-3 gap-x-3 gap-y-3">
            <Stat label="Processador" value={fmt(num(h, "cpu.used"), "%")} tone={num(h, "cpu.used") >= 90 ? "bad" : num(h, "cpu.used") >= 75 ? "warn" : undefined} />
            <Stat label="Memória" value={fmt(memPct, "%")} tone={memPct >= 90 ? "bad" : memPct >= 80 ? "warn" : undefined} />
            <Stat label="Disco" value={fmt(fsPct, "%")} tone={fsPct >= 95 ? "bad" : fsPct >= 85 ? "warn" : undefined} />
          </dl>
          <p className="num mt-3 text-[13px] text-muted">
            Rede: ↓ {bytes(num(h, "net.rx"))}/s · ↑ {bytes(num(h, "net.tx"))}/s
          </p>
          {stealHigh && (
            <p className={`mt-2 rounded-[8px] px-2.5 py-1.5 text-[13px] font-medium ${steal > 10 ? "bg-danger/10 text-danger" : "bg-warning/10 text-warning"}`}>
              Roubo de CPU: {fmt(steal, "%")}. O provedor está dando processador seu a outra VPS.
            </p>
          )}
          <div className="mt-3">
            <Sparkline points={pts} color="--chart-2" max={100} label={`Processador de ${hostName(h)} no período`} />
          </div>
        </>
      ) : (
        <p className="mt-3 text-[13px] text-muted">O servidor não responde. Os projetos dele continuam rodando; o painel só não consegue ver o uso.</p>
      )}
    </a>
  );
}

function Stat({ label, value, tone }: { label: string; value: string; tone?: "warn" | "bad" }) {
  return (
    <div className="min-w-0">
      <dt className="text-[12.5px] text-muted">{label}</dt>
      <dd className={`num text-[20px] leading-[26px] font-semibold ${tone === "bad" ? "text-danger" : tone === "warn" ? "text-warning" : ""}`}>{value}</dd>
    </div>
  );
}

/** Comparison puts the servers side by side: bars for now, lines for the period. */
function Comparison({ hosts }: { hosts: MonitorTarget[] }) {
  const online = hosts.filter((h) => h.online);
  if (hosts.length < 2) return null;
  const row = (h: MonitorTarget, k: string, of: string | number, text?: (v: number, of: number) => string) => {
    const total = typeof of === "number" ? of : num(h, of);
    return { name: hostName(h), href: hostHref(h), value: num(h, k), of: total, text: text?.(num(h, k), total) };
  };
  return (
    <section aria-labelledby="comparar" className="flex flex-col gap-3">
      <h2 id="comparar" className="text-[17px] leading-6 font-semibold">
        Comparar servidores
      </h2>
      <div className="grid gap-3 lg:grid-cols-3">
        <BarRank title="Processador agora" rows={online.map((h) => row(h, "cpu.used", 100))} />
        <BarRank title="Memória agora" rows={online.map((h) => row(h, "mem.used", "mem.total"))} />
        <BarRank title="Disco agora" rows={online.map((h) => row(h, "fs.used", "fs.total"))} />
      </div>
      <div className="grid gap-3 lg:grid-cols-2">
        <Compare kind="host" name="cpu.used">
          <Cmp title="Processador por servidor" unit="%" yFloor={10} yCap={100} />
        </Compare>
        <Compare kind="host" name="mem.used">
          <Cmp title="Memória por servidor" unit="bytes" />
        </Compare>
        <Compare kind="host" name="fs.used">
          <Cmp title="Disco por servidor" unit="bytes" />
        </Compare>
        <Compare kind="host" name="net.rx">
          <Cmp title="Rede de entrada por servidor" unit="bytes/s" />
        </Compare>
      </div>
    </section>
  );
}

function Cmp({ title, unit, yFloor, yCap }: { title: string; unit: "%" | "bytes" | "bytes/s"; yFloor?: number; yCap?: number }) {
  const m = useMonitor();
  const lines = compareLines(m);
  return <MetricChart title={title} unit={unit} lines={lines} yFloor={yFloor} yCap={yCap} height={190} />;
}

/** TopSpenders answers "who is using the most right now", for projects and databases. */
function TopSpenders({ items }: { items: MonitorTarget[] }) {
  const [by, setBy] = useState<"cpu" | "mem.used">("cpu");
  const [all, setAll] = useState(false);
  const sorted = [...items].filter((t) => t.online).sort((a, b) => num(b, by) - num(a, by));
  const rows = all ? sorted : sorted.slice(0, 8);
  const maxCpu = Math.max(100, ...sorted.map((t) => num(t, "cpu")));
  return (
    <section aria-labelledby="quem" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 id="quem" className="text-[17px] leading-6 font-semibold">
          Quem está gastando mais agora
        </h2>
        <div role="group" aria-label="Ordenar por" className="inline-flex gap-1 rounded-[10px] bg-default p-1">
          {(
            [
              ["cpu", "Processador"],
              ["mem.used", "Memória"],
            ] as const
          ).map(([id, label]) => (
            <button key={id} type="button" aria-pressed={by === id} onClick={() => setBy(id)} className={`cursor-pointer rounded-[8px] px-3 py-1.5 text-[13px] font-medium ${by === id ? "bg-surface shadow-sm" : "text-muted hover:text-foreground"}`}>
              {label}
            </button>
          ))}
        </div>
      </div>
      {sorted.length === 0 ? (
        <p className="rounded-[14px] border border-dashed border-border px-4 py-5 text-muted">Nenhum projeto ou banco rodando agora.</p>
      ) : (
        <>
          <ul className="divide-y divide-separator rounded-[14px] border border-border bg-surface">
            {rows.map((t) => {
              const limit = num(t, "mem.limit");
              const memMax = limit || Math.max(...sorted.map((x) => num(x, "mem.used")), 1);
              const v = by === "cpu" ? num(t, "cpu") : num(t, "mem.used");
              const href = t.kind === "db" ? `/databases/${encodeURIComponent(t.name)}/` : `/apps/${encodeURIComponent(t.name)}/`;
              return (
                <li key={t.id} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1.5 px-4 py-3 sm:grid-cols-[minmax(0,200px)_1fr_auto]">
                  <div className="min-w-0">
                    <a href={href} className="block truncate font-medium hover:underline">
                      {t.name}
                    </a>
                    <span className="text-[12.5px] text-muted">
                      {t.kind === "db" ? "banco" : "projeto"}
                      {t.server && t.server !== "local" ? ` · ${t.server}` : ""}
                    </span>
                  </div>
                  <span className="num text-right text-[13.5px] sm:order-3 sm:w-[170px]">
                    <span className="font-semibold">{by === "cpu" ? `${fmt(num(t, "cpu"), "%")} de um núcleo` : bytes(num(t, "mem.used"))}</span>
                    <span className="block text-[12.5px] text-muted">{by === "cpu" ? bytes(num(t, "mem.used")) : `${fmt(num(t, "cpu"), "%")} proc.`}</span>
                  </span>
                  <div className="col-span-2 h-1.5 overflow-hidden rounded-full bg-default sm:order-2 sm:col-span-1" role="meter" aria-label={`${t.name}`} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(Math.min(100, (v / (by === "cpu" ? maxCpu : memMax)) * 100))}>
                    <div className="h-full rounded-full bg-accent" style={{ width: `${Math.min(100, (v / (by === "cpu" ? maxCpu : memMax)) * 100)}%` }} />
                  </div>
                </li>
              );
            })}
          </ul>
          {sorted.length > 8 && (
            <button type="button" onClick={() => setAll((x) => !x)} className="w-fit cursor-pointer text-[13.5px] font-medium text-accent hover:underline">
              {all ? "Mostrar só os 8 maiores" : `Mostrar todos (${sorted.length})`}
            </button>
          )}
        </>
      )}
    </section>
  );
}
