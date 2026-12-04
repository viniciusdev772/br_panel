"use client";

import { ZoomOut } from "lucide-react";
import { ranges } from "@/lib/metrics";
import { useMonitor } from "./monitor";

/** PeriodPicker chooses the time window of every chart of the page and says whether they refresh by themselves. */
export function PeriodPicker() {
  const m = useMonitor();
  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
      <div role="group" aria-label="Período dos gráficos" className="inline-flex max-w-full gap-1 overflow-x-auto rounded-[10px] bg-default p-1">
        {ranges.map(([id, label]) => (
          <button
            key={id}
            type="button"
            aria-pressed={m.range === id && !m.zoom}
            onClick={() => m.setRange(id)}
            className={`shrink-0 cursor-pointer rounded-[8px] px-3 py-1.5 text-[13px] font-medium whitespace-nowrap transition-colors ${m.range === id && !m.zoom ? "bg-surface text-foreground shadow-sm" : "text-muted hover:text-foreground"}`}
          >
            {label}
          </button>
        ))}
      </div>
      {m.zoom ? (
        <button type="button" onClick={() => m.setZoom(null)} className="inline-flex cursor-pointer items-center gap-1.5 text-[13px] font-medium text-accent hover:underline">
          <ZoomOut className="size-4" aria-hidden="true" />
          Voltar ao período
        </button>
      ) : (
        <span className="text-[13px] text-muted">{m.live ? "Atualiza a cada 15 segundos." : "Período fechado: não atualiza sozinho."} Arraste num gráfico para ampliar.</span>
      )}
    </div>
  );
}
