"use client";

import { Button, Card, Skeleton } from "@heroui/react";
import { ArrowRight, CircleAlert, CircleCheck, CircleX, Database, FolderInput, FolderPlus, GitBranch, LayoutTemplate, Plus } from "lucide-react";
import dynamic from "next/dynamic";
import { useEffect, useMemo, useRef, useState } from "react";
import useSWR from "swr";
import { Meter } from "@/components/meter";
import { Done } from "@/components/section";
import { ServiceList, health, liveApp } from "@/components/services";
import { getJSON } from "@/lib/api";
import { ago, bytes } from "@/lib/format";
import { useLive, type Overview } from "@/lib/live";
import { projectHref, projectLabel, servicesText, useProjects, type ProjectList, type ProjectSummary, type ServiceKind } from "@/lib/projects";
import type { AppInfo, DBInfo } from "@/lib/types";

// Início is the projects dashboard (like EasyPanel): the projects as cards, then the services that are
// in no project, the pending items, who uses which database, this server and the latest actions.

const noProjects: ProjectList = { projects: [], unassigned: { apps: [], databases: [] } };

// The "Novo projeto" form is only downloaded when it is opened (Início has the smallest JS budget).
const NewProjectDialog = dynamic(() => import("@/components/new-project").then((m) => m.NewProjectDialog), { ssr: false });
const MoveToProjectDialog = dynamic(() => import("@/components/move-to-project").then((m) => m.MoveToProjectDialog), { ssr: false });

export default function Home() {
  const { overview } = useLive();
  const apps = useSWR("/api/apps", getJSON<AppInfo[]>);
  const dbs = useSWR("/api/databases", getJSON<DBInfo[]>);
  // Moves done elsewhere (CLI, assistant, another tab) do not change the overview: look again now and then.
  const projects = useProjects();
  const [creating, setCreating] = useState(false);

  // A resource appeared or disappeared (created elsewhere, CLI, assistant): reload the lists.
  const names = overview ? Object.keys(overview.res).sort().join(",") : "";
  const seen = useRef("");
  useEffect(() => {
    if (!names) return;
    if (seen.current && seen.current !== names) {
      void apps.mutate();
      void dbs.mutate();
      void projects.mutate();
    }
    seen.current = names;
  }, [names, apps, dbs, projects]);

  // A panel without the projects route still shows its services.
  const plist = projects.data ?? (projects.error ? noProjects : undefined);
  const loading = !apps.data || !dbs.data || !plist;
  const empty = !loading && apps.data!.length === 0 && dbs.data!.length === 0 && plist!.projects.length === 0;
  const dialog = creating && <NewProjectDialog open onClose={() => setCreating(false)} taken={plist?.projects.map((p) => p.name)} />;

  if (!loading && empty)
    return (
      <>
        <FirstSteps onProject={() => setCreating(true)} />
        {dialog}
      </>
    );

  const refresh = () => Promise.all([apps.mutate(), dbs.mutate(), projects.mutate()]);

  return (
    <div className="flex flex-col gap-10">
      <header className="flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
        <div className="min-w-0">
          <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Seus projetos</h1>
          {!loading && <p className="mt-1 text-muted">{summary(apps.data!, dbs.data!, plist!, overview)}</p>}
        </div>
        <Button onPress={() => setCreating(true)}>
          <FolderPlus className="size-4" />
          Novo projeto
        </Button>
      </header>
      {dialog}

      {loading ? (
        <ListSkeleton />
      ) : (
        <>
          <Todos apps={apps.data!} dbs={dbs.data!} overview={overview} />
          <div className="grid gap-10 xl:grid-cols-[1fr_320px]">
            <div className="flex min-w-0 flex-col gap-10">
              <Projects list={plist!} apps={apps.data!} dbs={dbs.data!} overview={overview} onNew={() => setCreating(true)} />
              <Unassigned list={plist!} apps={apps.data!} dbs={dbs.data!} overview={overview} refresh={refresh} />
              <ServiceMap apps={apps.data!} dbs={dbs.data!} />
            </div>
            <aside className="flex min-w-0 flex-col gap-10">
              <ServerCard overview={overview} />
              <Activity overview={overview} />
            </aside>
          </div>
        </>
      )}
    </div>
  );
}

function summary(apps: AppInfo[], dbs: DBInfo[], list: ProjectList, overview: Overview | null): string {
  const n = list.projects.length;
  const parts = [n === 0 ? "Nenhum projeto ainda" : n === 1 ? "1 projeto" : `${n} projetos`];
  const total = apps.length + dbs.length;
  if (total === 0) return `${parts[0]}.`;
  const { up, bad } = health(apps, dbs, overview?.res);
  parts.push(`${up} de ${total} serviços no ar`);
  if (bad) parts.push(bad === 1 ? "1 precisa de atenção" : `${bad} precisam de atenção`);
  return parts.join(" · ");
}

