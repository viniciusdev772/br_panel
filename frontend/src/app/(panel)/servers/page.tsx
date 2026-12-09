"use client";

import { AlertDialog, Button, Card, Skeleton, Spinner } from "@heroui/react";
import { CircleCheck, CircleDashed, Plus, Trash2, TriangleAlert, WifiOff } from "lucide-react";
import { useState } from "react";
import useSWR from "swr";
import { AddServer } from "@/components/add-server";
import { FormError } from "@/components/form-error";
import { Meter } from "@/components/meter";
import { act, errorText, getJSON } from "@/lib/api";
import { useLBList } from "@/lib/balancing";
import { ago, bytes } from "@/lib/format";
import type { AppInfo, LBGroupStatus } from "@/lib/types";
import { DockerOnServer } from "./docker";
import { ServerTrafficSummary } from "./edge-summary";
import { FirewallBadge, Network } from "./network";
import type { NetServer as ServerView, NetServersResponse as ServersResponse } from "./types";
import { DrainServer } from "./drain";

export default function ServersPage() {
  const { data, mutate } = useSWR("/api/v1/servers", getJSON<ServersResponse>, { refreshInterval: 15000 });
  const { data: apps } = useSWR("/api/apps", getJSON<AppInfo[]>);
  const { data: lbGroups } = useLBList();
  const [adding, setAdding] = useState(false);

  return (
    <div className="flex flex-col gap-10">
      <header className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Servidores</h1>
          <p className="mt-1 max-w-[560px] text-muted">Ligue outras VPS a este painel e use todas daqui. Elas não precisam ter o BR Panel instalado.</p>
        </div>
        <Button onPress={() => setAdding(true)}>
          <Plus className="size-4" />
          Adicionar servidor
        </Button>
      </header>

      {!data ? (
        <div className="grid gap-4 md:grid-cols-2">
          <Skeleton className="h-48 rounded-[14px]" />
          <Skeleton className="h-48 rounded-[14px]" />
        </div>
      ) : (
        <>
          <ul className="grid gap-4 md:grid-cols-2">
            {data.servers.map((s) => (
              <li key={s.name}>
                <ServerCard s={s} servers={data.servers} apps={apps} lbGroups={lbGroups} onRemoved={() => mutate()} />
              </li>
            ))}
          </ul>
          {data.pending.length > 0 && (
            <section aria-labelledby="esperando">
              <h2 id="esperando" className="mb-3 text-[15px] font-semibold">
                Esperando o comando
              </h2>
              <ul className="flex flex-col gap-2">
                {data.pending.map((n) => (
                  <li key={n} className="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-[14px] border border-dashed border-border px-4 py-3 text-muted">
                    <CircleDashed className="size-4 shrink-0" aria-hidden="true" />
                    <span className="min-w-0 flex-1">
                      <span className="font-medium text-foreground">{n}</span> foi convidado e ainda não se ligou. O convite vale por 1 hora.
                    </span>
                    <CancelInvite name={n} onDone={() => mutate()} />
                  </li>
                ))}
              </ul>
            </section>
          )}
        </>
      )}

      <AddServer
        open={adding}
        port={data?.port ?? 7443}
        onClose={() => setAdding(false)}
        onJoined={() => mutate()}
        known={data?.servers.map((s) => s.name) ?? []}
      />
    </div>
  );
}

function ServerCard({
  s,
  servers,
  apps,
  lbGroups,
  onRemoved,
}: {
  s: ServerView;
  servers: ServerView[];
  apps?: AppInfo[];
  lbGroups?: LBGroupStatus[];
  onRemoved: () => void;
}) {
  const h = s.host;
  const title = s.local ? "Este servidor" : s.name;
  return (
    <Card className="h-full">
      <Card.Header className="flex-row items-start justify-between gap-3">
        <div className="min-w-0">
          <Card.Title className="text-[15px] font-semibold">{title}</Card.Title>
          <Card.Description className="truncate">
            {[s.local ? "onde o painel roda" : s.public_ip, s.hostname, s.os && s.arch && `${s.os}/${s.arch}`].filter(Boolean).join(" · ")}
          </Card.Description>
        </div>
        {s.online ? (
          <span className="inline-flex shrink-0 items-center gap-1.5 text-[13px] font-medium text-success">
            <CircleCheck className="size-4" aria-hidden="true" />
            Ligado
          </span>
        ) : (
          <span className="inline-flex shrink-0 items-center gap-1.5 text-[13px] font-medium text-warning">
            <WifiOff className="size-4" aria-hidden="true" />
            Sem contato
          </span>
        )}
      </Card.Header>
      <Card.Content className="flex flex-col gap-3">
        {h ? (
          <>
            <Meter label="Processador" value={h.load[0]} max={h.cpus} detail={`${h.load[0].toLocaleString("pt-BR", { maximumFractionDigits: 1 })} de ${h.cpus} núcleos`} />
            <Meter label="Memória" value={h.mem_used} max={h.mem_total} detail={`${bytes(h.mem_used)} de ${bytes(h.mem_total)}`} />
            <Meter label="Disco" value={h.disk_used} max={h.disk_total} detail={`${bytes(h.disk_used)} de ${bytes(h.disk_total)}`} />
            {h.virt && (
              <details className="text-[13px]">
                <summary className={`cursor-pointer font-medium select-none ${h.virt.kvm ? "text-success" : "text-muted"}`}>
                  Emuladores (Android, Windows): {h.virt.kvm ? "funcionam aqui (tem KVM)" : "não funcionam aqui (sem KVM)"}
                </summary>
                <p className="mt-1 text-muted">{s.kvm_note}</p>
              </details>
            )}
          </>
        ) : (
          <p className="text-muted">
            O agente deste servidor não responde{s.last_seen && new Date(s.last_seen).getFullYear() > 2000 ? ` desde ${ago(s.last_seen)}` : ""}. Os serviços dele continuam rodando; o painel só não
            consegue ver nem mudar nada até ele voltar.
          </p>
        )}
        {!s.local && s.update_available && <UpdateAgent s={s} onDone={onRemoved} />}
        {!s.local && <DockerOnServer name={s.name} online={s.online} />}
        <Network s={s} />
        <FirewallBadge f={s.firewall} />
        <ServerTrafficSummary s={s} apps={apps} lbGroups={lbGroups} />
        <a href={`/servers/${s.local ? "local" : encodeURIComponent(s.name)}/`} className="w-fit text-[13.5px] font-medium text-accent no-underline hover:underline">
          Ver monitoramento detalhado
        </a>
        {s.wg_ip && (
          <p className="text-[12px] text-muted">
            Endereço privado: <code>{s.wg_ip}</code>
          </p>
        )}
      </Card.Content>
      {!s.local && (
        <Card.Footer className="justify-end gap-1">
          <DrainServer s={s} servers={servers} onDone={onRemoved} />
          <RemoveServer name={s.name} onRemoved={onRemoved} />
        </Card.Footer>
      )}
    </Card>
  );
}

