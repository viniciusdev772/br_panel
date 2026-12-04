// Builders of the series list of a chart when the number of series depends on the data
// (one per container, per network interface, per disk device).

import type { ChartLine } from "./time-chart";

export const palette = ["--chart-1", "--chart-2", "--chart-3", "--chart-4", "--chart-5", "--chart-6", "--chart-7", "--chart-8"];

type Source = { list: { name: string; label: string }[]; titles: Record<string, string> };

/** compareLines gives one line per target of a Compare, in the order of the API (largest first). */
export function compareLines(m: Source): ChartLine[] {
  return m.list.map((s, i) => ({ name: s.name, title: m.titles[s.name] ?? s.name, color: palette[i % palette.length], dashed: i >= palette.length }));
}

/** labelLines gives one line per label (interface, device) of a metric, skipping the unlabeled total. */
export function labelLines(m: { labels: (n: string) => string[] }, name: string, suffix: string, first = 0, dashed = false): ChartLine[] {
  return m
    .labels(name)
    .filter((l) => l !== "")
    .map((l, i) => ({ name, label: l, title: `${l} ${suffix}`, color: palette[(first + i) % palette.length], dashed }));
}
