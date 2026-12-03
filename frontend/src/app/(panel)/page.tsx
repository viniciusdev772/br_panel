"use client";

import { Card, Skeleton } from "@heroui/react";
import { ArrowRight, CircleAlert, Database, GitBranch, LayoutTemplate } from "lucide-react";
import { useEffect, useMemo, useRef } from "react";
import useSWR from "swr";
import { Meter } from "@/components/meter";
import { Status, appStatus, dbStatus } from "@/components/status";
import { getJSON } from "@/lib/api";
import { ago, bytes, percent } from "@/lib/format";
import { useLive, type Overview, type Resource } from "@/lib/live";
import type { AppInfo, DBInfo } from "@/lib/types";

export default function Home() {
  const { overview } = useLive();
  const apps = useSWR("/api/apps", getJSON<AppInfo[]>);
  const dbs = useSWR("/api/databases", getJSON<DBInfo[]>);

  // A resource appeared or disappeared (created elsewhere, CLI, assistant): reload the lists.
  const names = overview ? Object.keys(overview.res).sort().join(",") : "";
  const seen = useRef("");
  useEffect(() => {
    if (!names) return;
    if (seen.current && seen.current !== names) {
      void apps.mutate();
      void dbs.mutate();
    }
    seen.current = names;
  }, [names, apps, dbs]);

  const loading = !apps.data || !dbs.data;
  const empty = !loading && apps.data!.length === 0 && dbs.data!.length === 0;

  if (!loading && empty) return <FirstSteps />;

  return (
    <div className="flex flex-col gap-10">
      <header>
        <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Seus projetos</h1>
        {!loading && <p className="mt-1 text-muted">{summary(apps.data!, overview)}</p>}
      </header>

      {loading ? (
        <ListSkeleton />
      ) : (
        <>
          <Todos apps={apps.data!} dbs={dbs.data!} overview={overview} />
          <div className="grid gap-10 xl:grid-cols-[1fr_320px]">
            <div className="flex flex-col gap-10">
              <ServiceMap apps={apps.data!} dbs={dbs.data!} />
              {apps.data!.length > 0 && <Projects apps={apps.data!} res={overview?.res} />}
              {dbs.data!.length > 0 && <Databases dbs={dbs.data!} res={overview?.res} />}
            </div>
            <aside className="flex flex-col gap-10">
              <ServerCard overview={overview} />
              <Activity overview={overview} />
            </aside>
          </div>
        </>
      )}
    </div>
  );
}

function live(a: AppInfo, res?: Record<string, Resource>) {
  const r = res?.[a.name];
  return { status: r?.status ?? a.status, state: r?.state ?? a.state, cpu: r?.cpu ?? null, mem: r?.mem ?? null };
}

function summary(apps: AppInfo[], overview: Overview | null): string {
  if (apps.length === 0) return "Nenhum projeto publicado ainda.";
  let up = 0;
  let bad = 0;
  for (const a of apps) {
    const v = appStatus(live(a, overview?.res).status, live(a, overview?.res).state, a.node ?? "");
    if (v.tone === "success") up++;
    if (v.tone === "danger") bad++;
  }
  const parts = [`${up} de ${apps.length} no ar`];
  if (bad) parts.push(bad === 1 ? "1 precisa de atenção" : `${bad} precisam de atenção`);
  return parts.join(" · ");
}

function SectionTitle({ children, action }: { children: React.ReactNode; action?: React.ReactNode }) {
  return (
    <div className="mb-3 flex items-baseline justify-between gap-4">
      <h2 className="text-[15px] leading-[22px] font-semibold">{children}</h2>
      {action}
    </div>
  );
}

// ---- service map: which project talks to which database (DESIGN.md's signature) ----

const ROW = 40;

/**
 * ServiceMap draws one line from each project to the databases it uses (the panel already knows them:
 * DBInfo.used_by). It only appears when at least one project uses a database. On a phone the lines
 * become a sentence per project ("usa postgres").
 */
