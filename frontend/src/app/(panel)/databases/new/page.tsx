"use client";

import { Button, Description, Form, Input, Label, Radio, RadioGroup, Spinner, TextField } from "@heroui/react";
import { ArrowLeft, Check, Download } from "lucide-react";
import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import useSWR from "swr";
import { FormError } from "@/components/form-error";
import { ServerSelect, serverChoices } from "@/components/server-select";
import { act, errorText, getJSON } from "@/lib/api";
import type { ServersResponse } from "@/lib/types";
import { dbHref, kindLine, type Kind, type KindsResponse } from "../shared";

type InstallStatus = { running: boolean; error: string; installed: boolean; log: string };

export default function NewDatabasePage() {
  const { data, mutate } = useSWR("/api/v1/database-kinds", getJSON<KindsResponse>);
  const servers = useSWR("/api/v1/servers", getJSON<ServersResponse>);
  const places = serverChoices(servers.data?.servers, { onlyPrivate: true });
  const [where, setWhere] = useState("local");
  const [kind, setKind] = useState("postgres");
  const [names, setNames] = useState<Record<string, string>>({});
  const [runtime, setRuntime] = useState<"systemd" | "docker">("systemd");
  const [version, setVersion] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const sel = data?.kinds.find((k) => k.kind === kind);
  const name = names[kind] ?? sel?.suggested_name ?? "";
  const remote = where !== "local";
  const container = !remote && runtime === "docker";
  const needsInstall = !!sel && !container && !remote && !sel.installed;
  const blocked = remote && !!sel && !sel.remote;

  const create = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await act("/databases", { kind, name: name.trim(), runtime: container ? "docker" : "systemd", version: container ? version.trim() : "", node: remote ? where : undefined });
      window.location.assign(dbHref(name.trim()));
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
    }
  };

  return (
    <div className="flex max-w-[760px] flex-col gap-8">
      <header>
        <Link href="/databases/" className="mb-3 inline-flex items-center gap-1.5 text-[13px] text-muted no-underline hover:text-foreground">
          <ArrowLeft className="size-4" aria-hidden="true" />
          Bancos de dados
        </Link>
        <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Criar banco</h1>
        <p className="mt-1 text-muted">Escolha o tipo. Se estiver em dúvida, fique com o PostgreSQL.</p>
      </header>

      <Form className="flex flex-col gap-8" onSubmit={create}>
        {places.length > 1 && (
          <div className="flex flex-col gap-2">
            <ServerSelect label="Onde vai rodar?" value={where} onChange={setWhere} choices={places} />
            {remote && (
              <p className="text-[13px] text-muted">
                {blocked
                  ? `${sel?.label} só roda neste servidor. Escolha outro tipo ou volte para "Este servidor".`
                  : `O painel instala ${sel?.label ?? "o banco"} sozinho em ${where} e o banco só escuta na rede privada entre os servidores.`}
              </p>
            )}
          </div>
        )}

        <div role="radiogroup" aria-label="Tipo de banco" className="grid gap-3 sm:grid-cols-2">
          {!data
            ? [0, 1, 2, 3].map((i) => <div key={i} className="h-[92px] animate-pulse rounded-[14px] bg-surface-secondary motion-reduce:animate-none" />)
            : data.kinds.map((k) => (
                <KindCard key={k.kind} k={k} selected={k.kind === kind} onSelect={() => setKind(k.kind)} remote={remote} />
              ))}
        </div>

        <TextField isRequired name="name" value={name} onChange={(v) => setNames((n) => ({ ...n, [kind]: v }))} autoComplete="off" className="max-w-[360px]">
          <Label>Nome do banco</Label>
          <Input />
          <Description>Só para você reconhecer. Letras minúsculas, números e -.</Description>
        </TextField>

        {!remote && (
        <details className="group rounded-[14px] border border-border bg-surface">
          <summary className="cursor-pointer list-none px-4 py-3 font-medium select-none">
            Avançado <span className="font-normal text-muted">· versão e onde o banco roda</span>
          </summary>
          <div className="flex flex-col gap-5 border-t border-separator px-4 py-4">
            <RadioGroup name="runtime" value={runtime} onChange={(v) => setRuntime(v as "systemd" | "docker")}>
              <Label>Como rodar</Label>
              <Radio value="systemd">
                <Radio.Content>
                  <Radio.Control>
                    <Radio.Indicator />
                  </Radio.Control>
                  Leve (direto no servidor)
                </Radio.Content>
                <Description>Usa o programa instalado no servidor. Mais simples e gasta menos memória.</Description>
              </Radio>
              <Radio value="docker" isDisabled={sel ? !sel.docker : false}>
                <Radio.Content>
                  <Radio.Control>
                    <Radio.Indicator />
                  </Radio.Control>
                  Contêiner (Docker)
                </Radio.Content>
                <Description>Fica isolado do resto do servidor e não instala nada nele. Precisa do Docker.</Description>
              </Radio>
            </RadioGroup>
            {container && (
              <>
                {data && !data.docker_ready && (
                  <p className="rounded-[10px] bg-surface-secondary p-3 text-[13px] text-warning">O Docker não respondeu neste servidor. Instale ou inicie o Docker antes de criar um banco em contêiner.</p>
                )}
                <TextField name="version" value={version} onChange={setVersion} autoComplete="off" className="max-w-[240px]">
                  <Label>Versão</Label>
                  <Input placeholder={sel?.docker_image?.split(":").pop() ?? ""} />
                  <Description>Em branco usa a versão recomendada{sel?.docker_image ? ` (${sel.docker_image})` : ""}.</Description>
                </TextField>
              </>
            )}
          </div>
        </details>
        )}

        <FormError message={error} />

        {needsInstall && sel ? (
          <Install k={sel} onInstalled={mutate} onUseContainer={sel.docker && data?.docker_ready ? () => setRuntime("docker") : undefined} />
        ) : (
          <div>
            <Button type="submit" isPending={busy} isDisabled={!sel || blocked || (container && data ? !data.docker_ready : false)}>
              {({ isPending }) => (
                <>
                  {isPending && <Spinner color="current" size="sm" />}
                  Criar banco
                </>
              )}
            </Button>
          </div>
        )}
      </Form>
    </div>
  );
}

