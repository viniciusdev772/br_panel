"use client";

import { Button, Description, Input, Label, Modal, Spinner, Tabs, TextField } from "@heroui/react";
import { CircleCheck, ServerCog } from "lucide-react";
import { useEffect, useState } from "react";
import { CopyBox } from "@/components/copy-box";
import { FormError } from "@/components/form-error";
import { SshInstall } from "@/components/ssh-install";
import { act, errorText } from "@/lib/api";

type Invite = { ok: boolean; name: string; command: string; expires: string; error?: string };

function suggestName(known: string[]): string {
  for (let i = 2; i < 100; i++) {
    const n = `servidor-${i}`;
    if (!known.includes(n)) return n;
  }
  return "servidor-novo";
}

/** AddServer is the "Adicionar servidor" dialog: by SSH password/key (recommended) or by a command. */
export function AddServer({ open, port, known, onClose, onJoined }: { open: boolean; port: number; known: string[]; onClose: () => void; onJoined: () => void }) {
  const [name, setName] = useState("");
  const [locked, setLocked] = useState(false);
  const [tab, setTab] = useState<string>("ssh");
  const [round, setRound] = useState(0); // a new value remounts the tabs, dropping what was typed

  useEffect(() => {
    // only when the dialog opens: the list changes while it is open
    if (open) setName(suggestName(known));
  }, [open]);

  const close = () => {
    onClose();
    setTimeout(() => {
      setLocked(false);
      setTab("ssh");
      setRound((n) => n + 1);
    }, 200);
  };

  const joined = locked && known.includes(name);

  return (
    <Modal.Backdrop isOpen={open} onOpenChange={(o) => !o && close()}>
      <Modal.Container>
        <Modal.Dialog className="sm:max-w-[560px]">
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Icon className="bg-accent-soft text-accent-soft-foreground">
              <ServerCog className="size-5" />
            </Modal.Icon>
            <Modal.Heading>{joined ? `${name} está ligado` : "Adicionar servidor"}</Modal.Heading>
          </Modal.Header>
          <Modal.Body className="flex flex-col gap-4">
            <TextField isRequired name="name" value={name} onChange={(v) => setName(v.trim().toLowerCase())} isDisabled={locked}>
              <Label>Como quer chamar esse servidor?</Label>
              <Input autoComplete="off" spellCheck={false} />
              <Description>Só para você reconhecer. Letras minúsculas, números e -.</Description>
            </TextField>
            <Tabs key={round} selectedKey={tab} onSelectionChange={(k) => !locked && setTab(String(k))}>
              <Tabs.ListContainer>
                <Tabs.List aria-label="Como ligar o servidor" className="w-full">
                  <Tabs.Tab id="ssh" className="h-auto min-h-9 min-w-0 flex-1 py-1.5 text-center leading-tight whitespace-normal">
                    Tenho a senha ou chave
                    <Tabs.Indicator />
                  </Tabs.Tab>
                  <Tabs.Tab id="command" className="h-auto min-h-9 min-w-0 flex-1 py-1.5 text-center leading-tight whitespace-normal">
                    Prefiro rodar um comando
                    <Tabs.Indicator />
                  </Tabs.Tab>
                </Tabs.List>
              </Tabs.ListContainer>
              <Tabs.Panel id="ssh" className="pt-4">
                <p className="mb-4 flex flex-wrap items-center gap-2 text-[13px] text-muted">
                  <span className="rounded-full bg-accent-soft px-2 py-0.5 text-[12px] font-semibold text-accent-soft-foreground">Recomendado</span>
                  O painel entra no servidor por SSH e instala tudo sozinho.
                </p>
                <SshInstall name={name} known={known} onClose={close} onJoined={onJoined} onLock={setLocked} />
              </Tabs.Panel>
              <Tabs.Panel id="command" className="pt-4">
                <CommandInstall name={name} port={port} known={known} onClose={close} onJoined={onJoined} onLock={setLocked} />
              </Tabs.Panel>
            </Tabs>
          </Modal.Body>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}

/** adoptCommand turns the invitation command into the one that adopts a VPS that already has a BR Panel. */
export function adoptCommand(invite: string): string {
  const pin = /--pinnedpubkey '(sha256\/\/[^']+)'/.exec(invite)?.[1];
  const addr = /https:\/\/([^/\s]+)\/agent\/install\.sh/.exec(invite)?.[1];
  const token = /sh -s -- (\S+)\s*$/.exec(invite.trim())?.[1];
  if (!pin || !addr || !token) return "";
  return `printf '%s' '${token}' | sudo brpanel cluster join --panel ${addr} --pin '${pin}'`;
}