function ServiceMap({ apps, dbs }: { apps: AppInfo[]; dbs: DBInfo[] }) {
  const { left, right, links } = useMemo(() => {
    const used = new Map<string, string[]>(); // project → databases
    for (const d of dbs) for (const a of d.used_by ?? []) used.set(a, [...(used.get(a) ?? []), d.name]);
    const left = apps.map((a) => a.name).filter((n) => used.has(n));
    const right = dbs.filter((d) => d.used_by?.length).map((d) => d.name);
    const links: [number, number][] = [];
    left.forEach((n, i) => used.get(n)!.forEach((db) => right.includes(db) && links.push([i, right.indexOf(db)])));
    return { left, right, links };
  }, [apps, dbs]);
  if (links.length === 0) return null;
  const rows = Math.max(left.length, right.length);
  const h = rows * ROW;
  const y = (i: number) => i * ROW + ROW / 2;
  return (
    <section aria-labelledby="mapa">
      <SectionTitle>
        <span id="mapa">Quem usa quem</span>
      </SectionTitle>
      <ul className="flex flex-col gap-1 sm:hidden">
        {left.map((n) => (
          <li key={n} className="text-[14px]">
            <b>{n}</b> <span className="text-muted">usa {dbs.filter((d) => d.used_by?.includes(n)).map((d) => d.name).join(", ")}</span>
          </li>
        ))}
      </ul>
      <div className="hidden grid-cols-[minmax(0,1fr)_minmax(80px,200px)_minmax(0,1fr)] sm:grid" role="img" aria-label={`Ligações: ${left.map((n) => `${n} usa ${dbs.filter((d) => d.used_by?.includes(n)).map((d) => d.name).join(", ")}`).join("; ")}`}>
        <ol className="flex flex-col">
          {left.map((n) => (
            <li key={n} className="flex items-center justify-end truncate text-right font-medium" style={{ height: ROW }}>
              {n}
            </li>
          ))}
        </ol>
        <svg viewBox={`0 0 100 ${h}`} preserveAspectRatio="none" className="w-full" style={{ height: h }} aria-hidden="true">
          {links.map(([a, b], i) => (
            <path key={i} d={`M0 ${y(a)} C 50 ${y(a)}, 50 ${y(b)}, 100 ${y(b)}`} fill="none" className="stroke-accent" strokeWidth="1.5" vectorEffect="non-scaling-stroke" />
          ))}
        </svg>
        <ol className="flex flex-col">
          {right.map((n) => (
            <li key={n} className="flex items-center truncate text-muted" style={{ height: ROW }}>
              {n}
            </li>
          ))}
        </ol>
      </div>
    </section>
  );
}

