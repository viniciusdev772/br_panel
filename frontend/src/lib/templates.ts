// The catalog document of /api/v1/templates (Go: internal/server/api_templates.go).

import type { HostStats } from "./live";

/** One option of a "choice" question, with what the server needs for it (templates.Choice). */
export type TplChoice = {
  value: string;
  label: string;
  mem_mb?: number; // memory the whole server needs
  cores?: number; // processor cores the server needs
  arch?: string[]; // processors the option exists for; absent = all of the template's
};

export type TplField = {
  key: string;
  name: string; // form field name (field_<KEY>)
  label: string;
  hint?: string;
  kind: "text" | "password" | "bool" | "database" | "choice" | string;
  choices?: TplChoice[]; // options of a "choice" question
  version?: boolean; // the answer is the image version (no Versão box under Avançado)
  largest?: boolean; // a resource question: suggest the largest option that fits the server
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
  needs_kvm?: boolean; // runs a virtual machine: the server needs hardware virtualization (KVM)
  arch?: string[]; // processors the image exists for (amd64)
  disk_gb?: number;
  screen?: boolean; // the app page shows its screen (aba Tela)
  screen_hint?: string;
};

export type TplCatalog = { templates: Tpl[]; categories: string[]; auto_domain: boolean };

/** The words of the small badges on a card: only what changes the decision to install. */
export function tplTags(t: Tpl): string[] {
  const tags: string[] = [];
  if (t.needs_domain) tags.push("Pede domínio");
  if (!t.runtimes.includes("systemd")) tags.push("Roda em contêiner");
  else if (t.runtimes.includes("docker")) tags.push("Contêiner opcional");
  if (t.databases?.length) tags.push("Cria banco junto");
  if (t.needs_kvm) tags.push("Precisa de KVM");
  if (t.screen) tags.push("Tela no painel");
  return tags;
}

// ---- What fits the server (the same rules as templates.CheckFit in Go) ----

/**
 * What the form knows about the chosen server; zero values are unknown and never judged. availMB
 * is the memory free right now: other services (another emulator) may already use most of it.
 */
export type Fit = { memMB: number; availMB: number; cores: number; arch: string; kvm?: boolean };

/** A "4 GB" plan shows about 3.6 to 3.9 GB: the kernel keeps part of it (templates.MemSlackMB). */
const MEM_SLACK_MB = 512;

/** The part of an option's mem_mb that stands for "the rest of the server", already in use. */
const REST_MB = 1024;

export function fitOf(h?: HostStats): Fit {
  const mb = (b: number) => Math.floor(b / 1048576);
  return {
    memMB: h ? mb(h.mem_total) : 0,
    availMB: h && h.mem_total > 0 ? Math.max(1, mb(h.mem_total - h.mem_used)) : 0,
    cores: h?.cpus ?? 0,
    arch: h?.virt?.arch ?? "",
    kvm: h?.virt?.kvm,
  };
}

/** fitsNow: the option fits in the memory free right now (not only in the server's total). */
export function fitsNow(c: TplChoice, f: Fit): boolean {
  return !c.mem_mb || !f.availMB || c.mem_mb - REST_MB <= f.availMB;
}

/** needNow is the memory the chosen options take beyond what the server already runs (MB). */
export function needNow(fields: TplField[], answers: Record<string, string>): number {
  const picked = fields.filter((fl) => fl.kind === "choice").map((fl) => choiceOf(fl, answers[fl.name])?.mem_mb ?? 0);
  return Math.max(0, ...picked.map((m) => (m > 0 ? m - REST_MB : 0)));
}

/** memText writes MB the way people read it: "512 MB", "4 GB", "3,5 GB". */
export function memText(mb: number): string {
  if (mb < 1024) return `${mb} MB`;
  return `${(mb / 1024).toFixed(1).replace(/\.0$/, "").replace(".", ",")} GB`;
}

export function choiceFits(c: TplChoice, f: Fit): boolean {
  return (
    (!c.mem_mb || !f.memMB || c.mem_mb <= f.memMB + MEM_SLACK_MB) &&
    (!c.cores || !f.cores || c.cores <= f.cores) &&
    (!c.arch?.length || !f.arch || c.arch.includes(f.arch))
  );
}

