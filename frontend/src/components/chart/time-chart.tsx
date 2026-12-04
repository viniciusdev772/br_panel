"use client";

import { useCallback, useEffect, useId, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { derivedPct, fmt, nearest, when, yTicks, type SeriesPoint, type Unit } from "@/lib/metrics";
import { drawBase, drawOverlay, prepare, xOf, type Band, type DrawLine, type Layout, type Marker, type Palette, type Run, type Scene } from "./draw";
import { bandsFor, useMonitor, type CursorStore } from "./monitor";

/** ChartLine describes one series of a chart: which metric, how it is named and which theme color it uses. */
export type ChartLine = {
  name: string;
  label?: string;
  title: string;
  /** a CSS variable of the theme, e.g. "--chart-2" or "--danger" */
  color: string;
  /** stacked series pile up (CPU by type); the others are plain lines */
  stacked?: boolean;
  dashed?: boolean;
};

export type MetricChartProps = {
  title: string;
  help?: ReactNode;
  unit: Unit;
  lines: ChartLine[];
  /** fixed top of the Y axis, or the name of a metric whose latest value is the top (e.g. "mem.total") */
  yMax?: number | { metric: string };
  /** smallest top of the axis while the data is small (so a 2% CPU does not fill the chart) */
  yFloor?: number;
  /** never go above this top (100 for a percentage of the whole machine) */
  yCap?: number;
  /** horizontal reference lines taken from the latest value of a metric (the memory limit) */
  limit?: { metric: string; title: string };
  /** the alert rule threshold for these metrics, when there is an enabled rule */
  alertMetric?: string;
  height?: number;
  empty?: ReactNode;
};

function useThemeVersion(): number {
  const [v, setV] = useState(0);
  useEffect(() => {
    const bump = () => setV((x) => x + 1);
    const mo = new MutationObserver(bump);
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["class", "data-theme", "style"] });
    const mq = window.matchMedia("(prefers-color-scheme: dark)");
    mq.addEventListener("change", bump);
    return () => {
      mo.disconnect();
      mq.removeEventListener("change", bump);
    };
  }, []);
  return v;
}

function useCursor(store: CursorStore): number | null {
  return useSyncExternalStore(store.subscribe, store.snapshot, () => null);
}

type Model = {
  scene: Scene;
  /** primary timeline for snapping the cursor */
  stamps: number[];
  lookup: { line: ChartLine; points: SeriesPoint[]; stackTop?: Map<number, number> }[];
  any: boolean;
};

const hiddenKey = (l: ChartLine) => `${l.name}|${l.label ?? ""}`;

