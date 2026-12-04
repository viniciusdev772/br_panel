// Canvas drawing of the time charts. Pure functions: the component decides when to call them.
// Colors are read from the theme's CSS variables by the caller; nothing here knows a color value.

import { xTicks, yTicks, type Unit, fmt } from "@/lib/metrics";

export type Run = { t: number; v: number; base?: number }[];

/** Line is one series ready to draw: points already cut into runs at every gap. */
export type DrawLine = {
  color: string;
  stacked: boolean;
  dashed: boolean;
  /** runs of consecutive samples; a gap between two runs is never drawn as zero */
  runs: Run[];
};

export type Band = { from: number; to: number; severity: "warn" | "critical" };
export type Marker = { value: number; title: string; tone: "danger" | "muted" };

export type Palette = { grid: string; text: string; danger: string; warning: string; accent: string; font: string };

export type Layout = { L: number; T: number; pw: number; ph: number; w: number; h: number; from: number; to: number; top: number };

export type Scene = {
  unit: Unit;
  from: number;
  to: number;
  top: number;
  lines: DrawLine[];
  bands: Band[];
  markers: Marker[];
};

const PAD_R = 12;
const PAD_T = 8;
const PAD_B = 22;

export function prepare(c: CanvasRenderingContext2D, w: number, h: number, s: Scene, pal: Palette): Layout {
  c.font = pal.font;
  const { ticks } = yTicks(s.top, s.unit);
  const widest = Math.max(...ticks.map((t) => c.measureText(fmt(t, s.unit)).width), 0);
  const L = Math.ceil(widest) + 12;
  return { L, T: PAD_T, pw: Math.max(10, w - L - PAD_R), ph: Math.max(10, h - PAD_T - PAD_B), w, h, from: s.from, to: s.to, top: s.top };
}

export const xOf = (l: Layout, t: number) => l.L + ((t - l.from) / Math.max(1, l.to - l.from)) * l.pw;
export const yOf = (l: Layout, v: number) => l.T + l.ph - (Math.min(v, l.top) / l.top) * l.ph;

export function drawBase(c: CanvasRenderingContext2D, l: Layout, s: Scene, pal: Palette) {
  c.clearRect(0, 0, l.w, l.h);
  c.font = pal.font;
  c.textBaseline = "middle";
  c.lineWidth = 1;

  // grid + Y axis
  c.fillStyle = pal.text;
  c.strokeStyle = pal.grid;
  c.textAlign = "right";
  c.beginPath();
  for (const t of yTicks(s.top, s.unit).ticks) {
    const y = Math.round(yOf(l, t)) + 0.5;
    c.moveTo(l.L, y);
    c.lineTo(l.L + l.pw, y);
    c.fillText(fmt(t, s.unit), l.L - 6, y);
  }
  c.stroke();

  // X axis
  c.textAlign = "center";
  c.textBaseline = "top";
  const ticks = xTicks(s.from, s.to, Math.max(2, Math.floor(l.pw / 80)));
  c.beginPath();
  for (const t of ticks) {
    const x = Math.round(xOf(l, t.ts)) + 0.5;
    c.moveTo(x, l.T + l.ph);
    c.lineTo(x, l.T + l.ph + 3);
  }
  c.stroke();
  for (const t of ticks) {
    const x = xOf(l, t.ts);
    // keep the first and last label inside the canvas
    const half = c.measureText(t.label).width / 2;
    c.fillText(t.label, Math.min(l.w - half - 2, Math.max(half + 2, x)), l.T + l.ph + 7);
  }

  c.save();
  c.beginPath();
  c.rect(l.L, l.T - 1, l.pw, l.ph + 2);
  c.clip();

  // alert bands behind the data
  for (const b of s.bands) {
    const x0 = Math.max(l.L, xOf(l, b.from));
    const x1 = Math.min(l.L + l.pw, xOf(l, b.to));
    if (x1 <= x0) continue;
    c.fillStyle = b.severity === "critical" ? pal.danger : pal.warning;
    c.globalAlpha = 0.12;
    c.fillRect(x0, l.T, x1 - x0, l.ph);
    c.globalAlpha = 0.9;
    c.fillRect(x0, l.T, x1 - x0, 2);
  }
  c.globalAlpha = 1;

  const onlyOne = s.lines.length === 1;
  // stacked areas first (their base is the previous layer), lines on top
  for (const ln of s.lines.filter((x) => x.stacked)) drawStack(c, l, ln);
  for (const ln of s.lines.filter((x) => !x.stacked)) drawLine(c, l, ln, onlyOne);

  // reference lines (limit, alert threshold)
  c.setLineDash([5, 4]);
  c.lineWidth = 1.25;
  c.textAlign = "right";
  c.textBaseline = "bottom";
  for (const m of s.markers) {
    if (m.value > l.top) continue;
    const y = Math.round(yOf(l, m.value)) + 0.5;
    c.strokeStyle = m.tone === "danger" ? pal.danger : pal.text;
    c.fillStyle = c.strokeStyle;
    c.beginPath();
    c.moveTo(l.L, y);
    c.lineTo(l.L + l.pw, y);
    c.stroke();
    c.fillText(m.title, l.L + l.pw - 4, y - 2);
  }
  c.setLineDash([]);
  c.restore();
}