/** Why an option does not fit, in a few words ("precisa de 5 GB de memória"). */
export function choiceWhyNot(c: TplChoice, f: Fit): string {
  if (c.arch?.length && f.arch && !c.arch.includes(f.arch)) return "não existe para este processador";
  if (c.mem_mb && f.memMB && c.mem_mb > f.memMB + MEM_SLACK_MB) return `precisa de ${memText(c.mem_mb)} no servidor`;
  if (c.cores && f.cores && c.cores > f.cores) return `precisa de ${c.cores} núcleos`;
  if (!fitsNow(c, f)) return "pouca memória livre agora";
  return "";
}

const choiceOf = (fl: TplField, v: string | undefined) => fl.choices?.find((c) => c.value === (v || fl.default));

/**
 * recommend fills the choice questions the person has not touched with what fits the server:
 * an option that does not fit gives way to the first one that does, and a resource question
 * (largest) gets the largest option that leaves the rest of the server room and still covers
 * what the other answers need (Windows 11 needs 4 GB). With nothing known, it changes nothing.
 */
export function recommend(fields: TplField[], answers: Record<string, string>, touched: Record<string, boolean>, f: Fit): Record<string, string> {
  if (!f.memMB && !f.cores && !f.arch) return answers;
  const out = { ...answers };
  const choices = fields.filter((fl) => fl.kind === "choice" && fl.choices?.length);
  // Prefer what fits in the memory free right now (another emulator may hold the rest), then
  // what fits the server at all.
  const now = (c: TplChoice) => choiceFits(c, f) && fitsNow(c, f);
  for (const fl of choices.filter((x) => !x.largest)) {
    const cur = choiceOf(fl, out[fl.name]);
    if (touched[fl.name] || (cur && now(cur))) continue;
    const first = fl.choices!.find(now) ?? (cur && choiceFits(cur, f) ? cur : fl.choices!.find((c) => choiceFits(c, f)));
    if (first) out[fl.name] = first.value;
  }
  const need = Math.max(0, ...choices.filter((x) => !x.largest).map((fl) => choiceOf(fl, out[fl.name])?.mem_mb ?? 0));
  for (const fl of choices.filter((x) => x.largest)) {
    if (touched[fl.name]) continue;
    const ok = fl.choices!.filter((c) => choiceFits(c, f) && (!c.mem_mb || c.mem_mb >= need));
    // Room for the rest: the option's own number already counts the rest of the server, so
    // only the slack is left out here.
    const roomy = ok.filter((c) => (c.mem_mb ? (!f.memMB || c.mem_mb <= f.memMB) && fitsNow(c, f) : !c.cores || !f.cores || c.cores <= f.cores));
    const pick = roomy.length ? roomy[roomy.length - 1] : ok[0];
    if (pick) out[fl.name] = pick.value;
  }
  return out;
}

/**
 * tplFit says whether a template can run on the server: its processor, KVM and, for every
 * question with requirements, at least one option that fits. ok is null when nothing is known.
 */
export function tplFit(t: Tpl, f: Fit): { ok: boolean | null; why: string } {
  if (!f.arch && !f.memMB) return { ok: null, why: "" };
  if (f.arch && t.arch?.length && !t.arch.includes(f.arch)) return { ok: false, why: "não existe para este processador" };
  if (t.needs_kvm && f.kvm === false) return { ok: false, why: "o servidor não tem KVM" };
  for (const fl of t.fields ?? []) {
    if (fl.kind !== "choice" || !fl.choices?.some((c) => c.mem_mb || c.cores || c.arch)) continue;
    if (!fl.choices.some((c) => choiceFits(c, f))) {
      const light = Math.min(...fl.choices.map((c) => c.mem_mb ?? 0).filter((m) => m > 0));
      return { ok: false, why: Number.isFinite(light) ? `pede pelo menos ${memText(light)} de memória` : "nenhuma opção serve" };
    }
  }
  return { ok: true, why: "" };
}
