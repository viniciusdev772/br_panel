"use client";

import { useState } from "react";
import useSWR from "swr";
import { getJSON } from "@/lib/api";
import { bytes } from "@/lib/format";
import type { MetricPoint, Metrics } from "@/lib/types";

// A small line chart in SVG (no chart library: docs/adr/0009). The colors are the theme's.

const ranges = [
  ["1h", "1 hora"],
  ["6h", "6 horas"],
  ["24h", "24 horas"],
] as const;

const W = 600;
const H = 140;

function niceMax(v: number, floor: number): number {
  const m = Math.max(v * 1.15, floor);
  const p = Math.pow(10, Math.floor(Math.log10(m)));
  return Math.ceil(m / p) * p;
}

/** gapLimit is the distance between two samples (seconds) above which the line is cut. */
function gapLimit(points: MetricPoint[]): number {
  if (points.length < 2) return 60;
  const d = points.slice(1).map((p, i) => p.ts - points[i].ts).sort((a, b) => a - b);
  return Math.max(45, d[Math.floor(d.length / 2)] * 2.5);
}

function Line({ points, from, to, pick, ceil, label, format }: { points: MetricPoint[]; from: number; to: number; pick: (p: MetricPoint) => number; ceil: number; label: string; format: (v: number) => string }) {
  const span = Math.max(1, to - from);
  // A hole (the server did not answer, no samples) breaks the line: it is never drawn as zero.
  const gap = gapLimit(points);
  const runs: (readonly [number, number])[][] = [];
  points.forEach((p, i) => {
    const pt = [((p.ts - from) / span) * W, H - (Math.min(pick(p), ceil) / ceil) * H] as const;
    if (i === 0 || p.ts - points[i - 1].ts > gap) runs.push([pt]);
    else runs[runs.length - 1].push(pt);
  });
  const trace = (r: (readonly [number, number])[]) => r.map(([x, y], i) => `${i ? "L" : "M"}${x.toFixed(1)},${y.toFixed(1)}`).join(" ");
  const line = runs.map(trace).join(" ");
  const area = runs
    .filter((r) => r.length > 1)
    .map((r) => `${trace(r)} L${r[r.length - 1][0].toFixed(1)},${H} L${r[0][0].toFixed(1)},${H} Z`)
    .join(" ");
  // "agora" only means something while samples are still arriving.
  const fresh = points.length > 0 && to - points[points.length - 1].ts <= gap;
  const last = fresh ? pick(points[points.length - 1]) : 0;
  const peak = points.reduce((m, p) => Math.max(m, pick(p)), 0);
  return (
    <figure className="min-w-0">
      <figcaption className="mb-1.5 flex flex-wrap items-baseline justify-between gap-x-3 text-[13px]">
        <span className="font-medium">{label}</span>
        <span className="num text-muted">
          {fresh ? `agora ${format(last)}` : "sem dados agora"} · pico {format(peak)}
        </span>
      </figcaption>
      <div className="relative">
        <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" className="h-[140px] w-full overflow-visible rounded-[10px] bg-surface-secondary" role="img" aria-label={`${label}: ${fresh ? `agora ${format(last)}` : "sem dados agora"}, pico ${format(peak)}`}>
          {[0.25, 0.5, 0.75].map((g) => (
            <line key={g} x1={0} x2={W} y1={H * g} y2={H * g} className="stroke-separator" strokeWidth={1} vectorEffect="non-scaling-stroke" />
          ))}
          {area && <path d={area} className="fill-accent/15" />}
          <path d={line} fill="none" className="stroke-accent" strokeWidth={2} strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />
        </svg>
        <span className="num pointer-events-none absolute top-1 left-2 text-[11px] text-muted">{format(ceil)}</span>
      </div>
    </figure>
  );
}

/** UsageChart shows CPU and memory of a project over 1 h, 6 h or 24 h (GET /apps/{name}/metrics). */
export function UsageChart({ name }: { name: string }) {
  const [range, setRange] = useState<(typeof ranges)[number][0]>("1h");
  const { data, error } = useSWR(`/apps/${encodeURIComponent(name)}/metrics?range=${range}`, getJSON<Metrics>, { refreshInterval: 15000, keepPreviousData: true });
  const pts = data?.points ?? [];

  return (
    <div className="flex flex-col gap-4">
      <div role="group" aria-label="Período do gráfico" className="inline-flex w-fit gap-1 rounded-[10px] bg-default p-1">
        {ranges.map(([id, label]) => (
          <button
            key={id}
            type="button"
            aria-pressed={range === id}
            onClick={() => setRange(id)}
            className={`cursor-pointer rounded-[8px] px-3 py-1.5 text-[13px] font-medium transition-colors ${range === id ? "bg-surface text-foreground shadow-sm" : "text-muted hover:text-foreground"}`}
          >
            {label}
          </button>
        ))}
      </div>
      {error ? (
        <p className="text-[13px] text-muted">Não foi possível ler o histórico agora.</p>
      ) : !data ? (
        <div className="h-[140px] animate-pulse rounded-[10px] bg-surface-secondary motion-reduce:animate-none" />
      ) : pts.length < 2 ? (
        <p className="rounded-[10px] border border-dashed border-border px-4 py-6 text-[13px] text-muted">
          Ainda não há amostras neste período. O projeto precisa estar rodando: o painel anota o uso a cada 15 segundos e guarda por 24 horas.
        </p>
      ) : (
        <div className="grid gap-5 md:grid-cols-2">
          <Line points={pts} from={data.from} to={data.to} pick={(p) => p.cpu} ceil={niceMax(Math.max(...pts.map((p) => p.cpu)), 10)} label="Processador (% de um núcleo)" format={(v) => `${v.toLocaleString("pt-BR", { maximumFractionDigits: v < 10 ? 1 : 0 })}%`} />
          <Line points={pts} from={data.from} to={data.to} pick={(p) => p.mem} ceil={niceMax(Math.max(...pts.map((p) => p.mem)), 64 << 20)} label="Memória" format={bytes} />
        </div>
      )}
    </div>
  );
}