export function MetricChart(p: MetricChartProps) {
  const mon = useMonitor();
  const id = useId();
  const [hidden, setHidden] = useState<Set<string>>(new Set());
  const [size, setSize] = useState({ w: 0 });
  const theme = useThemeVersion();
  const h = p.height ?? 200;
  const wrap = useRef<HTMLDivElement>(null);
  const base = useRef<HTMLCanvasElement>(null);
  const over = useRef<HTMLCanvasElement>(null);
  const layout = useRef<Layout | null>(null);
  const pal = useRef<Palette | null>(null);
  const colors = useRef<Record<string, string>>({});
  const sel = useRef<[number, number] | null>(null);
  const dragging = useRef(false);

  useEffect(() => {
    const el = wrap.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setSize({ w: Math.floor(el.clientWidth) }));
    ro.observe(el);
    setSize({ w: Math.floor(el.clientWidth) });
    return () => ro.disconnect();
  }, []);

  const latest = (metric: string): number | undefined => {
    const s = mon.get(metric);
    return s && s.points.length ? s.points[s.points.length - 1][1] : undefined;
  };
  const topFixed = typeof p.yMax === "number" ? p.yMax : p.yMax ? latest(p.yMax.metric) : undefined;
  const limitV = p.limit ? latest(p.limit.metric) : undefined;
  // On a chart in bytes the rule is the percentage metric of the same thing (mem.avail_pct for mem.available…).
  const ruleMetric = p.alertMetric && p.unit === "bytes" ? (derivedPct[p.alertMetric] ?? p.alertMetric) : p.alertMetric;
  const rule = ruleMetric ? mon.rules.find((r) => r.metric === ruleMetric && r.kind === "threshold") : undefined;
  const metrics = useMemo(() => [...new Set(p.lines.map((l) => l.name))], [p.lines]);
  const bands: Band[] = bandsFor(mon, p.alertMetric ? [p.alertMetric, ruleMetric ?? "", ...metrics] : metrics);

  const model = useMemo<Model>(() => {
    const gap = Math.max(mon.step * 2.5, 20);
    const vis = p.lines.filter((l) => !hidden.has(hiddenKey(l)));
    const inView = (pts: SeriesPoint[]) => pts.filter((q) => q[0] >= mon.from - mon.step && q[0] <= mon.to + mon.step);
    const lookup: Model["lookup"] = [];
    const draw: DrawLine[] = [];
    let max = 0;
    let any = false;

    // stacked: align on the union of timestamps; a stretch where every layer is missing is a gap
    const st = vis.filter((l) => l.stacked);
    if (st.length) {
      const data = st.map((l) => ({ l, pts: inView(mon.get(l.name, l.label)?.points ?? []) }));
      const stamps = [...new Set(data.flatMap((d) => d.pts.map((q) => q[0])))].sort((a, b) => a - b);
      const maps = data.map((d) => new Map(d.pts.map((q) => [q[0], q[1]])));
      const cum = stamps.map(() => 0);
      const miss = stamps.map((t) => maps.every((m) => !m.has(t)));
      data.forEach((d, k) => {
        const runs: Run[] = [];
        let cur: Run | null = null;
        stamps.forEach((t, i) => {
          if (miss[i]) {
            cur = null;
            return;
          }
          const v = maps[k].get(t);
          const baseV = cum[i];
          cum[i] += v ?? 0;
          if (!cur || t - stamps[i - 1] > gap) runs.push((cur = []));
          cur.push({ t, v: cum[i], base: baseV });
          max = Math.max(max, cum[i]);
          any = true;
        });
        draw.push({ color: d.l.color, stacked: true, dashed: false, runs });
        lookup.push({ line: d.l, points: d.pts });
      });
    }
    for (const l of vis.filter((x) => !x.stacked)) {
      const pts = inView(mon.get(l.name, l.label)?.points ?? []);
      const runs: Run[] = [];
      let cur: Run | null = null;
      pts.forEach((q, i) => {
        if (!cur || q[0] - pts[i - 1][0] > gap) runs.push((cur = []));
        cur.push({ t: q[0], v: q[1] });
        max = Math.max(max, q[1]);
        any = true;
      });
      draw.push({ color: l.color, stacked: false, dashed: !!l.dashed, runs });
      lookup.push({ line: l, points: pts });
    }

    const markers: Marker[] = [];
    if (limitV != null && p.limit) {
      markers.push({ value: limitV, title: p.limit.title, tone: "muted" });
      max = Math.max(max, limitV);
    }
    if (rule && any) {
      // A rule on memory, swap or disk is a percentage; on a chart in bytes it is that share of the limit or total.
      const ref = limitV ?? topFixed;
      const v = p.unit === "bytes" ? (ref ? (ref * rule.threshold) / 100 : null) : rule.threshold;
      if (v != null && v <= max * 2.5) {
        markers.push({ value: v, title: `Alerta: ${rule.name}`, tone: "danger" });
        max = Math.max(max, v);
      }
    }
    let top: number;
    if (topFixed && topFixed > 0) top = yTicks(topFixed, p.unit).top;
    else {
      top = yTicks(Math.max(max * 1.08, p.yFloor ?? 0), p.unit).top;
      if (p.yCap) top = Math.min(top, p.yCap);
    }
    const stampsAll = [...new Set(lookup.flatMap((x) => x.points.map((q) => q[0])))].sort((a, b) => a - b);
    return { scene: { unit: p.unit, from: mon.from, to: mon.to, top, lines: draw, bands, markers }, stamps: stampsAll, lookup, any };
    // bands is recomputed every render but only changes with the data it is built from
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mon.from, mon.to, mon.step, mon.get, hidden, p.lines, p.unit, p.yFloor, p.yCap, topFixed, limitV, rule, JSON.stringify(bands)]);

  const readPalette = useCallback((): Palette => {
    const el = wrap.current!;
    const cs = getComputedStyle(el);
    const v = (n: string) => cs.getPropertyValue(n).trim() || cs.color;
    colors.current = Object.fromEntries(p.lines.map((l) => [l.color, v(l.color)]));
    return { grid: v("--separator"), text: v("--muted"), danger: v("--danger"), warning: v("--warning"), accent: v("--accent"), font: `11px ${cs.fontFamily}` };
  }, [p.lines]);

  // base canvas: data, axes, bands
  useEffect(() => {
    const cv = base.current;
    const ov = over.current;
    if (!cv || !ov || size.w < 40) return;
    const dpr = window.devicePixelRatio || 1;
    for (const c of [cv, ov]) {
      c.width = Math.round(size.w * dpr);
      c.height = Math.round(h * dpr);
    }
    const palette = readPalette();
    pal.current = palette;
    const c = cv.getContext("2d")!;
    c.setTransform(dpr, 0, 0, dpr, 0, 0);
    ov.getContext("2d")!.setTransform(dpr, 0, 0, dpr, 0, 0);
    const scene: Scene = { ...model.scene, lines: model.scene.lines.map((ln): DrawLine => ({ ...ln, color: colors.current[ln.color] ?? ln.color })) };
    const l = prepare(c, size.w, h, scene, palette);
    layout.current = l;
    drawBase(c, l, scene, palette);
    paintOverlay();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [model, size.w, h, theme, readPalette]);

  const valueAt = useCallback(
    (ts: number) => {
      const tol = Math.max(mon.step * 1.6, 20);
      return model.lookup.map((x) => {
        const i = nearest(x.points, ts);
        const pt = i >= 0 && Math.abs(x.points[i][0] - ts) <= tol ? x.points[i] : null;
        return { line: x.line, avg: pt ? pt[1] : null, max: pt ? pt[2] : null };
      });
    },
    [model, mon.step],
  );

  const paintOverlay = useCallback(() => {
    const ov = over.current;
    const l = layout.current;
    const pl = pal.current;
    if (!ov || !l || !pl) return;
    const c = ov.getContext("2d")!;
    const ts = mon.store.ts;
    let cursor = null;
    if (ts != null) {
      // dots sit on the line (or on the top of the stack)
      const stackedTop = model.scene.lines.filter((x) => x.stacked);
      const dots = valueAt(ts)
        .map((x, i) => {
          if (x.avg == null) return null;
          let v = x.avg;
          if (x.line.stacked) {
            const run = stackedTop[i]?.runs.find((r) => r.some((q) => q.t === nearestT(r, ts)));
            const q = run?.find((q) => q.t === nearestT(run, ts));
            v = q ? q.v : v;
          }
          return { v, color: colors.current[x.line.color] ?? pl.text };
        })
        .filter((d): d is { v: number; color: string } => d !== null);
      cursor = { t: ts, dots };
    }
    drawOverlay(c, l, cursor, sel.current, pl);
  }, [mon.store, model, valueAt]);

  useEffect(() => {
    paintOverlay();
    return mon.store.subscribe(paintOverlay);
  }, [mon.store, paintOverlay]);

  // --- pointer: crosshair, drag to zoom, double click to go back ---
  const tsAt = (clientX: number) => {
    const l = layout.current;
    const r = wrap.current?.getBoundingClientRect();
    if (!l || !r) return null;
    const x = clientX - r.left;
    return { x, t: l.from + ((x - l.L) / l.pw) * (l.to - l.from), inside: x >= l.L && x <= l.L + l.pw };
  };
  const snap = (t: number) => {
    const s = model.stamps;
    if (!s.length) return null;
    const pts = s.map((x) => [x, 0, 0] as SeriesPoint);
    return s[nearest(pts, t)];
  };
  const onMove = (e: React.PointerEvent) => {
    const a = tsAt(e.clientX);
    if (!a) return;
    if (dragging.current && sel.current) {
      sel.current = [sel.current[0], a.x];
      mon.store.set(null, null);
      paintOverlay();
      return;
    }
    if (!a.inside) return mon.store.set(null, null);
    const t = snap(a.t);
    mon.store.set(t, id);
  };
  const onDown = (e: React.PointerEvent) => {
    if (e.pointerType !== "mouse" || e.button !== 0) return;
    const a = tsAt(e.clientX);
    if (!a || !a.inside) return;
    dragging.current = true;
    sel.current = [a.x, a.x];
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
  };
  const onUp = (e: React.PointerEvent) => {
    if (!dragging.current) return;
    dragging.current = false;
    const s = sel.current;
    sel.current = null;
    const l = layout.current;
    if (s && l && Math.abs(s[1] - s[0]) > 8) {
      const t0 = l.from + ((Math.min(s[0], s[1]) - l.L) / l.pw) * (l.to - l.from);
      const t1 = l.from + ((Math.max(s[0], s[1]) - l.L) / l.pw) * (l.to - l.from);
      if (t1 - t0 >= mon.step * 4) mon.setZoom({ from: Math.max(l.from, t0), to: Math.min(l.to, t1) });
    }
    paintOverlay();
    onMove(e);
  };
  const onKey = (e: React.KeyboardEvent) => {
    if (e.key === "Escape") return mon.store.set(null, null);
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    e.preventDefault();
    const s = model.stamps;
    if (!s.length) return;
    const cur = mon.store.ts ?? s[s.length - 1];
    const i = nearest(s.map((x) => [x, 0, 0] as SeriesPoint), cur) + (e.key === "ArrowLeft" ? -1 : 1);
    mon.store.set(s[Math.max(0, Math.min(s.length - 1, i))], id);
  };

  const cursorTs = useCursor(mon.store);
  const rows = cursorTs != null ? valueAt(cursorTs) : null;
  const fresh = (() => {
    // "now" values for the legend: the last sample, only while the data is recent
    return model.lookup.map((x) => {
      const last = x.points[x.points.length - 1];
      const ok = last && mon.to - last[0] <= Math.max(mon.step * 3, 60);
      return { line: x.line, avg: ok ? last[1] : null, max: ok ? last[2] : null };
    });
  })();
  const shown = rows ?? fresh;
  const hovering = mon.store.source === id && cursorTs != null && layout.current;
  const x = hovering ? xOf(layout.current!, cursorTs!) : 0;
  const flip = hovering && layout.current ? x > layout.current.L + layout.current.pw * 0.55 : false;

  const summary = shown.map((r) => `${r.line.title} ${fmt(r.avg, p.unit)}`).join(", ");

  return (
    <section className="min-w-0 rounded-[14px] border border-border bg-surface p-4" aria-label={p.title}>
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <h3 className="text-[15px] leading-[22px] font-semibold">{p.title}</h3>
        {mon.zoom && <span className="text-[12px] text-muted">Ampliado: dê dois cliques no gráfico para voltar.</span>}
      </div>
      {p.help && <p className="mt-0.5 max-w-[720px] text-[13px] leading-[19px] text-muted">{p.help}</p>}

      <ul className="mt-3 flex max-h-[84px] flex-wrap gap-x-4 gap-y-1 overflow-y-auto pr-1" aria-label="Legenda" tabIndex={p.lines.length > 8 ? 0 : undefined}>
        {p.lines.map((l, i) => {
          const off = hidden.has(hiddenKey(l));
          const row = shown.find((r) => r.line === l);
          return (
            <li key={hiddenKey(l) + i}>
              <button
                type="button"
                aria-pressed={!off}
                title={off ? "Mostrar no gráfico" : "Esconder do gráfico"}
                onClick={() =>
                  setHidden((o) => {
                    const n = new Set(o);
                    if (n.has(hiddenKey(l))) n.delete(hiddenKey(l));
                    else n.add(hiddenKey(l));
                    return n;
                  })
                }
                className={`inline-flex cursor-pointer items-center gap-1.5 rounded-[6px] px-1 py-0.5 text-[13px] hover:bg-default ${off ? "opacity-45" : ""}`}
              >
                <span aria-hidden="true" className="inline-block h-[3px] w-4 rounded-full" style={{ background: `var(${l.color})` }} />
                <span className={off ? "line-through" : ""}>{l.title}</span>
                {!off && row && <span className="num text-muted">{fmt(row.avg, p.unit)}</span>}
              </button>
            </li>
          );
        })}
      </ul>

      <div
        ref={wrap}
        tabIndex={0}
        onKeyDown={onKey}
        onPointerMove={onMove}
        onPointerDown={onDown}
        onPointerUp={onUp}
        onPointerCancel={() => {
          dragging.current = false;
          sel.current = null;
        }}
        onPointerLeave={(e) => e.pointerType === "mouse" && !dragging.current && mon.store.set(null, null)}
        onDoubleClick={() => mon.setZoom(null)}
        className="relative mt-2 w-full touch-pan-y rounded-[8px] select-none focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus"
        style={{ height: h, cursor: mon.zoom ? "zoom-out" : "crosshair" }}
        role="img"
        aria-label={`${p.title}: ${summary}. Use as setas para percorrer o gráfico.`}
      >
        <canvas ref={base} className="absolute inset-0" style={{ width: "100%", height: h }} />
        <canvas ref={over} className="pointer-events-none absolute inset-0" style={{ width: "100%", height: h }} />
        {!mon.ready ? (
          <div className="absolute inset-0 animate-pulse rounded-[8px] bg-surface-secondary motion-reduce:animate-none" aria-hidden="true" />
        ) : !model.any ? (
          <div className="absolute inset-0 flex items-center justify-center rounded-[8px] bg-surface-secondary px-4 text-center text-[13px] text-muted">
            {mon.failed ? "Não foi possível ler o histórico agora." : (p.empty ?? "Sem dados neste período. O painel anota o uso a cada 15 segundos.")}
          </div>
        ) : null}
        {hovering && rows && (
          <div
            className="pointer-events-none absolute top-2 z-10 min-w-[170px] max-w-[260px] rounded-[10px] border border-border bg-overlay px-3 py-2 text-[12px] shadow-[var(--overlay-shadow)]"
            style={flip ? { right: layout.current!.w - x + 12 } : { left: x + 12 }}
          >
            <p className="num mb-1 font-semibold">{when(cursorTs!, mon.step < 60)}</p>
            <ul className="flex flex-col gap-0.5">
              {(rows.length > 8 ? [...rows].sort((a, b) => (b.avg ?? -1) - (a.avg ?? -1)).slice(0, 8) : rows).map((r) => (
                <li key={hiddenKey(r.line)} className="flex items-center justify-between gap-3">
                  <span className="inline-flex min-w-0 items-center gap-1.5">
                    <span aria-hidden="true" className="inline-block size-2 shrink-0 rounded-full" style={{ background: `var(${r.line.color})` }} />
                    <span className="truncate">{r.line.title}</span>
                  </span>
                  <span className="num font-medium">{r.avg == null ? "sem dados" : fmt(r.avg, p.unit)}</span>
                </li>
              ))}
            </ul>
            {rows.length > 8 && <p className="mt-1 text-muted">e mais {rows.length - 8} séries (os maiores valores primeiro)</p>}
            {rows.some((r) => r.max != null && r.avg != null && r.max > r.avg * 1.05 + 0.01 && mon.step >= 60) && (
              <p className="num mt-1 text-muted">Pico no intervalo: {fmt(Math.max(...rows.map((r) => r.max ?? 0)), p.unit)}</p>
            )}
          </div>
        )}
      </div>
    </section>
  );
}

function nearestT(run: Run, ts: number): number {
  let best = run[0].t;
  for (const q of run) if (Math.abs(q.t - ts) < Math.abs(best - ts)) best = q.t;
  return best;
}
