"use client";

import useSWR from "swr";
import { getJSON } from "@/lib/api";
import { bytes } from "@/lib/format";
import { Section, type DBDetail } from "../shared";

type Slow = { query: string; calls: number; mean_ms: number; total_ms: number; rows: number };
type Stats = {
  available: boolean;
  hint?: string;
  size_bytes: number;
  connections: { active: number; total: number; max: number };
  cache_hit_percent: number | null;
  slow_queries: { available: boolean; hint?: string; items: Slow[] | null };
};

const ms = (n: number) => (n >= 1000 ? `${(n / 1000).toLocaleString("pt-BR", { maximumFractionDigits: 1 })} s` : `${n.toLocaleString("pt-BR", { maximumFractionDigits: 1 })} ms`);

/** StatsCard is the numbers of a running database: size, connections, cache and the slowest queries. */
export function StatsCard({ db }: { db: DBDetail }) {
  const running = db.status === "ready" && (db.state === "active" || db.state === "running");
  const { data } = useSWR(running ? `/api/v1/databases/${encodeURIComponent(db.name)}/stats` : null, getJSON<Stats>, { refreshInterval: 15000, shouldRetryOnError: false });
  if (!running || !data) return null;
  if (!data.available) return data.hint ? <p className="text-[13px] text-muted">{data.hint}</p> : null;

  const c = data.connections;
  const cells: [string, string][] = [
    ["Tamanho", bytes(data.size_bytes)],
    ["Conexões", c.max > 0 ? `${c.active} ativas · ${c.total} de ${c.max}` : `${c.active} ativas · ${c.total}`],
  ];
  if (data.cache_hit_percent != null) cells.push(["Aproveitamento do cache", `${data.cache_hit_percent.toLocaleString("pt-BR", { maximumFractionDigits: 1 })}%`]);
  const slow = data.slow_queries;

  return (
    <Section title="Números do banco">
      <dl className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        {cells.map(([k, v]) => (
          <div key={k}>
            <dt className="text-[13px] text-muted">{k}</dt>
            <dd className="num text-[18px] font-semibold">{v}</dd>
          </div>
        ))}
      </dl>
      {(slow.available || slow.hint) && (
        <details className="mt-4">
          <summary className="cursor-pointer text-[13px] font-medium text-accent select-none">Consultas mais lentas</summary>
          {!slow.available ? (
            <p className="mt-2 text-[13px] text-muted">{slow.hint}</p>
          ) : !slow.items?.length ? (
            <p className="mt-2 text-[13px] text-muted">Nenhuma consulta registrada ainda.</p>
          ) : (
            <div className="mt-2 overflow-x-auto rounded-[10px] border border-border">
              <table className="w-full border-collapse text-left text-[13px]">
                <thead className="bg-surface-secondary">
                  <tr>
                    <th className="px-3 py-2 font-semibold">Consulta</th>
                    <th className="px-3 py-2 text-right font-semibold whitespace-nowrap">Tempo médio</th>
                    <th className="px-3 py-2 text-right font-semibold">Chamadas</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-separator">
                  {slow.items.map((q, i) => (
                    <tr key={i}>
                      <td className="max-w-[360px] truncate px-3 py-1.5 font-mono" title={q.query}>
                        {q.query}
                      </td>
                      <td className="num px-3 py-1.5 text-right whitespace-nowrap">{ms(q.mean_ms)}</td>
                      <td className="num px-3 py-1.5 text-right">{q.calls.toLocaleString("pt-BR")}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </details>
      )}
    </Section>
  );
}
