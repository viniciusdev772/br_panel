"use client";

import { Alert, Button, Description, FieldError, Input, Label, SearchField, Skeleton, Spinner, Switch, TextField } from "@heroui/react";
import { ArrowLeft, ArrowRight, Box, Database, GitBranch, LayoutTemplate, Lock, Plus, Server, Sparkles, X } from "lucide-react";
import Link from "next/link";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import useSWR from "swr";
import { Choice } from "@/components/choice";
import { FormError } from "@/components/form-error";
import { ProjectNote, ProjectPick } from "@/components/project-select";
import { act, errorText, getJSON } from "@/lib/api";
import { projectFromURL, withProject } from "@/lib/projects";
import { useSession } from "@/lib/session";
import type { Detection, GitHubRepo, NewProjectInfo, ServersResponse, TemplateInfo } from "@/lib/types";
import { ContainerAdvanced, DockerStatus, composeRemoteText, ImageFields, dockerFields, emptyContainer, imageError, nameFromImage, type ContainerOpts, type DockerSource } from "./docker";

// "Novo serviço" (DESIGN.md, Assistente): one question per screen, the panel detects and the person
// confirms, and every screen has a "do it later". It ends in the same POST /apps the classic form,
// the CLI and the assistant use; nothing here is a rule of its own except friendlier checks.

type Step = "kind" | "template" | "image" | "repo" | "detect" | "vars" | "where" | "address" | "review";
type Address = "auto" | "domain" | "later";
type EnvRow = { id: number; key: string; value: string; required: boolean; found: boolean };

// The GitHub path, in order; the progress bar counts these.
const basePath: Step[] = ["repo", "detect", "vars", "address", "review"];
// With more than one server there is a question "Onde vai rodar?" before the address.
const multiPath: Step[] = ["repo", "detect", "vars", "where", "address", "review"];
// A ready Docker image has no repository to detect; containers always run on this server for now.
const imagePath: Step[] = ["image", "vars", "address", "review"];
const imageMultiPath: Step[] = ["image", "vars", "where", "address", "review"];

const nameRe = /^[a-z][a-z0-9-]{1,31}$/;
const envKeyRe = /^[A-Za-z_][A-Za-z0-9_]*$/;
const domainRe = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$/;
const branchRe = /^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$/;
const nodeTools = ["node", "npm", "pnpm", "yarn"];

function freeName(base: string, taken: string[]): string {
  let n = base.toLowerCase().replace(/[^a-z0-9-]+/g, "-").replace(/^[^a-z]+/, "").replace(/-+$/, "").slice(0, 32).replace(/-+$/, "");
  if (!nameRe.test(n)) n = "servico";
  if (!taken.includes(n)) return n;
  for (let i = 2; i < 100; i++) {
    const c = `${n.slice(0, 29)}-${i}`;
    if (!taken.includes(c)) return c;
  }
  return n;
}

