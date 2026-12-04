"use client";

import { Button, Label, ListBox, Select, Spinner } from "@heroui/react";
import { Archive, CloudDownload, Download, FileText, FolderLock, HardDrive, History, Plus, Trash2, X } from "lucide-react";
import { useState } from "react";
import { Confirm } from "@/components/confirm";
import { Field } from "@/components/field";
import { FormError } from "@/components/form-error";
import { Done, Section, useRun, type Run } from "@/components/section";
import { act, errorText, getJSON } from "@/lib/api";
import { bytes } from "@/lib/format";
import type { AppDetail } from "@/lib/types";
import { appPath } from "./config";

const when = (iso: string) => new Date(iso).toLocaleString("pt-BR", { dateStyle: "short", timeStyle: "short" });

// The three kinds of storage, in plain words. "volume" is the Docker word, kept in brackets so a
// person who reads a tutorial can still find it here.
const kinds: Record<string, { title: string; short: string; text: string; icon: typeof FolderLock }> = {
  volume: {
    title: "Pasta nova, cuidada pelo painel",
    short: "pasta cuidada pelo painel",
    text: "O painel cria e guarda a pasta. Entra nas cópias de segurança. É a escolha certa na maioria dos casos (fotos enviadas, banco em arquivo, sessões).",
    icon: FolderLock,
  },
  bind: {
    title: "Pasta que já existe no servidor",
    short: "pasta do servidor",
    text: "Liga uma pasta que você já tem no servidor, como /srv/fotos. O painel não cria, não apaga e não faz cópia de segurança dela.",
    icon: HardDrive,
  },
  file: {
    title: "Arquivo de configuração",
    short: "arquivo de configuração",
    text: "Um arquivo de texto (.conf, .json, .yaml…) que você escreve aqui. O projeto só consegue ler, não mudar.",
    icon: FileText,
  },
};

// Folders that well-known images keep their data in: a person who does not know Docker picks one.
const dockerExamples: [string, string, string][] = [
  ["dados", "/data", "Muitas imagens (Uptime Kuma, Redis…)"],
  ["postgres", "/var/lib/postgresql/data", "PostgreSQL"],
  ["mysql", "/var/lib/mysql", "MySQL e MariaDB"],
  ["mongo", "/data/db", "MongoDB"],
  ["n8n", "/home/node/.n8n", "n8n"],
  ["wp-content", "/var/www/html/wp-content", "WordPress"],
  ["uploads", "/app/uploads", "Envios de um app em /app"],
];
const nativeExamples: [string, string, string][] = [
  ["uploads", "storage/uploads", "Envios de usuários"],
  ["dados", "data", "Uma pasta data na raiz do projeto"],
  ["fotos", "public/fotos", "Fotos servidas pelo site"],
];

type Remote = { file: string; size: number; time: string; local: boolean };

