// The catalog document of /api/v1/templates (Go: internal/server/api_templates.go).

export type TplField = {
  key: string;
  name: string; // form field name (field_<KEY>)
  label: string;
  hint?: string;
  kind: "text" | "password" | "bool" | "database" | string;
  default?: string;
  min?: number;
  db_kinds?: string[];
  options?: string[];
  optional?: boolean; // blank is fine: goes under "Avançado"
  confirm?: boolean; // must be ticked (opens ports to the internet)
  from_domain?: boolean; // blank = the domain without its first label
};

export type TplEndpoint = { id: string; label: string; hint?: string; field: string };

export type Tpl = {
  id: string;
  name: string;
  category: string;
  summary: string;
  description: string;
  docs?: string;
  after?: string;
  domain_label?: string;
  domain_hint?: string;
  main_label?: string;
  needs_domain: boolean;
  needs_https: boolean;
  runtimes: string[];
  default_runtime: string;
  systemd_version?: string;
  systemd_hint?: string;
  docker_version?: string;
  docker_hint?: string;
  image?: string;
  compose?: boolean;
  requires?: string[];
  databases?: string[];
  memory_mb?: number;
  public_ports?: number[]; // ports opened to the whole internet
  endpoints?: TplEndpoint[];
  fields?: TplField[];
};

export type TplCatalog = { templates: Tpl[]; categories: string[]; auto_domain: boolean };

/** The words of the small badges on a card: only what changes the decision to install. */
export function tplTags(t: Tpl): string[] {
  const tags: string[] = [];
  if (t.needs_domain) tags.push("Pede domínio");
  if (!t.runtimes.includes("systemd")) tags.push("Roda em contêiner");
  else if (t.runtimes.includes("docker")) tags.push("Contêiner opcional");
  if (t.databases?.length) tags.push("Cria banco junto");
  return tags;
}