/** Adopt explains how to bring in a VPS that already runs its own BR Panel (brpanel cluster join). */
function Adopt({ command }: { command: string }) {
  const cmd = adoptCommand(command);
  if (!cmd) return null;
  return (
    <details className="rounded-[10px] border border-border p-3">
      <summary className="cursor-pointer text-[14px] font-medium select-none">Já tem BR Panel nessa VPS?</summary>
      <div className="mt-3 flex flex-col gap-3">
        <p className="text-[13px] text-muted">
          Em vez do comando acima, rode este na VPS. Os projetos dela passam a aparecer neste painel, continuam rodando sem parar, e o painel antigo é desligado para o agente assumir.
        </p>
        <CopyBox value={cmd} />
        <p className="text-[13px] text-muted">
          Não são levados: bancos de dados, projetos em Docker, modelos prontos, pastas guardadas e tarefas agendadas. Se houver algum, o comando avisa e não muda nada; resolva no painel antigo e rode de novo.
        </p>
      </div>
    </details>
  );
}

// The invitation command: the person runs it in the new server's terminal.
function CommandInstall({
  name,
  port,
  known,
  onClose,
  onJoined,
  onLock,
}: {
  name: string;
  port: number;
  known: string[];
  onClose: () => void;
  onJoined: () => void;
  onLock: (locked: boolean) => void;
}) {
  const [invite, setInvite] = useState<Invite | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const joined = invite && known.includes(invite.name);

  useEffect(() => {
    onLock(!!invite);
  }, [invite, onLock]);

  // While the command waits to be run, look for the new server every few seconds.
  useEffect(() => {
    if (!invite || joined) return;
    const t = setInterval(onJoined, 3000);
    return () => clearInterval(t);
  }, [invite, joined, onJoined]);

  const create = async () => {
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

  if (!invite) {
    return (
      <div className="flex flex-col gap-4">
        <FormError message={error} />
        <p className="text-muted">O painel gera um comando para você colar no terminal (SSH) do novo servidor. Nenhuma senha passa pelo painel.</p>
        <div className="flex justify-end gap-2">
          <Button variant="ghost" onPress={onClose}>
            Cancelar
          </Button>
          <Button onPress={create} isPending={busy}>
            {({ isPending }) => (
              <>
                {isPending && <Spinner color="current" size="sm" />}
                Gerar comando
              </>
            )}
          </Button>
        </div>
      </div>
    );
  }
  if (joined) {
    return (
      <div className="flex flex-col gap-4">
        <p className="flex items-start gap-2">
          <CircleCheck className="mt-0.5 size-5 shrink-0 text-success" aria-hidden="true" />
          Pronto. O servidor já aparece na lista com o uso de processador, memória e disco.
        </p>
        <div className="flex justify-end">
          <Button onPress={onClose}>Fechar</Button>
        </div>
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-4">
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
        <li>
          <Adopt command={invite.command} />
        </li>
        <li className="rounded-[10px] bg-surface-secondary p-3 text-[13px] text-muted">
          Se não ligar: libere a porta <code>{port}</code> (TCP) para entrada <strong>neste</strong> servidor, no firewall da sua hospedagem.
        </li>
      </ol>
      <div className="flex justify-end">
        <Button onPress={onClose}>Ainda não, fechar</Button>
      </div>
    </div>
  );
}
