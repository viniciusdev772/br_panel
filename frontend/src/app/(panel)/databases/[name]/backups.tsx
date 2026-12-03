"use client";

import { Button, Label, ListBox, Select, Spinner } from "@heroui/react";
import { Archive, Copy, Download, History, Trash2 } from "lucide-react";
import { useState } from "react";
import { FormError } from "@/components/form-error";
import { act, errorText, getJSON } from "@/lib/api";
import { bytes } from "@/lib/format";
import { CloneForm } from "./clone";
import { PitrSection } from "./pitr";
import { ScheduleField } from "./schedule";
import { Confirm, Done, Section, useRun, type Backup, type DBDetail } from "../shared";

type Remote = { file: string; size: number; time: string; local: boolean };

const when = (iso: string) => new Date(iso).toLocaleString("pt-BR", { dateStyle: "short", timeStyle: "short" });

export function BackupsTab({ db, refresh }: { db: DBDetail; refresh: () => unknown }) {
  const base = `/databases/${encodeURIComponent(db.name)}`;
  const { busy, error, done, run } = useRun(refresh);
  const [restore, setRestore] = useState<Backup | null>(null);
  const [remove, setRemove] = useState<Backup | null>(null);
  // clone: null = closed, "now" = copy of the database as it is, otherwise the backup to restore into a new database.
  const [clone, setClone] = useState<Backup | "now" | null>(null);
  const ready = db.status === "ready";

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-[15px] font-semibold">Cópias de segurança</h2>
          <p className="text-[13px] text-muted">Guardam o banco como ele está agora. Os 14 mais recentes ficam no servidor.</p>
        </div>
        <div className="flex flex-wrap gap-2">
        <Button variant="secondary" onPress={() => setClone("now")} isDisabled={!ready || !!db.busy}>
          <Copy className="size-4" />
          Clonar este banco
        </Button>
        <Button onPress={() => run("backup", () => act(`${base}/backup`), "Backup iniciado. Ele aparece na lista em instantes.")} isDisabled={!ready || !!db.busy} isPending={busy === "backup"}>
          {({ isPending }) => (
            <>
              {isPending ? <Spinner color="current" size="sm" /> : <Archive className="size-4" />}
              Fazer backup agora
            </>
          )}
        </Button>
        </div>
      </div>
      <FormError message={error} />
      <Done message={done} />

      {clone && (
        <CloneForm
          key={clone === "now" ? "now" : clone.file}
          db={db}
          backup={clone === "now" ? undefined : clone.file}
          backupLabel={clone === "now" ? undefined : when(clone.time)}
          onClose={() => setClone(null)}
        />
      )}

      <PitrSection db={db} refresh={refresh} />

      <Section title="Backup automático" help="O painel faz a cópia sozinho, sem você lembrar.">
        <ScheduleField
          key={db.schedule}
          label="Frequência do backup automático"
          value={db.schedule}
          pending={busy === "schedule"}
          onSave={(v) => run("schedule", () => act(`${base}/schedule`, { schedule: v }), "Agendamento salvo.")}
        />
      </Section>

      <Destination db={db} base={base} run={run} />

      <section aria-labelledby="lista-backups">
        <h2 id="lista-backups" className="mb-3 text-[15px] font-semibold">
          Backups neste servidor
        </h2>
        {db.backups.length === 0 ? (
          <p className="rounded-[14px] border border-dashed border-border px-5 py-6 text-muted">Nenhum backup ainda. Use “Fazer backup agora” para criar o primeiro.</p>
        ) : (
          <ul className="divide-y divide-separator overflow-hidden rounded-[14px] border border-border bg-surface">
            {db.backups.map((b) => (
              <li key={b.file} className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3 sm:px-5">
                <div className="min-w-0 flex-1">
                  <p className="font-medium">{when(b.time)}</p>
                  <p className="num text-[13px] text-muted">{bytes(b.size)}</p>
                </div>
                <div className="flex flex-wrap items-center gap-1">
                  <a href={`${base}/backups/${encodeURIComponent(b.file)}`} download className="inline-flex h-8 items-center gap-1.5 rounded-[10px] px-3 text-[13px] font-medium text-foreground no-underline hover:bg-default">
                    <Download className="size-4" aria-hidden="true" />
                    Baixar
                  </a>
                  <Button size="sm" variant="ghost" onPress={() => setRestore(b)} isDisabled={!ready || !!db.busy}>
                    <History className="size-4" />
                    Restaurar
                  </Button>
                  <Button size="sm" variant="ghost" onPress={() => setClone(b)} isDisabled={!ready || !!db.busy}>
                    <Copy className="size-4" />
                    Restaurar num banco novo
                  </Button>
                  <Button size="sm" variant="ghost" className="text-danger" onPress={() => setRemove(b)}>
                    <Trash2 className="size-4" />
                    Excluir
                  </Button>
                </div>
              </li>
            ))}
          </ul>
        )}
      </section>

      <Confirm
        open={!!restore}
        onClose={() => setRestore(null)}
        title="Voltar o banco para este backup?"
        confirmLabel="Restaurar"
        onConfirm={async () => {
          await run("restore", () => act(`${base}/restore`, { file: restore?.file }));
        }}
      >
        <p>
          Todos os dados de hoje serão <strong>trocados</strong> pelos do backup de {restore ? when(restore.time) : ""}. O que foi gravado depois dele se perde. Se tiver dúvida, faça um backup agora antes de continuar.
        </p>
      </Confirm>
      <Confirm
        open={!!remove}
        onClose={() => setRemove(null)}
        title="Excluir este backup?"
        confirmLabel="Excluir backup"
        onConfirm={async () => {
          await run("delete", () => act(`${base}/backup-delete`, { file: remove?.file }));
        }}
      >
        <p>O arquivo do backup de {remove ? when(remove.time) : ""} some do servidor. Cópias no destino externo não são afetadas.</p>
      </Confirm>
    </div>
  );
}