/** CancelInvite revokes an invitation nobody used yet: the command stops working. */
function CancelInvite({ name, onDone }: { name: string; onDone: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const cancel = async () => {
    setBusy(true);
    setError("");
    try {
      await act(`/servers/invites/${encodeURIComponent(name)}/revoke`);
      onDone();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="flex flex-col items-end gap-1">
      <Button size="sm" variant="ghost" onPress={cancel} isPending={busy} aria-label={`Cancelar o convite de ${name}`}>
        Cancelar convite
      </Button>
      {error && <p className="text-[13px] text-danger">{error}</p>}
    </div>
  );
}

/** UpdateAgent warns that the agent is older than the panel and offers the update (up to 5 minutes). */
function UpdateAgent({ s, onDone }: { s: ServerView; onDone: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");
  const update = async () => {
    setBusy(true);
    setError("");
    setDone("");
    try {
      const r = await act(`/servers/${encodeURIComponent(s.name)}/update`);
      setDone(r.message || "Servidor atualizado.");
      onDone();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="flex flex-col gap-2 rounded-[10px] bg-surface-secondary p-3 text-[13px]" aria-live="polite">
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <span className="flex items-center gap-2">
          <TriangleAlert className="size-4 shrink-0 text-warning" aria-hidden="true" />
          <span>
            <strong>Agente desatualizado</strong>
            {s.version ? <span className="text-muted"> · versão {s.version}</span> : null}
          </span>
        </span>
        {!done && (
          <Button size="sm" variant="secondary" onPress={update} isPending={busy} isDisabled={!s.online}>
            {({ isPending }) => (
              <>
                {isPending ? <Spinner size="sm" color="current" /> : null}
                {isPending ? "Atualizando…" : "Atualizar"}
              </>
            )}
          </Button>
        )}
      </div>
      {busy && (
        <>
          <div className="h-1 overflow-hidden rounded-full bg-default" role="progressbar" aria-label="Atualizando o agente">
            <div className="h-full w-1/3 animate-pulse rounded-full bg-accent motion-reduce:animate-none" />
          </div>
          <p className="text-muted">Pode levar até 5 minutos. O servidor reconecta sozinho no fim; os serviços dele continuam rodando.</p>
        </>
      )}
      {!s.online && !busy && !done && <p className="text-muted">Sem contato agora: atualize quando o servidor voltar.</p>}
      {done && <p className="text-success">{done}</p>}
      <FormError message={error} />
    </div>
  );
}

function RemoveServer({ name, onRemoved }: { name: string; onRemoved: () => void }) {
  const [error, setError] = useState("");
  const remove = async (close: () => void) => {
    setError("");
    try {
      await act(`/servers/${encodeURIComponent(name)}/delete`);
      close();
      onRemoved();
    } catch (e) {
      setError(errorText(e));
    }
  };
  return (
    <AlertDialog>
      <Button size="sm" variant="ghost" className="text-danger">
        <Trash2 className="size-4" />
        Remover
      </Button>
      <AlertDialog.Backdrop>
        <AlertDialog.Container>
          <AlertDialog.Dialog className="sm:max-w-[420px]">
            {({ close }) => (
              <>
                <AlertDialog.Header>
                  <AlertDialog.Icon status="danger" />
                  <AlertDialog.Heading>Remover {name} do painel?</AlertDialog.Heading>
                </AlertDialog.Header>
                <AlertDialog.Body className="flex flex-col gap-3">
                  <p>O agente perde o acesso na hora. O que já roda lá continua rodando, mas o painel deixa de ver e de controlar.</p>
                  <FormError message={error} />
                  {/ainda tem/.test(error) && <p className="text-[13px] text-muted">Feche esta janela e use Esvaziar neste cartão para levar os serviços para outro servidor; depois remova.</p>}
                </AlertDialog.Body>
                <AlertDialog.Footer>
                  <Button variant="ghost" slot="close">
                    Cancelar
                  </Button>
                  <Button variant="danger" onPress={() => remove(close)}>
                    Remover servidor
                  </Button>
                </AlertDialog.Footer>
              </>
            )}
          </AlertDialog.Dialog>
        </AlertDialog.Container>
      </AlertDialog.Backdrop>
    </AlertDialog>
  );
}
