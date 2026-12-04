"use client";

import { Description, Label, ListBox, Select, Spinner } from "@heroui/react";
import { ArrowLeft, FolderOpen } from "lucide-react";
import Link from "next/link";
import { useEffect, useState } from "react";
import { FormError } from "@/components/form-error";
import { Done, Section } from "@/components/section";
import { errorText } from "@/lib/api";
import { moveService, projectHref, projectLabel, useProjects, type ProjectSummary, type ServiceKind } from "@/lib/projects";

const NONE = "__none";

/** ProjectSelect picks a project, with "Nenhum projeto" first. */
export function ProjectSelect({
  label = "Projeto",
  value,
  onChange,
  projects,
  hint,
  isDisabled,
  allowNone = true,
  className = "w-full max-w-[320px]",
}: {
  label?: string;
  value: string;
  onChange: (name: string) => void;
  projects: ProjectSummary[];
  hint?: React.ReactNode;
  isDisabled?: boolean;
  allowNone?: boolean;
  className?: string;
}) {
  const items = [...(allowNone ? [{ id: NONE, text: "Nenhum projeto" }] : []), ...projects.map((p) => ({ id: p.name, text: projectLabel(p) }))];
  return (
    <Select className={className} value={value || NONE} onChange={(v) => onChange(v == null || v === NONE ? "" : String(v))} isDisabled={isDisabled}>
      <Label>{label}</Label>
      <Select.Trigger>
        <Select.Value />
        <Select.Indicator />
      </Select.Trigger>
      <Select.Popover>
        <ListBox>
          {items.map((o) => (
            <ListBox.Item key={o.id} id={o.id} textValue={o.text}>
              {o.text}
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </Select.Popover>
      {hint && <Description>{hint}</Description>}
    </Select>
  );
}

/**
 * ProjectPick is the project question of the creation flows (new app, database, template). It shows
 * nothing while there is no project; a project that no longer exists falls back to none.
 */
export function ProjectPick({ value, onChange }: { value: string; onChange: (name: string) => void }) {
  const { data } = useProjects();
  const projects = data?.projects ?? [];
  const known = projects.find((p) => p.name === value);
  useEffect(() => {
    if (data && value && !data.projects.some((p) => p.name === value)) onChange("");
  }, [data, value, onChange]);
  if (projects.length === 0) return null;
  return (
    <ProjectSelect
      value={known ? value : ""}
      onChange={onChange}
      projects={projects}
      hint={known ? `Vai entrar no projeto ${projectLabel(known)}.` : "Fica fora dos projetos. Dá para mover depois."}
    />
  );
}

/** ProjectNote is the short line at the top of a creation flow that came from a project page. */
export function ProjectNote({ value, className = "" }: { value: string; className?: string }) {
  const { data } = useProjects(!!value);
  const p = data?.projects.find((x) => x.name === value);
  if (!value || !p) return null;
  return (
    <p className={`flex items-center gap-2 text-[13px] text-muted ${className}`}>
      <FolderOpen className="size-4 shrink-0" aria-hidden="true" strokeWidth={1.75} />
      <span>
        Vai entrar no projeto <b className="font-semibold text-foreground">{projectLabel(p)}</b>.
      </span>
    </p>
  );
}

/**
 * ServiceBack is the link above the title of a service page: "← Projeto: X" when the service is in a
 * project (the breadcrumb), otherwise the usual way back.
 */
export function ServiceBack({ project, href, label }: { project?: string; href: string; label: string }) {
  const { data } = useProjects(!!project);
  if (!project) {
    return (
      <Link href={href} className="inline-flex w-fit items-center gap-1.5 text-[13px] text-muted no-underline hover:text-foreground">
        <ArrowLeft className="size-4" aria-hidden="true" />
        {label}
      </Link>
    );
  }
  const p = data?.projects.find((x) => x.name === project);
  return (
    // A plain link: the project page is one page served for every name.
    <a href={projectHref(project)} className="inline-flex w-fit max-w-full items-center gap-1.5 text-[13px] text-muted no-underline hover:text-foreground">
      <ArrowLeft className="size-4 shrink-0" aria-hidden="true" />
      <span className="truncate">
        Projeto: <span className="font-semibold text-accent">{p ? projectLabel(p) : project}</span>
      </span>
    </a>
  );
}

/** ProjectSection moves a service between projects from its own page (Configurações / Avançado). */
export function ProjectSection({ service, kind, current, refresh }: { service: string; kind: ServiceKind; current: string; refresh: () => unknown }) {
  const { data, mutate } = useProjects();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");
  const projects = data?.projects ?? [];

  const change = async (to: string) => {
    if (to === current) return;
    setBusy(true);
    setError("");
    setDone("");
    try {
      const res = await moveService(service, kind, current, to);
      setDone(to ? res.message || "Serviço movido." : "Serviço saiu do projeto. Nada foi apagado.");
      await Promise.all([refresh(), mutate()]);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Section title="Projeto" help="Projetos só organizam a lista. Trocar de projeto não muda nada no serviço nem o tira do ar.">
      {!data ? (
        <Spinner size="sm" />
      ) : projects.length === 0 ? (
        <p className="text-[13px] text-muted">
          Você ainda não tem projetos.{" "}
          <a href="/" className="font-semibold text-accent no-underline hover:underline">
            Criar um na tela Projetos
          </a>
        </p>
      ) : (
        <div className="flex flex-col gap-3">
          <ProjectSelect value={current} onChange={(v) => void change(v)} projects={projects} isDisabled={busy} />
          <FormError message={error} />
          <Done message={done} />
        </div>
      )}
    </Section>
  );
}
