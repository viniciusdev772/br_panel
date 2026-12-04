"use client";

import { Button, Dropdown, Label, ListBox, Modal, Select, Skeleton, Spinner, Description } from "@heroui/react";
import { ArrowLeft, ArrowRight, Box, ChevronDown, CircleCheck, CircleX, Database, FolderInput, FolderMinus, GitBranch, LayoutTemplate, Plus, Trash2 } from "lucide-react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { useEffect, useRef, useState } from "react";
import useSWR from "swr";
import { Confirm } from "@/components/confirm";
import { Field } from "@/components/field";
import { FormError } from "@/components/form-error";
import { Done, Section, useRun } from "@/components/section";
import { ServiceList, health } from "@/components/services";
import { InternalAddresses } from "./internal";
import { ApiError, act, errorText, getJSON } from "@/lib/api";
import { useLive } from "@/lib/live";
import {
  addToProject,
  maxDescription,
  maxTitle,
  projectLabel,
  projectNameRe,
  removeFromProject,
  servicesText,
  useProjects,
  withProject,
  type ProjectDetail,
  type ProjectList,
  type ServiceKind,
} from "@/lib/projects";

// The page of one project: its services (apps and databases), how to add new or existing ones, and
// the project's own settings. Data: GET /api/v1/projects/{name}; actions: POST /projects/{name}/….

/** nameFromPath reads the project name out of /projects/<name>/. */
function nameFromPath(path: string): string {
  const parts = path.split("/").filter(Boolean);
  const i = parts.indexOf("projects");
  return decodeURIComponent(parts[i + 1] ?? "");
}

/** The three ways to create a service inside the project (the creation screens read ?project=). */
function newOptions(project: string) {
  return [
    { id: "app", href: withProject("/new/", project), icon: GitBranch, title: "Aplicação", text: "Do GitHub ou de uma imagem Docker." },
    { id: "database", href: withProject("/databases/new/", project), icon: Database, title: "Banco de dados", text: "PostgreSQL, MySQL, MongoDB ou Redis." },
    { id: "template", href: withProject("/templates/", project), icon: LayoutTemplate, title: "Modelo pronto", text: "n8n, WordPress, Uptime Kuma e outros." },
  ];
}