function KindCard({ k, selected, onSelect, remote }: { k: Kind; selected: boolean; onSelect: () => void; remote: boolean }) {
  const off = remote && !k.remote;
  return (
    <button
      type="button"
      role="radio"
      aria-checked={selected}
      aria-disabled={off}
      disabled={off}
      onClick={onSelect}
      className={`relative disabled:cursor-not-allowed disabled:opacity-60 flex min-h-[92px] cursor-pointer flex-col items-start gap-1 rounded-[14px] border bg-surface p-4 text-left transition-colors duration-150 hover:bg-surface-secondary focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus ${
        selected ? "border-accent ring-1 ring-accent" : "border-border"
      }`}
    >
      <span className="flex w-full items-center gap-2">
        <span className="text-[16px] font-semibold">{k.label}</span>
        {k.recommended && <span className="rounded-full bg-accent-soft px-2 py-0.5 text-[12px] font-medium text-accent-soft-foreground">Recomendado</span>}
        {selected && <Check className="ml-auto size-4 text-accent" aria-hidden="true" />}
      </span>
      <span className="text-[13px] text-muted">{kindLine[k.kind] ?? k.description}</span>
      {off ? (
        <span className="mt-auto text-[12px] text-muted">Só roda neste servidor</span>
      ) : (
        !remote && !k.installed && <span className="mt-auto text-[12px] text-muted">Ainda não instalado no servidor</span>
      )}
    </button>
  );
}

/** Install offers to install the engine on the host and follows the progress. */
function Install({ k, onInstalled, onUseContainer }: { k: Kind; onInstalled: () => void; onUseContainer?: () => void }) {
  const [running, setRunning] = useState(k.installing);
  const [log, setLog] = useState("");
  const [error, setError] = useState("");
  const logRef = useRef<HTMLPreElement>(null);

  useEffect(() => {
    if (!running) return;
    let stop = false;
    const tick = async () => {
      try {
        const st = await getJSON<InstallStatus>(`/databases/install/status?kind=${encodeURIComponent(k.kind)}`);
        if (stop) return;
        setLog(st.log);
        if (!st.running) {
          setRunning(false);
          if (st.error) setError(st.error);
          onInstalled();
        }
      } catch (e) {
        if (!stop) {
          setError(errorText(e));
          setRunning(false);
        }
      }
    };
    void tick();
    const t = setInterval(tick, 2000);
    return () => {
      stop = true;
      clearInterval(t);
    };
  }, [running, k.kind, onInstalled]);

  useEffect(() => {
    if (logRef.current) logRef.current.scrollTop = logRef.current.scrollHeight;
  }, [log]);

  const start = async () => {
    setError("");
    try {
      const res = await act("/databases/install", { kind: k.kind });
      // The panel answers an install that could not start with the reason as the message.
      if (res.message) setError(res.message);
      else setRunning(true);
    } catch (e) {
      setError(errorText(e));
    }
  };

  return (
    <div className="flex flex-col gap-3 rounded-[14px] border border-border bg-surface p-4 sm:p-5">
      <p className="font-semibold">{k.label} ainda não está instalado neste servidor.</p>
      {k.missing && <p className="text-[13px] text-muted">Faltam: {k.missing}.</p>}
      {k.install_note && <p className="text-[13px] text-muted">{k.install_note}</p>}
      <FormError message={error} />
      {k.can_install ? (
        <div className="flex flex-wrap items-center gap-3">
          <Button type="button" onPress={start} isPending={running}>
            {({ isPending }) => (
              <>
                {isPending ? <Spinner color="current" size="sm" /> : <Download className="size-4" />}
                {isPending ? "Instalando…" : `Instalar ${k.label}`}
              </>
            )}
          </Button>
          {onUseContainer && (
            <Button type="button" variant="ghost" onPress={onUseContainer}>
              Prefiro usar contêiner
            </Button>
          )}
        </div>
      ) : (
        <p className="text-[13px] text-muted">
          O painel não consegue instalar este programa sozinho aqui.{" "}
          {onUseContainer ? (
            <button type="button" onClick={onUseContainer} className="cursor-pointer font-semibold text-accent hover:underline">
              Use um contêiner em vez disso
            </button>
          ) : (
            "Instale-o pelo terminal do servidor ou use um contêiner (em Avançado)."
          )}
        </p>
      )}
      {(running || log) && (
        <pre ref={logRef} className="max-h-48 overflow-auto rounded-[10px] bg-surface-secondary p-3 font-mono text-[12px] leading-[18px] whitespace-pre-wrap" aria-label="Andamento da instalação">
          {log || "Começando…"}
        </pre>
      )}
    </div>
  );
}