function repoLabel(repo: string): string {
  return repo.replace(/^https:\/\/github\.com\//, "").replace(/\.git$/, "");
}

function repoError(repo: string): string {
  const r = repo.trim();
  if (!r) return "Informe o endereço do repositório.";
  if (/\s/.test(r) || r.startsWith("-")) return "O endereço não pode ter espaços.";
  if (!/^(https:\/\/|ssh:\/\/|git@[^:]+:)/.test(r)) return "Use um endereço que comece com https://, como https://github.com/voce/meu-site.";
  if (/^https:\/\/[^/]*@/.test(r)) return "Não coloque usuário ou senha no endereço. Para repositórios privados, conecte o GitHub em Configurações.";
  return "";
}

export default function NewProjectPage() {
  const { data: session } = useSession();
  const { data: info } = useSWR("/api/v1/new-project", getJSON<NewProjectInfo>);
  const { data: servers } = useSWR("/api/v1/servers", getJSON<ServersResponse>);
  const [step, setStep] = useState<Step>("kind");
  const [kind, setKind] = useState("github");
  const [node, setNode] = useState("local");
  // "runtime" is the choice between running natively (systemd) and in a container.
  const [runtime, setRuntime] = useState<"systemd" | "docker">("systemd");
  const [dSource, setDSource] = useState<DockerSource>("image");
  const [cont, setCont] = useState<ContainerOpts>(emptyContainer);
  const setContainer = (p: Partial<ContainerOpts>) => setCont((o) => ({ ...o, ...p }));
  const container = runtime === "docker";
  const imageFlow = container && dSource === "image";
  const severalServers = (servers?.servers.length ?? 0) > 1;
  const multi = severalServers;
  const composeFlow = container && dSource === "compose";
  // "Automático" never places a container elsewhere (the panel keeps it here) and Compose only runs here.
  const effNode = (container && node === "auto") || (composeFlow && node !== "local") ? "local" : node;
  const path = imageFlow ? (multi ? imageMultiPath : imagePath) : multi ? multiPath : basePath;
  const nodeTouched = useRef(false);
  const remote = multi && effNode !== "local";

  const [repo, setRepo] = useState("");
  const [branch, setBranch] = useState("main");
  const [root, setRoot] = useState("");

  const [det, setDet] = useState<Detection | null>(null);
  const [detecting, setDetecting] = useState(false);
  const [detectError, setDetectError] = useState("");
  const [pickRoot, setPickRoot] = useState(false);

  const [editing, setEditing] = useState(false);
  const [build, setBuild] = useState("");
  const [start, setStart] = useState("");
  const [port, setPort] = useState("");

  const [env, setEnv] = useState<EnvRow[]>([]);
  const [address, setAddress] = useState<Address>("auto");
  const [domain, setDomain] = useState("");
  const [name, setName] = useState("");
  const [nameEdited, setNameEdited] = useState(false);
  const [autoDeploy, setAutoDeploy] = useState(true);
  const [publishing, setPublishing] = useState(false);
  const [publishError, setPublishError] = useState("");
  // ?project=<name>: the project page sends people here to create a service inside it.
  const [project, setProject] = useState("");

  // The Início page links straight to a path: /new/?de=github or ?de=modelo.
  useEffect(() => {
    setProject(projectFromURL());
    const de = new URLSearchParams(window.location.search).get("de");
    if (de === "github") setStep("repo");
    if (de === "modelo") {
      setKind("template");
      setStep("template");
    }
  }, []);

  useEffect(() => {
    if (info && !info.auto_base) setAddress((a) => (a === "auto" ? "later" : a));
  }, [info]);

  // The temporary address points at the panel's own IP, so it only fits this server.
  useEffect(() => {
    if (remote) setAddress((a) => (a === "auto" ? "domain" : a));
  }, [remote]);

  // With other servers online, "Automático" is the suggested choice until the person picks one.
  const hasOtherOnline = !!servers?.servers.some((s) => !s.local && s.online);
  useEffect(() => {
    if (hasOtherOnline && !nodeTouched.current) setNode("auto");
  }, [hasOtherOnline]);

  useEffect(() => {
    window.scrollTo({ top: 0 });
  }, [step]);

  const taken = useMemo(() => info?.taken ?? [], [info]);

  const detect = async (opts: { root?: string; ai?: boolean } = {}) => {
    const dir = opts.root ?? root;
    setStep("detect");
    setDetecting(true);
    setDetectError("");
    setPickRoot(false);
    try {
      const d = (await act("/apps/detect", { repo: repo.trim(), branch: branch.trim() || "main", root_dir: dir, ai: opts.ai ? "1" : undefined })) as unknown as Detection;
      setDet(d);
      setContainer({ file: d.docker?.file ?? "", context: d.docker?.context ?? "" });
      setRoot(d.root ?? dir);
      setBuild(d.build ?? "");
      setStart(d.start ?? "");
      setPort("");
      setEditing(!d.kind && !(d.apps?.length && !dir));
      if (!nameEdited) setName(freeName(d.name || repoLabel(repo).split("/").pop() || "servico", taken));
      // Keys found in the code come first, values the person already typed are kept.
      setEnv((rows) => {
        const typed = new Map(rows.map((r) => [r.key, r]));
        const found: EnvRow[] = (d.env_vars ?? []).map((v, i) => ({ id: i, key: v.name, value: typed.get(v.name)?.value ?? "", required: v.required, found: true }));
        const extra = rows.filter((r) => !r.found && !found.some((f) => f.key === r.key));
        return [...found, ...extra.map((r, i) => ({ ...r, id: found.length + i }))];
      });
    } catch (e) {
      setDet(null);
      setDetectError(errorText(e));
    } finally {
      setDetecting(false);
    }
  };

  // Commands go to the panel only when they differ from what it would detect again at publish time:
  // left empty, the deploy detects (and installs Node.js when the project needs it).
  const commandFields = () => {
    const out: Record<string, string> = {};
    const known = det?.kind && !det.ai;
    if (!known || start.trim() !== (det?.start ?? "")) {
      out.start_cmd = start.trim();
      out.build_cmd = build.trim();
    } else if (build.trim() !== (det?.build ?? "")) {
      out.build_cmd = build.trim();
    }
    if (port.trim()) out.port = port.trim();
    return out;
  };

  const isGitHub = /^(https:\/\/github\.com\/|git@github\.com:)/.test(repo.trim());
  const canAutoDeploy = !!info?.github && isGitHub && !imageFlow;

  const publish = async () => {
    setPublishing(true);
    setPublishError("");
    try {
      const res = await act("/apps", {
        name,
        repo: imageFlow ? undefined : repo.trim(),
        branch: imageFlow ? undefined : branch.trim() || "main",
        root_dir: imageFlow || container ? undefined : root,
        domain: address === "auto" ? "auto" : address === "domain" ? domain.trim().toLowerCase() : "",
        env: env
          .filter((r) => r.key && r.value)
          .map((r) => `${r.key}=${r.value}`)
          .join("\n"),
        auto_deploy: canAutoDeploy && autoDeploy,
        node: remote ? effNode : undefined,
        project: project || undefined,
        ...(container ? dockerFields(dSource, cont, address !== "later") : commandFields()),
      });
      // "Vai rodar em servidor X…" (node=auto) is shown on the progress screen of the project page.
      if (res.message) {
        try {
          sessionStorage.setItem(`brp-placed:${name}`, res.message);
        } catch {
          // storage blocked: the project page still shows the server it runs on
        }
      }
      // The project page is a template page served for any name: a full load, not a client route.
      window.location.assign(`/apps/${encodeURIComponent(name)}/`);
    } catch (e) {
      setPublishError(errorText(e));
      setPublishing(false);
    }
  };

  const index = path.indexOf(step);
  const progress = step === "kind" || step === "template" ? 0 : index + 1;

  return (
    <div className="mx-auto max-w-[640px]">
      <div className="mb-8 h-1 overflow-hidden rounded-full bg-default" role="progressbar" aria-label="Progresso" aria-valuemin={0} aria-valuemax={path.length} aria-valuenow={progress}>
        <div className="h-full rounded-full bg-accent transition-[width] duration-300 ease-out" style={{ width: `${Math.max(4, (progress / path.length) * 100)}%` }} />
      </div>
      {step !== "review" && <ProjectNote value={project} className="-mt-4 mb-6" />}

      {step === "kind" && (
        <KindStep
          kind={kind}
          setKind={setKind}
          project={project}
          onNext={(k) => {
            if (k === "template") return setStep("template");
            if (k === "docker") {
              setRuntime("docker");
              setDSource("image");
              return setStep("image");
            }
            setRuntime("systemd");
            setStep("repo");
          }}
        />
      )}

      {step === "image" && (
        <ImageStep
          o={cont}
          set={setContainer}
          remote={remote}
          onBack={() => setStep("kind")}
          onNext={() => {
            if (!nameEdited) setName(freeName(nameFromImage(cont.image) || "servico", taken));
            setStep("vars");
          }}
        />
      )}

      {step === "template" && <TemplateStep project={project} onBack={() => setStep("kind")} />}

      {step === "repo" && (
        <RepoStep
          github={!!info?.github}
          loadingInfo={!info}
          repo={repo}
          setRepo={(r) => {
            setRepo(r);
            setRoot("");
            setDet(null);
            setRuntime("systemd");
          }}
          branch={branch}
          setBranch={setBranch}
          onBack={() => setStep("kind")}
          onNext={() => detect({ root: "" })}
        />
      )}

      {step === "detect" && (
        <DetectStep
          repo={repo}
          det={det}
          detecting={detecting}
          error={detectError}
          aiReady={!!session?.aiReady}
          pickRoot={pickRoot}
          setPickRoot={setPickRoot}
          root={root}
          editing={editing}
          setEditing={setEditing}
          build={build}
          setBuild={setBuild}
          start={start}
          setStart={setStart}
          port={port}
          setPort={setPort}
          onRetry={(o) => detect(o)}
          onBack={() => setStep("repo")}
          onNext={() => setStep("vars")}
          container={container}
          setContainer={(on) => {
            setRuntime(on ? "docker" : "systemd");
            if (det?.docker) setDSource(det.docker.source === "compose" ? "compose" : "dockerfile");
          }}
          opts={cont}
          setOpts={setContainer}
          remote={remote}
        />
      )}

      {step === "vars" && <VarsStep env={env} setEnv={setEnv} onBack={() => setStep(imageFlow ? "image" : "detect")} onNext={() => setStep(multi ? "where" : "address")} />}

      {step === "where" && servers && <WhereStep servers={servers} node={effNode} container={container} compose={composeFlow} build={container && dSource === "dockerfile"} setNode={(n) => { nodeTouched.current = true; setNode(n); }} onBack={() => setStep("vars")} onNext={() => setStep("address")} />}

      {step === "address" && (
        <AddressStep
          autoBase={remote ? "" : (info?.auto_base ?? "")}
          remote={remote}
          autoNode={effNode === "auto"}
          name={name}
          address={address}
          setAddress={setAddress}
          domain={domain}
          setDomain={setDomain}
          onBack={() => setStep(multi ? "where" : "vars")}
          onNext={() => setStep("review")}
        />
      )}

      {step === "review" && (
        <ReviewStep
          name={name}
          setName={(n) => {
            setName(n);
            setNameEdited(true);
          }}
          taken={taken}
          repo={repo}
          branch={branch}
          root={root}
          det={det}
          start={start}
          container={container ? { source: dSource, image: cont.image.trim() } : null}
          envCount={env.filter((r) => r.key && r.value).length}
          missingRequired={env.filter((r) => r.required && !r.value).map((r) => r.key)}
          address={address}
          domain={domain}
          autoBase={info?.auto_base ?? ""}
          nodeName={remote ? (effNode === "auto" ? "Automático" : effNode) : ""}
          multi={multi}
          canAutoDeploy={canAutoDeploy}
          autoDeploy={autoDeploy}
          setAutoDeploy={setAutoDeploy}
          project={project}
          setProject={setProject}
          publishing={publishing}
          error={publishError}
          goTo={setStep}
          onPublish={publish}
        />
      )}
    </div>
  );
}

// ---- frame ----

function StepFrame({
  title,
  lead,
  children,
  onBack,
  backLabel = "Voltar",
  action,
}: {
  title: ReactNode;
  lead?: ReactNode;
  children: ReactNode;
  onBack?: () => void;
  backLabel?: string;
  action?: ReactNode;
}) {
  // The first step goes back to where the person came from: the project (?project=) or the home.
  const [project, setProjectBack] = useState("");
  useEffect(() => {
    setProjectBack(projectFromURL());
  }, []);
  return (
    <section aria-labelledby="passo" className="flex flex-col gap-6">
      <header>
        <h1 id="passo" className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em] text-balance">
          {title}
        </h1>
        {lead && <p className="mt-2 text-pretty text-muted">{lead}</p>}
      </header>
      {children}
      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-separator pt-5">
        {onBack ? (
          <Button variant="ghost" onPress={onBack}>
            <ArrowLeft className="size-4" />
            {backLabel}
          </Button>
        ) : (
          <Link href={project ? `/projects/${encodeURIComponent(project)}/` : "/"} className="no-underline">
            <Button variant="ghost">
              <ArrowLeft className="size-4" />
              {project ? "Voltar ao projeto" : "Início"}
            </Button>
          </Link>
        )}
        {action}
      </div>
    </section>
  );
}

