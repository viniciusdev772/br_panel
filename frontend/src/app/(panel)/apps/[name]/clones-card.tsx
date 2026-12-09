"use client";

import { Alert, Button, Description, FieldError, Input, Label, Modal, Spinner, TextField } from "@heroui/react";
import { ArrowRight, ArrowUpRight, CheckCircle2, CopyPlus, FlaskConical, Rocket, Trash2, X, XCircle } from "lucide-react";
import Link from "next/link";
import { useEffect, useState } from "react";
import useSWR from "swr";
import { Confirm } from "@/components/confirm";
import { FormError } from "@/components/form-error";
import { Done, Section } from "@/components/section";
import { ServerSelect, serverChoices } from "@/components/server-select";
import { appView } from "@/components/services";
import { Status } from "@/components/status";
import { errorText, getJSON } from "@/lib/api";
import {
  appNameHint,
  appNameRe,
  cloneApp,
  discardClone,
  promoteAppClone,
  suggestCloneName,
  testAppClone,
  useLBList,
} from "@/lib/balancing";
import type { Resource } from "@/lib/live";
import type { AppDetail, AppInfo, CloneTestResult, ServersResponse } from "@/lib/types";

type ProbeState = {
  busy?: boolean;
  result?: CloneTestResult;
  error?: string;
};

/** ProbeBox shows the private HTTP test output of a clone (status, latency, body snippet). */
function ProbeBox({ state, onClose }: { state: ProbeState; onClose: () => void }) {
  if (!state.result && !state.error) return null;
  const r = state.result;
  return (
    <div
      className="mt-3 flex flex-col gap-2.5 rounded-[10px] border border-border bg-surface-secondary p-3.5 text-[13px]"
      role="status"
      aria-live="polite"
    >
      <div className="flex items-start justify-between gap-3">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {state.error ? (
            <span className="inline-flex items-center gap-1.5 font-semibold text-danger">
              <XCircle className="size-4 shrink-0" aria-hidden="true" />
              Teste falhou
            </span>
          ) : r?.ok ? (
            <span className="inline-flex items-center gap-1.5 font-semibold text-success">
              <CheckCircle2 className="size-4 shrink-0" aria-hidden="true" />
              Respondeu HTTP {r.status}
            </span>
          ) : (
            <span className="inline-flex items-center gap-1.5 font-semibold text-danger">
              <XCircle className="size-4 shrink-0" aria-hidden="true" />
              {r?.status ? `Respondeu HTTP ${r.status}` : "Não respondeu"}
            </span>
          )}
          {r && (
            <>
              <span className="num text-muted">{r.duration_ms} ms</span>
              <code className="mono text-muted">{r.path || "/"}</code>
            </>
          )}
        </div>
        <Button size="sm" variant="ghost" isIconOnly aria-label="Fechar resultado do teste" onPress={onClose}>
          <X className="size-3.5" />
        </Button>
      </div>
      {state.error && <p className="text-danger">{state.error}</p>}
      {r?.error && <p className="text-danger">{r.error}</p>}
      {r?.snippet && (
        <pre className="mono max-h-40 overflow-auto rounded-[10px] border border-border bg-surface p-2.5 text-[12px] break-words whitespace-pre-wrap text-foreground">
          {r.snippet}
        </pre>
      )}
    </div>
  );
}

/**
 * CloneBanner appears on a clone's own page so the user can test, promote or discard it directly
 * and jump back to the origin app.
 */