function SectionTitle({ children, action, id }: { children: React.ReactNode; action?: React.ReactNode; id?: string }) {
  return (
    <div className="mb-3 flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
      <h2 id={id} className="text-[15px] leading-[22px] font-semibold">
        {children}
      </h2>
      {action}
    </div>
  );
}

// ---- projects ----

function Projects({ list, apps, dbs, overview, onNew }: { list: ProjectList; apps: AppInfo[]; dbs: DBInfo[]; overview: Overview | null; onNew: () => void }) {
  const byApp = useMemo(() => new Map(apps.map((a) => [a.name, a])), [apps]);
  const byDB = useMemo(() => new Map(dbs.map((d) => [d.name, d])), [dbs]);

  if (list.projects.length === 0) {
    return (
      <section aria-labelledby="projetos">
        <SectionTitle id="projetos">Projetos</SectionTitle>
        <div className="flex flex-col items-start gap-3 rounded-[14px] border border-dashed border-border bg-surface p-5">
          <p className="font-semibold">Organize seus serviços em projetos</p>
          <p className="max-w-[520px] text-[13px] text-muted">Um projeto junta tudo de um mesmo trabalho, como o site, a API e o banco de dados de uma loja. Nada muda nos serviços: é só para achar tudo mais rápido.</p>
          <Button variant="secondary" onPress={onNew}>
            <FolderPlus className="size-4" />
            Criar o primeiro projeto
          </Button>
        </div>
      </section>
    );
  }

  return (
    <section aria-labelledby="projetos">
      <SectionTitle id="projetos">Projetos</SectionTitle>
      <ul className="grid gap-3 sm:grid-cols-2">
        {list.projects.map((p) => {
          const pa = p.apps.map((n) => byApp.get(n)).filter((a): a is AppInfo => !!a);
          const pd = p.databases.map((n) => byDB.get(n)).filter((d): d is DBInfo => !!d);
          // Live counts when every service is known here; the panel's own counts otherwise.
          const live = pa.length === p.apps.length && pd.length === p.databases.length;
          const h = live ? health(pa, pd, overview?.res) : { up: p.running, bad: p.failing };
          return (
            <li key={p.name} className="min-w-0">
              <ProjectCard p={p} up={h.up} bad={h.bad} />
            </li>
          );
        })}
      </ul>
    </section>
  );
}

function ProjectCard({ p, up, bad }: { p: ProjectSummary; up: number; bad: number }) {
  const total = p.apps.length + p.databases.length;
  const names = [...p.apps, ...p.databases];
  return (
    // A plain link: the project page is one page served for every name, so the browser must load it.
    <a href={projectHref(p.name)} className="group flex h-full flex-col gap-2 rounded-[14px] border border-border bg-surface p-4 text-foreground no-underline transition-colors duration-150 hover:border-accent sm:p-5">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h3 className="truncate text-[15px] leading-[22px] font-semibold">{projectLabel(p)}</h3>
          {p.title && <p className="truncate font-mono text-[12px] text-muted">{p.name}</p>}
        </div>
        <ArrowRight className="mt-1 size-4 shrink-0 text-muted transition-transform duration-150 group-hover:translate-x-0.5 group-hover:text-accent" aria-hidden="true" />
      </div>
      {p.description && <p className="line-clamp-2 text-[13px] text-pretty text-muted">{p.description}</p>}
      {names.length > 0 && <p className="truncate text-[13px] text-muted">{names.slice(0, 4).join(", ") + (names.length > 4 ? "…" : "")}</p>}
      <p className="mt-auto flex flex-wrap items-center gap-x-3 gap-y-1 pt-1 text-[13px]">
        <span className="font-medium">{servicesText(total)}</span>
        {total > 0 && (
          <span className="inline-flex items-center gap-1 text-success">
            <CircleCheck className="size-3.5" aria-hidden="true" />
            {up} no ar
          </span>
        )}
        {bad > 0 && (
          <span className="inline-flex items-center gap-1 text-danger">
            <CircleX className="size-3.5" aria-hidden="true" />
            {bad} com problema
          </span>
        )}
      </p>
    </a>
  );
}

// ---- services in no project ----