function drawStack(c: CanvasRenderingContext2D, l: Layout, ln: DrawLine) {
  c.fillStyle = ln.color;
  c.strokeStyle = ln.color;
  for (const run of ln.runs) {
    c.globalAlpha = 0.55;
    c.beginPath();
    run.forEach((p, i) => (i ? c.lineTo(xOf(l, p.t), yOf(l, p.v)) : c.moveTo(xOf(l, p.t), yOf(l, p.v))));
    for (let i = run.length - 1; i >= 0; i--) c.lineTo(xOf(l, run[i].t), yOf(l, run[i].base ?? 0));
    c.closePath();
    c.fill();
    c.globalAlpha = 1;
    c.lineWidth = 1.25;
    c.lineJoin = "round";
    c.beginPath();
    run.forEach((p, i) => (i ? c.lineTo(xOf(l, p.t), yOf(l, p.v)) : c.moveTo(xOf(l, p.t), yOf(l, p.v))));
    c.stroke();
  }
}

function drawLine(c: CanvasRenderingContext2D, l: Layout, ln: DrawLine, withArea: boolean) {
  c.strokeStyle = ln.color;
  c.fillStyle = ln.color;
  c.lineWidth = 1.75;
  c.lineJoin = "round";
  c.lineCap = "round";
  c.setLineDash(ln.dashed ? [5, 4] : []);
  for (const run of ln.runs) {
    if (run.length === 1) {
      c.beginPath();
      c.arc(xOf(l, run[0].t), yOf(l, run[0].v), 2.5, 0, Math.PI * 2);
      c.fill();
      continue;
    }
    c.beginPath();
    run.forEach((p, i) => (i ? c.lineTo(xOf(l, p.t), yOf(l, p.v)) : c.moveTo(xOf(l, p.t), yOf(l, p.v))));
    c.stroke();
    if (withArea && !ln.dashed) {
      c.lineTo(xOf(l, run[run.length - 1].t), l.T + l.ph);
      c.lineTo(xOf(l, run[0].t), l.T + l.ph);
      c.closePath();
      c.globalAlpha = 0.1;
      c.fill();
      c.globalAlpha = 1;
    }
  }
  c.setLineDash([]);
}

/** drawOverlay paints what moves with the mouse: the crosshair, its dots and the zoom selection. */
export function drawOverlay(c: CanvasRenderingContext2D, l: Layout, cursor: { t: number; dots: { v: number; color: string }[] } | null, sel: [number, number] | null, pal: Palette) {
  c.clearRect(0, 0, l.w, l.h);
  if (sel) {
    const x0 = Math.max(l.L, Math.min(sel[0], sel[1]));
    const x1 = Math.min(l.L + l.pw, Math.max(sel[0], sel[1]));
    c.fillStyle = pal.accent;
    c.globalAlpha = 0.16;
    c.fillRect(x0, l.T, x1 - x0, l.ph);
    c.globalAlpha = 1;
    c.strokeStyle = pal.accent;
    c.lineWidth = 1;
    c.strokeRect(x0 + 0.5, l.T + 0.5, x1 - x0, l.ph - 1);
    return;
  }
  if (!cursor || cursor.t < l.from || cursor.t > l.to) return;
  const x = Math.round(xOf(l, cursor.t)) + 0.5;
  c.strokeStyle = pal.text;
  c.globalAlpha = 0.7;
  c.lineWidth = 1;
  c.beginPath();
  c.moveTo(x, l.T);
  c.lineTo(x, l.T + l.ph);
  c.stroke();
  c.globalAlpha = 1;
  for (const d of cursor.dots) {
    c.beginPath();
    c.arc(x, yOf(l, d.v), 3.5, 0, Math.PI * 2);
    c.fillStyle = d.color;
    c.fill();
    c.strokeStyle = pal.grid;
    c.lineWidth = 1.5;
    c.stroke();
  }
}
