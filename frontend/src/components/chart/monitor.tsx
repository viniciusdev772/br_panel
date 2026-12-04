"use client";

import { createContext, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import useSWR from "swr";
import { getJSON } from "@/lib/api";
import {
  liveRanges,
  secs,
  type AlertItem,
  type AlertRule,
  type AlertsResponse,
  type MetricsResponse,
  type RangeId,
  type SeriesData,
} from "@/lib/metrics";

/** CursorStore is the shared crosshair: every chart of a page listens to it, nothing re-renders for a mouse move. */
export class CursorStore {
  ts: number | null = null;
  source: string | null = null;
  private subs = new Set<() => void>();
  set(ts: number | null, source: string | null) {
    if (ts === this.ts && source === this.source) return;
    this.ts = ts;
    this.source = source;
    this.subs.forEach((f) => f());
  }
  subscribe = (f: () => void) => {
    this.subs.add(f);
    return () => {
      this.subs.delete(f);
    };
  };
  snapshot = () => this.ts;
}

export type Zoom = { from: number; to: number } | null;

type Ctx = {
  target: string;
  range: RangeId;
  setRange: (r: RangeId) => void;
  zoom: Zoom;
  setZoom: (z: Zoom) => void;
  live: boolean;
  from: number;
  to: number;
  step: number;
  ready: boolean;
  failed: boolean;
  get: (name: string, label?: string) => SeriesData | undefined;
  labels: (name: string) => string[];
  /** every series of the request, in the API's order */
  list: SeriesData[];
  /** display names for compare series (key: target) */
  titles: Record<string, string>;
  store: CursorStore;
  active: AlertItem[];
  recent: AlertItem[];
  rules: AlertRule[];
};

const MonitorCtx = createContext<Ctx | null>(null);

export function useMonitor(): Ctx {
  const c = useContext(MonitorCtx);
  if (!c) throw new Error("useMonitor outside <Monitor>");
  return c;
}

const noRetry = { shouldRetryOnError: false } as const;

/**
 * Monitor loads the series of one target in a single request and shares them, the period, the zoom
 * and the crosshair with the charts below it.
 */
export function Monitor({ target, names, initialRange = "1h", children }: { target: string; names: string[]; initialRange?: RangeId; children: ReactNode }) {
  const [range, setRangeState] = useState<RangeId>(initialRange);
  const [zoom, setZoom] = useState<Zoom>(null);
  const store = useRef(new CursorStore()).current;

  useEffect(() => {
    const saved = window.localStorage.getItem("brp.range");
    if (saved && ["1h", "6h", "24h", "7d", "30d", "1y"].includes(saved)) setRangeState(saved as RangeId);
  }, []);
  const setRange = (r: RangeId) => {
    setRangeState(r);
    setZoom(null);
    try {
      window.localStorage.setItem("brp.range", r);
    } catch {
      // private mode: the choice just is not remembered
    }
  };

  const list = names.join(",");
  const q = `target=${encodeURIComponent(target)}&names=${encodeURIComponent(list)}`;
  const key = !target || names.length === 0 ? null : zoom ? `/api/v1/metrics?${q}&from=${Math.floor(zoom.from)}&to=${Math.ceil(zoom.to)}` : `/api/v1/metrics?${q}&range=${range}`;
  const live = !zoom && liveRanges.includes(range);
  // SWR pauses polling on a hidden tab by itself (refreshWhenHidden is off).
  const { data, error } = useSWR(key, getJSON<MetricsResponse>, { refreshInterval: live ? 15000 : 0, keepPreviousData: true, ...noRetry });
  const alerts = useSWR("/api/v1/alerts", getJSON<AlertsResponse>, { refreshInterval: 30000, ...noRetry });
  const rules = useSWR("/api/v1/alerts/rules", getJSON<{ rules: AlertRule[] | null } | AlertRule[]>, { ...noRetry });

  const value = useMemo<Ctx>(() => {
    const byKey = new Map<string, SeriesData>();
    const labelsOf = new Map<string, string[]>();
    for (const s of data?.series ?? []) {
      byKey.set(`${s.name}|${s.label ?? ""}`, s);
      labelsOf.set(s.name, [...(labelsOf.get(s.name) ?? []), s.label ?? ""]);
    }
    const mine = (a: AlertItem) => a.target === target;
    const ruleList = Array.isArray(rules.data) ? rules.data : (rules.data?.rules ?? []);
    const now = Date.now() / 1000;
    return {
      target,
      range,
      setRange,
      zoom,
      setZoom,
      live,
      from: zoom?.from ?? data?.from ?? now - 3600,
      to: zoom?.to ?? data?.to ?? now,
      step: data?.step ?? 15,
      ready: !!data,
      failed: !!error && !data,
      get: (name, label = "") => byKey.get(`${name}|${label}`),
      labels: (name) => labelsOf.get(name) ?? [],
      list: data?.series ?? [],
      titles: {},
      store,
      active: (alerts.data?.active ?? []).filter(mine),
      recent: (alerts.data?.history ?? []).filter(mine),
      rules: ruleList.filter((r) => r.enabled && r.target_kind === target.split(":")[0] && (!r.target || r.target === target)),
    };
    // setRange only touches state setters and localStorage.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data, error, target, range, zoom, live, alerts.data, rules.data, store]);

  return <MonitorCtx.Provider value={value}>{children}</MonitorCtx.Provider>;
}

type CompareResponse = { from: number; to: number; step: number; unit: SeriesData["unit"]; series: { target: string; name: string; points: SeriesData["points"] }[] | null };

/**
 * Compare draws one series per target (servers, or the containers of one server) for one metric
 * (GET /api/v1/metrics/compare). It shares the period, zoom and crosshair of the Monitor around it.
 */
export function Compare({ kind, server, name, label = "", children }: { kind: "host" | "app" | "db"; server?: string; name: string; label?: string; children: ReactNode }) {
  const parent = useMonitor();
  const q = `kind=${kind}&name=${encodeURIComponent(name)}${server ? `&server=${encodeURIComponent(server)}` : ""}${label ? `&label=${encodeURIComponent(label)}` : ""}`;
  const key = parent.zoom ? `/api/v1/metrics/compare?${q}&from=${Math.floor(parent.zoom.from)}&to=${Math.ceil(parent.zoom.to)}` : `/api/v1/metrics/compare?${q}&range=${parent.range}`;
  const { data, error } = useSWR(key, getJSON<CompareResponse>, { refreshInterval: parent.live ? 15000 : 0, keepPreviousData: true, ...noRetry });
  const value = useMemo<Ctx>(() => {
    const list: SeriesData[] = (data?.series ?? []).map((s) => ({ name: s.target, label: "", unit: data!.unit, points: s.points }));
    const byTarget = new Map(list.map((s) => [s.name, s]));
    const titles = Object.fromEntries((data?.series ?? []).map((s) => [s.target, s.name]));
    return {
      ...parent,
      from: parent.zoom?.from ?? data?.from ?? parent.from,
      to: parent.zoom?.to ?? data?.to ?? parent.to,
      step: data?.step ?? parent.step,
      ready: !!data,
      failed: !!error && !data,
      get: (n) => byTarget.get(n),
      labels: () => [""],
      list,
      titles,
      active: [],
      recent: [],
      rules: [],
    };
  }, [data, error, parent]);
  return <MonitorCtx.Provider value={value}>{children}</MonitorCtx.Provider>;
}

/** bandsFor turns the alerts of a target that concern one of the metrics into shaded stretches of time. */
export function bandsFor(c: Ctx, metrics: string[]): { from: number; to: number; severity: "warn" | "critical" }[] {
  const now = Date.now() / 1000;
  return [...c.active, ...c.recent]
    .filter((a) => metrics.includes(a.metric))
    .map((a) => ({ from: secs(a.started), to: secs(a.resolved) || now, severity: a.severity }))
    .filter((b) => b.to >= c.from && b.from <= c.to);
}
