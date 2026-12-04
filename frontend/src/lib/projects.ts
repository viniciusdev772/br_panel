// Projects group services (apps and databases), like the projects of EasyPanel. The panel's JSON:
// GET /api/v1/projects and GET /api/v1/projects/{name} (internal/server/projects.go).

import useSWR from "swr";
import { act, getJSON, type Result } from "./api";
import type { AppInfo, DBInfo } from "./types";

export type ProjectSummary = {
  name: string;
  title: string;
  description: string;
  created_at: string;
  apps: string[];
  databases: string[];
  running: number;
  failing: number;
};

export type ProjectList = {
  projects: ProjectSummary[];
  unassigned: { apps: string[]; databases: string[] };
};

export type ProjectDetail = {
  name: string;
  title: string;
  description: string;
  created_at: string;
  apps: AppInfo[];
  databases: DBInfo[];
  running: number;
  failing: number;
};

export type ServiceKind = "app" | "database";

/** The rule of the panel for project names (validate.ProjectName): 2 to 32 of a-z, 0-9 and -, starting with a letter. */
export const projectNameRe = /^[a-z][a-z0-9-]{1,31}$/;
export const projectNameHint = "De 2 a 32 letras minúsculas, números e -, começando com letra.";
export const maxTitle = 60;
export const maxDescription = 300;

/** projectNameError explains what is wrong with a project name, or "" when it is fine. */
export function projectNameError(name: string, taken: string[] = []): string {
  if (!name) return "Informe o nome.";
  if (!projectNameRe.test(name)) return projectNameHint;
  if (taken.includes(name)) return "Já existe um projeto com esse nome.";
  return "";
}

/** slugify suggests a project name from a title: lower case, no accents, spaces → hyphen. */
export function slugify(title: string): string {
  return title
    .normalize("NFD")
    .replace(/\p{M}/gu, "")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^[^a-z]+/, "")
    .slice(0, 32)
    .replace(/-+$/, "");
}

/** projectLabel is what the screens call a project: its title, or its name when it has none. */
export function projectLabel(p: { name: string; title?: string }): string {
  return p.title?.trim() || p.name;
}

/** projectHref is the page of a project (one page built for "_", served for every name: load it fully). */
export function projectHref(name: string): string {
  return `/projects/${encodeURIComponent(name)}/`;
}

/** servicesText is "1 serviço" / "3 serviços". */
export function servicesText(n: number): string {
  if (n === 0) return "Nenhum serviço";
  return n === 1 ? "1 serviço" : `${n} serviços`;
}

/** healthText is the short status line of a project: "3 no ar · 1 com problema". */
export function healthText(running: number, failing: number, total: number): string {
  if (total === 0) return "Vazio";
  const parts: string[] = [];
  parts.push(`${running} no ar`);
  if (failing) parts.push(`${failing} com problema`);
  return parts.join(" · ");
}

/** useProjects keeps the list of projects (and of services with no project). */
export function useProjects(enabled = true) {
  return useSWR(enabled ? "/api/v1/projects" : null, getJSON<ProjectList>);
}

/** addToProject moves a service into a project (it leaves the previous one, if any). */
export function addToProject(project: string, service: string, kind: ServiceKind): Promise<Result> {
  return act(`/projects/${encodeURIComponent(project)}/add`, { service, kind });
}

/** removeFromProject takes a service out of its project; nothing is deleted. */
export function removeFromProject(project: string, service: string, kind: ServiceKind): Promise<Result> {
  return act(`/projects/${encodeURIComponent(project)}/remove`, { service, kind });
}

/** moveService puts a service in the project `to` ("" = no project), coming from `from` ("" = none). */
export async function moveService(service: string, kind: ServiceKind, from: string, to: string): Promise<Result> {
  if (to === from) return { ok: true };
  if (to) return addToProject(to, service, kind);
  return removeFromProject(from, service, kind);
}

/** projectFromURL reads ?project= of the address (creation flows), or "" when absent or malformed. */
export function projectFromURL(): string {
  if (typeof window === "undefined") return "";
  const p = new URLSearchParams(window.location.search).get("project") ?? "";
  return projectNameRe.test(p) ? p : "";
}

/** withProject adds ?project= (or &project=) to an address when a project is set. */
export function withProject(href: string, project: string): string {
  if (!project) return href;
  return `${href}${href.includes("?") ? "&" : "?"}project=${encodeURIComponent(project)}`;
}