function Next({ onPress, isDisabled, children = "Continuar" }: { onPress: () => void; isDisabled?: boolean; children?: ReactNode }) {
  return (
    <Button onPress={onPress} isDisabled={isDisabled}>
      {children}
      <ArrowRight className="size-4" />
    </Button>
  );
}

// ---- 1. what ----

function KindStep({ kind, setKind, project, onNext }: { kind: string; setKind: (k: string) => void; project: string; onNext: (k: string) => void }) {
  const go = () => {
    // Databases have their own creation screen (it reads ?project= too).
    if (kind === "database") window.location.assign(withProject("/databases/new/", project));
    else onNext(kind);
  };
  return (
    <StepFrame title="O que você quer colocar no ar?" lead="Escolha um caminho. Dá para mudar tudo depois." action={<Next onPress={go} />}>
      <Choice
        name="tipo"
        labelledBy="passo"
        value={kind}
        onChange={setKind}
        options={[
          { value: "github", icon: GitBranch, title: "Do GitHub", text: "Aponte para o repositório. O painel descobre como rodar e publica.", recommended: true },
          { value: "template", icon: LayoutTemplate, title: "Modelo pronto", text: "n8n, Uptime Kuma, WordPress e outros, já configurados." },
          { value: "docker", icon: Box, title: "Imagem Docker", text: "Uma imagem pronta, como nginx ou ghcr.io/voce/app, rodando em contêiner." },
          { value: "database", icon: Database, title: "Banco de dados", text: "PostgreSQL, MySQL, MongoDB ou Redis, já com senha e backup." },
        ]}
      />
    </StepFrame>
  );
}

// ---- ready Docker image ----

function ImageStep({ o, set, remote, onBack, onNext }: { o: ContainerOpts; set: (p: Partial<ContainerOpts>) => void; remote: boolean; onBack: () => void; onNext: () => void }) {
  const [tried, setTried] = useState(false);
  const next = () => {
    setTried(true);
    if (!imageError(o.image) && !(o.port && !/^\d{1,5}$/.test(o.port.trim()))) onNext();
  };
  return (
    <StepFrame title="Qual imagem você quer rodar?" lead="O painel baixa a imagem, sobe o contêiner ao lado da versão atual e só troca quando ele estiver saudável." onBack={onBack} action={<Next onPress={next} />}>
      <DockerStatus />
      <ImageFields o={o} set={set} tried={tried} />
      <ContainerAdvanced o={o} set={set} remote={remote} />
    </StepFrame>
  );
}