export function ProjectView() {
  const name = nameFromPath(usePathname());
  const valid = projectNameRe.test(name);
  const { data, error, mutate } = useSWR(valid ? `/api/v1/projects/${encodeURIComponent(name)}` : null, getJSON<ProjectDetail>, { refreshInterval: 10000 });
  const list = useProjects();
  const { overview } = useLive();
  const [adding, setAdding] = useState(false);
  const refresh = () => Promise.all([mutate(), list.mutate()]);
  const { busy, error: actError, done, run } = useRun(refresh);

  // A service appeared or disappeared elsewhere (CLI, assistant): look again.
  const names = overview ? Object.keys(overview.res).sort().join(",") : "";
  const seen = useRef("");
  useEffect(() => {
    if (!names) return;
    if (seen.current && seen.current !== names) {
      void mutate();
      void list.mutate();
    }
    seen.current = names;
  }, [names, mutate, list]);

  if (!valid || (error instanceof ApiError && error.status === 404)) {
    return (
      <div className="max-w-[640px]">
        <Back />
        <h1 className="mt-6 text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Projeto não encontrado</h1>
        <p className="mt-2 text-muted">
          Não há um projeto chamado <code>{name || "—"}</code> neste painel. Ele pode ter sido excluído.
        </p>
      </div>
    );
  }
  if (error) {
    return (
      <div className="flex flex-col gap-4">
        <Back />
        <FormError message={errorText(error)} />
      </div>
    );
  }
  if (!data) {
    return (
      <div className="flex flex-col gap-6" aria-busy="true" aria-label="Carregando projeto">
        <Back />
        <Skeleton className="h-10 w-64 rounded-lg" />
        <Skeleton className="h-5 w-80 max-w-full rounded-md" />
        <div className="flex flex-col gap-3">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} className="h-16 rounded-[14px]" />
          ))}
        </div>
      </div>
    );
  }

  const total = data.apps.length + data.databases.length;
  const h = health(data.apps, data.databases, overview?.res);

  return (
    <div className="mx-auto flex w-full max-w-[960px] flex-col gap-8">
      <div className="flex flex-col gap-4">
        <Back />
        <header className="flex flex-wrap items-start justify-between gap-x-6 gap-y-4">
          <div className="min-w-0 max-w-[640px]">
            <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em] break-words">{projectLabel(data)}</h1>
            {data.title && <p className="font-mono text-[12.5px] text-muted">{data.name}</p>}
            {data.description && <p className="mt-2 whitespace-pre-line text-pretty text-muted">{data.description}</p>}
            <p className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-[13px]">
              <span className="font-medium">{servicesText(total)}</span>
              {h.up > 0 && (
                <span className="inline-flex items-center gap-1 text-success">
                  <CircleCheck className="size-3.5" aria-hidden="true" />
                  {h.up} no ar
                </span>
              )}
              {h.bad > 0 && (
                <span className="inline-flex items-center gap-1 text-danger">
                  <CircleX className="size-3.5" aria-hidden="true" />
                  {h.bad} com problema
                </span>
              )}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <NewServiceMenu project={data.name} />
            <Button variant="secondary" onPress={() => setAdding(true)}>
              <FolderInput className="size-4" />
              Adicionar serviço existente
            </Button>
          </div>
        </header>
      </div>

      {total === 0 ? (
        <Empty project={data.name} onAdd={() => setAdding(true)} />
      ) : (
        <section aria-labelledby="servicos" className="flex flex-col gap-3">
          <h2 id="servicos" className="text-[15px] leading-[22px] font-semibold">
            Serviços
          </h2>
          <FormError message={actError} />
          <Done message={done} />
          <ServiceList
            label="Serviços do projeto"
            apps={data.apps}
            dbs={data.databases}
            res={overview?.res}
            action={(service, kind) => (
              <Button
                variant="ghost"
                size="sm"
                isPending={busy === `${kind}:${service}`}
                aria-label={`Tirar ${service} do projeto`}
                onPress={() => run(`${kind}:${service}`, () => removeFromProject(data.name, service, kind), "Serviço saiu do projeto. Nada foi apagado.")}
              >
                <FolderMinus className="size-4" aria-hidden="true" />
                <span className="hidden md:inline">Tirar do projeto</span>
              </Button>
            )}
          />
          <p className="text-[13px] text-muted">Tirar do projeto não apaga nem para o serviço: ele só volta para a lista de serviços sem projeto.</p>
        </section>
      )}

      {total > 0 && <InternalAddresses apps={data.apps} dbs={data.databases} />}

      <ProjectSettings project={data} total={total} refresh={refresh} />

      <AddExisting open={adding} onClose={() => setAdding(false)} project={data.name} list={list.data} onDone={refresh} />
    </div>
  );
}

function Back() {
  return (
    <Link href="/" className="inline-flex w-fit items-center gap-1.5 text-[13px] text-muted no-underline hover:text-foreground">
      <ArrowLeft className="size-4" aria-hidden="true" />
      Projetos
    </Link>
  );
}

/** NewServiceMenu is the "+ Novo serviço" button: the three creation screens, already in this project. */
function NewServiceMenu({ project }: { project: string }) {
  const options = newOptions(project);
  return (
    <Dropdown>
      <Button>
        <Plus className="size-4" />
        Novo serviço
        <ChevronDown className="size-4" aria-hidden="true" />
      </Button>
      <Dropdown.Popover>
        <Dropdown.Menu
          aria-label="Novo serviço"
          onAction={(key) => {
            const o = options.find((x) => x.id === key);
            // Plain page loads: the creation screens read ?project= when they start.
            if (o) window.location.assign(o.href);
          }}
        >
          {[
            { ...options[0], label: "Aplicação (do GitHub ou imagem)", icon: Box },
            { ...options[1], label: "Banco de dados" },
            { ...options[2], label: "Modelo pronto" },
          ].map((o) => (
            <Dropdown.Item key={o.id} id={o.id} textValue={o.label}>
              <o.icon className="size-4" aria-hidden="true" />
              <Label>{o.label}</Label>
            </Dropdown.Item>
          ))}
        </Dropdown.Menu>
      </Dropdown.Popover>
    </Dropdown>
  );
}

