"use client";

import { Globe, Network } from "lucide-react";
import Link from "next/link";
import { isEdgeOnNode, memberHealth } from "@/lib/balancing";
import type { AppInfo, LBGroupStatus } from "@/lib/types";
import type { NetServer } from "./types";

/**
 * ServerTrafficSummary shows, on each server card, which apps have their traffic edge on this
 * server and how many load-balancing copies it serves, without adding noise when neither applies.
 */
export function ServerTrafficSummary({
  s,
  apps,
  lbGroups,
}: {
  s: NetServer;
  apps?: AppInfo[];
  lbGroups?: LBGroupStatus[];
}) {
  const edgeApps = (apps ?? []).filter((a) => {
    if (!a.domain) return false;
    if (s.local) return !isEdgeOnNode(a);
    return a.node === s.name && isEdgeOnNode(a);
  });

  const lbCopies: { domain: string; app: string; health: "healthy" | "degraded" | "out" }[] = [];
  for (const g of lbGroups ?? []) {
    for (const m of g.members) {
      const match = s.local ? m.node === "local" || m.node === "" : m.node === s.name;
      if (match) lbCopies.push({ domain: g.domain, app: m.app, health: memberHealth(m) });
    }
  }

  if (edgeApps.length === 0 && lbCopies.length === 0) return null;

  const shown = edgeApps.slice(0, 3);
  const rest = edgeApps.slice(3);
  const degraded = lbCopies.filter((c) => c.health === "degraded").length;
  const out = lbCopies.filter((c) => c.health === "out").length;
  const lbHref = lbCopies.length === 1 ? `/balancing/?domain=${encodeURIComponent(lbCopies[0].domain)}` : "/balancing/";

  return (
    <div className="flex flex-col gap-2 border-t border-separator pt-2.5 text-[13px]">
      {edgeApps.length > 0 && (
        <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
          <span className="inline-flex items-center gap-1.5 text-muted">
            <Globe className="size-3.5 shrink-0" aria-hidden="true" />
            {s.local ? "Entrada pelo principal:" : "Entrada direta:"}
          </span>
          <span className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            {shown.map((a, i) => (
              <span key={a.name}>
                {i > 0 && <span className="text-muted">, </span>}
                <a href={`/apps/${encodeURIComponent(a.name)}/`} className="font-medium text-foreground no-underline hover:text-accent hover:underline">
                  {a.name}
                </a>
              </span>
            ))}
          </span>
          {rest.length > 0 && (
            <details className="inline">
              <summary className="cursor-pointer font-medium text-accent select-none">
                +{rest.length} {rest.length === 1 ? "serviço" : "serviços"}
              </summary>
              <span className="mt-1 flex flex-wrap gap-x-2 gap-y-0.5">
                {rest.map((a, i) => (
                  <span key={a.name}>
                    {i > 0 && <span className="text-muted">, </span>}
                    <a href={`/apps/${encodeURIComponent(a.name)}/`} className="font-medium text-foreground no-underline hover:text-accent hover:underline">
                      {a.name}
                    </a>
                  </span>
                ))}
              </span>
            </details>
          )}
        </div>
      )}

      {lbCopies.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
          <span className="inline-flex flex-wrap items-center gap-1.5 text-muted">
            <Network className="size-3.5 shrink-0" aria-hidden="true" />
            <span className="num font-medium text-foreground">
              {lbCopies.length} {lbCopies.length === 1 ? "cópia de balanceamento" : "cópias de balanceamento"}
            </span>
            {out > 0 && <span className="text-danger">· {out} fora do DNS</span>}
            {out === 0 && degraded > 0 && <span className="text-warning">· {degraded} com falhas</span>}
          </span>
          <Link href={lbHref} className="text-[12.5px] font-medium text-accent no-underline hover:underline">
            Ver balanceamento
          </Link>
        </div>
      )}
    </div>
  );
}
