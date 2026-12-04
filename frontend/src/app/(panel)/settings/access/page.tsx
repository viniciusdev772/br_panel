"use client";

import { AlertDialog, Button, Disclosure, Skeleton } from "@heroui/react";
import { KeyRound, Trash2 } from "lucide-react";
import { useState } from "react";
import useSWR from "swr";
import { CopyBox } from "@/components/copy-box";
import { FormError } from "@/components/form-error";
import { act, errorText, getJSON } from "@/lib/api";
import { ago } from "@/lib/format";
import { useSettings } from "../data";
import { Field, useAction } from "../parts";
import { AgentPrompt, CommandList } from "./commands";

type Token = { id: number; name: string; created: string; last_used: string };

const repo = "https://raw.githubusercontent.com/viniciusdev772/br_panel/main/scripts";

function neverUsed(iso: string) {
  return !iso || new Date(iso).getFullYear() < 2000;
}

export default function AccessPage() {
  const { data: s } = useSettings();
  const { data: tokens, mutate } = useSWR("/api/tokens", getJSON<Token[]>);
  const [name, setName] = useState("");
  const [fresh, setFresh] = useState<{ name: string; secret: string } | null>(null);
  const a = useAction();
  const host = s?.panel_url ?? "https://SEU-PAINEL";

  const create = async () => {
    const n = name.trim();
    const ok = await a.run(async () => {
      const r = await act("/cli/tokens", { name: n });
      if (!r.token) throw new Error("O painel não devolveu o token.");
      setFresh({ name: n, secret: r.token });
      await mutate();
    }, "Token criado. Copie agora: ele não aparece de novo.");
    if (ok) setName("");
  };

  return (
    <div className="flex max-w-[720px] flex-col gap-10">
      <p className="text-muted">
        Controle este servidor do seu computador, ou deixe um agente de IA ou um pipeline de CI fazer isso, com a CLI <code>brpanel</code>. São três passos: instalar, criar um token e entrar.
      </p>

      <Step n={1} title="Instale a CLI no seu computador">
        <p className="text-muted">No Linux ou macOS:</p>
        <CopyBox value={`curl -fsSL ${repo}/install-cli.sh | sh`} />
        <p className="text-muted">No Windows (PowerShell):</p>
        <CopyBox value={`irm ${repo}/install-cli.ps1 | iex`} />
        <p className="text-[13.5px] text-muted">O instalador confere a soma SHA-256 e não pede administrador.</p>
      </Step>

      <Step n={2} title="Crie um token">
        <p className="text-muted">Um token é uma senha de acesso para a CLI. Crie um por computador ou agente, para poder revogar cada um.</p>
        <form
          className="flex max-w-[460px] flex-col gap-3"
          onSubmit={(e) => {
            e.preventDefault();
            create();
          }}
        >
          <Field label="Nome do token" value={name} onChange={setName} placeholder="notebook" hint="Letras minúsculas, números e -. Ex.: notebook, agente-ia, ci." required />
          <div>
            <Button type="submit" isPending={a.busy}>
              <KeyRound className="size-4" />
              Criar token
            </Button>
          </div>
          <FormError message={a.error} />
        </form>
        {fresh && (
          <div role="status" className="flex flex-col gap-3 rounded-[14px] border border-accent p-4">
            <p>
              Token <b>{fresh.name}</b> criado. <b>Copie agora: ele não aparece de novo.</b>
            </p>
            <CopyBox value={fresh.secret} label="Copiar token" />
            <p className="text-[13.5px] text-muted">Ou entre direto, no seu computador:</p>
            <CopyBox value={`printf '%s' '${fresh.secret}' | brpanel login ${host} --token-stdin`} label="Copiar comando" />
          </div>
        )}
        {!tokens ? (
          <Skeleton className="h-16 rounded-[14px]" />
        ) : tokens.length === 0 ? (
          <p className="text-muted">Nenhum token ainda.</p>
        ) : (
          <ul className="divide-y divide-separator rounded-[14px] border border-border">
            {tokens.map((t) => (
              <li key={t.id} className="flex items-center justify-between gap-3 px-4 py-3">
                <div className="min-w-0">
                  <p className="font-medium">{t.name}</p>
                  <p className="text-[13.5px] text-muted">
                    Criado {ago(t.created)} · {neverUsed(t.last_used) ? "nunca usado" : `usado ${ago(t.last_used)}`}
                  </p>
                </div>
                <Revoke token={t} onDone={() => mutate()} />
              </li>
            ))}
          </ul>
        )}
        <p className="text-[13.5px] text-muted">Um token tem o mesmo poder que esta tela, inclusive apagar serviços e bancos. Trate como senha e revogue o que não usa mais.</p>
      </Step>

      <Step n={3} title="Entre pelo terminal">
        <p className="text-muted">O token é pedido sem aparecer na tela.</p>
        <CopyBox value={`brpanel login ${host}`} />
        <CopyBox value="brpanel status" />
        <p className="text-[13.5px] text-muted">
          {s?.has_domain ? "" : "Sem domínio e cadeado, o token viaja sem criptografia: a CLI avisa e pede confirmação. Configure um domínio em Geral. "}
          Para voltar ao servidor local use <code>brpanel logout</code>.
        </p>
      </Step>

      <section aria-labelledby="ia-agentes" className="border-t border-separator pt-8">
        <h2 id="ia-agentes" className="text-[17px] font-semibold">
          Para agentes de IA
        </h2>
        <p className="mt-1 text-muted">Um guia curto que qualquer agente entende, com todos os comandos e receitas. Salve como AGENTS.md ou CLAUDE.md do seu repositório.</p>
        <div className="mt-4">
          <AgentPrompt />
        </div>
        <div className="mt-4 flex flex-wrap gap-3">
          <a href="/cli/guide.txt" target="_blank" rel="noreferrer" className="no-underline">
            <Button variant="secondary">Ver o guia</Button>
          </a>
          <a href="/cli/guide.txt?download=1" className="no-underline">
            <Button variant="ghost">Baixar (.txt)</Button>
          </a>
        </div>
      </section>

      <section aria-labelledby="comandos" className="border-t border-separator pt-8">
        <Disclosure>
          <Disclosure.Heading>
            <Button slot="trigger" variant="ghost" className="-ml-3">
              <span id="comandos" className="text-[17px] font-semibold">
                Lista de comandos
              </span>
              <Disclosure.Indicator />
            </Button>
          </Disclosure.Heading>
          <Disclosure.Content>
            <Disclosure.Body className="pt-3">
              <CommandList />
            </Disclosure.Body>
          </Disclosure.Content>
        </Disclosure>
      </section>
    </div>
  );
}