/** Empty is the first screen of a project with no service yet. */
function Empty({ project, onAdd }: { project: string; onAdd: () => void }) {
  return (
    <section aria-labelledby="vazio" className="flex flex-col gap-4">
      <div>
        <h2 id="vazio" className="text-[20px] leading-[28px] font-semibold">
          O que vai entrar neste projeto?
        </h2>
        <p className="mt-1 text-muted">Crie o primeiro serviço aqui dentro, ou traga um que já existe.</p>
      </div>
      <ul className="grid gap-3 sm:grid-cols-3">
        {newOptions(project).map((o) => (
          <li key={o.id} className="min-w-0">
            <a href={o.href} className="group flex h-full flex-col gap-2 rounded-[14px] border border-border bg-surface p-4 text-foreground no-underline transition-colors duration-150 hover:border-accent sm:p-5">
              <span className="flex items-center justify-between gap-3">
                <o.icon className="size-5 shrink-0 text-accent" aria-hidden="true" strokeWidth={1.75} />
                <ArrowRight className="size-4 shrink-0 text-muted transition-transform duration-150 group-hover:translate-x-0.5" aria-hidden="true" />
              </span>
              <span className="font-semibold">{o.title}</span>
              <span className="text-[13px] text-muted">{o.text}</span>
            </a>
          </li>
        ))}
      </ul>
      <div>
        <Button variant="ghost" onPress={onAdd}>
          <FolderInput className="size-4" />
          Adicionar um serviço que já existe
        </Button>
      </div>
    </section>
  );
}

type Candidate = { id: string; name: string; kind: ServiceKind; from: string };

/** candidates lists the services that can come into the project: first the ones with no project, then the ones in other projects. */
function candidates(list: ProjectList | undefined, project: string): Candidate[] {
  if (!list) return [];
  const out: Candidate[] = [
    ...list.unassigned.apps.map((n) => ({ id: `app:${n}`, name: n, kind: "app" as const, from: "" })),
    ...list.unassigned.databases.map((n) => ({ id: `database:${n}`, name: n, kind: "database" as const, from: "" })),
  ];
  for (const p of list.projects) {
    if (p.name === project) continue;
    const label = projectLabel(p);
    out.push(...p.apps.map((n) => ({ id: `app:${n}`, name: n, kind: "app" as const, from: label })));
    out.push(...p.databases.map((n) => ({ id: `database:${n}`, name: n, kind: "database" as const, from: label })));
  }
  return out;
}

function candidateText(c: Candidate): string {
  return `${c.name} · ${c.kind === "app" ? "aplicação" : "banco de dados"}${c.from ? ` · está em ${c.from}` : ""}`;
}