export function CloneBanner({ app, refresh }: { app: AppDetail; refresh: () => unknown }) {
  const { data: apps } = useSWR("/api/apps", getJSON<AppInfo[]>);
  const [probe, setProbe] = useState<ProbeState>({});
  const [confirmPromote, setConfirmPromote] = useState(false);
  const [confirmDiscard, setConfirmDiscard] = useState(false);
  const [done, setDone] = useState("");
  const [error, setError] = useState("");

  if (!app.cloned_from) return null;
  const origin = apps?.find((a) => a.name === app.cloned_from);
  const originDomain = origin?.domain || "";

  const runTest = async () => {
    setProbe({ busy: true });
    setError("");
    try {
      const result = await testAppClone(app.name);
      setProbe({ result });
    } catch (e) {
      setProbe({ error: errorText(e) });
    }
  };

  return (
    <Section
      title={`Clone de ${app.cloned_from}`}
      help={`Criado a partir da imagem pronta de ${app.cloned_from}. Roda isolado no servidor ${app.node || "principal"} até você testar, promover ou descartar.`}
      action={
        <a
          href={`/apps/${encodeURIComponent(app.cloned_from)}/`}
          className="inline-flex items-center gap-1 text-[13px] font-semibold text-accent no-underline hover:underline"
        >
          Abrir origem
          <ArrowUpRight className="size-3.5" aria-hidden="true" />
        </a>
      }
    >
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="secondary" onPress={runTest} isPending={!!probe.busy}>
            {({ isPending }) => (
              <>
                {isPending ? <Spinner size="sm" color="current" /> : <FlaskConical className="size-4" />}
                Testar agora
              </>
            )}
          </Button>
          <Button
            onPress={() => {
              setError("");
              setConfirmPromote(true);
            }}
            isDisabled={!originDomain || !!app.domain}
          >
            <Rocket className="size-4" />
            Promover para o domínio
          </Button>
          <Button
            variant="danger-soft"
            onPress={() => {
              setError("");
              setConfirmDiscard(true);
            }}
          >
            <Trash2 className="size-4" />
            Descartar clone
          </Button>
        </div>

        {!originDomain && !app.domain && (
          <p className="text-[13px] text-muted">
            O serviço original {app.cloned_from} não tem domínio para transferir.
          </p>
        )}

        <FormError message={error} />
        <Done message={done} />
        <ProbeBox state={probe} onClose={() => setProbe({})} />
      </div>

      <Confirm
        open={confirmPromote}
        onClose={() => setConfirmPromote(false)}
        title={`Promover ${app.name}?`}
        confirmLabel="Promover clone"
        danger={false}
        onConfirm={async () => {
          const res = await promoteAppClone(app.name);
          setDone(res.message || "Clone promovido.");
          await refresh();
        }}
      >
        <p>
          O painel testa este clone, passa o endereço <strong className="mono">{originDomain}</strong> (e os endereços extras) para{" "}
          <strong>{app.name}</strong> e remove o endereço de <strong>{app.cloned_from}</strong>.
        </p>
        <p className="text-[13px] text-muted">O serviço original continua rodando sem domínio e nada é apagado.</p>
      </Confirm>

      <Confirm
        open={confirmDiscard}
        onClose={() => setConfirmDiscard(false)}
        title={`Descartar ${app.name}?`}
        confirmLabel="Descartar clone"
        onConfirm={async () => {
          await discardClone(app.name);
          window.location.assign(`/apps/${encodeURIComponent(app.cloned_from!)}/`);
        }}
      >
        <p>
          Para este clone e apaga o contêiner e a imagem enviada para o servidor. O serviço original <strong>{app.cloned_from}</strong> não é alterado.
        </p>
      </Confirm>
    </Section>
  );
}

/**
 * ClonesCard lists every ready-image clone of this app and opens the "Clonar para outro servidor"
 * dialog (docs/adr/0011, package 3).
 */