function Step({ n, title, children }: { n: number; title: string; children: React.ReactNode }) {
  return (
    <section aria-labelledby={`passo-${n}`} className="flex flex-col gap-3">
      <h2 id={`passo-${n}`} className="text-[17px] font-semibold">
        <span className="mr-2 text-muted">{n}.</span>
        {title}
      </h2>
      {children}
    </section>
  );
}

function Revoke({ token, onDone }: { token: Token; onDone: () => void }) {
  const [error, setError] = useState("");
  return (
    <AlertDialog>
      <Button size="sm" variant="ghost" className="text-danger" aria-label={`Revogar o token ${token.name}`}>
        <Trash2 className="size-4" />
        Revogar
      </Button>
      <AlertDialog.Backdrop>
        <AlertDialog.Container>
          <AlertDialog.Dialog className="sm:max-w-[420px]">
            {({ close }) => (
              <>
                <AlertDialog.Header>
                  <AlertDialog.Icon status="danger" />
                  <AlertDialog.Heading>Revogar o token {token.name}?</AlertDialog.Heading>
                </AlertDialog.Header>
                <AlertDialog.Body className="flex flex-col gap-3">
                  <p>Quem usa este token perde o acesso na hora.</p>
                  <FormError message={error} />
                </AlertDialog.Body>
                <AlertDialog.Footer>
                  <Button variant="ghost" slot="close">
                    Cancelar
                  </Button>
                  <Button
                    variant="danger"
                    onPress={async () => {
                      try {
                        await act(`/cli/tokens/${token.id}/revoke`);
                        onDone();
                        close();
                      } catch (e) {
                        setError(errorText(e));
                      }
                    }}
                  >
                    Revogar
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
