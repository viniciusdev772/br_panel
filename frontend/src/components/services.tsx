"use client";

import { ArrowRight } from "lucide-react";
import type { ReactNode } from "react";
import { Status, appStatus, dbStatus, type StatusView } from "@/components/status";
import { bytes, percent } from "@/lib/format";
import type { Resource } from "@/lib/live";
import type { ServiceKind } from "@/lib/projects";
import type { AppInfo, DBInfo } from "@/lib/types";

// The rows of services (apps and databases) used by Início and by the project page: status, kind,
// address and a link to the service page. Each row may carry its own action, outside the link.

export const dbNames: Record<string, string> = { postgres: "PostgreSQL", mysql: "MySQL", mariadb: "MariaDB", mongodb: "MongoDB", redis: "Redis" };

/** liveApp mixes the app from the list with the fresher state of the live overview. */
export function liveApp(a: AppInfo, res?: Record<string, Resource>) {
  const r = res?.[a.name];
  return { status: r?.status ?? a.status, state: r?.state ?? a.state, cpu: r?.cpu ?? null, mem: r?.mem ?? null };
}

/** appView is the status of an app, live when the overview knows it. */
export function appView(a: AppInfo, res?: Record<string, Resource>): StatusView {
  const l = liveApp(a, res);
  return appStatus(l.status, l.state, a.node ?? "");
}

/** dbView is the status of a database, live when the overview knows it. */
export function dbView(d: DBInfo, res?: Record<string, Resource>): StatusView {
  const r = res?.[d.name];
  return dbStatus(r?.status ?? d.status, r?.state ?? d.state);
}

/** health counts the services of a list that are up and the ones with a problem. */
export function health(apps: AppInfo[], dbs: DBInfo[], res?: Record<string, Resource>) {
  let up = 0;
  let bad = 0;
  for (const v of [...apps.map((a) => appView(a, res)), ...dbs.map((d) => dbView(d, res))]) {
    if (v.tone === "success") up++;
    if (v.tone === "danger") bad++;
  }
  return { up, bad };
}

function Kind({ children }: { children: ReactNode }) {
  return <span className="rounded-full bg-surface-secondary px-2 py-0.5 text-[12px] font-medium text-muted">{children}</span>;
}

function Row({ href, name, kind, status, line, metrics, action }: { href: string; name: string; kind: string; status: StatusView; line: ReactNode; metrics?: ReactNode; action?: ReactNode }) {
  return (
    <li className="flex items-center gap-2 pr-2 transition-colors duration-150 hover:bg-surface-secondary sm:pr-3">
      <a href={href} className="group flex min-w-0 flex-1 items-center gap-4 py-3.5 pl-4 text-foreground no-underline sm:pl-5">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <span className="truncate font-semibold">{name}</span>
            <Kind>{kind}</Kind>
            <Status view={status} />
          </div>
          <p className="mt-0.5 truncate text-[13px] text-muted">{line}</p>
        </div>
        {metrics}
        <ArrowRight className="mr-1 hidden size-4 shrink-0 text-muted opacity-0 transition-opacity group-hover:opacity-100 sm:block" aria-hidden="true" />
      </a>
      {action && <div className="shrink-0">{action}</div>}
    </li>
  );
}

/**
 * ServiceList shows apps first, then databases, in one card. `action` renders the extra control of a
 * row (move to a project, take out of the project); it stays outside the link.
 */
export function ServiceList({
  apps,
  dbs,
  res,
  action,
  label,
}: {
  apps: AppInfo[];
  dbs: DBInfo[];
  res?: Record<string, Resource>;
  action?: (name: string, kind: ServiceKind) => ReactNode;
  label?: string;
}) {
  return (
    <ul aria-label={label} className="divide-y divide-separator overflow-hidden rounded-[14px] border border-border bg-surface">
      {apps.map((a) => {
        const l = liveApp(a, res);
        return (
          <Row
            key={`app:${a.name}`}
            href={`/apps/${encodeURIComponent(a.name)}/`}
            name={a.name}
            kind={a.runtime === "docker" ? "Contêiner" : "Aplicação"}
            status={appView(a, res)}
            line={a.domain || a.url || a.repo.replace(/^https:\/\/github\.com\//, "") || a.image || "Sem endereço próprio"}
            metrics={
              l.cpu != null || l.mem != null ? (
                <span className="num hidden text-right text-[13px] text-muted sm:block">
                  {l.cpu != null && <span className="block">CPU {percent(l.cpu)}</span>}
                  {l.mem != null && <span className="block">RAM {bytes(l.mem)}</span>}
                </span>
              ) : undefined
            }
            action={action?.(a.name, "app")}
          />
        );
      })}
      {dbs.map((d) => {
        const used = d.used_by?.length ? `usado por ${d.used_by.join(", ")}` : "ainda não usado por nenhum serviço";
        return (
          <Row
            key={`db:${d.name}`}
            href={`/databases/${encodeURIComponent(d.name)}/`}
            name={d.name}
            kind="Banco de dados"
            status={dbView(d, res)}
            line={`${dbNames[d.kind] ?? d.kind} · ${used}`}
            action={action?.(d.name, "database")}
          />
        );
      })}
    </ul>
  );
}