export function ClonesCard({
  app,
  res,
  refresh,
}: {
  app: AppDetail;
  res?: Record<string, Resource>;
  refresh: () => unknown;
}) {
  const { data: apps, mutate: mutateApps } = useSWR("/api/apps", getJSON<AppInfo[]>);
  const { data: servers } = useSWR("/api/v1/servers", getJSON<ServersResponse>);
  const { data: lbGroups } = useLBList(!!app.domain);

  const [openCreate, setOpenCreate] = useState(false);
  const [probes, setProbes] = useState<Record<string, ProbeState>>({});
  const [promoting, setPromoting] = useState<AppInfo | null>(null);
  const [discarding, setDiscarding] = useState<AppInfo | null>(null);
  const [done, setDone] = useState("");
  const [error, setError] = useState("");

  const clones = (apps ?? []).filter((a) => a.cloned_from === app.name);
  const here = app.node || "local";
  const choices = serverChoices(servers?.servers, { exclude: here });

  // Eligibility matches deploy.Deployer.Clone in internal/deploy/clone.go.
  const docker = app.runtime === "docker";
  const compose = docker && app.source === "compose";
  const hasMounts = app.mounts.length > 0;
  const hasRelease = !!app.active_release;
  const hasOtherServer = choices.length > 0;
  const canClone = docker && !compose && !hasMounts && hasRelease && hasOtherServer;

  let reason: React.ReactNode = "";
  if (!docker) {
    reason = "Clonar com imagem pronta vale apenas para serviços em contêiner.";
  } else if (compose) {
    reason = "Serviços criados por Docker Compose não podem ser clonados com imagem pronta.";
  } else if (hasMounts) {
    reason = "Serviços com pastas guardadas ou arquivos montados não podem ser clonados porque os dados locais não são duplicados.";
  } else if (!hasRelease) {
    reason = "Publique o serviço ao menos uma vez para gerar a imagem pronta antes de clonar.";
  } else if (!hasOtherServer) {
    reason = (
      <>
        Adicione outro servidor em{" "}
        <Link href="/servers/" className="font-semibold text-accent no-underline hover:underline">
          Servidores
        </Link>{" "}
        para criar clones fora desta máquina.
      </>
    );
  }

  // Apps that are themselves clones only need the list if they somehow already have clones of their own.
  if (app.cloned_from && clones.length === 0) return null;

  const lbMembers = new Set<string>();
  for (const g of lbGroups ?? []) {
    for (const m of g.members) lbMembers.add(m.app);
  }

  const runTest = async (cloneName: string) => {
    setProbes((p) => ({ ...p, [cloneName]: { busy: true } }));
    setError("");
    try {
      const result = await testAppClone(cloneName);
      setProbes((p) => ({ ...p, [cloneName]: { result } }));
    } catch (e) {
      setProbes((p) => ({ ...p, [cloneName]: { error: errorText(e) } }));
    }
  };

  const refreshAll = async () => {
    await Promise.all([mutateApps(), refresh()]);
  };

  return (
    <Section
      title="Clones em outros servidores"
      help="Copia a imagem pronta para outro servidor sem reconstruir, para testar antes de trocar ou para dividir o tráfego."
      action={
        <Button
          variant="secondary"
          size="sm"
          onPress={() => {
            setDone("");
            setError("");
            setOpenCreate(true);
          }}
          isDisabled={!canClone}
        >
          <CopyPlus className="size-4" />
          Clonar para outro servidor
        </Button>
      }
    >
      <div className="flex flex-col gap-4">
        {!canClone && reason && <p className="rounded-[10px] bg-surface-secondary p-3 text-[13px] text-muted">{reason}</p>}
        <FormError message={error} />
        <Done message={done} />

        {clones.length === 0 ? (
          canClone && (
            <p className="text-[13px] text-muted">
              Nenhum clone criado ainda. O clone sobe sem domínio próprio para você testar com segurança antes de promover.
            </p>
          )
        ) : (
          <ul className="-my-1 divide-y divide-separator" aria-label={`Clones de ${app.name}`}>
            {clones.map((c) => {
              const probe = probes[c.name] ?? {};
              const inLB = lbMembers.has(c.name);
              return (
                <li key={c.name} className="py-3.5 first:pt-1 last:pb-1">
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                        <a href={`/apps/${encodeURIComponent(c.name)}/`} className="truncate font-semibold text-foreground no-underline hover:text-accent">
                          {c.name}
                        </a>
                        <Status view={appView(c, res)} />
                        {inLB && (
                          <Link
                            href={app.domain ? `/balancing/?domain=${encodeURIComponent(app.domain)}` : "/balancing/"}
                            className="inline-flex items-center gap-1 rounded-full bg-accent-soft px-2 py-0.5 text-[12px] font-medium text-accent-soft-foreground no-underline hover:underline"
                          >
                            No balanceamento
                            <ArrowRight className="size-3" aria-hidden="true" />
                          </Link>
                        )}
                      </div>
                      <p className="mt-0.5 text-[13px] text-muted">
                        Servidor: {c.node || "Este servidor"}
                        {c.domain ? ` · ${c.domain}` : " · sem domínio público"}
                      </p>
                    </div>

                    <div className="flex flex-wrap items-center gap-2">
                      <Button size="sm" variant="secondary" onPress={() => runTest(c.name)} isPending={!!probe.busy}>
                        {({ isPending }) => (
                          <>
                            {isPending ? <Spinner size="sm" color="current" /> : <FlaskConical className="size-3.5" />}
                            Testar
                          </>
                        )}
                      </Button>
                      <Button
                        size="sm"
                        variant="secondary"
                        isDisabled={!app.domain}
                        onPress={() => {
                          setError("");
                          setPromoting(c);
                        }}
                      >
                        <Rocket className="size-3.5" />
                        Promover
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        className="text-danger"
                        onPress={() => {
                          setError("");
                          setDiscarding(c);
                        }}
                      >
                        <Trash2 className="size-3.5" />
                        Descartar
                      </Button>
                    </div>
                  </div>
                  {!app.domain && <p className="mt-1.5 text-[12.5px] text-muted">Adicione um domínio a {app.name} para poder promover este clone.</p>}
                  <ProbeBox
                    state={probe}
                    onClose={() =>
                      setProbes((p) => {
                        const next = { ...p };
                        delete next[c.name];
                        return next;
                      })
                    }
                  />
                </li>
              );
            })}
          </ul>
        )}
      </div>

      <CloneModal
        open={openCreate}
        app={app}
        choices={choices}
        taken={(apps ?? []).map((a) => a.name)}
        onClose={() => setOpenCreate(false)}
        onCreated={async (msg) => {
          setDone(msg);
          await refreshAll();
        }}
      />

      <Confirm
        open={!!promoting}
        onClose={() => setPromoting(null)}
        title={`Promover ${promoting?.name ?? ""}?`}
        confirmLabel="Promover clone"
        danger={false}
        onConfirm={async () => {
          if (!promoting) return;
          const res = await promoteAppClone(promoting.name);
          setDone(res.message || `${promoting.name} agora atende o domínio ${app.domain}.`);
          await refreshAll();
        }}
      >
        <p>
          O painel testa <strong>{promoting?.name}</strong>, passa o domínio <strong className="mono">{app.domain}</strong> (e os endereços extras) para o clone e ajusta o DNS quando a entrada é direta.
        </p>
        <p className="text-[13px] text-muted">
          O serviço <strong>{app.name}</strong> continua rodando sem domínio e nada é apagado.
        </p>
      </Confirm>

      <Confirm
        open={!!discarding}
        onClose={() => setDiscarding(null)}
        title={`Descartar ${discarding?.name ?? ""}?`}
        confirmLabel="Descartar clone"
        onConfirm={async () => {
          if (!discarding) return;
          await discardClone(discarding.name);
          setDone(`Clone ${discarding.name} descartado.`);
          await refreshAll();
        }}
      >
        <p>
          Para <strong>{discarding?.name}</strong> e apaga o contêiner e a imagem enviada para o servidor dele. O serviço <strong>{app.name}</strong> não é alterado.
        </p>
      </Confirm>
    </Section>
  );
}