// ---- template ----

function TemplateStep({ project, onBack }: { project: string; onBack: () => void }) {
  const { data, error } = useSWR("/api/templates", getJSON<TemplateInfo[]>);
  return (
    <StepFrame title="Qual modelo você quer instalar?" lead="Cada modelo faz só as perguntas que precisa." onBack={onBack}>
      {error ? (
        <FormError message={errorText(error)} />
      ) : !data ? (
        <div className="flex flex-col gap-2" aria-busy="true" aria-label="Carregando modelos">
          {[0, 1, 2, 3].map((i) => (
            <Skeleton key={i} className="h-16 rounded-[14px]" />
          ))}
        </div>
      ) : (
        <ul className="divide-y divide-separator overflow-hidden rounded-[14px] border border-border bg-surface">
          {data.map((t) => (
            <li key={t.id}>
              <a href={withProject(`/templates/${encodeURIComponent(t.id)}/`, project)} className="group flex items-center gap-4 px-4 py-3.5 text-foreground no-underline transition-colors duration-150 hover:bg-surface-secondary sm:px-5">
                <span className="min-w-0 flex-1">
                  <span className="block font-semibold">{t.name}</span>
                  <span className="mt-0.5 block text-[13px] text-pretty text-muted">{t.summary}</span>
                </span>
                <ArrowRight className="size-4 shrink-0 text-muted transition-transform duration-150 group-hover:translate-x-0.5" aria-hidden="true" />
              </a>
            </li>
          ))}
        </ul>
      )}
    </StepFrame>
  );
}

// ---- 2. repository ----

function RepoStep({
  github,
  loadingInfo,
  repo,
  setRepo,
  branch,
  setBranch,
  onBack,
  onNext,
}: {
  github: boolean;
  loadingInfo: boolean;
  repo: string;
  setRepo: (r: string) => void;
  branch: string;
  setBranch: (b: string) => void;
  onBack: () => void;
  onNext: () => void;
}) {
  const repos = useSWR(github ? "/api/github/repos" : null, getJSON<{ repos: GitHubRepo[] }>, { revalidateOnFocus: false });
  const [manual, setManual] = useState(false);
  const [query, setQuery] = useState("");
  const [tried, setTried] = useState(false);
  const list = repos.data?.repos ?? [];
  const typing = !github || manual || !!repos.error || (repos.data && list.length === 0);
  const err = repoError(repo);
  const bErr = branch.trim() && !branchRe.test(branch.trim()) ? "Nome de branch inválido." : "";

  const shown = useMemo(() => {
    const q = query.trim().toLowerCase();
    return list.filter((r) => !q || r.full_name.toLowerCase().includes(q)).slice(0, 8);
  }, [list, query]);

  const next = () => {
    setTried(true);
    if (!err && !bErr) onNext();
  };

  return (
    <StepFrame title="Qual repositório você quer publicar?" lead="O painel baixa o código do GitHub e cuida do resto." onBack={onBack} action={<Next onPress={next} isDisabled={loadingInfo} />}>
      {loadingInfo ? (
        <Skeleton className="h-24 rounded-[14px]" />
      ) : typing ? (
        <div className="flex flex-col gap-3">
          {repos.error && <FormError message={errorText(repos.error)} />}
          <TextField isRequired name="repo" value={repo} onChange={setRepo} isInvalid={tried && !!err} autoFocus>
            <Label>Endereço do repositório</Label>
            <Input className="mono" placeholder="https://github.com/voce/meu-site" autoComplete="off" spellCheck={false} />
            {tried && err ? <FieldError>{err}</FieldError> : <Description>Repositórios públicos funcionam direto. Endereços git@github.com:voce/meu-site também.</Description>}
          </TextField>
          {github && list.length > 0 && (
            <button type="button" className="self-start text-[13px] font-semibold text-accent hover:underline" onClick={() => setManual(false)}>
              Escolher da lista do GitHub
            </button>
          )}
          {!github && (
            <p className="text-[13px] text-muted">
              Repositório privado?{" "}
              <a href="/settings/github/" className="font-semibold text-accent no-underline hover:underline">
                Conecte o GitHub
              </a>{" "}
              e ele aparece numa lista aqui, com publicação a cada push.
            </p>
          )}
        </div>
      ) : (
        <div className="flex flex-col gap-3">
          <SearchField value={query} onChange={setQuery} aria-label="Buscar repositório">
            <SearchField.Group>
              <SearchField.SearchIcon />
              <SearchField.Input placeholder="Buscar pelo nome" />
              <SearchField.ClearButton />
            </SearchField.Group>
          </SearchField>
          {!repos.data ? (
            <div className="flex flex-col gap-2" aria-busy="true" aria-label="Carregando repositórios">
              {[0, 1, 2].map((i) => (
                <Skeleton key={i} className="h-12 rounded-[10px]" />
              ))}
            </div>
          ) : shown.length === 0 ? (
            <p className="text-muted">Nenhum repositório com esse nome.</p>
          ) : (
            <ul className="divide-y divide-separator overflow-hidden rounded-[14px] border border-border bg-surface" aria-label="Repositórios do GitHub">
              {shown.map((r) => {
                const selected = repo === r.clone_url;
                return (
                  <li key={r.full_name}>
                    <button
                      type="button"
                      aria-pressed={selected}
                      onClick={() => {
                        setRepo(r.clone_url);
                        setBranch(r.default_branch || "main");
                      }}
                      className={`flex w-full items-center gap-3 px-4 py-3 text-left transition-colors duration-150 ${selected ? "bg-accent-soft text-accent-soft-foreground" : "hover:bg-surface-secondary"}`}
                    >
                      <span className="min-w-0 flex-1 truncate font-medium">{r.full_name}</span>
                      {r.private && <Lock className="size-3.5 shrink-0 text-muted" aria-label="Privado" />}
                      {selected && <span className="text-[13px] font-semibold">Escolhido</span>}
                    </button>
                  </li>
                );
              })}
            </ul>
          )}
          {tried && err && <FormError message="Escolha um repositório da lista." />}
          <button type="button" className="self-start text-[13px] font-semibold text-accent hover:underline" onClick={() => setManual(true)}>
            Usar o endereço de outro repositório
          </button>
        </div>
      )}
      {!loadingInfo && (
        <TextField name="branch" value={branch} onChange={setBranch} isInvalid={!!bErr}>
          <Label>Branch</Label>
          <Input className="mono" autoComplete="off" spellCheck={false} />
          {bErr ? <FieldError>{bErr}</FieldError> : <Description>A versão do código que vai ao ar. Quase sempre é main.</Description>}
        </TextField>
      )}
    </StepFrame>
  );
}

