"use client";

import { useEffect, useRef } from "react";

/** Sparkline is a tiny line with a soft area under it, in a theme color (a CSS variable name). Gaps stay gaps. */
export function Sparkline({ points, color = "--accent", height = 36, max, label }: { points: [number, number][]; color?: string; height?: number; max?: number; label: string }) {
  const wrap = useRef<HTMLDivElement>(null);
  const cv = useRef<HTMLCanvasElement>(null);

  useEffect(() => {
    const el = wrap.current;
    const c = cv.current;
    if (!el || !c) return;
    const paint = () => {
      const w = el.clientWidth;
      const dpr = window.devicePixelRatio || 1;
      c.width = Math.round(w * dpr);
      c.height = Math.round(height * dpr);
      const g = c.getContext("2d")!;
      g.setTransform(dpr, 0, 0, dpr, 0, 0);
      g.clearRect(0, 0, w, height);
      if (points.length < 2) return;
      const col = getComputedStyle(el).getPropertyValue(color).trim() || "currentColor";
      const t0 = points[0][0];
      const t1 = points[points.length - 1][0];
      const hi = max ?? Math.max(...points.map((p) => p[1]), 1) * 1.1;
      const gapLimit = Math.max(45, ((t1 - t0) / points.length) * 2.5);
      const X = (t: number) => ((t - t0) / Math.max(1, t1 - t0)) * (w - 2) + 1;
      const Y = (v: number) => height - 2 - (Math.min(v, hi) / hi) * (height - 4);
      g.strokeStyle = col;
      g.fillStyle = col;
      g.lineWidth = 1.5;
      g.lineJoin = "round";
      let run: [number, number][] = [];
      const flush = () => {
        if (run.length > 1) {
          g.beginPath();
          run.forEach(([t, v], i) => (i ? g.lineTo(X(t), Y(v)) : g.moveTo(X(t), Y(v))));
          g.stroke();
          g.lineTo(X(run[run.length - 1][0]), height);
          g.lineTo(X(run[0][0]), height);
          g.closePath();
          g.globalAlpha = 0.12;
          g.fill();
          g.globalAlpha = 1;
        }
        run = [];
      };
      points.forEach((p, i) => {
        if (i && p[0] - points[i - 1][0] > gapLimit) flush();
        run.push(p);
      });
      flush();
    };
    paint();
    const ro = new ResizeObserver(paint);
    ro.observe(el);
    const mo = new MutationObserver(paint);
    mo.observe(document.documentElement, { attributes: true, attributeFilter: ["class", "data-theme"] });
    return () => {
      ro.disconnect();
      mo.disconnect();
    };
  }, [points, color, height, max]);

  return (
    <div ref={wrap} className="w-full" style={{ height }}>
      <canvas ref={cv} role="img" aria-label={label} style={{ width: "100%", height }} />
    </div>
  );
}