function CloneModal({
  open,
  app,
  choices,
  taken,
  onClose,
  onCreated,
}: {
  open: boolean;
  app: AppDetail;
  choices: ReturnType<typeof serverChoices>;
  taken: string[];
  onClose: () => void;
  onCreated: (msg: string) => Promise<void>;
}) {
  const firstId = choices.find((c) => !c.disabled)?.id ?? choices[0]?.id ?? "";
  const [to, setTo] = useState(firstId);
  const [name, setName] = useState(() => (firstId ? suggestCloneName(app.name, firstId) : ""));
  const [nameTyped, setNameTyped] = useState(false);
  const [tried, setTried] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const target = choices.some((c) => c.id === to) ? to : firstId;

  useEffect(() => {
    if (!open) return;
    const def = choices.find((c) => !c.disabled)?.id ?? choices[0]?.id ?? "";
    setTo(def);
    setName(def ? suggestCloneName(app.name, def) : "");
    setNameTyped(false);
    setTried(false);
    setError("");
  }, [open, app.name, choices]);

  const cleanName = name.trim().toLowerCase();
  let nameErr = "";
  if (cleanName) {
    if (!appNameRe.test(cleanName)) nameErr = appNameHint;
    else if (taken.includes(cleanName)) nameErr = "Já existe um serviço com esse nome.";
  }

  const close = () => {
    if (busy) return;
    onClose();
  };

  const submit = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    setTried(true);
    if (!target || nameErr) return;
    setBusy(true);
    setError("");
    try {
      const res = await cloneApp(app.name, target, cleanName);
      onClose();
      await onCreated(res.message || "Clone criado com a imagem pronta.");
    } catch (err) {
      setError(errorText(err));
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
            <Modal.Icon className="bg-accent-soft text-accent-soft-foreground">
              <CopyPlus className="size-5" />
            </Modal.Icon>
            <Modal.Heading>Clonar para outro servidor</Modal.Heading>
            <p className="text-[13px] text-muted">Usa a imagem pronta da versão ativa, sem baixar código nem reconstruir.</p>
          </Modal.Header>
          <Modal.Body className="p-1">
            <form id="clonar-app" className="flex flex-col gap-4" onSubmit={submit}>
              <FormError message={error} />
              <ServerSelect
                label="Servidor de destino"
                value={target}
                onChange={(v) => {
                  setTo(v);
                  if (!nameTyped) setName(suggestCloneName(app.name, v));
                }}
                choices={choices}
                className="w-full"
              />
              <TextField
                name="clone-name"
                value={name}
                onChange={(v) => {
                  setName(v.toLowerCase());
                  setNameTyped(true);
                }}
                isInvalid={tried && !!nameErr}
                autoComplete="off"
              >
                <Label>Nome do clone</Label>
                <Input className="font-mono text-[13px]" placeholder={suggestCloneName(app.name, target)} spellCheck={false} />
                {tried && nameErr ? (
                  <FieldError>{nameErr}</FieldError>
                ) : (
                  <Description>Nome sugerido automaticamente. Pode deixar assim ou escolher outro.</Description>
                )}
              </TextField>
              <Alert status="default">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>Sobe isolado para teste</Alert.Title>
                  <Alert.Description>
                    O clone não recebe o domínio agora e não ativa publicação automática. Depois você testa, promove ou adiciona ao balanceamento.
                  </Alert.Description>
                </Alert.Content>
              </Alert>
              {busy && (
                <p className="text-[13px] text-muted" role="status" aria-live="polite">
                  Enviando a imagem pronta para o servidor de destino. Isso pode levar alguns instantes.
                </p>
              )}
            </form>
          </Modal.Body>
          <Modal.Footer className="flex-wrap">
            <Button variant="ghost" onPress={close} isDisabled={busy}>
              Cancelar
            </Button>
            <Button type="submit" form="clonar-app" isPending={busy} isDisabled={!target}>
              {({ isPending }) => (
                <>
                  {isPending && <Spinner size="sm" color="current" />}
                  {isPending ? "Clonando…" : "Criar clone"}
                </>
              )}
            </Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}
