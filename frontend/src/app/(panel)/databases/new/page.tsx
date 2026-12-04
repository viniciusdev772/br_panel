"use client";

import { Button, Checkbox, Description, Form, Input, Label, ListBox, Radio, RadioGroup, Select, Spinner, TextField } from "@heroui/react";
import { ArrowLeft, Check, Download, TriangleAlert } from "lucide-react";
import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import useSWR from "swr";
import { FormError } from "@/components/form-error";
import { ProjectNote, ProjectPick } from "@/components/project-select";
import { ServerSelect, serverChoices } from "@/components/server-select";
import { act, errorText, getJSON } from "@/lib/api";
import { projectFromURL } from "@/lib/projects";
import type { ServersResponse } from "@/lib/types";
import { dbHref, eolText, kindLine, type Kind, type KindsResponse, type VersionOpt } from "../shared";

/** What each PostgreSQL extension is for, in plain words (the panel's own description is technical). */
const extHint: Record<string, string> = {
  pgvector: "IA e busca por semelhança",
  postgis: "Mapas e localização",
  pg_trgm: "Busca por texto parecido",
  "uuid-ossp": "Gera identificadores únicos (UUID)",
  citext: "Texto sem diferença entre maiúsculas e minúsculas",
  hstore: "Guarda pares chave-valor numa coluna",
  pg_stat_statements: "Mostra quais consultas são mais lentas",
};

/** optLabel is one line of the version list: the default is marked and a version past its end of life says so. */
function optLabel(o: VersionOpt, redis: boolean): string {
  let l = o.label;
  if (redis) l = o.value === "valkey" ? "Valkey (recomendado)" : "Redis";
  else if (o.default) l += " (recomendada)";
  if (o.eol === "ended") l += " · sem correções de segurança";
  else if (o.eol === "soon") l += " · fim de vida próximo";
  return l;
}

type InstallStatus ={ running: boolean; error: string; installed: boolean; log: string };

