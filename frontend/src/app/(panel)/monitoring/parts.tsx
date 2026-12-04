"use client";

import { CircleCheck, TriangleAlert } from "lucide-react";
import type { ReactNode } from "react";
import { ago } from "@/lib/format";
import { fmt, metricUnit, secs, type AlertItem, type Unit } from "@/lib/metrics";

/** targetLink gives the page of a monitored target and a readable name for it. */
export function targetInfo(target: string): { href: string; name: string } {
  const [kind, ...rest] = target.split(":");
  const name = rest.join(":");
  if (kind === "host") return { href: `/servers/${encodeURIComponent(name)}/`, name: name === "local" ? "Este servidor" : name };
  if (kind === "db") return { href: `/databases/${encodeURIComponent(name)}/`, name };
  return { href: `/apps/${encodeURIComponent(name)}/`, name };
}

/** Big is a number with its label, the way the top of a Grafana panel shows it. tone colors only when it matters. */
export function Big({ label, value, note, tone }: { label: string; value: string; note?: ReactNode; tone?: "warn" | "bad" | "good" }) {
  const color = tone === "bad" ? "text-danger" : tone === "warn" ? "text-warning" : "";
  return (
    <div className="min-w-0 rounded-[14px] border border-border bg-surface px-4 py-3.5">
      <p className="text-[13px] text-muted">{label}</p>
      <p className={`num mt-1 truncate text-[28px] leading-[34px] font-semibold ${color}`}>{value}</p>
      {note && <p className="mt-0.5 text-[12.5px] leading-[18px] text-muted">{note}</p>}
    </div>
  );
}

/** ActiveAlerts lists what is wrong now; with nothing wrong it says so in one line. */
export function ActiveAlerts({ alerts, loading }: { alerts: AlertItem[]; loading?: boolean }) {
  if (loading) return null;
  if (alerts.length === 0)
    return (
      <p className="inline-flex items-center gap-2 text-[14px] text-muted">
        <CircleCheck className="size-4 text-success" aria-hidden="true" />
        Nenhum alerta ativo agora.
      </p>
    );
  return (
    <ul className="flex flex-col gap-2" aria-label="Alertas ativos">
      {alerts.map((a) => {
        const t = targetInfo(a.target);
        const crit = a.severity === "critical";
        const u: Unit = metricUnit(a.metric);
        return (
          <li key={a.id} className={`flex items-start gap-3 rounded-[12px] border px-4 py-3 ${crit ? "border-danger/50" : "border-warning/50"}`}>
            <TriangleAlert className={`mt-0.5 size-4 shrink-0 ${crit ? "text-danger" : "text-warning"}`} aria-hidden="true" />
            <div className="min-w-0 flex-1">
              <p className="font-medium">
                {a.rule_name} <span className="font-normal text-muted">· {crit ? "crítico" : "aviso"}</span>
              </p>
              <p className="text-[13.5px] text-muted">
                {a.message || `${fmt(a.value, u)} (limite ${fmt(a.threshold, u)})`} · <a href={t.href} className="text-accent hover:underline">{t.name}</a> · desde {ago(new Date(secs(a.started) * 1000).toISOString())}
              </p>
            </div>
          </li>
        );
      })}
    </ul>
  );
}

/** BarRank is a horizontal bar per server (or app) for one number, largest first. */
export function BarRank({ title, rows, unit = "%" }: { title: string; rows: { name: string; href?: string; value: number; of: number; text?: string }[]; unit?: "%" }) {
  const sorted = [...rows].sort((a, b) => b.value / (b.of || 1) - a.value / (a.of || 1));
  return (
    <section className="min-w-0 rounded-[14px] border border-border bg-surface p-4" aria-label={title}>
      <h3 className="text-[15px] leading-[22px] font-semibold">{title}</h3>
      {sorted.length === 0 ? (
        <p className="mt-3 text-[13px] text-muted">Sem dados agora.</p>
      ) : (
        <ul className="mt-3 flex flex-col gap-2.5">
          {sorted.map((r) => {
            const pct = Math.min(100, (r.value / (r.of || 1)) * 100);
            const tone = pct >= 90 ? "bg-danger" : pct >= 75 ? "bg-warning" : "bg-accent";
            return (
              <li key={r.name} className="grid grid-cols-[minmax(0,110px)_1fr_auto] items-center gap-3 text-[13px]">
                {r.href ? (
                  <a href={r.href} className="truncate font-medium hover:underline">
                    {r.name}
                  </a>
                ) : (
                  <span className="truncate font-medium">{r.name}</span>
                )}
                <div className="h-2 overflow-hidden rounded-full bg-default" role="meter" aria-label={`${title}: ${r.name}`} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(pct)}>
                  <div className={`h-full rounded-full ${tone}`} style={{ width: `${pct}%` }} />
                </div>
                <span className="num w-[84px] text-right text-muted">{r.text ?? fmt(pct, unit)}</span>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
