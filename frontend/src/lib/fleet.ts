"use client";

import { useMemo } from "react";
import useSWR from "swr";
import { getJSON } from "./api";
import type { SeriesPoint, Unit } from "./metrics";

export type CompareSeries = { target: string; name: string; points: SeriesPoint[] };
type CompareResponse = { unit: Unit; series: CompareSeries[] | null };

/** useCompare reads one metric of every server (or app) in the same window; used for the fleet strip and the sparklines. */
export function useCompare(name: string, range: string, from?: number, to?: number, kind: "host" | "app" | "db" = "host", label = "") {
  const q = from && to ? `from=${Math.floor(from)}&to=${Math.ceil(to)}` : `range=${range}`;
  const { data } = useSWR(`/api/v1/metrics/compare?kind=${kind}&name=${encodeURIComponent(name)}&${q}${label ? `&label=${encodeURIComponent(label)}` : ""}`, getJSON<CompareResponse>, {
    refreshInterval: from ? 0 : 15000,
    keepPreviousData: true,
    shouldRetryOnError: false,
  });
  return data?.series ?? null;
}

/** combine merges the series of several servers into one: mean (CPU) or sum (memory, disk, network). */
export function combine(list: CompareSeries[] | null, mode: "mean" | "sum"): [number, number][] {
  if (!list || list.length === 0) return [];
  const acc = new Map<number, { s: number; n: number }>();
  for (const s of list) for (const [t, v] of s.points) {
    const a = acc.get(t) ?? { s: 0, n: 0 };
    a.s += v;
    a.n++;
    acc.set(t, a);
  }
  return [...acc.entries()].sort((a, b) => a[0] - b[0]).map(([t, a]) => [t, mode === "mean" ? a.s / a.n : a.s]);
}

/** useMemoCombine keeps the combined points stable between renders. */
export function useCombined(list: CompareSeries[] | null, mode: "mean" | "sum") {
  return useMemo(() => combine(list, mode), [list, mode]);
}

/** useSum adds the points of two lists (inbound + outbound network). */
export function useSumOf(a: CompareSeries[] | null, b: CompareSeries[] | null) {
  return useMemo(() => combine([...(a ?? []), ...(b ?? [])], "sum"), [a, b]);
}