/** Destination is where copies go besides this server: an S3-compatible bucket set up in Integrações. */
function Destination({ db, base, run }: { db: DBDetail; base: string; run: ReturnType<typeof useRun>["run"] }) {
  const [remote, setRemote] = useState<Remote[] | null>(null);
  const [remoteErr, setRemoteErr] = useState("");
  const [looking, setLooking] = useState(false);

  const look = async () => {
    setLooking(true);
    setRemoteErr("");
    try {
      setRemote(await getJSON<Remote[]>(`/api/backup-targets/files?db=${encodeURIComponent(db.name)}`));
    } catch (e) {
      setRemoteErr(errorText(e));
    } finally {
      setLooking(false);
    }
  };

  return (
    <Section title="Guardar também fora do servidor" help="Se o servidor quebrar, uma cópia só nele não ajuda. Escolha um destino para enviar cada backup também para lá.">
      {db.targets.length === 0 ? (
        <p className="text-[13px] text-muted">
          Nenhum destino cadastrado ainda.{" "}
          <a href="/settings/integrations/" className="font-semibold text-accent no-underline hover:underline">
            Cadastrar em Integrações
          </a>
        </p>
      ) : (
        <div className="flex flex-col gap-4">
          <Select
            className="max-w-[320px]"
            aria-label="Destino dos backups"
            value={db.backup_target || "off"}
            onChange={(v) => run("target", () => act(`${base}/backup-target`, { target: String(v) }))}
          >
            <Select.Trigger>
              <Select.Value />
              <Select.Indicator />
            </Select.Trigger>
            <Select.Popover>
              <ListBox>
                <ListBox.Item id="off" textValue="Só neste servidor">
                  Só neste servidor
                  <ListBox.ItemIndicator />
                </ListBox.Item>
                {db.targets.map((t) => (
                  <ListBox.Item key={t.name} id={t.name} textValue={t.name}>
                    {t.name}
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                ))}
              </ListBox>
            </Select.Popover>
          </Select>
          {db.backup_target && (
            <div className="flex flex-col gap-3">
              <div>
                <Button size="sm" variant="secondary" onPress={look} isPending={looking}>
                  Ver backups no destino
                </Button>
              </div>
              <FormError message={remoteErr} />
              {remote && remote.length === 0 && <p className="text-[13px] text-muted">Nada guardado no destino ainda.</p>}
              {remote && remote.length > 0 && (
                <ul className="divide-y divide-separator rounded-[10px] border border-border">
                  {remote.map((f) => (
                    <li key={f.file} className="flex flex-wrap items-center gap-3 px-3 py-2">
                      <span className="flex-1">
                        {when(f.time)} <span className="num text-[13px] text-muted">· {bytes(f.size)}</span>
                      </span>
                      {f.local ? (
                        <span className="text-[13px] text-muted">já está no servidor</span>
                      ) : (
                        <Button
                          size="sm"
                          variant="ghost"
                          onPress={() => run("fetch", () => act(`${base}/backup-fetch`, { file: f.file }), "Baixando para o servidor. Em instantes ele aparece na lista e pode ser restaurado.")}
                        >
                          Trazer para o servidor
                        </Button>
                      )}
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}
        </div>
      )}
    </Section>
  );
}
