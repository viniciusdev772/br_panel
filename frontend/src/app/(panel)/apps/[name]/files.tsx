"use client";

import { Button, Label, ListBox, Select, Spinner } from "@heroui/react";
import { Archive, CloudDownload, Download, History, Plus, Trash2 } from "lucide-react";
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

const kindText: Record<string, string> = { volume: "arquivos do projeto", bind: "pasta do servidor", file: "arquivo de configuração" };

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
  return (
    <div className="flex flex-col gap-6">
      <FormError message={error} />
      <Done message={done} />
      <p className="rounded-[10px] bg-surface-secondary p-3 text-[13px]">
        Tudo o que o projeto grava numa pasta guardada continua depois de cada publicação. Com mais de uma cópia, todas veem os mesmos arquivos. Fora delas, o que o projeto grava se perde a cada publicação.
      </p>
      <Folders app={app} run={run} busy={busy} />
      <Copies app={app} run={run} busy={busy} />
    </div>
  );
}

type P = { app: AppDetail; run: Run; busy: string };

function Folders({ app, run, busy }: P) {
  const docker = app.runtime === "docker";
  const [kind, setKind] = useState("volume");
  const [name, setName] = useState("");
  const [target, setTarget] = useState("");
  const [source, setSource] = useState("");
  const [content, setContent] = useState("");
  const [drop, setDrop] = useState<{ id: number; name: string } | null>(null);

  return (
    <Section title="Pastas guardadas" help={`Cada pasta aparece num caminho dentro do projeto.${app.node ? ` Elas ficam no servidor ${app.node}; os backups são baixados pelo painel.` : ""}`}>
      <div className="flex flex-col gap-5">
        {app.mounts.length === 0 ? (
          <p className="text-muted">Nenhuma pasta guardada ainda.</p>
        ) : (
          <ul className="-my-1 divide-y divide-separator">
            {app.mounts.map((m) => (
              <li key={m.id} className="flex flex-wrap items-center gap-x-4 gap-y-1 py-3">
                <div className="min-w-0 flex-1">
                  <p className="font-medium">{m.name}</p>
                  <p className="text-[13px] text-muted">
                    {kindText[m.kind] ?? m.kind} · aparece em <code>{m.target}</code>
                    {m.source ? <> · vem de <code>{m.source}</code></> : null}
                  </p>
                </div>
                <Button size="sm" variant="ghost" className="text-danger" onPress={() => setDrop({ id: m.id, name: m.name })} aria-label={`Remover ${m.name}`}>
                  <Trash2 className="size-4" />
                  Remover
                </Button>
              </li>
            ))}
          </ul>
        )}
        <details>
          <summary className="cursor-pointer text-[13px] font-semibold text-accent select-none">Adicionar pasta guardada</summary>
          <div className="mt-4 flex max-w-[520px] flex-col gap-4">
            {pick("O que você quer guardar?", kind, setKind, [
              ["volume", "Arquivos do projeto (fotos, uploads…)"],
              ["bind", "Uma pasta que já existe no servidor"],
              ["file", "Um arquivo de configuração"],
            ])}
            <Field label="Nome" value={name} onChange={setName} placeholder="uploads" hint="Só para você identificar." />
            <Field label="Onde aparece no projeto" value={target} onChange={setTarget} placeholder={docker ? "/var/lib/dados" : "storage/uploads"} hint={docker ? "Caminho absoluto dentro do contêiner." : "Caminho dentro da pasta do projeto."} />
            {kind === "bind" && <Field label="Pasta no servidor" value={source} onChange={setSource} placeholder="/srv/midia" hint={`O painel não cria nem apaga essa pasta${app.node ? `; ela precisa existir no servidor ${app.node}` : ""}.`} />}
            {kind === "file" && <Field label="Conteúdo do arquivo" value={content} onChange={setContent} multiline rows={4} mono hint="O projeto só consegue ler este arquivo." />}
            <div>
              <Button
                isDisabled={!name.trim() || !target.trim() || (kind === "bind" && !source.trim())}
                isPending={busy === "mount-add"}
                onPress={() =>
                  run("mount-add", async () => {
                    const res = await act(`${appPath(app.name)}/mount-add`, { mount_kind: kind, mount_name: name.trim(), mount_target: target.trim(), mount_source: source.trim(), mount_content: content });
                    setName("");
                    setTarget("");
                    setSource("");
                    setContent("");
                    return { message: res.message ? res.message.replace(/deploy/gi, "publicação") : "Pasta adicionada. Publique de novo para valer." };
                  })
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
      title={`Cópias das pastas${working ? ` · ${app.volume_busy} em andamento…` : ""}`}
      help="Cópias de segurança dos arquivos guardados. Ficam neste servidor, e também num destino externo se você escolher um."
      action={
        <Button onPress={() => run("backup", () => act(`${base}/volume-backup`), "Cópia iniciada. Ela aparece na lista em instantes.")} isDisabled={working || app.mounts.length === 0} isPending={busy === "backup"}>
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
        <div className="grid max-w-[520px] gap-4 sm:grid-cols-2">
          {pick("Cópia automática", app.volume_schedule, (v) => run("schedule", () => act(`${base}/volume-schedule`, { schedule: v }), "Agendamento salvo."), [
            ["off", "Desligada"],
            ["daily", "Todo dia"],
            ["weekly", "Toda semana"],
          ])}
          {pick("Também enviar para", app.backup_target || "off", (v) => run("target", () => act(`${base}/backup-target`, { target: v })), [["off", "Só este servidor"], ...app.targets.map((t) => [t.name, `${t.name} (${t.bucket})`])])}
        </div>
        {app.targets.length === 0 && (
          <p className="text-[13px] text-muted">
            Para guardar cópias fora deste servidor, crie um destino (Amazon S3, Cloudflare R2, MinIO…) em{" "}
            <a href="/integrations#s3" className="font-semibold text-accent no-underline hover:underline">
              Integrações
            </a>
            .
          </p>
        )}

        {app.volume_backups.length === 0 ? (
          <p className="rounded-[10px] border border-dashed border-border px-5 py-5 text-muted">Nenhuma cópia ainda. Os 7 mais recentes de cada pasta ficam guardados.</p>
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
                Destino externo: <strong className="text-foreground">{app.backup_target}</strong>
              </p>
              <Button size="sm" variant="secondary" onPress={look} isPending={looking}>
                {({ isPending }) => (
                  <>
                    {isPending ? <Spinner size="sm" color="current" /> : <CloudDownload className="size-4" />}
                    Ver cópias no destino
                  </>
                )}
              </Button>
            </div>
            <FormError message={remoteErr} />
            {remote && remote.length === 0 && <p className="text-[13px] text-muted">Nenhuma cópia no destino ainda.</p>}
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
        <p>O arquivo some deste servidor. Cópias no destino externo não são afetadas.</p>
      </Confirm>
    </Section>
  );
}