// ---- 3. detection ----

function DetectStep(p: {
  repo: string;
  det: Detection | null;
  detecting: boolean;
  error: string;
  aiReady: boolean;
  pickRoot: boolean;
  setPickRoot: (v: boolean) => void;
  root: string;
  editing: boolean;
  setEditing: (v: boolean) => void;
  build: string;
  setBuild: (v: string) => void;
  start: string;
  setStart: (v: string) => void;
  port: string;
  setPort: (v: string) => void;
  onRetry: (o: { root?: string; ai?: boolean }) => void;
  onBack: () => void;
  onNext: () => void;
  container: boolean;
  setContainer: (on: boolean) => void;
  opts: ContainerOpts;
  setOpts: (p: Partial<ContainerOpts>) => void;
  remote: boolean;
}) {
  const { det } = p;
  const [chosen, setChosen] = useState("");
  const [tried, setTried] = useState(false);
  const candidates = (det?.apps ?? []).filter((a) => a.deployable);

  if (p.detecting) {
    return (
      <StepFrame title="Olhando o seu código…" lead="Baixamos uma cópia do código para descobrir como ele roda. Leva alguns segundos." onBack={p.onBack}>
        <div className="flex items-center gap-3 rounded-[14px] border border-border bg-surface p-5" aria-live="polite">
          <Spinner size="sm" aria-label="Detectando" />
          <span className="min-w-0 truncate text-muted">{repoLabel(p.repo)}</span>
        </div>
      </StepFrame>
    );
  }

  if (p.error || !det) {
    return (
      <StepFrame
        title="Não conseguimos abrir o repositório"
        lead="Confira o endereço e a branch. Se o repositório for privado, conecte o GitHub em Configurações."
        onBack={p.onBack}
        action={<Next onPress={() => p.onRetry({})}>Tentar de novo</Next>}
      >
        <FormError message={p.error || "A detecção não respondeu."} />
      </StepFrame>
    );
  }

  // A monorepo: which folder holds the app to publish?
  if ((candidates.length > 0 && !det.kind) || p.pickRoot) {
    const options = candidates.map((a) => {
      const named = !!a.name && a.name !== a.path;
      return { value: a.path, title: named ? a.name : a.path, text: named ? <span className="mono">{a.path}</span> : a.kind };
    });
    return (
      <StepFrame
        title="Qual serviço deste repositório?"
        lead="Ele guarda vários serviços. Escolha o que vai ao ar; os outros podem virar serviços separados depois."
        onBack={det.kind ? () => p.setPickRoot(false) : p.onBack}
        action={<Next onPress={() => chosen && p.onRetry({ root: chosen })} isDisabled={!chosen} />}
      >
        {options.length ? (
          <Choice name="pasta" labelledBy="passo" value={chosen} onChange={setChosen} options={options} />
        ) : (
          <p className="text-muted">Não encontramos serviços publicáveis nas pastas do repositório.</p>
        )}
      </StepFrame>
    );
  }

  const unknown = !det.kind;
  const missing = det.missing ?? [];
  const nodeMissing = missing.filter((m) => nodeTools.includes(m));
  const otherMissing = missing.filter((m) => !nodeTools.includes(m));
  const label = det.framework || det.kind;
  const startErr = tried && !p.start.trim() ? "Informe o comando que inicia o serviço." : "";
  const next = () => {
    setTried(true);
    if (p.container || p.start.trim()) p.onNext();
  };
  const dockerHint = det.docker;
  const inBox = p.container && !!dockerHint;

  return (
    <StepFrame
      title={inBox ? "Vamos rodar em contêiner" : unknown ? "Não reconhecemos o tipo do código" : `Detectamos ${label}`}
      lead={
        inBox
          ? dockerHint.source === "compose"
            ? `O painel usa o arquivo ${dockerHint.file} do repositório e sobe todos os serviços dele.`
            : "O painel constrói a imagem com o Dockerfile do repositório e só troca de versão quando o contêiner novo estiver saudável."
          : unknown
            ? "Diga como ele inicia. Se tiver um Procfile ou um brpanel.json no repositório, o painel usa."
            : "Confira como o serviço vai rodar. Se algo estiver errado, altere."
      }
      onBack={p.onBack}
      action={<Next onPress={next} />}
    >
      {unknown && !inBox && det.error && <p className="text-muted">{det.error.charAt(0).toUpperCase() + det.error.slice(1)}.</p>}
      {unknown && !inBox && p.aiReady && (
        <Button variant="secondary" className="self-start" onPress={() => p.onRetry({ ai: true })}>
          <Sparkles className="size-4" />
          Descobrir com a IA
        </Button>
      )}

      {!unknown && !inBox && (
        <dl className="divide-y divide-separator rounded-[14px] border border-border bg-surface">
          <Row term="Tipo">{det.framework && det.kind !== det.framework ? `${det.framework} · ${det.kind}` : det.kind}</Row>
          {p.root && <Row term="Pasta">{<code>{p.root}</code>}</Row>}
          <Row term="Para iniciar">{p.start ? <code className="break-all">{p.start}</code> : <span className="text-muted">a descobrir na publicação</span>}</Row>
          {p.build && <Row term="Antes de iniciar">{<code className="break-all">{p.build}</code>}</Row>}
        </dl>
      )}

      {!inBox && det.ai && (
        <Alert status="warning">
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Description>Os comandos vieram da IA. Confira antes de publicar.</Alert.Description>
          </Alert.Content>
        </Alert>
      )}
      {!inBox && nodeMissing.length > 0 && (
        <Alert>
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Description>Este servidor ainda não tem o Node.js. Ele é instalado sozinho na primeira publicação.</Alert.Description>
          </Alert.Content>
        </Alert>
      )}
      {!inBox && otherMissing.length > 0 && (
        <Alert status="warning">
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Title>Falta instalar no servidor: {otherMissing.join(", ")}</Alert.Title>
            <Alert.Description>A publicação falha sem esses programas. Instale-os pelo terminal do servidor antes de publicar.</Alert.Description>
          </Alert.Content>
        </Alert>
      )}
      {(det.notes?.length ?? 0) > 0 && (
        <ul className="flex list-disc flex-col gap-1 pl-5 text-[13px] text-muted">
          {det.notes!.map((n) => (
            <li key={n}>{n.charAt(0).toUpperCase() + n.slice(1)}</li>
          ))}
        </ul>
      )}
      {dockerHint && (
        <div className="flex flex-col gap-3 rounded-[14px] border border-border bg-surface p-4 sm:p-5">
          <Switch isSelected={p.container} onChange={p.setContainer}>
            <Switch.Content>
              <Switch.Control>
                <Switch.Thumb />
              </Switch.Control>
              Rodar em contêiner
            </Switch.Content>
          </Switch>
          <p className="text-[13px] text-muted">
            O repositório tem {dockerHint.source === "compose" ? `o arquivo ${dockerHint.file}` : dockerHint.file && dockerHint.file !== "Dockerfile" ? <>um Dockerfile em <code>{dockerHint.file}</code></> : "um Dockerfile"}.
            {p.container ? " Os comandos de build e início abaixo não são usados." : " Ligue para usá-lo no lugar dos comandos detectados."}
          </p>
          {p.container && (
            <>
              <DockerStatus />
              {dockerHint.source === "dockerfile" && (
                <>
                  <div className="grid gap-4 sm:grid-cols-2">
                    <TextField name="dockerfile" value={p.opts.file} onChange={(v) => p.setOpts({ file: v })}>
                      <Label>Dockerfile</Label>
                      <Input className="mono" placeholder="Dockerfile" />
                      <Description>Caminho a partir da raiz do repositório.</Description>
                    </TextField>
                    <TextField name="docker_context" value={p.opts.context} onChange={(v) => p.setOpts({ context: v })}>
                      <Label>Pasta do build</Label>
                      <Input className="mono" placeholder="." />
                      <Description>O que o Dockerfile pode copiar. &quot;.&quot; é o repositório todo.</Description>
                    </TextField>
                  </div>
                  <TextField name="container_port" type="number" value={p.opts.port} onChange={(v) => p.setOpts({ port: v })}>
                    <Label>Porta do serviço no contêiner (opcional)</Label>
                    <Input inputMode="numeric" />
                    <Description>Em branco, o painel usa a do EXPOSE do Dockerfile.</Description>
                  </TextField>
                </>
              )}
              <ContainerAdvanced o={p.opts} set={p.setOpts} remote={p.remote} />
            </>
          )}
        </div>
      )}

      <div className={p.container && dockerHint ? "hidden" : "flex flex-col gap-4"}>
        <div className="flex flex-wrap gap-x-5 gap-y-2">
          {!unknown && (
            <button type="button" aria-expanded={p.editing} className="text-[13px] font-semibold text-accent hover:underline" onClick={() => p.setEditing(!p.editing)}>
              {p.editing ? "Fechar os comandos" : "Alterar"}
            </button>
          )}
          {candidates.length > 0 && (
            <button type="button" className="text-[13px] font-semibold text-accent hover:underline" onClick={() => p.setPickRoot(true)}>
              Escolher outro serviço do repositório
            </button>
          )}
        </div>
        {(p.editing || unknown) && (
          <div className="flex flex-col gap-4 rounded-[14px] border border-border bg-surface p-4 sm:p-5">
            <TextField name="start_cmd" value={p.start} onChange={p.setStart} isRequired isInvalid={!!startErr}>
              <Label>Comando para iniciar</Label>
              <Input className="mono" placeholder="node server.js" autoComplete="off" spellCheck={false} />
              {startErr ? <FieldError>{startErr}</FieldError> : <Description>Use $PORT para a porta que o painel entrega ao serviço.</Description>}
            </TextField>
            <TextField name="build_cmd" value={p.build} onChange={p.setBuild}>
              <Label>Comando antes de iniciar (opcional)</Label>
              <Input className="mono" placeholder="npm ci && npm run build" autoComplete="off" spellCheck={false} />
              <Description>Instala as dependências e constrói o serviço a cada publicação.</Description>
            </TextField>
            <TextField name="port" type="number" value={p.port} onChange={p.setPort}>
              <Label>Porta (opcional)</Label>
              <Input inputMode="numeric" />
              <Description>Em branco, o painel escolhe uma porta livre.</Description>
            </TextField>
          </div>
        )}
      </div>
    </StepFrame>
  );
}

