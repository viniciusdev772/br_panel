"use client";

import { Alert, Button, Checkbox, Chip, Description, Disclosure, Form, Input, Label, ListBox, Radio, RadioGroup, Select, Skeleton, Spinner, Switch, TextField } from "@heroui/react";
import { ArrowLeft, CircleCheck, ExternalLink, Info } from "lucide-react";
import { usePathname } from "next/navigation";
import { useEffect, useRef, useState } from "react";
import useSWR from "swr";
import { FormError } from "@/components/form-error";
import { ProjectNote, ProjectPick } from "@/components/project-select";
import { ServerSelect, serverChoices } from "@/components/server-select";
import { act, errorText, getJSON } from "@/lib/api";
import { projectFromURL, withProject } from "@/lib/projects";
import { choiceFits, choiceWhyNot, fitOf, memText, needNow, recommend, tplTags, type Fit, type Tpl, type TplCatalog, type TplField } from "@/lib/templates";
import type { AppInfo, ServersResponse } from "@/lib/types";

type Addr = "auto" | "own" | "none";

/** The id comes from the address: /templates/<id>/ (the page is built once for "_"). */
function useTemplateId(): string {
  const parts = usePathname().split("/").filter(Boolean);
  const i = parts.indexOf("templates");
  return i >= 0 ? decodeURIComponent(parts[i + 1] ?? "") : "";
}

export function Install() {
  const id = useTemplateId();
  const { data, error } = useSWR("/api/v1/templates", getJSON<TplCatalog>);
  const tpl = data?.templates.find((t) => t.id === id);
  // ?project=<name>: the template goes into that project (the person can change it in the form).
  const [project, setProject] = useState("");
  useEffect(() => setProject(projectFromURL()), []);

  return (
    <div className="flex flex-col gap-8">
      <a href={withProject("/templates/", project)} className="inline-flex w-fit items-center gap-1.5 text-[13.5px] font-medium text-muted no-underline hover:text-foreground">
        <ArrowLeft className="size-4" aria-hidden="true" />
        Modelos prontos
      </a>
      {error ? (
        <FormError message={errorText(error)} />
      ) : !data || !id || id === "_" ? (
        <Skeleton className="h-72 max-w-[640px] rounded-[14px]" />
      ) : !tpl ? (
        <div>
          <h1 className="text-[28px] leading-[34px] font-[650]">Modelo não encontrado</h1>
          <p className="mt-1 text-muted">
            Não existe um modelo chamado <code>{id}</code>. <a href="/templates/">Ver todos os modelos</a>.
          </p>
        </div>
      ) : (
        <InstallForm key={tpl.id} tpl={tpl} autoDomain={data.auto_domain} project={project} setProject={setProject} />
      )}
    </div>
  );
}

/** KVMCheck says, before anything is typed, whether the chosen server can run this emulator. */
function KVMCheck(p: { tpl: Tpl; serverName: string; known: boolean; kvm: boolean; archBlocked: boolean; arch?: string; note?: string }) {
  if (!p.known) {
    return (
      <Alert>
        <Alert.Indicator />
        <Alert.Content>
          <Alert.Title>Não deu para conferir {p.serverName}</Alert.Title>
          <Alert.Description>
            {p.tpl.needs_kvm ? `${p.tpl.name} precisa de virtualização de hardware (KVM). ` : ""}O servidor não respondeu agora ou tem uma versão antiga do agente. Dá para instalar; se faltar algo, a publicação avisa.
          </Alert.Description>
        </Alert.Content>
      </Alert>
    );
  }
  if (p.archBlocked) {
    return (
      <Alert status="danger">
        <Alert.Indicator />
        <Alert.Content>
          <Alert.Title>Não roda em {p.serverName}</Alert.Title>
          <Alert.Description>
            O processador de {p.serverName} é {p.arch} (ARM), e {p.tpl.name} só existe para processadores Intel ou AMD ({p.tpl.arch?.join(", ")}). Escolha outro servidor.
          </Alert.Description>
        </Alert.Content>
      </Alert>
    );
  }
  if (!p.tpl.needs_kvm) return null;
  return p.kvm ? (
    <Alert status="success">
      <Alert.Indicator />
      <Alert.Content>
        <Alert.Title>{p.serverName.charAt(0).toUpperCase() + p.serverName.slice(1)} tem virtualização (KVM)</Alert.Title>
        <Alert.Description>{p.tpl.name} vai funcionar aqui. A tela aparece na aba Tela do serviço.</Alert.Description>
      </Alert.Content>
    </Alert>
  ) : (
    <Alert status="danger">
      <Alert.Indicator />
      <Alert.Content>
        <Alert.Title>{p.serverName.charAt(0).toUpperCase() + p.serverName.slice(1)} não tem virtualização (KVM)</Alert.Title>
        <Alert.Description>
          {p.tpl.name} liga uma máquina virtual e precisa dela. {p.note}{" "}
          <a href="/templates/desktop-linux/" className="font-semibold">
            O Desktop Linux no navegador funciona sem KVM.
          </a>
        </Alert.Description>
      </Alert.Content>
    </Alert>
  );
}

