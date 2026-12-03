"use client";

import { Button, Checkbox, Description, Input, Label, ListBox, Select, Skeleton, Spinner, TextField } from "@heroui/react";
import { useState } from "react";
import useSWR from "swr";
import { FormError } from "@/components/form-error";
import { act, errorText, getJSON } from "@/lib/api";
import { Confirm, dbHref, Done, Section, useRun, type DBDetail } from "../shared";

type PITR = {
  possible: boolean;
  reason?: string;
  enabled: boolean;
  status?: string; // off | provisioning | ready | failed
  error?: string;
  destination?: string;
  retention_full?: number;
  from?: string;
  to?: string;
  info_error?: string;
  busy?: string;
};

const when = (iso: string) => new Date(iso).toLocaleString("pt-BR", { dateStyle: "short", timeStyle: "short" });

/** toLocalInput formats a date for <input type="datetime-local"> in the browser's own zone. */
function toLocalInput(d: Date): string {
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`;
}

/** PitrSection is "Recuperar até uma data e hora": PostgreSQL as a service only. */
export function PitrSection({ db, refresh }: { db: DBDetail; refresh: () => unknown }) {
  const base = `/databases/${encodeURIComponent(db.name)}`;
  const { data, error, mutate } = useSWR(db.kind === "postgres" ? `/api/v1${base}/pitr` : null, getJSON<PITR>, {
    shouldRetryOnError: false,
    refreshInterval: (d) => (d?.status === "provisioning" || d?.busy ? 8000 : 0),
  });
  const { busy, error: fail, done, run } = useRun(async () => {
    await mutate();
    await refresh();
  });

  if (db.kind !== "postgres") return null;
  if (error) return <Section title="Recuperar até uma data e hora"><FormError message={errorText(error)} /></Section>;
  if (!data) return <Skeleton className="h-32 rounded-[14px]" />;

  const help = "Guarda cada alteração no seu armazenamento S3 para voltar o banco a qualquer minuto dos últimos dias.";

  if (!data.possible) {
    return <Section title="Recuperar até uma data e hora" help={data.reason || "Não disponível para este banco."} />;
  }

  const on = data.enabled;
  return (
    <Section
      title="Recuperar até uma data e hora"
      help={help}
      action={
        on ? (
          <Button size="sm" variant="ghost" isPending={busy === "off"} onPress={() => run("off", () => act(`${base}/pitr`, { enabled: false }))}>
            Desligar
          </Button>
        ) : undefined
      }
    >
      <div className="flex flex-col gap-4">
        <FormError message={fail} />
        <Done message={done} />
        {!on ? <Enable db={db} base={base} run={run} busy={busy} failed={data.status === "failed" ? data.error : undefined} /> : <Recover db={db} base={base} info={data} />}
      </div>
    </Section>
  );
}

function Enable({ db, base, run, busy, failed }: { db: DBDetail; base: string; run: ReturnType<typeof useRun>["run"]; busy: string; failed?: string }) {
  const [dest, setDest] = useState(db.backup_target || db.targets[0]?.name || "");
  const [retention, setRetention] = useState("2");

  if (db.targets.length === 0) {
    return (
      <p className="text-[13px] text-muted">
        Para ligar, cadastre antes um destino S3.{" "}
        <a href="/settings/integrations/" className="font-semibold text-accent no-underline hover:underline">
          Cadastrar em Integrações
        </a>
      </p>
    );
  }
  return (
    <form
      className="flex max-w-[420px] flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault();
        void run("on", () => act(`${base}/pitr`, { enabled: true, destination: dest, retention }));
      }}
    >
      {failed && <p className="text-[13px] text-danger">A última tentativa de ligar falhou: {failed}</p>}
      <Select value={dest} onChange={(v) => setDest(String(v))}>
        <Label>Onde guardar o histórico</Label>
        <Select.Trigger>
          <Select.Value />
          <Select.Indicator />
        </Select.Trigger>
        <Select.Popover>
          <ListBox>
            {db.targets.map((t) => (
              <ListBox.Item key={t.name} id={t.name} textValue={t.name}>
                {t.name}
                <ListBox.ItemIndicator />
              </ListBox.Item>
            ))}
          </ListBox>
        </Select.Popover>
      </Select>
      <TextField value={retention} onChange={setRetention} type="number" name="retention">
        <Label>Backups completos guardados</Label>
        <Input min={1} max={30} />
        <Description>Cada um dura uma semana. 2 guarda cerca de duas semanas de histórico.</Description>
      </TextField>
      <p className="text-[13px] text-muted">Ao ligar, o banco reinicia uma vez e o primeiro backup completo roda em segundo plano.</p>
      <div>
        <Button type="submit" isDisabled={!dest} isPending={busy === "on"}>
          {({ isPending }) => (
            <>
              {isPending && <Spinner color="current" size="sm" />}
              Ligar recuperação
            </>
          )}
        </Button>
      </div>
    </form>
  );
}

function Recover({ db, base, info }: { db: DBDetail; base: string; info: PITR }) {
  const [target, setTarget] = useState(info.to ? toLocalInput(new Date(info.to)) : "");
  const [newName, setNewName] = useState("");
  const [replace, setReplace] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [askReplace, setAskReplace] = useState(false);

  if (info.status === "provisioning") {
    return <p className="text-[13px] text-muted">Preparando o histórico: o primeiro backup completo está rodando. Leva alguns minutos e esta tela se atualiza sozinha.</p>;
  }
  if (!info.from) {
    return <p className="text-[13px] text-muted">{info.info_error ? `Não foi possível ler o histórico agora: ${info.info_error}` : "O histórico ainda está vazio. Volte em alguns minutos."}</p>;
  }

  const send = async (mode: "new" | "replace") => {
    // The input is in the browser's zone; sending an ISO string carries the zone along.
    const iso = new Date(target).toISOString();
    const res = await act(`${base}/pitr/restore`, { target: iso, mode, new_name: mode === "new" ? newName.trim() : undefined, confirm: mode === "replace" });
    const m = /^\/databases\/([^/#?]+)/.exec(res.location ?? "");
    if (mode === "new" && m) window.location.assign(dbHref(decodeURIComponent(m[1])));
  };

  const valid = !!target && !Number.isNaN(new Date(target).getTime());
  const submit = async () => {
    if (replace) {
      setAskReplace(true);
      return;
    }
    setBusy(true);
    setError("");
    try {
      await send("new");
    } catch (e) {
      setError(errorText(e));
      setBusy(false);
    }
  };

  return (
    <div className="flex flex-col gap-4">
      <p className="text-[13px]">
        Dá para voltar a qualquer momento <strong>de {when(info.from)} até agora</strong>.
      </p>
      <form
        className="flex max-w-[420px] flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          void submit();
        }}
      >
        <TextField value={target} onChange={setTarget} type="datetime-local" name="target" isRequired>
          <Label>Voltar o banco para</Label>
          <Input min={toLocalInput(new Date(info.from))} max={info.to ? toLocalInput(new Date(info.to)) : undefined} />
          <Description>Horário do seu navegador ({Intl.DateTimeFormat().resolvedOptions().timeZone}).</Description>
        </TextField>
        {!replace && (
          <TextField value={newName} onChange={setNewName} autoComplete="off" name="new_name">
            <Label>Nome do banco novo (opcional)</Label>
            <Input placeholder={`${db.name}-recuperado`} />
            <Description>O banco original não é tocado. Vazio escolhe um nome.</Description>
          </TextField>
        )}
        <details className="text-[13px]" onToggle={(e) => !(e.currentTarget as HTMLDetailsElement).open && setReplace(false)}>
          <summary className="cursor-pointer font-medium text-accent select-none">Avançado</summary>
          <div className="mt-3">
            <Checkbox isSelected={replace} onChange={setReplace}>
              <Checkbox.Control>
                <Checkbox.Indicator />
              </Checkbox.Control>
              <Checkbox.Content>
                <Label>Substituir este banco</Label>
                <Description>Os dados atuais são trocados pelos do momento escolhido.</Description>
              </Checkbox.Content>
            </Checkbox>
          </div>
        </details>
        <FormError message={error} />
        <div>
          <Button type="submit" variant={replace ? "danger" : "primary"} isDisabled={!valid || !!info.busy || db.status !== "ready"} isPending={busy}>
            {({ isPending }) => (
              <>
                {isPending && <Spinner color="current" size="sm" />}
                {replace ? "Substituir este banco" : "Recuperar num banco novo"}
              </>
            )}
          </Button>
        </div>
      </form>
      <Confirm
        open={askReplace}
        onClose={() => setAskReplace(false)}
        title={`Substituir ${db.name}?`}
        confirmLabel="Substituir este banco"
        typeName={db.name}
        onConfirm={async () => {
          await send("replace");
        }}
      >
        <p>
          Tudo que foi gravado depois de <strong>{valid ? new Date(target).toLocaleString("pt-BR", { dateStyle: "short", timeStyle: "short" }) : ""}</strong> se perde. O banco reinicia. Se a recuperação falhar, os dados de antes voltam sozinhos.
        </p>
      </Confirm>
    </div>
  );
}
