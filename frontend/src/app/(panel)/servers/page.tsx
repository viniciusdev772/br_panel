"use client";

import { AlertDialog, Button, Card, Description, Form, Input, Label, Modal, Skeleton, Spinner, TextField } from "@heroui/react";
import { CircleCheck, CircleDashed, Plus, ServerCog, Trash2, WifiOff } from "lucide-react";
import { useEffect, useState } from "react";
import useSWR from "swr";
import { CopyBox } from "@/components/copy-box";
import { FormError } from "@/components/form-error";
import { Meter } from "@/components/meter";
import { act, errorText, getJSON } from "@/lib/api";
import { ago, bytes } from "@/lib/format";
import type { HostStats } from "@/lib/live";

type ServerView = {
  name: string;
  local: boolean;
  online: boolean;
  public_ip?: string;
  hostname?: string;
  os?: string;
  arch?: string;
  version?: string;
  last_seen?: string;
  host?: HostStats;
};

type ServersResponse = { servers: ServerView[]; pending: string[]; port: number };

type Invite = { ok: boolean; name: string; command: string; expires: string; error?: string };

export default function ServersPage() {
  const { data, mutate } = useSWR("/api/v1/servers", getJSON<ServersResponse>, { refreshInterval: 15000 });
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
                <ServerCard s={s} onRemoved={() => mutate()} />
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
                  <li key={n} className="flex items-center gap-3 rounded-[14px] border border-dashed border-border px-4 py-3 text-muted">
                    <CircleDashed className="size-4" aria-hidden="true" />
                    <span>
                      <span className="font-medium text-foreground">{n}</span> foi convidado e ainda não se ligou. O convite vale por 1 hora.
                    </span>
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

function ServerCard({ s, onRemoved }: { s: ServerView; onRemoved: () => void }) {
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
          </>
        ) : (
          <p className="text-muted">
            O agente deste servidor não responde{s.last_seen && new Date(s.last_seen).getFullYear() > 2000 ? ` desde ${ago(s.last_seen)}` : ""}. Os projetos dele continuam rodando; o painel só não
            consegue ver nem mudar nada até ele voltar.
          </p>
        )}
      </Card.Content>
      {!s.local && (
        <Card.Footer className="justify-end">
          <RemoveServer name={s.name} onRemoved={onRemoved} />
        </Card.Footer>
      )}
    </Card>
  );
}

function RemoveServer({ name, onRemoved }: { name: string; onRemoved: () => void }) {
  const [error, setError] = useState("");
  const remove = async (close: () => void) => {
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

function suggestName(known: string[]): string {
  for (let i = 2; i < 100; i++) {
    const n = `servidor-${i}`;
    if (!known.includes(n)) return n;
  }
  return "servidor-novo";
}

function AddServer({ open, port, known, onClose, onJoined }: { open: boolean; port: number; known: string[]; onClose: () => void; onJoined: () => void }) {
  const [invite, setInvite] = useState<Invite | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const joined = invite && known.includes(invite.name);

  // While the command waits to be run, look for the new server every few seconds.
  useEffect(() => {
    if (!invite || joined) return;
    const t = setInterval(onJoined, 3000);
    return () => clearInterval(t);
  }, [invite, joined, onJoined]);

  const close = () => {
    onClose();
    setTimeout(() => {
      setInvite(null);
      setError("");
    }, 200);
  };

  const create = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const name = String(new FormData(e.currentTarget).get("name") ?? "").trim();
    setBusy(true);
    setError("");
    try {
      const res = (await act("/servers/invite", { name })) as unknown as Invite;
      setInvite(res);
      onJoined();
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal.Backdrop isOpen={open} onOpenChange={(o) => !o && close()}>
      <Modal.Container>
        <Modal.Dialog className="sm:max-w-[560px]">
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Icon className="bg-accent-soft text-accent-soft-foreground">
              <ServerCog className="size-5" />
            </Modal.Icon>
            <Modal.Heading>{joined ? `${invite.name} está ligado` : "Adicionar servidor"}</Modal.Heading>
          </Modal.Header>
          <Modal.Body>
            {!invite ? (
              <Form id="novo-servidor" className="flex flex-col gap-4" onSubmit={create}>
                <FormError message={error} />
                <TextField isRequired name="name" defaultValue={suggestName(known)} autoFocus>
                  <Label>Como quer chamar esse servidor?</Label>
                  <Input />
                  <Description>Só para você reconhecer. Letras minúsculas, números e -.</Description>
                </TextField>
              </Form>
            ) : joined ? (
              <p className="flex items-start gap-2">
                <CircleCheck className="mt-0.5 size-5 shrink-0 text-success" aria-hidden="true" />
                Pronto. O servidor já aparece na lista com o uso de processador, memória e disco.
              </p>
            ) : (
              <ol className="flex flex-col gap-5">
                <li>
                  <p className="font-medium">1. Entre no novo servidor pelo terminal (SSH).</p>
                </li>
                <li className="flex flex-col gap-2">
                  <p className="font-medium">2. Cole e rode este comando:</p>
                  <CopyBox value={invite.command} />
                  <p className="text-[13px] text-muted">Vale uma vez só, por 1 hora. Ele baixa o agente deste painel e liga o servidor com segurança.</p>
                </li>
                <li>
                  <p className="font-medium">3. Pronto: ele aparece aqui sozinho.</p>
                  <p className="mt-1 flex items-center gap-2 text-[13px] text-muted">
                    <Spinner size="sm" aria-hidden="true" />
                    Esperando o servidor se ligar…
                  </p>
                </li>
                <li className="rounded-[10px] bg-surface-secondary p-3 text-[13px] text-muted">
                  Se não ligar: libere a porta <code>{port}</code> (TCP) para entrada <strong>neste</strong> servidor, no firewall da sua hospedagem.
                </li>
              </ol>
            )}
          </Modal.Body>
          <Modal.Footer>
            {!invite ? (
              <>
                <Button variant="ghost" onPress={close}>
                  Cancelar
                </Button>
                <Button type="submit" form="novo-servidor" isPending={busy}>
                  {({ isPending }) => (
                    <>
                      {isPending && <Spinner color="current" size="sm" />}
                      Gerar comando
                    </>
                  )}
                </Button>
              </>
            ) : (
              <Button onPress={close}>{joined ? "Fechar" : "Ainda não, fechar"}</Button>
            )}
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}