function InstallForm({ tpl, autoDomain, project, setProject }: { tpl: Tpl; autoDomain: boolean; project: string; setProject: (p: string) => void }) {
  const { data: servers } = useSWR("/api/v1/servers", getJSON<ServersResponse>);
  const choices = serverChoices(servers?.servers);
  const [node, setNode] = useState("local");
  const remote = node !== "local";
  const canAuto = autoDomain && !tpl.needs_https && !remote;
  const [name, setName] = useState(tpl.id);
  const [addr, setAddr] = useState<Addr>(tpl.needs_domain || tpl.needs_https ? "own" : canAuto ? "auto" : "none");
  const [domain, setDomain] = useState("");
  const [extra, setExtra] = useState<Record<string, string>>({});
  const [answers, setAnswers] = useState<Record<string, string>>(() => Object.fromEntries((tpl.fields ?? []).filter((f) => f.kind !== "password").map((f) => [f.name, f.default ?? ""])));
  const [runtime, setRuntime] = useState(tpl.default_runtime);
  const [version, setVersion] = useState("");
  const [advanced, setAdvanced] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const errBox = useRef<HTMLDivElement>(null);
  // The form is long: bring the reason into view when the install is refused.
  useEffect(() => {
    if (error) errBox.current?.scrollIntoView({ block: "center", behavior: "smooth" });
  }, [error]);
  const [done, setDone] = useState<{ app: string; message: string } | null>(null);

  const [touched, setTouched] = useState<Record<string, boolean>>({});
  const setAnswer = (k: string, v: string) => {
    setAnswers((a) => ({ ...a, [k]: v }));
    setTouched((t) => ({ ...t, [k]: true }));
  };
  // A question that follows the domain ("from_domain") is filled in until the person types in it.
  const parts = domain.trim().toLowerCase().split(".");
  const fromDomain = addr === "own" && parts.length > 2 ? parts.slice(1).join(".") : "";
  const fieldValue = (f: TplField) => (f.from_domain && !touched[f.name] ? fromDomain : (answers[f.name] ?? ""));
  const allFields = tpl.fields ?? [];
  const confirmFields = allFields.filter((f) => f.confirm);
  const optFields = allFields.filter((f) => f.optional && !f.confirm);
  const mainFields = allFields.filter((f) => !f.optional && !f.confirm);
  const both = tpl.runtimes.length > 1;
  const defaultVersion = runtime === "docker" ? tpl.docker_version : tpl.systemd_version;
  const versionHint = runtime === "docker" ? tpl.docker_hint : tpl.systemd_hint;
  const domainLabel = tpl.domain_label || "Domínio";
  const needsOwn = tpl.needs_domain || tpl.needs_https;
  // A template that creates its own database container only installs on this server (templatenode.go).
  const dbBlocked = remote && runtime === "docker" && (tpl.databases?.length ?? 0) > 0;
  // Emulators need hardware virtualization (KVM) and an amd64 processor on the chosen server
  // (server/emulators.go refuses the install too; here the person sees it before filling the form).
  const target = servers?.servers.find((s) => (node === "local" ? s.local : s.name === node));
  const virt = target?.host?.virt;
  const archBlocked = !!virt && (tpl.arch?.length ?? 0) > 0 && !tpl.arch!.includes(virt.arch);
  const kvmBlocked = !!tpl.needs_kvm && !!virt && !virt.kvm;
  // What fits the chosen server: the questions the person has not touched follow it (the
  // version, the memory and the cores of Windows), and the options that cannot work there are
  // greyed out with the reason. The install checks the same (templates.CheckFit).
  const fit: Fit = fitOf(target?.host);
  const sized = allFields.some((f) => f.choices?.some((c) => c.mem_mb || c.cores || c.arch?.length));
  const fitKey = `${fit.memMB}/${Math.round(fit.availMB / 256)}/${fit.cores}/${fit.arch}`;
  const versionField = allFields.some((f) => f.version);
  // Other emulators already on that server: two virtual machines rarely fit in one server's
  // memory, and a server out of memory also stops answering the panel.
  const { data: apps } = useSWR(sized ? "/api/apps" : null, getJSON<AppInfo[]>);
  const others = (apps ?? []).filter((a) => a.screen && (a.node ?? "") === (remote ? node : ""));
  const short = sized && fit.availMB > 0 && needNow(allFields, answers) > fit.availMB;
  useEffect(() => {
    if (!sized) return;
    setAnswers((a) => {
      const next = recommend(allFields, a, touched, fit);
      return JSON.stringify(next) === JSON.stringify(a) ? a : next;
    });
  }, [fitKey, sized, touched, JSON.stringify(answers)]);

  const submit = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    setError("");
    setBusy(true);
    const body: Record<string, string | boolean | undefined> = { name: name.trim(), runtime, version: version.trim(), fields_form: "1" };
    if (remote) body.node = node;
    if (project) body.project = project;
    body.domain = addr === "auto" ? "auto" : addr === "own" ? domain.trim() : "";
    for (const ep of tpl.endpoints ?? []) body[ep.field] = (extra[ep.field] ?? "").trim();
    for (const f of tpl.fields ?? []) {
      const v = fieldValue(f);
      if (f.kind === "bool") body[f.name] = v === "true";
      else if (f.kind === "password") {
        if (v.trim()) body[f.name] = v;
      } else if (f.kind !== "database" || v) body[f.name] = v;
    }
    try {
      const res = await act(`/templates/${encodeURIComponent(tpl.id)}`, body);
      const app = (res.location ?? "").replace(/^\/apps\//, "").split(/[/#?]/)[0] || name.trim();
      // The app page of the new interface may not exist in every build: only go there when it does.
      let page = false;
      try {
        page = (await fetch("/apps/_/", { method: "HEAD", credentials: "same-origin" })).ok;
      } catch {
        // offline between the two calls: show the result below
      }
      if (page) {
        window.location.assign(`/apps/${encodeURIComponent(app)}/`);
        return;
      }
      setDone({ app, message: res.message ?? "" });
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  const renderField = (f: TplField) => {
              if (f.kind === "choice")
                return (
                  <Select key={f.name} name={f.name} selectedKey={answers[f.name] || f.default || null} onSelectionChange={(k) => k != null && setAnswer(f.name, String(k))}>
                    <Label>{f.label}</Label>
                    <Select.Trigger>
                      <Select.Value />
                      <Select.Indicator />
                    </Select.Trigger>
                    <Select.Popover>
                      <ListBox>
                        {(f.choices ?? []).map((o) => {
                          const why = choiceWhyNot(o, fit);
                          return (
                            <ListBox.Item key={o.value} id={o.value} textValue={o.label} isDisabled={!choiceFits(o, fit)}>
                              {o.label}
                              {why ? <span className="ml-2 text-[12px] text-muted">{why}</span> : null}
                              <ListBox.ItemIndicator />
                            </ListBox.Item>
                          );
                        })}
                      </ListBox>
                    </Select.Popover>
                    {f.hint && <Description>{f.hint}</Description>}
                  </Select>
                );
              if (f.kind === "bool")
                return (
                  <Switch key={f.name} name={f.name} isSelected={answers[f.name] === "true"} onChange={(on) => setAnswer(f.name, String(on))}>
                    <Switch.Control>
                      <Switch.Thumb />
                    </Switch.Control>
                    <Switch.Content>
                      <Label>{f.label}</Label>
                      {f.hint && <Description>{f.hint}</Description>}
                    </Switch.Content>
                  </Switch>
                );
              if (f.kind === "database")
                return (f.options ?? []).length > 0 ? (
                  <Select key={f.name} name={f.name} placeholder="Nenhum" selectedKey={answers[f.name] || "__none"} onSelectionChange={(k) => setAnswer(f.name, k === "__none" || k == null ? "" : String(k))}>
                    <Label>{f.label}</Label>
                    <Select.Trigger>
                      <Select.Value />
                      <Select.Indicator />
                    </Select.Trigger>
                    <Select.Popover>
                      <ListBox>
                        {[{ id: "__none", text: "Nenhum" }, ...(f.options ?? []).map((o) => ({ id: o, text: o }))].map((o) => (
                          <ListBox.Item key={o.id} id={o.id} textValue={o.text}>
                            {o.text}
                            <ListBox.ItemIndicator />
                          </ListBox.Item>
                        ))}
                      </ListBox>
                    </Select.Popover>
                    {f.hint && <Description>{f.hint}</Description>}
                  </Select>
                ) : (
                  <p key={f.name} className="text-[13.5px] text-muted">
                    <strong className="font-medium text-foreground">{f.label}:</strong> você ainda não tem um banco {(f.db_kinds ?? []).join(" ou ")}. Instale agora e ligue depois nas variáveis do serviço.
                  </p>
                );
              const pass = f.kind === "password";
              return (
                <TextField key={f.name} name={f.name} type={pass ? "password" : "text"} value={fieldValue(f)} onChange={(v) => setAnswer(f.name, v)} autoComplete={pass ? "new-password" : "off"} minLength={f.min || undefined}>
                  <Label>{f.label}</Label>
                  <Input placeholder={pass && !f.optional ? "Deixe em branco para o painel criar uma" : undefined} />
                  <Description>{pass && !f.optional && !/em branco/i.test(f.hint ?? "") ? `Em branco, o painel gera uma senha forte e a mostra no serviço.${f.hint ? " " + f.hint : ""}` : f.hint}</Description>
                </TextField>
              );
  };

  if (done) {
    return (
      <div className="flex max-w-[640px] flex-col gap-4" role="status">
        <h1 className="flex items-center gap-2 text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">
          <CircleCheck className="size-7 text-success" aria-hidden="true" />
          {tpl.name} está sendo instalado
        </h1>
        <p className="text-muted">A instalação segue em segundo plano e pode levar alguns minutos. Você acompanha pelo serviço.</p>
        {tpl.after && <p>{tpl.after}</p>}
        <div>
          <a href={`/apps/${encodeURIComponent(done.app)}/`}>
            <Button>
              Abrir {done.app}
              <ExternalLink className="size-4" />
            </Button>
          </a>
        </div>
      </div>
    );
  }

  return (
    <div className="flex max-w-[640px] flex-col gap-8">
      <header>
        <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Instalar {tpl.name}</h1>
        <p className="mt-1 text-muted">{tpl.summary}</p>
        <ProjectNote value={project} className="mt-2" />
        {tpl.description && tpl.description !== tpl.summary && (
          <details className="mt-2 text-muted">
            <summary className="w-fit cursor-pointer text-[13.5px] font-medium text-accent">Mais sobre o {tpl.name}</summary>
            <p className="mt-2">{tpl.description}</p>
          </details>
        )}
        <div className="mt-3 flex flex-wrap gap-1.5">
          {tplTags(tpl).map((t) => (
            <Chip key={t} size="sm" variant="soft">
              {t}
            </Chip>
          ))}
        </div>
      </header>

      <Form className="flex flex-col gap-8" onSubmit={submit}>
        <div ref={errBox}>
          <FormError message={error} />
        </div>

        <TextField isRequired name="name" value={name} onChange={setName} autoComplete="off">
          <Label>Nome do serviço</Label>
          <Input />
          <Description>Letras minúsculas, números e hífen. Aparece na sua lista de serviços.</Description>
        </TextField>

        <ProjectPick value={project} onChange={setProject} />

        {choices.length > 1 && (
          <div className="flex flex-col gap-2">
            <ServerSelect
              label="Servidor"
              value={node}
              onChange={(n) => {
                setNode(n);
                if (n !== "local" && addr === "auto") setAddr(needsOwn ? "own" : "none");
              }}
              choices={choices}
            />
            <p className="text-[13px] text-muted">
              {remote ? "O modelo é instalado no servidor escolhido; o endereço temporário só funciona em \"Este servidor\". " : ""}
              Depois dá para mudar em Mover, na página do serviço.
            </p>
            {dbBlocked && (
              <Alert status="warning">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>Este modelo só instala em &quot;Este servidor&quot;</Alert.Title>
                  <Alert.Description>Ele cria um banco de dados junto, em contêiner, e o banco só roda neste servidor. Escolha &quot;Este servidor&quot; ou instale a versão sem contêiner, se houver.</Alert.Description>
                </Alert.Content>
              </Alert>
            )}
          </div>
        )}

        {(tpl.needs_kvm || (tpl.arch?.length ?? 0) > 0) && (
          <KVMCheck tpl={tpl} serverName={remote ? node : "este servidor"} known={!!virt} kvm={!!virt?.kvm} archBlocked={archBlocked} arch={virt?.arch} note={target?.kvm_note} />
        )}

        <fieldset className="flex flex-col gap-3">
          <RadioGroup name="endereco" value={addr} onChange={(v) => setAddr(v as Addr)}>
            <Label>Endereço</Label>
            {canAuto && (
              <Radio value="auto">
                <Radio.Content>
                  <Radio.Control>
                    <Radio.Indicator />
                  </Radio.Control>
                  Endereço temporário
                </Radio.Content>
                <Description>O painel cria um endereço que já funciona, sem configurar nada. Bom para testar. Abre sem cadeado (HTTP).</Description>
              </Radio>
            )}
            <Radio value="own">
              <Radio.Content>
                <Radio.Control>
                  <Radio.Indicator />
                </Radio.Control>
                Meu domínio
              </Radio.Content>
              <Description>O painel liga o endereço e o cadeado (HTTPS). Antes, aponte o DNS do domínio para este servidor.</Description>
            </Radio>
            {!needsOwn && (
              <Radio value="none">
                <Radio.Content>
                  <Radio.Control>
                    <Radio.Indicator />
                  </Radio.Control>
                  Só pela porta do servidor
                </Radio.Content>
                <Description>Sem endereço. Abre pelo IP do servidor e a porta do serviço.</Description>
              </Radio>
            )}
          </RadioGroup>
          {addr === "own" && (
            <TextField isRequired name="domain" value={domain} onChange={setDomain} autoComplete="off">
              <Label>{domainLabel}</Label>
              <Input placeholder="app.exemplo.com.br" />
              <Description>{tpl.domain_hint || "Sem https:// e sem barra no final."}</Description>
            </TextField>
          )}
          {!canAuto && !needsOwn && !autoDomain && addr !== "auto" && (
            <p className="text-[13px] text-muted">O endereço temporário precisa do IP público do servidor. Informe-o em Configurações para usar.</p>
          )}
          {tpl.needs_https && <p className="text-[13px] text-muted">Este modelo só funciona com um domínio e HTTPS, por isso não oferece endereço temporário.</p>}
          {(tpl.endpoints ?? []).length > 0 && (
            <div className="flex flex-col gap-3 border-t border-separator pt-3">
              <p className="text-[13.5px] text-muted">{tpl.name} usa mais de uma porta. Cada uma pode ter o próprio domínio (opcional). Dá para mudar depois.</p>
              {(tpl.endpoints ?? []).map((ep) => (
                <TextField key={ep.id} name={ep.field} value={extra[ep.field] ?? ""} onChange={(v) => setExtra((x) => ({ ...x, [ep.field]: v }))} autoComplete="off">
                  <Label>Domínio: {ep.label} (opcional)</Label>
                  <Input placeholder="s3.exemplo.com.br" />
                  {ep.hint && <Description>{ep.hint}</Description>}
                </TextField>
              ))}
            </div>
          )}
        </fieldset>

        {(confirmFields.length > 0 || mainFields.length > 0) && (
          <section aria-labelledby="perguntas" className="flex flex-col gap-4">
            <div>
              <h2 id="perguntas" className="text-[16px] font-semibold">
                Configuração
              </h2>
              <p className="text-[13.5px] text-muted">Cada resposta vira uma variável do serviço. Você muda depois.</p>
            </div>
            {sized && fit.memMB > 0 && (
              <p className="flex items-start gap-2 rounded-[12px] bg-surface-secondary px-3.5 py-2.5 text-[13.5px]">
                <Info className="mt-0.5 size-4 shrink-0 text-muted" aria-hidden="true" />
                <span>
                  Já escolhemos o que mais funciona {remote ? `em ${node}` : "neste servidor"}: {memText(fit.memMB)} de memória
                  {fit.availMB ? ` (${memText(fit.availMB)} livres agora)` : ""}
                  {fit.cores ? `, ${fit.cores} ${fit.cores === 1 ? "núcleo" : "núcleos"}` : ""}
                  {fit.arch ? `, processador ${fit.arch === "arm64" ? "ARM" : "Intel ou AMD"}` : ""}. O que não cabe fica apagado na lista; mudar uma opção é com você.
                </span>
              </p>
            )}
            {sized && (short || others.length > 0) && (
              <Alert status="warning">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>{short ? "Pouca memória livre agora" : "Já há um emulador neste servidor"}</Alert.Title>
                  <Alert.Description>
                    {others.length > 0 && `Já ${others.length === 1 ? "roda" : "rodam"} aqui: ${others.map((a) => a.name).join(", ")}. `}
                    {short
                      ? `O que você escolheu precisa de uns ${memText(needNow(allFields, answers))} livres, e agora há ${memText(fit.availMB)}. `
                      : "Dois emuladores raramente cabem na memória de um servidor. "}
                    Sem memória, o emulador não liga (fica na tela de espera) e o servidor fica tão lento que o painel perde contato com ele. Pare ou remova o outro emulador, ou escolha uma opção mais leve.
                  </Alert.Description>
                </Alert.Content>
              </Alert>
            )}
            {confirmFields.map((f) => (
              <Alert key={f.name} status="warning">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>Atenção: portas abertas para a internet</Alert.Title>
                  {f.hint && <Alert.Description>{f.hint}</Alert.Description>}
                  <Checkbox className="mt-3" name={f.name} isRequired isSelected={answers[f.name] === "true"} onChange={(on) => setAnswer(f.name, String(on))}>
                    <Checkbox.Content>
                      <Checkbox.Control>
                        <Checkbox.Indicator />
                      </Checkbox.Control>
                      <Label>{f.label}</Label>
                    </Checkbox.Content>
                  </Checkbox>
                </Alert.Content>
              </Alert>
            ))}
            {mainFields.map(renderField)}
          </section>
        )}

        <Disclosure isExpanded={advanced} onExpandedChange={setAdvanced}>
          <Disclosure.Heading>
            <Button slot="trigger" variant="ghost" size="sm">
              Avançado
              <Disclosure.Indicator />
            </Button>
          </Disclosure.Heading>
          <Disclosure.Content>
            <Disclosure.Body className="flex flex-col gap-5 pt-3">
              {both ? (
                <RadioGroup name="runtime" value={runtime} onChange={setRuntime}>
                  <Label>Como rodar</Label>
                  <Radio value="systemd">
                    <Radio.Content>
                      <Radio.Control>
                        <Radio.Indicator />
                      </Radio.Control>
                      Direto no servidor
                    </Radio.Content>
                    <Description>Serviço do sistema. Usa menos memória.</Description>
                  </Radio>
                  <Radio value="docker">
                    <Radio.Content>
                      <Radio.Control>
                        <Radio.Indicator />
                      </Radio.Control>
                      Em contêiner (Docker)
                    </Radio.Content>
                    <Description>Isolado do resto, com limites de segurança. Precisa do Docker instalado.</Description>
                  </Radio>
                </RadioGroup>
              ) : (
                <p className="text-[13.5px] text-muted">
                  <strong className="font-medium text-foreground">Como rodar:</strong> {runtime === "docker" ? "em contêiner Docker isolado, com limites de segurança. O painel baixa a imagem na primeira vez." : "como serviço do sistema, direto no servidor."}
                </p>
              )}
              {(defaultVersion || tpl.systemd_version || tpl.docker_version) && !(versionField && runtime === "docker") && (
                <TextField name="version" value={version} onChange={setVersion} autoComplete="off">
                  <Label>Versão</Label>
                  <Input placeholder={defaultVersion} />
                  <Description>Em branco usa a padrão{defaultVersion ? ` (${defaultVersion})` : ""}.{versionHint ? ` ${versionHint}.` : ""}</Description>
                </TextField>
              )}
              {optFields.length > 0 && (
                <div className="flex flex-col gap-4 border-t border-separator pt-4">
                  <p className="text-[13.5px] text-muted">Opcional. Pode deixar em branco e mudar depois nas variáveis do serviço.</p>
                  {optFields.map(renderField)}
                </div>
              )}
              {tpl.memory_mb ? (
                <p className="text-[13.5px] text-muted">
                  Costuma precisar de uns {tpl.memory_mb >= 1024 ? `${Math.round(tpl.memory_mb / 1024)} GB` : `${tpl.memory_mb} MB`} de memória livre
                  {tpl.disk_gb ? ` e ${tpl.disk_gb} GB de disco livre` : ""}.
                </p>
              ) : null}
              {tpl.docs && (
                <a href={tpl.docs} target="_blank" rel="noopener noreferrer" className="inline-flex w-fit items-center gap-1.5 text-[13.5px]">
                  Documentação do {tpl.name}
                  <ExternalLink className="size-3.5" aria-hidden="true" />
                </a>
              )}
            </Disclosure.Body>
          </Disclosure.Content>
        </Disclosure>

        {tpl.after && (
          <p className="flex items-start gap-2.5 rounded-[12px] bg-surface-secondary p-4">
            <Info className="mt-0.5 size-4 shrink-0 text-muted" aria-hidden="true" />
            <span>
              <strong className="font-semibold">Depois de instalar:</strong> {tpl.after}
            </span>
          </p>
        )}

        <div className="flex flex-wrap items-center gap-3">
          <Button type="submit" isPending={busy} isDisabled={dbBlocked || kvmBlocked || archBlocked}>
            {({ isPending }) => (
              <>
                {isPending && <Spinner color="current" size="sm" />}
                Instalar {tpl.name}
              </>
            )}
          </Button>
          <p className="text-[13px] text-muted">Roda em segundo plano e pode levar alguns minutos.</p>
        </div>
      </Form>
    </div>
  );
}
