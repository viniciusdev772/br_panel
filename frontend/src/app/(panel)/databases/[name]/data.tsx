"use client";

import { Skeleton } from "@heroui/react";
import { useState } from "react";
import useSWR from "swr";
import { FormError } from "@/components/form-error";
import { errorText, getJSON } from "@/lib/api";
import { itemNoun, type DBDetail } from "../shared";
import { StatsCard } from "./stats";

type Preview = { columns: string[] | null; rows: string[][] | null; total: number };

/** DataTab shows the database's numbers, then a read-only look at what is inside. */
export function DataTab({ db }: { db: DBDetail }) {
  return (
    <div className="flex flex-col gap-6">
      <StatsCard db={db} />
      <DataBrowser db={db} />
    </div>
  );
}

/** DataBrowser is the list, and the first rows of one item. */
function DataBrowser({ db }: { db: DBDetail }) {
  const base = `/databases/${encodeURIComponent(db.name)}/data`;
  const noun = itemNoun[db.kind] ?? { one: "item", many: "itens" };
  const [item, setItem] = useState("");
  const running = db.status === "ready" && (db.state === "active" || db.state === "running");
  const list = useSWR(running ? base : null, getJSON<{ items: string[] | null }>, { shouldRetryOnError: false });
  const prev = useSWR(running && item ? `${base}?item=${encodeURIComponent(item)}` : null, getJSON<Preview>, { shouldRetryOnError: false });

  if (!running) {
    return <p className="rounded-[14px] border border-dashed border-border px-5 py-6 text-muted">O banco precisa estar funcionando para mostrar o que tem dentro. Inicie-o em “Gerenciar”.</p>;
  }
  if (list.error) return <FormError message={errorText(list.error)} />;
  if (!list.data) return <Skeleton className="h-48 rounded-[14px]" />;

  const items = list.data.items ?? [];
  if (items.length === 0) {
    return <p className="rounded-[14px] border border-dashed border-border px-5 py-6 text-muted">Este banco ainda está vazio. Quando o seu serviço criar {noun.many}, elas aparecem aqui.</p>;
  }

  // MongoDB also lists the other databases of the server as "banco/coleção": group them by database.
  const groups = new Map<string, string[]>();
  for (const it of items) {
    const cut = it.indexOf("/");
    const group = cut < 0 ? (db.database ?? "") : it.slice(0, cut);
    groups.set(group, [...(groups.get(group) ?? []), it]);
  }
  const titled = groups.size > 1 || !groups.has(db.database ?? "");

  return (
    <div className="grid gap-4 md:grid-cols-[240px_1fr]">
      <nav aria-label={`Lista de ${noun.many}`} className="max-h-[420px] overflow-auto rounded-[14px] border border-border bg-surface">
        {[...groups].map(([group, list]) => (
          <div key={group}>
            {titled && (
              <p className="sticky top-0 border-b border-separator bg-surface-secondary px-4 py-1.5 text-[12px] font-semibold text-muted">
                banco {group}
                {group === db.database && " (da conexão)"} · {list.length}
              </p>
            )}
            <ul className="divide-y divide-separator">
              {list.map((it) => (
                <li key={it}>
                  <button
                    type="button"
                    onClick={() => setItem(it)}
                    aria-current={it === item ? "true" : undefined}
                    title={it}
                    className={`w-full cursor-pointer truncate px-4 py-2.5 text-left transition-colors hover:bg-surface-secondary focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-focus ${it === item ? "bg-surface-secondary font-semibold" : ""}`}
                  >
                    {it.includes("/") ? it.slice(it.indexOf("/") + 1) : it}
                  </button>
                </li>
              ))}
            </ul>
          </div>
        ))}
      </nav>
      <div className="min-w-0">
        {!item ? (
          <p className="rounded-[14px] border border-dashed border-border px-5 py-6 text-muted">Escolha uma {noun.one} para ver as primeiras linhas.</p>
        ) : prev.error ? (
          <FormError message={errorText(prev.error)} />
        ) : !prev.data ? (
          <Skeleton className="h-48 rounded-[14px]" />
        ) : (
          <div className="flex flex-col gap-2">
            <p className="text-[13px] text-muted">
              Mostrando até 50 linhas{prev.data.total >= 0 ? ` de ${prev.data.total.toLocaleString("pt-BR")}` : ""}. Só leitura.
            </p>
            <div className="max-h-[420px] overflow-auto rounded-[14px] border border-border bg-surface">
              <table className="w-full border-collapse text-left text-[13px]">
                <thead className="sticky top-0 bg-surface-secondary">
                  <tr>
                    {(prev.data.columns ?? []).map((c) => (
                      <th key={c} className="px-3 py-2 font-semibold whitespace-nowrap">
                        {c}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody className="divide-y divide-separator font-mono">
                  {(prev.data.rows ?? []).map((r, i) => (
                    <tr key={i}>
                      {r.map((cell, j) => (
                        <td key={j} className="max-w-[320px] truncate px-3 py-1.5" title={cell}>
                          {cell}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
              {(prev.data.rows ?? []).length === 0 && <p className="px-3 py-4 text-muted">Sem linhas.</p>}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
