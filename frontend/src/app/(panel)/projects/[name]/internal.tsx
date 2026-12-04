"use client";

import { Network } from "lucide-react";
import type { AppInfo, DBInfo } from "@/lib/types";

// How the services of a project reach each other, like EasyPanel's internal host names. Container
// services of the project share a network and answer by their own name (deploy/docker_project.go);
// everything of this server also answers on 127.0.0.1 and its port; a database is reached through
// the ${{nome.VARIAVEL}} reference in the Variáveis tab of the service that uses it.

type Row = { name: string; lines: [string, string][] };

function appRow(a: AppInfo): Row {
  const lines: [string, string][] = [];
  const container = a.runtime === "docker" && !a.node && a.source !== "compose" && (a.container_port ?? 0) > 0;
  if (container) lines.push(["De outro contêiner deste projeto", `http://${a.name}:${a.container_port}`]);
  // A container's host port moves with each blue/green switch: its name is the stable address.
  // 127.0.0.1 inside a container is the container itself: only services without one use it.
  if (!a.node && a.runtime !== "docker" && a.port > 0) lines.push(["De um serviço sem contêiner deste servidor", `http://127.0.0.1:${a.port}`]);
  if (a.node) lines.push(["Roda no servidor", `${a.node} (use o endereço com domínio)`]);
  return { name: a.name, lines };
}

function dbRow(d: DBInfo): Row {
  const ref = d.refs?.find((r) => r.includes(".URL}}") || r.includes("_URL}}")) ?? d.refs?.[0];
  return { name: d.name, lines: ref ? [["Nas Variáveis do serviço que usa o banco", ref]] : [] };
}

export function InternalAddresses({ apps, dbs }: { apps: AppInfo[]; dbs: DBInfo[] }) {
  const rows = [...apps.map(appRow), ...dbs.map(dbRow)].filter((r) => r.lines.length > 0);
  if (rows.length === 0) return null;
  return (
    <section aria-labelledby="enderecos" className="flex flex-col gap-3">
      <div>
        <h2 id="enderecos" className="flex items-center gap-2 text-[15px] leading-[22px] font-semibold">
          <Network className="size-4 text-muted" aria-hidden="true" />
          Como os serviços se falam
        </h2>
        <p className="mt-0.5 max-w-[680px] text-[13px] text-muted">
          Os serviços em contêiner deste projeto ficam numa rede só deles e se encontram pelo nome, sem domínio e sem abrir porta. Use estes endereços na configuração de um serviço para chamar o outro.
        </p>
      </div>
      <ul className="divide-y divide-separator rounded-[14px] border border-border bg-surface">
        {rows.map((r) => (
          <li key={r.name} className="flex flex-col gap-1 px-4 py-3">
            <p className="font-medium">{r.name}</p>
            {r.lines.map(([label, value]) => (
              <p key={label} className="flex flex-wrap items-baseline gap-x-2 text-[13px]">
                <span className="text-muted">{label}:</span>
                <code className="break-all select-all">{value}</code>
              </p>
            ))}
          </li>
        ))}
      </ul>
    </section>
  );
}