function Projects({ apps, res }: { apps: AppInfo[]; res?: Record<string, Resource> }) {
  return (
    <section aria-labelledby="projetos">
      <SectionTitle>
        <span id="projetos">Projetos</span>
      </SectionTitle>
      <ul className="divide-y divide-separator overflow-hidden rounded-[14px] border border-border bg-surface">
        {apps.map((a) => {
          const l = live(a, res);
          return (
            <li key={a.name}>
              <a href={`/apps/${encodeURIComponent(a.name)}/`} className="group flex items-center gap-4 px-4 py-3.5 text-foreground no-underline transition-colors duration-150 hover:bg-surface-secondary sm:px-5">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                    <span className="truncate font-semibold">{a.name}</span>
                    <Status view={appStatus(l.status, l.state, a.node ?? "")} />
                  </div>
                  <p className="mt-0.5 truncate text-[13px] text-muted">{a.domain || a.url || a.repo.replace(/^https:\/\/github\.com\//, "")}</p>
                </div>
                <span className="num hidden text-right text-[13px] text-muted sm:block">
                  {l.cpu != null && <span className="block">CPU {percent(l.cpu)}</span>}
                  {l.mem != null && <span className="block">RAM {bytes(l.mem)}</span>}
                </span>
                <ArrowRight className="size-4 text-muted opacity-0 transition-opacity group-hover:opacity-100" aria-hidden="true" />
              </a>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

const dbNames: Record<string, string> = { postgres: "PostgreSQL", mysql: "MySQL", mariadb: "MariaDB", mongodb: "MongoDB", redis: "Redis" };

function Databases({ dbs, res }: { dbs: DBInfo[]; res?: Record<string, Resource> }) {
  return (
    <section aria-labelledby="bancos">
      <SectionTitle>
        <span id="bancos">Bancos de dados</span>
      </SectionTitle>
      <ul className="divide-y divide-separator overflow-hidden rounded-[14px] border border-border bg-surface">
        {dbs.map((d) => {
          const r = res?.[d.name];
          const used = d.used_by?.length ? `usado por ${d.used_by.join(", ")}` : "ainda não usado por nenhum projeto";
          return (
            <li key={d.name}>
              <a href={`/databases/${encodeURIComponent(d.name)}/`} className="group flex items-center gap-4 px-4 py-3.5 text-foreground no-underline transition-colors duration-150 hover:bg-surface-secondary sm:px-5">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                    <span className="truncate font-semibold">{d.name}</span>
                    <Status view={dbStatus(r?.status ?? d.status, r?.state ?? d.state)} />
                  </div>
                  <p className="mt-0.5 truncate text-[13px] text-muted">
                    {dbNames[d.kind] ?? d.kind} · {used}
                  </p>
                </div>
                <ArrowRight className="size-4 text-muted opacity-0 transition-opacity group-hover:opacity-100" aria-hidden="true" />
              </a>
            </li>
          );
        })}
      </ul>
    </section>
  );
}

type Todo = { key: string; text: string; href: string; action: string };

function Todos({ apps, dbs, overview }: { apps: AppInfo[]; dbs: DBInfo[]; overview: Overview | null }) {
  const todos = useMemo(() => {
    const out: Todo[] = [];
    for (const a of apps) {
      const l = live(a, overview?.res);
      if (l.status === "failed") out.push({ key: "f" + a.name, text: `${a.name} não foi publicado na última tentativa.`, href: `/apps/${encodeURIComponent(a.name)}/`, action: "Ver o que houve" });
      else if (a.missing_env?.length)
        out.push({ key: "e" + a.name, text: `${a.name} usa variáveis que ainda não têm valor: ${a.missing_env.slice(0, 3).join(", ")}.`, href: `/apps/${encodeURIComponent(a.name)}/#variaveis`, action: "Preencher" });
      else if (!a.domain && l.status === "deployed") out.push({ key: "d" + a.name, text: `${a.name} ainda não tem endereço próprio.`, href: `/apps/${encodeURIComponent(a.name)}/#dominios`, action: "Adicionar domínio" });
    }
    for (const d of dbs) {
      if (d.status === "failed") out.push({ key: "b" + d.name, text: `O banco ${d.name} não ficou pronto.`, href: `/databases/${encodeURIComponent(d.name)}/`, action: "Ver o que houve" });
    }
    const h = overview?.host;
    if (h && h.disk_total > 0 && h.disk_used / h.disk_total > 0.85) out.push({ key: "disk", text: "O disco do servidor está quase cheio.", href: "/settings", action: "Liberar espaço" });
    return out;
  }, [apps, dbs, overview]);

  if (todos.length === 0) return null;
  return (
    <section aria-labelledby="pendencias">
      <SectionTitle>
        <span id="pendencias">Pendências</span>
      </SectionTitle>
      <ul className="flex flex-col gap-2">
        {todos.slice(0, 5).map((t) => (
          <li key={t.key} className="flex flex-wrap items-center gap-x-4 gap-y-2 rounded-[14px] border border-border bg-surface px-4 py-3 sm:px-5">
            <CircleAlert className="size-[18px] shrink-0 text-warning" aria-hidden="true" />
            <span className="min-w-0 flex-1">{t.text}</span>
            <a href={t.href} className="text-[13px] font-semibold text-accent no-underline hover:underline">
              {t.action}
            </a>
          </li>
        ))}
      </ul>
    </section>
  );
}

function ServerCard({ overview }: { overview: Overview | null }) {
  const h = overview?.host;
  return (
    <section aria-labelledby="servidor">
      <SectionTitle>
        <span id="servidor">Este servidor</span>
      </SectionTitle>
      <Card>
        <Card.Content className="flex flex-col gap-4">
          {!h ? (
            <>
              <Skeleton className="h-8 rounded-lg" />
              <Skeleton className="h-8 rounded-lg" />
              <Skeleton className="h-8 rounded-lg" />
            </>
          ) : (
            <>
              <Meter label="Processador" value={h.load[0]} max={h.cpus} detail={`${h.load[0].toLocaleString("pt-BR", { maximumFractionDigits: 1 })} de ${h.cpus} núcleos`} />
              <Meter label="Memória" value={h.mem_used} max={h.mem_total} detail={`${bytes(h.mem_used)} de ${bytes(h.mem_total)}`} />
              <Meter label="Disco" value={h.disk_used} max={h.disk_total} detail={`${bytes(h.disk_used)} de ${bytes(h.disk_total)}`} />
            </>
          )}
        </Card.Content>
      </Card>
    </section>
  );
}

/** resourceLabel turns the Docker housekeeping of another server ("prune@srv2", "disk@srv2") into words. */
function resourceLabel(resource: string): string {
  const m = /^(prune|disk)@(.+)$/.exec(resource);
  if (!m) return resource;
  return m[1] === "prune" ? `Limpeza no servidor ${m[2]}` : `Disco do servidor ${m[2]}`;
}

function Activity({ overview }: { overview: Overview | null }) {
  const events = overview?.events ?? [];
  return (
    <section aria-labelledby="acoes">
      <SectionTitle>
        <span id="acoes">Últimas ações</span>
      </SectionTitle>
      {events.length === 0 ? (
        <p className="text-muted">Nada por aqui ainda.</p>
      ) : (
        <ol className="flex flex-col">
          {events.slice(0, 8).map((e, i) => (
            <li key={i} className="flex gap-3 border-l border-separator py-2 pl-4">
              <div className="min-w-0">
                <p className={`text-pretty ${e.level === "error" ? "text-danger" : ""}`}>
                  <span className="font-medium">{resourceLabel(e.resource)}</span> · {e.message}
                </p>
                <p className="text-[12.5px] text-muted">{ago(e.ts)}</p>
              </div>
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}

function FirstSteps() {
  // The first two open the "Novo projeto" assistant on their path.
  const options = [
    { href: "/new/?de=github", icon: GitBranch, title: "Do GitHub", text: "Aponte para o repositório. O painel descobre como rodar e publica.", rec: true },
    { href: "/new/?de=modelo", icon: LayoutTemplate, title: "Modelo pronto", text: "n8n, Uptime Kuma, WordPress e outros em um clique." },
    { href: "/databases/new", icon: Database, title: "Banco de dados", text: "PostgreSQL, MySQL, MongoDB ou Redis, já com senha e backup." },
  ];
  return (
    <section aria-labelledby="comecar" className="max-w-[640px]">
      <h1 id="comecar" className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">
        O que você quer colocar no ar?
      </h1>
      <p className="mt-2 text-muted">Escolha um caminho. Dá para mudar tudo depois.</p>
      <ul className="mt-6 flex flex-col gap-3">
        {options.map((o) => (
          <li key={o.href}>
            <a
              href={o.href}
              className={`group flex items-start gap-4 rounded-[14px] border bg-surface p-4 text-foreground no-underline transition-colors duration-150 hover:border-accent sm:p-5 ${
                o.rec ? "border-accent" : "border-border"
              }`}
            >
              <o.icon className="mt-0.5 size-5 shrink-0 text-accent" aria-hidden="true" strokeWidth={1.75} />
              <span className="min-w-0 flex-1">
                <span className="flex flex-wrap items-center gap-2 font-semibold">
                  {o.title}
                  {o.rec && <span className="rounded-full bg-accent-soft px-2 py-0.5 text-[12px] font-semibold text-accent-soft-foreground">Recomendado</span>}
                </span>
                <span className="mt-0.5 block text-muted">{o.text}</span>
              </span>
              <ArrowRight className="mt-0.5 size-4 shrink-0 text-muted transition-transform duration-150 group-hover:translate-x-0.5" aria-hidden="true" />
            </a>
          </li>
        ))}
      </ul>
    </section>
  );
}

function ListSkeleton() {
  return (
    <div className="flex flex-col gap-3" aria-busy="true" aria-label="Carregando projetos">
      {[0, 1, 2].map((i) => (
        <Skeleton key={i} className="h-16 rounded-[14px]" />
      ))}
    </div>
  );
}