/** AddExisting brings a service that already exists into the project (it leaves its previous project, if any). */
function AddExisting({ open, onClose, project, list, onDone }: { open: boolean; onClose: () => void; project: string; list: ProjectList | undefined; onDone: () => unknown }) {
  const options = candidates(list, project);
  const [picked, setPicked] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const sel = options.find((o) => o.id === picked) ?? options[0];

  const close = () => {
    onClose();
    setPicked("");
    setError("");
  };
  const add = async () => {
    if (!sel) return;
    setBusy(true);
    setError("");
    try {
      await addToProject(project, sel.name, sel.kind);
      await onDone();
      close();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal.Backdrop isOpen={open} onOpenChange={(o) => !o && close()}>
      <Modal.Container scroll="outside">
        <Modal.Dialog className="sm:max-w-[480px]">
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Heading>Adicionar serviço existente</Modal.Heading>
          </Modal.Header>
          <Modal.Body className="flex flex-col gap-4 p-1">
            {!list ? (
              <Skeleton className="h-16 rounded-[10px]" />
            ) : options.length === 0 ? (
              <p className="text-muted">Todos os seus serviços já estão neste projeto. Crie um novo pelo botão &quot;Novo serviço&quot;.</p>
            ) : (
              <>
                <Select className="w-full" value={sel?.id} onChange={(v) => setPicked(String(v))}>
                  <Label>Serviço</Label>
                  <Select.Trigger>
                    <Select.Value />
                    <Select.Indicator />
                  </Select.Trigger>
                  <Select.Popover>
                    <ListBox>
                      {options.map((o) => (
                        <ListBox.Item key={o.id} id={o.id} textValue={candidateText(o)}>
                          {candidateText(o)}
                          <ListBox.ItemIndicator />
                        </ListBox.Item>
                      ))}
                    </ListBox>
                  </Select.Popover>
                  <Description>{sel?.from ? `Ele sai do projeto ${sel.from} e entra neste.` : "Nada muda no serviço: ele só passa a aparecer aqui."}</Description>
                </Select>
                <FormError message={error} />
              </>
            )}
          </Modal.Body>
          <Modal.Footer className="flex-wrap">
            <Button variant="ghost" onPress={close}>
              Cancelar
            </Button>
            <Button onPress={add} isPending={busy} isDisabled={!sel}>
              {({ isPending }) => (
                <>
                  {isPending && <Spinner size="sm" color="current" />}
                  Adicionar
                </>
              )}
            </Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}

/** ProjectSettings edits the title and the description, and deletes the project. */
function ProjectSettings({ project, total, refresh }: { project: ProjectDetail; total: number; refresh: () => unknown }) {
  const [title, setTitle] = useState(project.title);
  const [description, setDescription] = useState(project.description);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");
  const [del, setDel] = useState(false);
  const titleErr = title.trim().length > maxTitle ? `O título pode ter no máximo ${maxTitle} letras.` : "";
  const descErr = description.trim().length > maxDescription ? `A descrição pode ter no máximo ${maxDescription} letras.` : "";
  const base = `/projects/${encodeURIComponent(project.name)}`;

  const save = async () => {
    setSaving(true);
    setError("");
    setDone("");
    try {
      await act(`${base}/edit`, { title: title.trim(), description: description.trim() });
      setDone("Projeto salvo.");
      await refresh();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <section aria-labelledby="config-projeto" className="flex flex-col gap-4">
      <h2 id="config-projeto" className="text-[15px] leading-[22px] font-semibold">
        Configurações do projeto
      </h2>
      <Section title="Nome e descrição" help="Só mudam como o projeto aparece no painel. O nome do endereço não muda.">
        <div className="flex max-w-[560px] flex-col gap-4">
          <Field label="Título" value={title} onChange={setTitle} placeholder={project.name} hint={titleErr || "Vazio: o painel mostra o nome do projeto."} />
          <Field label="Descrição" value={description} onChange={setDescription} multiline rows={3} hint={descErr || "Opcional."} />
          <FormError message={error} />
          <div className="flex flex-wrap items-center gap-3">
            <Button variant="secondary" onPress={save} isPending={saving} isDisabled={!!titleErr || !!descErr}>
              {({ isPending }) => (
                <>
                  {isPending && <Spinner size="sm" color="current" />}
                  Salvar
                </>
              )}
            </Button>
            <Done message={done} />
          </div>
        </div>
      </Section>

      <section className="flex flex-wrap items-start justify-between gap-3 rounded-[14px] border border-danger/40 bg-surface p-4 sm:p-5">
        <div className="max-w-[620px]">
          <h3 className="text-[15px] font-semibold">Excluir projeto</h3>
          <p className="mt-0.5 text-[13px] text-muted">
            {total > 0
              ? `Só dá para excluir um projeto vazio. Antes, tire ${total === 1 ? "o serviço" : `os ${total} serviços`} do projeto (ou mova para outro projeto) ou exclua${total === 1 ? "-o" : "-os"}.`
              : "O projeto está vazio. Excluir só apaga o grupo."}
          </p>
        </div>
        <Button variant="danger-soft" onPress={() => setDel(true)}>
          <Trash2 className="size-4" />
          Excluir
        </Button>
      </section>

      <Confirm
        open={del}
        onClose={() => setDel(false)}
        title={`Excluir o projeto ${projectLabel(project)}?`}
        confirmLabel="Excluir projeto"
        onConfirm={async () => {
          await act(`${base}/delete`);
          window.location.assign("/");
        }}
      >
        {total > 0 ? (
          <p>
            Este projeto ainda tem {total === 1 ? "1 serviço" : `${total} serviços`}. O painel não exclui um projeto com serviços dentro, para nada ser apagado sem querer. Tire cada serviço do projeto (botão &quot;Tirar do projeto&quot;), mova para outro projeto ou exclua o serviço, e depois tente de novo.
          </p>
        ) : (
          <p>Só o projeto é apagado. Não há serviços dentro dele.</p>
        )}
      </Confirm>
    </section>
  );
}