export default function NewDatabasePage() {
  const { data, mutate } = useSWR("/api/v1/database-kinds", getJSON<KindsResponse>);
  const servers = useSWR("/api/v1/servers", getJSON<ServersResponse>);
  const places = serverChoices(servers.data?.servers, { onlyPrivate: true });
  const [where, setWhere] = useState("local");
  const [kind, setKind] = useState("postgres");
  const [names, setNames] = useState<Record<string, string>>({});
  const [runtime, setRuntime] = useState<"systemd" | "docker">("systemd");
  const [versions, setVersions] = useState<Record<string, string>>({});
  const [exts, setExts] = useState<string[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  // ?project=<name>: the project page sends people here to create a database inside it.
  const [project, setProject] = useState("");
  useEffect(() => setProject(projectFromURL()), []);

  const sel = data?.kinds.find((k) => k.kind === kind);
  const name = names[kind] ?? sel?.suggested_name ?? "";
  const remote = where !== "local";
  const container = runtime === "docker";
  const needsInstall = !!sel && !container && !remote && !sel.installed;
  const blocked = remote && !!sel && !sel.remote;

  // The versions on offer depend on how the database runs. A service on this server can only
  // use what is installed; Redis offers Valkey only where the server has its package.
  let options: VersionOpt[] = (container ? sel?.docker_versions : sel?.versions) ?? [];
  if (kind === "redis" && !container && !remote && sel && !sel.valkey_available) options = options.filter((o) => o.value !== "valkey");
  const versionKey = `${kind}/${container ? "c" : "s"}`;
  const version = versions[versionKey] && options.some((o) => o.value === versions[versionKey]) ? versions[versionKey] : (options.find((o) => o.default)?.value ?? options[0]?.value ?? "");
  const chosen = options.find((o) => o.value === version);
  const needsVersionInstall = !!sel && sel.installed && !container && !remote && !!chosen && !chosen.installed;
  const extList = kind === "postgres" ? (sel?.extensions ?? []) : [];
  const picked = exts.filter((id) => extList.some((x) => x.id === id));
  const both = container && picked.includes("pgvector") && picked.includes("postgis");
  const isRedisChoice = kind === "redis";

  const create = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await act("/databases", {
        kind,
        name: name.trim(),
        runtime: container ? "docker" : "systemd",
        version: options.length > 0 ? version : "",
        extensions: picked.length > 0 ? picked : undefined,
        node: remote ? where : undefined,
        project: project || undefined,
      });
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
        <ProjectNote value={project} className="mt-2" />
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
            {remote && kind === "mongodb" && (
              <p className="flex max-w-[620px] items-start gap-2 rounded-[10px] bg-surface-secondary p-3 text-[13px]">
                <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
                <span>O MongoDB exige um processador com suporte a AVX. Se o servidor não tiver, o painel avisa e não cria o banco.</span>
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

        <ProjectPick value={project} onChange={setProject} />

        <details className="group rounded-[14px] border border-border bg-surface">
          <summary className="cursor-pointer list-none px-4 py-3 font-medium select-none">
            Mais opções <span className="font-normal text-muted">· versão, {kind === "postgres" ? "extensões e " : ""}como rodar</span>
          </summary>
          <div className="flex flex-col gap-6 border-t border-separator px-4 py-4">
            {options.length > 0 && (
              <div className="flex flex-col gap-2">
                <Select className="w-full max-w-[320px]" value={version} onChange={(v) => setVersions((m) => ({ ...m, [versionKey]: String(v) }))}>
                  <Label>{isRedisChoice ? "Qual Redis" : "Versão"}</Label>
                  <Select.Trigger>
                    <Select.Value />
                    <Select.Indicator />
                  </Select.Trigger>
                  <Select.Popover>
                    <ListBox>
                      {options.map((o) => (
                        <ListBox.Item key={o.value} id={o.value} textValue={optLabel(o, isRedisChoice)}>
                          {optLabel(o, isRedisChoice)}
                          <ListBox.ItemIndicator />
                        </ListBox.Item>
                      ))}
                    </ListBox>
                  </Select.Popover>
                </Select>
                {isRedisChoice && <p className="max-w-[560px] text-[13px] text-muted">Valkey é a continuação livre do Redis e funciona com os mesmos programas.</p>}
                {chosen?.eol && <p className="max-w-[560px] text-[13px] text-warning">{eolText(chosen.eol, chosen.eol_date)}</p>}
              </div>
            )}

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
            {container && !remote && data && !data.docker_ready && (
              <p className="rounded-[10px] bg-surface-secondary p-3 text-[13px] text-warning">O Docker não respondeu neste servidor. Instale ou inicie o Docker antes de criar um banco em contêiner.</p>
            )}

            {extList.length > 0 && (
              <fieldset className="flex flex-col gap-3">
                <legend className="mb-1 text-[14px] font-medium">Extensões do PostgreSQL</legend>
                <div className="grid gap-3 sm:grid-cols-2">
                  {extList.map((x) => (
                    <Checkbox key={x.id} isSelected={exts.includes(x.id)} onChange={(on) => setExts((l) => (on ? [...l, x.id] : l.filter((i) => i !== x.id)))}>
                      <Checkbox.Content>
                        <Checkbox.Control>
                          <Checkbox.Indicator />
                        </Checkbox.Control>
                        <span className="flex flex-col">
                          <span>{x.label}</span>
                          <span className="text-[13px] text-muted">{extHint[x.id] ?? x.description}</span>
                        </span>
                      </Checkbox.Content>
                    </Checkbox>
                  ))}
                </div>
                <p className="text-[13px] text-muted">Dá para ligar mais extensões depois, na aba Avançado. pgvector e PostGIS juntos só funcionam no modo Leve.</p>
                {both && <p className="text-[13px] text-danger">Em contêiner só dá para usar uma destas: pgvector ou PostGIS. Escolha uma, ou volte para o modo Leve.</p>}
              </fieldset>
            )}
          </div>
        </details>

        <FormError message={error} />

        {(needsInstall || needsVersionInstall) && sel ? (
          <Install
            key={`${kind}/${version}`}
            k={sel}
            version={needsVersionInstall ? chosen?.label : undefined}
            versionValue={options.length > 0 ? version : ""}
            onInstalled={mutate}
            onUseContainer={sel.docker && data?.docker_ready ? () => setRuntime("docker") : undefined}
          />
        ) : (
          <div>
            <Button type="submit" isPending={busy} isDisabled={!sel || blocked || both || (container && !remote && data ? !data.docker_ready : false)}>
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
function Install({ k, version, versionValue, onInstalled, onUseContainer }: { k: Kind; version?: string; versionValue: string; onInstalled: () => void; onUseContainer?: () => void }) {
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
      const res = await act("/databases/install", { kind: k.kind, version: versionValue });
      // The panel answers an install that could not start with the reason as the message.
      if (res.message) setError(res.message);
      else setRunning(true);
    } catch (e) {
      setError(errorText(e));
    }
  };

  return (
    <div className="flex flex-col gap-3 rounded-[14px] border border-border bg-surface p-4 sm:p-5">
      <p className="font-semibold">{version ?? k.label} ainda não está instalado neste servidor.</p>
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