function Row({ term, children }: { term: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-1 px-4 py-3 sm:flex-row sm:gap-4 sm:px-5">
      <dt className="shrink-0 text-[13px] font-medium text-muted sm:w-36">{term}</dt>
      <dd className="min-w-0 flex-1">{children}</dd>
    </div>
  );
}

// ---- 4. variables ----

function VarsStep({ env, setEnv, onBack, onNext }: { env: EnvRow[]; setEnv: (f: (rows: EnvRow[]) => EnvRow[]) => void; onBack: () => void; onNext: () => void }) {
  const [tried, setTried] = useState(false);
  const found = env.filter((r) => r.found);
  const keyError = (r: EnvRow) => {
    if (r.found) return "";
    if (!r.key) return r.value ? "Dê um nome à variável." : "";
    if (!envKeyRe.test(r.key)) return "Use letras, números e _, começando com letra.";
    if (env.some((o) => o.id !== r.id && o.key === r.key)) return "Já existe uma variável com esse nome.";
    return "";
  };
  const invalid = env.some((r) => keyError(r));
  const update = (id: number, patch: Partial<EnvRow>) => setEnv((rows) => rows.map((r) => (r.id === id ? { ...r, ...patch } : r)));
  const add = () => setEnv((rows) => [...rows, { id: Math.max(-1, ...rows.map((r) => r.id)) + 1, key: "", value: "", required: false, found: false }]);
  const next = () => {
    setTried(true);
    if (!invalid) onNext();
  };
  const emptyRequired = env.filter((r) => r.required && !r.value).length;

  return (
    <StepFrame
      title={found.length ? "O serviço usa estas variáveis" : "O serviço precisa de variáveis?"}
      lead={
        found.length
          ? "Encontramos os nomes no código. Preencha o que souber; o resto dá para completar depois."
          : "Não encontramos nenhuma no código. Se o serviço precisa de uma chave ou senha, adicione aqui."
      }
      onBack={onBack}
      action={<Next onPress={next}>{env.some((r) => r.value) ? "Continuar" : "Pular por agora"}</Next>}
    >
      {env.length > 0 && (
        <ul className="flex flex-col gap-4">
          {env.map((r) => (
            <li key={r.id} className="flex items-start gap-2">
              {r.found ? (
                <TextField className="flex-1" name={`env-${r.key}`} value={r.value} onChange={(v) => update(r.id, { value: v.replace(/[\r\n]/g, "") })}>
                  <Label className="flex flex-wrap items-center gap-2">
                    <span className="mono">{r.key}</span>
                    {r.required && <span className="text-[12px] font-medium text-muted">provavelmente obrigatória</span>}
                  </Label>
                  <Input autoComplete="off" spellCheck={false} />
                </TextField>
              ) : (
                <div className="grid flex-1 gap-2 sm:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
                  <TextField name={`env-key-${r.id}`} value={r.key} onChange={(v) => update(r.id, { key: v.trim() })} isInvalid={tried && !!keyError(r)}>
                    <Label>Nome</Label>
                    <Input className="mono" placeholder="API_KEY" autoComplete="off" spellCheck={false} />
                    {tried && keyError(r) && <FieldError>{keyError(r)}</FieldError>}
                  </TextField>
                  <TextField name={`env-value-${r.id}`} value={r.value} onChange={(v) => update(r.id, { value: v.replace(/[\r\n]/g, "") })}>
                    <Label>Valor</Label>
                    <Input autoComplete="off" spellCheck={false} />
                  </TextField>
                </div>
              )}
              {!r.found && (
                <Button isIconOnly variant="ghost" size="sm" className="mt-6" aria-label={`Remover ${r.key || "variável"}`} onPress={() => setEnv((rows) => rows.filter((o) => o.id !== r.id))}>
                  <X className="size-4" />
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
      <Button variant="secondary" className="self-start" onPress={add}>
        <Plus className="size-4" />
        Adicionar variável
      </Button>
      <p className="text-[13px] text-muted">
        Para usar um banco criado no painel, escreva <code>{"${{nome-do-banco.DATABASE_URL}}"}</code> no valor.
        {emptyRequired > 0 && " Variáveis sem valor ficam de fora; o painel avisa na página do serviço."}
      </p>
    </StepFrame>
  );
}

// ---- 5. address ----

function AddressStep({
  autoBase,
  remote,
  autoNode,
  name,
  address,
  setAddress,
  domain,
  setDomain,
  onBack,
  onNext,
}: {
  autoBase: string;
  remote: boolean;
  autoNode: boolean;
  name: string;
  address: Address;
  setAddress: (a: Address) => void;
  domain: string;
  setDomain: (d: string) => void;
  onBack: () => void;
  onNext: () => void;
}) {
  const [tried, setTried] = useState(false);
  const d = domain.trim().toLowerCase();
  const err = address === "domain" && (!d ? "Informe o domínio." : !domainRe.test(d) ? "Domínio inválido. Exemplo: app.exemplo.com.br" : "");
  const next = () => {
    setTried(true);
    if (!err) onNext();
  };
  return (
    <StepFrame title="Onde as pessoas vão acessar?" lead="Você pode começar com um endereço temporário e trocar por um domínio quando quiser." onBack={onBack} action={<Next onPress={next} />}>
      <Choice
        name="endereco"
        labelledBy="passo"
        value={address}
        onChange={(v) => setAddress(v as Address)}
        options={[
          {
            value: "auto",
            title: "Usar endereço temporário",
            recommended: !!autoBase,
            disabled: !autoBase,
            text: autoBase ? (
              <>
                <code className="break-all">
                  {name}.{autoBase}
                </code>{" "}
                já aponta para este servidor. Abre só em HTTP: bom para testar.
              </>
            ) : remote ? (
              autoNode ? "Indisponível com \"Automático\": o painel pode escolher outro servidor, onde o endereço temporário não funciona. Use um domínio, ou escolha \"Este servidor\" no passo anterior." : "Indisponível em outro servidor: o endereço temporário só funciona neste servidor. Use um domínio."
            ) : (
              "Indisponível: o painel não sabe o IP público deste servidor. Informe-o em Configurações."
            ),
          },
          { value: "domain", title: "Tenho um domínio", text: "O painel configura o site e o HTTPS sozinho." },
          { value: "later", title: "Decidir depois", text: "O serviço roda só na porta do servidor, sem endereço público por enquanto." },        ]}
      />
      {address === "domain" && (
        <TextField isRequired name="domain" value={domain} onChange={setDomain} isInvalid={tried && !!err} autoFocus>
          <Label>Domínio</Label>
          <Input className="mono" placeholder="app.exemplo.com.br" autoComplete="off" spellCheck={false} />
          {tried && err ? <FieldError>{err}</FieldError> : <Description>Antes de publicar, aponte o registro A do domínio para o IP deste servidor.</Description>}
        </TextField>
      )}
    </StepFrame>
  );
}

// ---- where it runs (only with more than one server) ----

function WhereStep({
  servers,
  node,
  container,
  compose,
  build,
  setNode,
  onBack,
  onNext,
}: {
  servers: ServersResponse;
  node: string;
  container: boolean;
  compose: boolean;
  build: boolean;
  setNode: (n: string) => void;
  onBack: () => void;
  onNext: () => void;
}) {
  const auto = {
    value: "auto",
    title: "Automático",
    icon: Sparkles,
    recommended: servers.servers.some((s) => !s.local && s.online),
    text: "O painel escolhe o servidor com mais memória livre na hora de publicar e avisa qual foi. Não dá para usar o endereço temporário.",
  };
  const list = servers.servers.map((s) => {
    const blocked = compose && !s.local;
    return {
      value: s.local ? "local" : s.name,
      title: s.local ? "Este servidor" : s.name,
      icon: Server,
      recommended: s.local && !servers.servers.some((o) => !o.local && o.online),
      disabled: !s.online || blocked,
      text: blocked
        ? composeRemoteText
        : !s.online
          ? "Sem contato agora: o painel não consegue publicar nele até o servidor voltar."
          : s.local
            ? "Onde o painel roda."
            : [s.public_ip, s.hostname].filter(Boolean).join(" · ") || "Servidor ligado ao painel.",
    };
  });
  return (
    <StepFrame
      title="Onde vai rodar?"
      lead="Escolha em qual servidor o serviço vai ficar. Depois de publicado, dá para mudar em Mover, na página do serviço."
      onBack={onBack}
      action={<Next onPress={onNext} />}
    >
      <Choice name="servidor" labelledBy="passo" value={node} onChange={setNode} options={container ? list : [auto, ...list]} />
      {container && !compose && <p className="text-[13px] text-muted">Contêineres só vão para um servidor escolhido: o modo Automático não vale para eles.</p>}
      {build && node !== "local" && (
        <p className="text-[13px] text-muted">Construir a imagem em outro servidor exige o usuário das apps (Configurações). Se faltar, o painel avisa ao publicar.</p>
      )}
    </StepFrame>
  );
}

// ---- 6. review ----

function ReviewStep(p: {
  name: string;
  setName: (n: string) => void;
  taken: string[];
  repo: string;
  branch: string;
  root: string;
  det: Detection | null;
  start: string;
  container: { source: DockerSource; image: string } | null;
  envCount: number;
  missingRequired: string[];
  address: Address;
  domain: string;
  autoBase: string;
  nodeName: string;
  multi: boolean;
  canAutoDeploy: boolean;
  autoDeploy: boolean;
  setAutoDeploy: (v: boolean) => void;
  project: string;
  setProject: (p: string) => void;
  publishing: boolean;
  error: string;
  goTo: (s: Step) => void;
  onPublish: () => void;
}) {
  const nameErr = !nameRe.test(p.name)
    ? "Use de 2 a 32 letras minúsculas, números e -, começando com letra."
    : p.taken.includes(p.name)
      ? "Já existe um serviço ou banco com esse nome."
      : "";
  const where =
    p.address === "auto" ? (
      <code className="break-all">
        {p.name}.{p.autoBase}
      </code>
    ) : p.address === "domain" ? (
      <code className="break-all">{p.domain.trim().toLowerCase()}</code>
    ) : (
      <span className="text-muted">sem endereço por enquanto</span>
    );
  const how = p.container ? (
    p.container.source === "image" ? (
      <>
        Contêiner · <code className="break-all">{p.container.image}</code>
      </>
    ) : (
      `Contêiner · ${p.container.source === "compose" ? "Docker Compose" : "Dockerfile do repositório"}`
    )
  ) : p.det?.kind ? (
    p.det.framework || p.det.kind
  ) : p.start ? (
    <code className="break-all">{p.start}</code>
  ) : (
    "—"
  );
  const imageOnly = p.container?.source === "image";
  return (
    <StepFrame
      title="Tudo pronto para publicar"
      lead="Confira o resumo. Tudo isso pode ser mudado depois, na página do serviço."
      onBack={() => p.goTo("address")}
      action={
        <Button onPress={p.onPublish} isDisabled={!!nameErr} isPending={p.publishing}>
          {({ isPending }) => (
            <>
              {isPending ? <Spinner size="sm" color="current" /> : null}
              Publicar
            </>
          )}
        </Button>
      }
    >
      <FormError message={p.error} />
      <TextField isRequired name="name" value={p.name} onChange={(v) => p.setName(v.trim().toLowerCase())} isInvalid={!!nameErr}>
        <Label>Nome do serviço</Label>
        <Input className="mono" autoComplete="off" spellCheck={false} />
        {nameErr ? <FieldError>{nameErr}</FieldError> : <Description>Aparece no painel e no endereço temporário.</Description>}
      </TextField>
      <ProjectPick value={p.project} onChange={p.setProject} />
      <dl className="divide-y divide-separator rounded-[14px] border border-border bg-surface">
        {!imageOnly && (
          <Summary term="Repositório" onEdit={() => p.goTo("repo")}>
            <span className="break-all">{repoLabel(p.repo)}</span> <span className="text-muted">· {p.branch || "main"}</span>
            {p.root && <span className="text-muted"> · {p.root}</span>}
          </Summary>
        )}
        <Summary term="Como roda" onEdit={() => p.goTo(imageOnly ? "image" : "detect")}>
          {how}
        </Summary>
        <Summary term="Variáveis" onEdit={() => p.goTo("vars")}>
          {p.envCount === 0 ? <span className="text-muted">nenhuma</span> : p.envCount === 1 ? "1 variável" : `${p.envCount} variáveis`}
          {p.missingRequired.length > 0 && <span className="block text-[13px] text-warning">Sem valor: {p.missingRequired.join(", ")}</span>}
        </Summary>
        {p.multi && (
          <Summary term="Onde roda" onEdit={() => p.goTo("where")}>
            {p.nodeName || "Este servidor"}
          </Summary>
        )}
        <Summary term="Endereço" onEdit={() => p.goTo("address")}>
          {where}
        </Summary>
      </dl>
      {p.canAutoDeploy && (
        <Switch isSelected={p.autoDeploy} onChange={p.setAutoDeploy}>
          <Switch.Content>
            <Switch.Control>
              <Switch.Thumb />
            </Switch.Control>
            Publicar de novo a cada push na branch {p.branch || "main"}
          </Switch.Content>
        </Switch>
      )}
    </StepFrame>
  );
}

function Summary({ term, onEdit, children }: { term: string; onEdit: () => void; children: ReactNode }) {
  return (
    <div className="flex items-start gap-4 px-4 py-3 sm:px-5">
      <div className="flex min-w-0 flex-1 flex-col gap-1 sm:flex-row sm:gap-4">
        <dt className="shrink-0 text-[13px] font-medium text-muted sm:w-28">{term}</dt>
        <dd className="min-w-0 flex-1">{children}</dd>
      </div>
      <button type="button" className="shrink-0 text-[13px] font-semibold text-accent hover:underline" onClick={onEdit} aria-label={`Alterar ${term.toLowerCase()}`}>
        Alterar
      </button>
    </div>
  );
}