function Unassigned({ list, apps, dbs, overview, refresh }: { list: ProjectList; apps: AppInfo[]; dbs: DBInfo[]; overview: Overview | null; refresh: () => unknown }) {
  const known = new Set(list.projects.map((p) => p.name));
  const freeApps = apps.filter((a) => !a.project || !known.has(a.project));
  const freeDBs = dbs.filter((d) => !d.project || !known.has(d.project));
  const [moving, setMoving] = useState<{ name: string; kind: ServiceKind } | null>(null);
  const [done, setDone] = useState("");
  if (freeApps.length + freeDBs.length === 0) return null;
  const hasProjects = list.projects.length > 0;

  return (
    <section aria-labelledby="sem-projeto">
      <SectionTitle id="sem-projeto">{hasProjects ? "Serviços sem projeto" : "Seus serviços"}</SectionTitle>
      <div className="flex flex-col gap-3">
        <Done message={done} />
        <ServiceList
          label={hasProjects ? "Serviços sem projeto" : "Seus serviços"}
          apps={freeApps}
          dbs={freeDBs}
          res={overview?.res}
          action={
            hasProjects
              ? (name, kind) => (
                  <Button
                    variant="ghost"
                    size="sm"
                    aria-label={`Mover ${name} para um projeto`}
                    onPress={() => {
                      setDone("");
                      setMoving({ name, kind });
                    }}
                  >
                    <FolderInput className="size-4" aria-hidden="true" />
                    <span className="hidden md:inline">Mover para um projeto</span>
                  </Button>
                )
              : undefined
          }
        />
      </div>
      {moving && (
        <MoveToProjectDialog
          service={moving.name}
          kind={moving.kind}
          onClose={() => setMoving(null)}
          onDone={async (msg) => {
            setDone(msg);
            await refresh();
          }}
        />
      )}
    </section>
  );
}

// ---- service map: which app talks to which database (DESIGN.md's signature) ----

const ROW = 40;

/**
 * ServiceMap draws one line from each app to the databases it uses (the panel already knows them:
 * DBInfo.used_by). It only appears when at least one app uses a database. On a phone the lines
 * become a sentence per app ("usa postgres").
 */
function ServiceMap({ apps, dbs }: { apps: AppInfo[]; dbs: DBInfo[] }) {
  const { left, right, links } = useMemo(() => {
    const used = new Map<string, string[]>(); // app → databases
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
      <SectionTitle id="mapa">Quem usa quem</SectionTitle>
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

type Todo = { key: string; text: string; href: string; action: string };

function Todos({ apps, dbs, overview }: { apps: AppInfo[]; dbs: DBInfo[]; overview: Overview | null }) {
  const todos = useMemo(() => {
    const out: Todo[] = [];
    for (const a of apps) {
      const l = liveApp(a, overview?.res);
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
      <SectionTitle id="pendencias">Pendências</SectionTitle>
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
      <SectionTitle id="servidor">Este servidor</SectionTitle>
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
      <SectionTitle id="acoes">Últimas ações</SectionTitle>
      {events.length === 0 ? (
        <p className="text-muted">Nada por aqui ainda.</p>
      ) : (
        <ol className="flex flex-col">
          {events.slice(0, 8).map((e, i) => (
            <li key={i} className="flex gap-3 border-l border-separator py-2 pl-4">
              <div className="min-w-0">
                <p className={`text-pretty break-words ${e.level === "error" ? "text-danger" : ""}`}>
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

function FirstSteps({ onProject }: { onProject: () => void }) {
  // The first two open the "Novo serviço" assistant on their path.
  const options = [
    { href: "/new/?de=github", icon: GitBranch, title: "Do GitHub", text: "Aponte para o repositório. O painel descobre como rodar e publica.", rec: true },
    { href: "/new/?de=modelo", icon: LayoutTemplate, title: "Modelo pronto", text: "n8n, Uptime Kuma, WordPress e outros em um clique." },
    { href: "/databases/new/", icon: Database, title: "Banco de dados", text: "PostgreSQL, MySQL, MongoDB ou Redis, já com senha e backup." },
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
      <div className="mt-6 flex flex-wrap items-center gap-x-3 gap-y-2 border-t border-separator pt-5">
        <p className="text-[13px] text-muted">Prefere começar organizando?</p>
        <Button variant="ghost" size="sm" onPress={onProject}>
          <Plus className="size-4" />
          Criar um projeto
        </Button>
      </div>
    </section>
  );
}

function ListSkeleton() {
  return (
    <div className="flex flex-col gap-6" aria-busy="true" aria-label="Carregando projetos">
      <div className="grid gap-3 sm:grid-cols-2">
        {[0, 1].map((i) => (
          <Skeleton key={i} className="h-32 rounded-[14px]" />
        ))}
      </div>
      <div className="flex flex-col gap-3">
        {[0, 1, 2].map((i) => (
          <Skeleton key={i} className="h-16 rounded-[14px]" />
        ))}
      </div>
    </div>
  );
}
