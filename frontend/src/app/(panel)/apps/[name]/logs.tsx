"use client";

import { Switch } from "@heroui/react";
import { Download } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import useSWR from "swr";
import { getText } from "@/lib/api";
import type { AppDetail } from "@/lib/types";
import { appPath } from "./config";

/** LogsTab shows the project's log live: it reads again every 2 s while "Acompanhar" is on. */
export function LogsTab({ app }: { app: AppDetail }) {
  const [kind, setKind] = useState<"service" | "deploy">("service");
  const [follow, setFollow] = useState(true);
  const base = `${appPath(app.name)}/log`;
  const { data, error } = useSWR(`${base}?lines=400&kind=${kind}`, getText, { refreshInterval: follow ? 2000 : 0 });
  const ref = useRef<HTMLPreElement>(null);

  useEffect(() => {
    if (follow && ref.current) ref.current.scrollTop = ref.current.scrollHeight;
  }, [data, kind, follow]);

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div role="group" aria-label="Qual registro ver" className="inline-flex gap-1 rounded-[10px] bg-default p-1">
          {(
            [
              ["service", app.runtime === "docker" ? "Contêiner" : "Funcionamento"],
              ["deploy", "Publicação"],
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
        <div className="flex flex-wrap items-center gap-4">
          <Switch isSelected={follow} onChange={setFollow}>
            <Switch.Content>
              <Switch.Control>
                <Switch.Thumb />
              </Switch.Control>
              Acompanhar
            </Switch.Content>
          </Switch>
          <a href={`${base}?kind=${kind}&lines=5000&download=1`} download className="inline-flex h-8 items-center gap-1.5 rounded-[10px] px-3 text-[13px] font-medium text-foreground no-underline hover:bg-default">
            <Download className="size-4" aria-hidden="true" />
            Baixar
          </a>
        </div>
      </div>
      <pre
        ref={ref}
        tabIndex={0}
        aria-label="Registro do serviço"
        className="h-[460px] overflow-auto rounded-[14px] border border-border bg-surface-secondary p-4 font-mono text-[12px] leading-[18px] whitespace-pre-wrap break-all"
      >
        {error ? "Não foi possível ler o registro agora." : data === undefined ? "Carregando…" : data.trim() || "Nada registrado ainda."}
      </pre>
    </div>
  );
}
