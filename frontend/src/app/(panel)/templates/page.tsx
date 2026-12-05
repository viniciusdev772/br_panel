"use client";

import { Chip, Label, SearchField, Skeleton } from "@heroui/react";
import { ArrowRight } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import useSWR from "swr";
import { ProjectNote } from "@/components/project-select";
import { errorText, getJSON } from "@/lib/api";
import { projectFromURL, withProject } from "@/lib/projects";
import { fitOf, tplFit, tplTags, type Fit, type Tpl, type TplCatalog } from "@/lib/templates";
import type { ServersResponse } from "@/lib/types";

const norm = (s: string) => s.normalize("NFD").replace(/\p{M}/gu, "").toLowerCase();

export default function TemplatesPage() {
  const { data, error } = useSWR("/api/v1/templates", getJSON<TplCatalog>);
  // This server's facts: the cards of the emulators say whether they run here.
  const { data: servers } = useSWR("/api/v1/servers", getJSON<ServersResponse>);
  const here = fitOf(servers?.servers.find((s) => s.local)?.host);
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState("");
  // ?project=<name> (from a project page) goes on to the install page of the chosen template.
  const [project, setProject] = useState("");
  useEffect(() => setProject(projectFromURL()), []);

  const shown = useMemo(() => {
    const q = norm(query.trim());
    return (data?.templates ?? []).filter((t) => (!category || t.category === category) && (!q || norm(`${t.name} ${t.summary} ${t.category}`).includes(q)));
  }, [data, query, category]);

  return (
    <div className="flex flex-col gap-8">
      <header>
        <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Modelos prontos</h1>
        <p className="mt-1 max-w-[560px] text-muted">Programas conhecidos que o painel instala por você. Escolha um, responda poucas perguntas e ele fica no ar.</p>
        <ProjectNote value={project} className="mt-2" />
      </header>

      <div className="flex flex-col gap-4">
        <SearchField name="busca" value={query} onChange={setQuery} className="max-w-[420px]">
          <Label>Buscar modelo</Label>
          <SearchField.Group>
            <SearchField.SearchIcon />
            <SearchField.Input placeholder="Nome ou o que faz" />
            <SearchField.ClearButton />
          </SearchField.Group>
        </SearchField>
        {data && (
          <div role="group" aria-label="Categorias" className="flex flex-wrap gap-2">
            {["", ...data.categories].map((c) => (
              <button
                key={c || "todos"}
                type="button"
                aria-pressed={category === c}
                onClick={() => setCategory(c)}
                className={`rounded-full border px-3.5 py-1.5 text-[13.5px] font-medium transition-colors duration-150 ${
                  category === c ? "border-accent bg-accent-soft text-accent-soft-foreground" : "border-border text-muted hover:bg-default hover:text-foreground"
                }`}
              >
                {c || "Todos"}
              </button>
            ))}
          </div>
        )}
      </div>

      {error ? (
        <p role="alert" className="text-danger">
          {errorText(error)}
        </p>
      ) : !data ? (
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
          {Array.from({ length: 6 }).map((_, i) => (
            <Skeleton key={i} className="h-36 rounded-[14px]" />
          ))}
        </div>
      ) : shown.length === 0 ? (
        <p className="text-muted">Nenhum modelo combina com essa busca. Tente outra palavra ou escolha &quot;Todos&quot;.</p>
      ) : (
        <ul className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
          {shown.map((t) => (
            <li key={t.id}>
              <TemplateCard t={t} project={project} here={here} />
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function TemplateCard({ t, project, here }: { t: Tpl; project: string; here: Fit }) {
  const tags = tplTags(t);
  // Only the templates that depend on the machine (emulators) get the verdict.
  const sized = !!t.needs_kvm || (t.arch?.length ?? 0) > 0 || (t.fields ?? []).some((f) => f.choices?.some((c) => c.mem_mb || c.cores || c.arch?.length));
  const fit = sized ? tplFit(t, here) : { ok: null, why: "" };
  return (
    // A plain link: the install page is one template served for every id, so the browser must load it.
    <a
      href={withProject(`/templates/${encodeURIComponent(t.id)}/`, project)}
      className="group flex h-full flex-col gap-3 rounded-[14px] border border-border bg-surface p-5 text-foreground no-underline transition-colors duration-150 hover:border-accent"
    >
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 className="truncate text-[16px] font-semibold">{t.name}</h2>
          <p className="text-[12.5px] text-muted">{t.category}</p>
        </div>
        <ArrowRight className="mt-1 size-4 shrink-0 text-muted transition-transform duration-150 group-hover:translate-x-0.5 group-hover:text-accent" aria-hidden="true" />
      </div>
      <p className="text-muted">{t.summary}</p>
      {(tags.length > 0 || fit.ok !== null) && (
        <div className="mt-auto flex flex-wrap gap-1.5 pt-1">
          {fit.ok === true && (
            <Chip size="sm" variant="soft" color="success">
              Funciona neste servidor
            </Chip>
          )}
          {fit.ok === false && (
            <Chip size="sm" variant="soft" color="danger">
              Não roda aqui: {fit.why}
            </Chip>
          )}
          {tags.map((x) => (
            <Chip key={x} size="sm" variant="soft">
              {x}
            </Chip>
          ))}
        </div>
      )}
    </a>
  );
}
