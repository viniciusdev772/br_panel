"use client";

import { Button, Label, ListBox, Select, Spinner, Switch } from "@heroui/react";
import { CircleCheck, CircleDashed, Lock, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { Confirm } from "@/components/confirm";
import { Field } from "@/components/field";
import { FormError } from "@/components/form-error";
import { Done, Section, useRun, type Run } from "@/components/section";
import { act } from "@/lib/api";
import type { AppDetail, SiteDomain } from "@/lib/types";
import { appPath, saveConfig } from "./config";

export function DomainsTab({ app, refresh }: { app: AppDetail; refresh: () => unknown }) {
  const { busy, error, done, run } = useRun(refresh);
  const site = `${appPath(app.name)}/site`;
  return (
    <div className="flex flex-col gap-6">
      <FormError message={error} />
      <Done message={done} />
      <Main app={app} run={run} busy={busy} />
      <Extra app={app} run={run} busy={busy} site={site} />
      <Password app={app} run={run} busy={busy} site={site} />
      <Maintenance app={app} run={run} busy={busy} site={site} />
      <details className="rounded-[14px] border border-border bg-surface p-4 sm:p-5">
        <summary className="cursor-pointer text-[15px] font-semibold select-none">Avançado: limites do site</summary>
        <Limits app={app} run={run} busy={busy} site={site} />
      </details>
    </div>
  );
}

type P = { app: AppDetail; run: Run; busy: string };

/** Secure says in plain words whether the address has the padlock. */
function Secure({ ssl, auto, redirect }: { ssl: boolean; auto?: boolean; redirect?: boolean }) {
  if (auto) {
    return (
      <span className="inline-flex items-center gap-1.5 text-[13px] text-muted">
        <CircleDashed className="size-4" aria-hidden="true" />
        Endereço de teste: abre só sem cadeado (HTTP)
      </span>
    );
  }
  if (redirect) return <span className="text-[13px] text-muted">Só leva para outro endereço</span>;
  return ssl ? (
    <span className="inline-flex items-center gap-1.5 text-[13px] font-medium text-success">
      <Lock className="size-4" aria-hidden="true" />
      Conexão segura (cadeado) ativa
    </span>
  ) : (
    <span className="inline-flex items-center gap-1.5 text-[13px] text-warning">
      <CircleDashed className="size-4" aria-hidden="true" />
      Sem cadeado ainda
    </span>
  );
}

function Main({ app, run, busy }: P) {
  const [domain, setDomain] = useState(app.domain);
  return (
    <Section title="Endereço principal" help="O endereço que as pessoas digitam. O cadeado (HTTPS) é emitido de graça pelo painel, depois que o domínio aponta para este servidor.">
      <div className="flex flex-col gap-4">
        <Field label="Domínio" value={domain} onChange={(v) => setDomain(v.toLowerCase())} placeholder="meusite.com.br" hint="Deixe vazio para ficar sem domínio. Ex.: meusite.com.br ou app.meusite.com.br" />
        {app.domain && <Secure ssl={app.ssl} auto={app.auto_address} />}
        {!app.ssl && app.domain && !app.auto_address && (
          <p className="text-[13px] text-muted">
            Para o cadeado aparecer, crie no seu provedor de domínio um apontamento (registro A) deste endereço para o IP do servidor. A emissão pode levar alguns minutos depois de publicar.
          </p>
        )}
        <div>
          <Button
            variant="secondary"
            isDisabled={domain.trim() === app.domain}
            isPending={busy === "domain"}
            onPress={() => run("domain", () => saveConfig(app, { domain: domain.trim() }))}
          >
            Salvar endereço
          </Button>
        </div>
      </div>
    </Section>
  );
}

function Extra({ app, run, busy, site }: P & { site: string }) {
  const docker = app.runtime === "docker";
  const [name, setName] = useState("");
  const [kind, setKind] = useState("serve");
  const [to, setTo] = useState("");
  const [permanent, setPermanent] = useState(true);
  const [port, setPort] = useState("");
  const [label, setLabel] = useState("");
  const [drop, setDrop] = useState<SiteDomain | null>(null);

  const kinds = [
    ["serve", "Abre este projeto"],
    ["redirect", "Leva para outro endereço"],
    ...(docker ? [["port", "Abre outra porta do contêiner (API, painel extra)"]] : []),
  ];
  const what = (d: SiteDomain) => (d.to ? `leva para ${d.to}${d.permanent ? " (definitivo)" : ""}` : d.container_port ? `${d.label ? d.label + ": " : ""}abre a porta ${d.container_port} do contêiner` : "abre este projeto");

  return (
    <Section title="Outros endereços" help="O www, outro domínio apontando para o mesmo projeto, ou um endereço que leva para outro lugar. Cada endereço ganha o próprio cadeado.">
      <div className="flex flex-col gap-5">
        {!app.domain && <p className="rounded-[10px] bg-surface-secondary p-3 text-[13px]">Defina antes o endereço principal acima para usar esta parte.</p>}
        {app.site_domains.length > 0 && (
          <ul className="-my-1 divide-y divide-separator">
            {app.site_domains.map((d) => (
              <li key={d.name} className="flex flex-wrap items-center gap-x-4 gap-y-1 py-3">
                <div className="min-w-0 flex-1">
                  <p className="truncate font-medium">{d.name}</p>
                  <p className="text-[13px] text-muted">{what(d)}</p>
                  <Secure ssl={d.ssl} redirect={!!d.to} />
                </div>
                <Button size="sm" variant="ghost" className="text-danger" onPress={() => setDrop(d)} aria-label={`Remover ${d.name}`}>
                  <Trash2 className="size-4" />
                  Remover
                </Button>
              </li>
            ))}
          </ul>
        )}
        <details>
          <summary className="cursor-pointer text-[13px] font-semibold text-accent select-none">Adicionar endereço</summary>
          <div className="mt-4 flex max-w-[520px] flex-col gap-4">
            <Field label="Endereço" value={name} onChange={(v) => setName(v.toLowerCase())} placeholder="www.meusite.com.br" />
            <Select aria-label="O que acontece quando alguém abrir este endereço" value={kind} onChange={(v) => setKind(String(v))}>
              <Label>O que acontece quando alguém abrir?</Label>
              <Select.Trigger>
                <Select.Value />
                <Select.Indicator />
              </Select.Trigger>
              <Select.Popover>
                <ListBox>
                  {kinds.map(([id, text]) => (
                    <ListBox.Item key={id} id={id} textValue={text}>
                      {text}
                      <ListBox.ItemIndicator />
                    </ListBox.Item>
                  ))}
                </ListBox>
              </Select.Popover>
            </Select>
            {kind === "redirect" && (
              <>
                <Field label="Levar para" value={to} onChange={(v) => setTo(v.toLowerCase())} placeholder="meusite.com.br" />
                <Switch isSelected={permanent} onChange={setPermanent}>
                  <Switch.Content>
                    <Switch.Control>
                      <Switch.Thumb />
                    </Switch.Control>
                    Mudança definitiva (o Google passa a usar o endereço novo)
                  </Switch.Content>
                </Switch>
              </>
            )}
            {kind === "port" && (
              <>
                <Field label="Porta dentro do contêiner" type="number" value={port} onChange={setPort} placeholder="9000" hint="O painel publica essa porta só para o Nginx. Se ela ainda não estava publicada, publique de novo depois." />
                <Field label="Para que serve (opcional)" value={label} onChange={setLabel} placeholder="API S3" />
              </>
            )}
            <div>
              <Button
                isDisabled={!name.trim() || (kind === "redirect" && !to.trim()) || (kind === "port" && !port.trim())}
                isPending={busy === "domain-add"}
                onPress={() =>
                  run(
                    "domain-add",
                    async () => {
                      const res = await act(`${site}/domain-add`, { domain: name.trim(), kind, to: to.trim(), permanent: kind === "redirect" && permanent, container_port: port.trim(), label: label.trim() });
                      setName("");
                      setTo("");
                      setPort("");
                      setLabel("");
                      return res;
                    },
                  )
                }
              >
                {({ isPending }) => (
                  <>
                    {isPending ? <Spinner size="sm" color="current" /> : <Plus className="size-4" />}
                    Adicionar
                  </>
                )}
              </Button>
            </div>
          </div>
        </details>
      </div>
      <Confirm open={!!drop} onClose={() => setDrop(null)} title={`Remover ${drop?.name}?`} confirmLabel="Remover endereço" onConfirm={() => run("domain-delete", () => act(`${site}/domain-delete`, { domain: drop?.name }))}>
        <p>Quem abrir esse endereço deixa de chegar ao projeto.</p>
      </Confirm>
    </Section>
  );
}

function Password({ app, run, busy, site }: P & { site: string }) {
  const [user, setUser] = useState("");
  const [pass, setPass] = useState("");
  const [drop, setDrop] = useState("");
  return (
    <Section title="Senha para entrar no site" help={app.auth_users.length === 0 ? "Sem senha: qualquer pessoa abre o site. Adicione um usuário para o site pedir usuário e senha." : "O site pede usuário e senha antes de abrir."}>
      <div className="flex flex-col gap-4">
        {app.auth_users.length > 0 && (
          <ul className="-my-1 divide-y divide-separator">
            {app.auth_users.map((u) => (
              <li key={u} className="flex items-center justify-between gap-3 py-2.5">
                <span className="font-medium">{u}</span>
                <Button size="sm" variant="ghost" className="text-danger" onPress={() => setDrop(u)} aria-label={`Remover ${u}`}>
                  <Trash2 className="size-4" />
                  Remover
                </Button>
              </li>
            ))}
          </ul>
        )}
        <details>
          <summary className="cursor-pointer text-[13px] font-semibold text-accent select-none">Adicionar usuário</summary>
          <div className="mt-4 flex max-w-[420px] flex-col gap-4">
            <Field label="Usuário" value={user} onChange={setUser} hint="Se o usuário já existe, a senha dele é trocada." />
            <Field label="Senha" type="password" value={pass} onChange={setPass} autoComplete="new-password" hint="De 8 a 72 caracteres. Depois de salva, ela não aparece mais." />
            <div>
              <Button
                isDisabled={!user.trim() || !pass}
                isPending={busy === "auth-add"}
                onPress={() =>
                  run("auth-add", async () => {
                    const res = await act(`${site}/auth-add`, { user: user.trim(), password: pass });
                    setUser("");
                    setPass("");
                    return res;
                  })
                }
              >
                <Lock className="size-4" />
                Salvar usuário
              </Button>
            </div>
          </div>
        </details>
      </div>
      <Confirm open={!!drop} onClose={() => setDrop("")} title={`Remover o usuário ${drop}?`} confirmLabel="Remover usuário" onConfirm={() => run("auth-delete", () => act(`${site}/auth-delete`, { user: drop }))}>
        <p>{app.auth_users.length === 1 ? "Era o único usuário: o site deixa de pedir senha." : "Ele não consegue mais entrar no site."}</p>
      </Confirm>
    </Section>
  );
}

function Maintenance({ app, run, busy, site }: P & { site: string }) {
  const [title, setTitle] = useState(app.maint_title ?? "");
  const [text, setText] = useState(app.maint_text ?? "");
  const post = (state: "on" | "off") => act(`${site}/maintenance`, { title: title.trim(), text, state });
  return (
    <Section
      title="Página de manutenção"
      help="Ligada, quem abrir o site vê este aviso e o projeto continua rodando por trás."
      action={app.maintenance ? <span className="inline-flex items-center gap-1.5 text-[13px] font-medium text-warning"><CircleCheck className="size-4" aria-hidden="true" />Ligada agora</span> : undefined}
    >
      <div className="flex max-w-[520px] flex-col gap-4">
        <Field label="Título" value={title} onChange={setTitle} placeholder="Em manutenção" hint="Se ficar vazio: Em manutenção" />
        <Field label="Mensagem" value={text} onChange={setText} multiline rows={3} placeholder="Voltamos em instantes." hint="Se ficar vazia: Voltamos em instantes." />
        <div className="flex flex-wrap gap-2">
          <Button isPending={busy === "maint-on"} onPress={() => run("maint-on", () => post("on"))}>
            {app.maintenance ? "Salvar aviso" : "Ligar manutenção"}
          </Button>
          {app.maintenance && (
            <Button variant="secondary" isPending={busy === "maint-off"} onPress={() => run("maint-off", () => post("off"))}>
              Desligar
            </Button>
          )}
        </div>
      </div>
    </Section>
  );
}

function Limits({ app, run, busy, site }: P & { site: string }) {
  const [upload, setUpload] = useState(app.upload_mb ? String(app.upload_mb) : "");
  const [timeout, setTimeoutValue] = useState(app.read_timeout ? String(app.read_timeout) : "");
  return (
    <div className="mt-4 flex max-w-[520px] flex-col gap-4">
      <Field label="Tamanho máximo de upload (MB)" type="number" value={upload} onChange={setUpload} hint="Vazio usa o padrão do Nginx (1 MB). Aumente se o projeto recebe fotos ou arquivos." />
      <Field label="Tempo de espera pela resposta (segundos)" type="number" value={timeout} onChange={setTimeoutValue} hint="Vazio usa 300. De 10 a 3600. Aumente para páginas lentas, como relatórios." />
      <div>
        <Button variant="secondary" isPending={busy === "limits"} onPress={() => run("limits", () => act(`${site}/limits`, { upload_mb: upload.trim(), read_timeout: timeout.trim() }))}>
          Salvar limites
        </Button>
      </div>
    </div>
  );
}
