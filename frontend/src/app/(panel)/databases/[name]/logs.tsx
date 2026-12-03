"use client";

import { Download } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import useSWR from "swr";
import { getText } from "@/lib/api";
import type { DBDetail } from "../shared";

export function LogsTab({ db }: { db: DBDetail }) {
  const [kind, setKind] = useState<"service" | "setup">("service");
  const base = `/databases/${encodeURIComponent(db.name)}/log`;
  const { data, error } = useSWR(`${base}?lines=300&kind=${kind}`, getText, { refreshInterval: 5000 });
  const ref = useRef<HTMLPreElement>(null);

  useEffect(() => {
    if (ref.current) ref.current.scrollTop = ref.current.scrollHeight;
  }, [data, kind]);

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div role="group" aria-label="Qual registro ver" className="inline-flex gap-1 rounded-[10px] bg-default p-1">
          {(
            [
              ["service", db.runtime === "docker" ? "Contêiner" : "Funcionamento"],
              ["setup", "Preparação e backups"],
            ] as const
          ).map(([id, label]) => (
            <button
              key={id}
              type="button"
              aria-pressed={kind === id}
              onClick={() => setKind(id)}
              className={`cursor-pointer rounded-[8px] px-3 py-1.5 text-[13px] font-medium transition-colors ${kind === id ? "bg-surface text-foreground shadow-sm" : "text-muted hover:text-foreground"}`}
            >
              {label}
            </button>
          ))}
        </div>
        <a href={`${base}?kind=${kind}&lines=5000&download=1`} download className="inline-flex h-8 items-center gap-1.5 rounded-[10px] px-3 text-[13px] font-medium text-foreground no-underline hover:bg-default">
          <Download className="size-4" aria-hidden="true" />
          Baixar
        </a>
      </div>
      <pre
        ref={ref}
        tabIndex={0}
        aria-label="Registro do banco"
        className="h-[420px] overflow-auto rounded-[14px] border border-border bg-surface-secondary p-4 font-mono text-[12px] leading-[18px] whitespace-pre-wrap"
      >
        {error ? "Não foi possível ler o registro agora." : data === undefined ? "Carregando…" : data.trim() || "Nada registrado ainda."}
      </pre>
    </div>
  );
}