function pick(label: string, value: string, onChange: (v: string) => void, items: string[][]) {
  return (
    <Select aria-label={label} value={value} onChange={(v) => onChange(String(v))}>
      <Label>{label}</Label>
      <Select.Trigger>
        <Select.Value />
        <Select.Indicator />
      </Select.Trigger>
      <Select.Popover>
        <ListBox>
          {items.map(([id, text]) => (
            <ListBox.Item key={id} id={id} textValue={text}>
              {text}
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </Select.Popover>
    </Select>
  );
}

export function FilesTab({ app, refresh }: { app: AppDetail; refresh: () => unknown }) {
  const { busy, error, done, run } = useRun(refresh);
  const docker = app.runtime === "docker";
  return (
    <div className="flex flex-col gap-6">
      <FormError message={error} />
      <Done message={done} />
      <div className="rounded-[10px] bg-surface-secondary p-3 text-[13px]">
        <p className="font-semibold">Por que guardar pastas?</p>
        <p className="mt-1">
          {docker
            ? "A cada publicação o contêiner (a caixa onde o projeto roda) é jogado fora e criado de novo. Tudo o que o programa gravou dentro dele some junto, menos o que estiver numa pasta guardada. No Docker, isso se chama volume."
            : "A cada publicação o código é baixado de novo. Tudo o que o projeto gravou na pasta dele some, menos o que estiver numa pasta guardada."}{" "}
          Com mais de uma cópia do projeto, todas veem os mesmos arquivos.
        </p>
      </div>
      <Folders app={app} run={run} busy={busy} />
      <Copies app={app} run={run} busy={busy} />
    </div>
  );
}

type P = { app: AppDetail; run: Run; busy: string };

function Folders({ app, run, busy }: P) {
  const docker = app.runtime === "docker";
  const [adding, setAdding] = useState(false);
  const [kind, setKind] = useState("volume");
  const [name, setName] = useState("");
  const [target, setTarget] = useState("");
  const [source, setSource] = useState("");
  const [content, setContent] = useState("");
  const [drop, setDrop] = useState<{ id: number; name: string } | null>(null);
  const examples = docker ? dockerExamples : nativeExamples;
  const nameOk = /^[a-z][a-z0-9-]{0,31}$/.test(name.trim());
  const targetOk = docker ? target.trim().startsWith("/") : !!target.trim();
  const k = kinds[kind];

  return (
    <Section
      title={docker ? "Pastas guardadas (volumes)" : "Pastas guardadas"}
      help={`Cada pasta guardada aparece num caminho ${docker ? "dentro do contêiner" : "dentro da pasta do projeto"}. As mudanças valem na próxima publicação.${app.node ? ` Elas ficam no servidor ${app.node}; as cópias de segurança são trazidas para este painel.` : ""}`}
      action={
        !adding && (
          <Button variant="secondary" onPress={() => setAdding(true)}>
            <Plus className="size-4" />
            Adicionar pasta
          </Button>
        )
      }
    >
      <div className="flex flex-col gap-5">
        {app.mounts.length === 0 ? (
          <p className="rounded-[10px] border border-dashed border-border px-5 py-5 text-muted">Nenhuma pasta guardada ainda. Se o projeto grava arquivos que você não pode perder, adicione uma.</p>
        ) : (
          <ul className="-my-1 divide-y divide-separator">
            {app.mounts.map((m) => {
              const Icon = kinds[m.kind]?.icon ?? FolderLock;
              return (
                <li key={m.id} className="flex flex-wrap items-start gap-x-4 gap-y-2 py-3">
                  <Icon className="mt-0.5 size-5 shrink-0 text-muted" aria-hidden="true" />
                  <div className="min-w-0 flex-1">
                    <p className="font-medium">
                      {m.name} <span className="text-[13px] font-normal text-muted">· {kinds[m.kind]?.short ?? m.kind}</span>
                    </p>
                    <dl className="mt-1 grid gap-x-3 gap-y-0.5 text-[13px] sm:grid-cols-[auto_1fr]">
                      <dt className="text-muted">{docker ? "Dentro do contêiner" : "Dentro do projeto"}</dt>
                      <dd className="min-w-0 break-all">
                        <code>{m.target}</code>
                      </dd>
                      {m.host && (
                        <>
                          <dt className="text-muted">No servidor</dt>
                          <dd className="min-w-0 break-all">
                            <code>{m.host}</code>
                          </dd>
                        </>
                      )}
                      {m.env && (
                        <>
                          <dt className="text-muted">Variável</dt>
                          <dd className="min-w-0 break-all">
                            <code>${m.env}</code> <span className="text-muted">({docker ? "o caminho dentro do contêiner" : "o caminho real"})</span>
                          </dd>
                        </>
                      )}
                    </dl>
                    {m.kind !== "volume" && <p className="mt-1 text-[12px] text-muted">Não entra nas cópias de segurança.</p>}
                  </div>
                  <Button size="sm" variant="ghost" className="text-danger" onPress={() => setDrop({ id: m.id, name: m.name })} aria-label={`Remover ${m.name}`}>
                    <Trash2 className="size-4" />
                    Remover
                  </Button>
                </li>
              );
            })}
          </ul>
        )}

        {adding && (
          <div className="flex flex-col gap-4 rounded-[14px] border border-border p-4">
            <div className="flex items-center justify-between gap-3">
              <h3 className="text-[15px] font-semibold">Nova pasta guardada</h3>
              <Button size="sm" variant="ghost" isIconOnly aria-label="Fechar" onPress={() => setAdding(false)}>
                <X className="size-4" />
              </Button>
            </div>
            <div className="flex max-w-[560px] flex-col gap-4">
              <div className="flex flex-col gap-1">
                {pick(
                  "1. O que você quer guardar?",
                  kind,
                  setKind,
                  Object.entries(kinds).map(([id, v]) => [id, v.title]),
                )}
                <p className="text-[13px] text-muted">{k.text}</p>
              </div>

              <div className="flex flex-col gap-2">
                <Field
                  label={docker ? "2. Onde o programa procura esses arquivos (dentro do contêiner)" : "2. Onde o projeto procura esses arquivos"}
                  value={target}
                  onChange={setTarget}
                  mono
                  placeholder={docker ? "/data" : "storage/uploads"}
                  hint={docker ? "Começa com /. A documentação da imagem costuma dizer qual é (procure por volume ou data)." : "Caminho a partir da pasta do projeto, como storage/uploads."}
                />
                {kind !== "file" && (
                  <div className="flex flex-col gap-1.5">
                    <p className="text-[13px] text-muted">Exemplos comuns (toque para usar):</p>
                    <div className="flex flex-wrap gap-2">
                      {examples.map(([n, t, who]) => (
                        <button
                          key={t}
                          type="button"
                          className="rounded-full border border-border px-3 py-1 text-left text-[13px] hover:border-accent hover:text-accent"
                          onClick={() => {
                            setTarget(t);
                            if (!name.trim()) setName(n);
                          }}
                        >
                          <span className="mono">{t}</span> <span className="text-muted">· {who}</span>
                        </button>
                      ))}
                    </div>
                  </div>
                )}
                {target.trim() && !targetOk && <p className="text-[13px] text-danger">No contêiner o caminho começa com /, como /data.</p>}
              </div>

              {kind === "bind" && <Field label="3. Qual pasta do servidor" value={source} onChange={setSource} mono placeholder="/srv/fotos" hint={`Caminho completo no servidor${app.node ? ` ${app.node}` : ""}, começando com /. A pasta precisa existir antes. Pastas protegidas do sistema e a do painel são recusadas.`} />}
              {kind === "file" && <Field label="3. Conteúdo do arquivo" value={content} onChange={setContent} multiline rows={6} mono hint="Cole aqui o texto do arquivo." />}

              <Field
                label={`${kind === "volume" ? "3" : "4"}. Um nome curto`}
                value={name}
                onChange={(v) => setName(v.toLowerCase())}
                mono
                placeholder="uploads"
                hint={name.trim() && !nameOk ? "Use letras minúsculas, números e hífen, começando com letra (até 32)." : `Só para você reconhecer. Também vira a variável $VOLUME_${(name.trim() || "nome").toUpperCase().replace(/-/g, "_")}.`}
              />

              <div>
                <Button
                  isDisabled={!nameOk || !targetOk || (kind === "bind" && !source.trim()) || (kind === "file" && !content.trim())}
                  isPending={busy === "mount-add"}
                  onPress={() =>
                    run("mount-add", async () => {
                      const res = await act(`${appPath(app.name)}/mount-add`, { mount_kind: kind, mount_name: name.trim(), mount_target: target.trim(), mount_source: source.trim(), mount_content: content });
                      setName("");
                      setTarget("");
                      setSource("");
                      setContent("");
                      setAdding(false);
                      return { message: res.message ? res.message.replace(/deploy/gi, "publicação") : "Pasta adicionada. Publique de novo para valer." };
                    })
                  }
                >
                  {({ isPending }) => (
                    <>
                      {isPending ? <Spinner size="sm" color="current" /> : <Plus className="size-4" />}
                      Guardar esta pasta
                    </>
                  )}
                </Button>
              </div>
            </div>
          </div>
        )}
      </div>
      <Confirm open={!!drop} onClose={() => setDrop(null)} title={`Remover ${drop?.name}?`} confirmLabel="Remover pasta" onConfirm={() => run("mount-delete", () => act(`${appPath(app.name)}/mount-delete`, { id: drop?.id }))}>
        <p>A pasta deixa de aparecer no projeto. Os arquivos continuam no servidor.</p>
      </Confirm>
    </Section>
  );
}

function Copies({ app, run, busy }: P) {
  const base = appPath(app.name);
  const [restore, setRestore] = useState<string | null>(null);
  const [remove, setRemove] = useState<string | null>(null);
  const [remote, setRemote] = useState<Remote[] | null>(null);
  const [remoteErr, setRemoteErr] = useState("");
  const [looking, setLooking] = useState(false);
  const working = !!app.volume_busy;
  // Only the folders the panel looks after are copied (a server folder and a file are not).
  const copyable = app.mounts.some((m) => m.kind === "volume");

  const look = async () => {
    setLooking(true);
    setRemoteErr("");
    try {
      setRemote(await getJSON<Remote[]>(`/api/backup-targets/files?app=${encodeURIComponent(app.name)}`));
    } catch (e) {
      setRemoteErr(errorText(e));
    } finally {
      setLooking(false);
    }
  };

  return (
    <Section
      title={`Cópias de segurança (backup)${working ? ` · ${app.volume_busy} em andamento…` : ""}`}
      help="Uma foto dos arquivos das pastas guardadas, para voltar atrás se algo der errado. Ficam neste servidor e, se você quiser, também num lugar fora dele."
      action={
        <Button onPress={() => run("backup", () => act(`${base}/volume-backup`), "Cópia iniciada. Ela aparece na lista em instantes.")} isDisabled={working || !copyable} isPending={busy === "backup"}>
          {({ isPending }) => (
            <>
              {isPending ? <Spinner size="sm" color="current" /> : <Archive className="size-4" />}
              Fazer cópia agora
            </>
          )}
        </Button>
      }
    >
      <div className="flex flex-col gap-6">
        {!copyable && <p className="text-[13px] text-muted">Para fazer cópias, primeiro adicione uma pasta do tipo &quot;pasta nova, cuidada pelo painel&quot; em Pastas guardadas, logo acima.</p>}
        <div className="grid max-w-[520px] gap-4 sm:grid-cols-2">
          {pick("Cópia automática", app.volume_schedule, (v) => run("schedule", () => act(`${base}/volume-schedule`, { schedule: v }), "Agendamento salvo."), [
            ["off", "Desligada"],
            ["daily", "Todo dia"],
            ["weekly", "Toda semana"],
          ])}
          {pick("Também guardar em", app.backup_target || "off", (v) => run("target", () => act(`${base}/backup-target`, { target: v })), [["off", "Só neste servidor"], ...app.targets.map((t) => [t.name, `${t.name} (${t.bucket})`])])}
        </div>
        {app.targets.length === 0 && (
          <p className="text-[13px] text-muted">
            Se o servidor quebrar, as cópias que estão nele somem junto. Para guardar fora dele, cadastre um lugar (Amazon S3, Cloudflare R2, MinIO…) em{" "}
            <a href="/integrations#s3" className="font-semibold text-accent no-underline hover:underline">
              Integrações
            </a>
            .
          </p>
        )}

        {app.volume_backups.length === 0 ? (
          <p className="rounded-[10px] border border-dashed border-border px-5 py-5 text-muted">Nenhuma cópia ainda. As 7 mais recentes de cada pasta ficam guardadas.</p>
        ) : (
          <ul className="-my-1 divide-y divide-separator" aria-label="Cópias neste servidor">
            {app.volume_backups.map((b) => (
              <li key={b.file} className="flex flex-wrap items-center gap-x-4 gap-y-2 py-3">
                <div className="min-w-0 flex-1">
                  <p className="font-medium">{when(b.time)}</p>
                  <p className="num truncate text-[13px] text-muted">
                    {bytes(b.size)} · {b.file}
                  </p>
                </div>
                <div className="flex items-center gap-1">
                  <a href={`${base}/volume-backups/${encodeURIComponent(b.file)}`} download className="inline-flex h-8 items-center gap-1.5 rounded-[10px] px-3 text-[13px] font-medium text-foreground no-underline hover:bg-default">
                    <Download className="size-4" aria-hidden="true" />
                    Baixar
                  </a>
                  <Button size="sm" variant="ghost" onPress={() => setRestore(b.file)} isDisabled={working}>
                    <History className="size-4" />
                    Restaurar
                  </Button>
                  <Button size="sm" variant="ghost" className="text-danger" onPress={() => setRemove(b.file)} aria-label="Excluir esta cópia">
                    <Trash2 className="size-4" />
                  </Button>
                </div>
              </li>
            ))}
          </ul>
        )}

        {app.backup_target && (
          <div className="flex flex-col gap-3 border-t border-separator pt-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <p className="text-[13px] text-muted">
                Também guardadas em: <strong className="text-foreground">{app.backup_target}</strong>
              </p>
              <Button size="sm" variant="secondary" onPress={look} isPending={looking}>
                {({ isPending }) => (
                  <>
                    {isPending ? <Spinner size="sm" color="current" /> : <CloudDownload className="size-4" />}
                    Ver cópias lá
                  </>
                )}
              </Button>
            </div>
            <FormError message={remoteErr} />
            {remote && remote.length === 0 && <p className="text-[13px] text-muted">Nenhuma cópia lá ainda.</p>}
            {remote && remote.length > 0 && (
              <ul className="divide-y divide-separator">
                {remote.map((f) => (
                  <li key={f.file} className="flex flex-wrap items-center gap-x-4 gap-y-2 py-2.5">
                    <div className="min-w-0 flex-1">
                      <p className="truncate text-[13px] font-medium">{f.file}</p>
                      <p className="num text-[13px] text-muted">
                        {when(f.time)} · {bytes(f.size)}
                      </p>
                    </div>
                    {f.local ? (
                      <span className="text-[13px] text-muted">já está neste servidor</span>
                    ) : (
                      <Button size="sm" variant="secondary" isPending={busy === "fetch" + f.file} onPress={() => run("fetch" + f.file, () => act(`${base}/backup-fetch`, { file: f.file }))}>
                        Trazer para cá
                      </Button>
                    )}
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
      </div>

      <Confirm
        open={restore !== null}
        onClose={() => setRestore(null)}
        title="Voltar os arquivos para esta cópia?"
        confirmLabel="Restaurar"
        onConfirm={() => run("restore", () => act(`${base}/volume-restore`, { file: restore }))}
      >
        <p>Os arquivos de hoje são trocados pelos da cópia. O projeto para um instante e volta com eles.</p>
      </Confirm>
      <Confirm open={remove !== null} onClose={() => setRemove(null)} title="Excluir esta cópia?" confirmLabel="Excluir cópia" onConfirm={() => run("delete", () => act(`${base}/volume-delete`, { file: remove }))}>
        <p>O arquivo some deste servidor. As cópias guardadas fora dele não são afetadas.</p>
      </Confirm>
    </Section>
  );
}
