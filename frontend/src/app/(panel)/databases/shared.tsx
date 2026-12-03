"use client";

import { AlertDialog, Button, Description, Input, Label, Spinner, TextField } from "@heroui/react";
import { useState } from "react";
import { FormError } from "@/components/form-error";
import { errorText } from "@/lib/api";

// Types of the read-only endpoints in internal/server/api_databases.go, plus small pieces the
// database screens share.

export type Kind = {
  kind: string;
  label: string;
  badge: string;
  description: string;
  recommended: boolean;
  installed: boolean;
  missing?: string;
  can_install: boolean;
  installing: boolean;
  install_note?: string;
  remote: boolean; // can run on another server
  docker: boolean;
  docker_image?: string;
  version?: string;
  suggested_name: string;
  packages?: string[];
};

export type KindsResponse = { kinds: Kind[]; docker_ready: boolean };

export type Conn = { label: string; value?: string; secret: boolean };

export type Backup = { file: string; size: number; time: string };

export type DBDetail = {
  name: string;
  kind: string;
  label: string;
  badge: string;
  version?: string;
  runtime: "systemd" | "docker";
  node?: string; // server it runs on: "" = this one
  image?: string;
  port: number;
  status: string;
  state: string;
  public: boolean;
  schedule: string; // off | daily | weekly | daily@HH:MM | weekly@dia@HH:MM
  busy?: string;
  created: string;
  used_by: string[];
  refs: string[];
  username: string;
  database?: string;
  host: string;
  public_host?: string;
  container_host?: string;
  connections: Conn[];
  forward: { possible: boolean; active: boolean; port: number };
  backups: Backup[];
  backup_target: string;
  targets: { name: string; bucket: string }[];
};

export type Secrets = { password: string; connections: Conn[]; console: string };

/** One line per engine, in the words of someone who does not know what a database engine is. */
export const kindLine: Record<string, string> = {
  postgres: "O mais completo. Bom padrão para apps novas.",
  mysql: "Muito usado em PHP e WordPress.",
  mongodb: "Guarda documentos flexíveis, sem tabelas fixas.",
  redis: "Memória rápida, para cache e filas.",
};

/** What the data tab calls one entry of each engine. */
export const itemNoun: Record<string, { one: string; many: string }> = {
  postgres: { one: "tabela", many: "tabelas" },
  mysql: { one: "tabela", many: "tabelas" },
  mongodb: { one: "coleção", many: "coleções" },
  redis: { one: "chave", many: "chaves" },
};

/** dbHref is a full-page address: the export serves any name with the page built for "_". */
export const dbHref = (name: string) => `/app/databases/${encodeURIComponent(name)}/`;

/** Confirm asks before something that cannot be undone. With `typeName` the user types it first. */
export function Confirm({
  open,
  onClose,
  title,
  children,
  confirmLabel,
  danger = true,
  typeName,
  onConfirm,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  children: React.ReactNode;
  confirmLabel: string;
  danger?: boolean;
  typeName?: string;
  onConfirm: () => Promise<void>;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [typed, setTyped] = useState("");
  const blocked = typeName !== undefined && typed.trim() !== typeName;

  const close = () => {
    onClose();
    setError("");
    setTyped("");
  };
  const run = async () => {
    setBusy(true);
    setError("");
    try {
      await onConfirm();
      close();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <AlertDialog.Backdrop isOpen={open} onOpenChange={(o) => !o && close()}>
      <AlertDialog.Container>
        <AlertDialog.Dialog className="sm:max-w-[440px]">
          <AlertDialog.Header>
            <AlertDialog.Icon status={danger ? "danger" : "warning"} />
            <AlertDialog.Heading>{title}</AlertDialog.Heading>
          </AlertDialog.Header>
          <AlertDialog.Body className="flex flex-col gap-3">
            {children}
            {typeName !== undefined && (
              <TextField value={typed} onChange={setTyped} name="confirmar" autoComplete="off">
                <Label>
                  Para confirmar, digite <strong>{typeName}</strong>
                </Label>
                <Input />
                <Description>Isso não pode ser desfeito.</Description>
              </TextField>
            )}
            <FormError message={error} />
          </AlertDialog.Body>
          <AlertDialog.Footer>
            <Button variant="ghost" onPress={close}>
              Cancelar
            </Button>
            <Button variant={danger ? "danger" : "primary"} onPress={run} isDisabled={blocked} isPending={busy}>
              {({ isPending }) => (
                <>
                  {isPending && <Spinner color="current" size="sm" />}
                  {confirmLabel}
                </>
              )}
            </Button>
          </AlertDialog.Footer>
        </AlertDialog.Dialog>
      </AlertDialog.Container>
    </AlertDialog.Backdrop>
  );
}

/** useRun runs an action and keeps its outcome for the screen: what happened or why it did not. */
export function useRun(refresh: () => unknown) {
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [done, setDone] = useState("");
  const run = async (id: string, fn: () => Promise<{ message?: string } | void>, fallback = "") => {
    setBusy(id);
    setError("");
    setDone("");
    try {
      const res = await fn();
      setDone((res && res.message) || fallback);
      await refresh();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy("");
    }
  };
  return { busy, error, done, run };
}

/** Done is the green line after an action that worked. */
export function Done({ message }: { message: string }) {
  if (!message) return null;
  return (
    <p role="status" className="text-[13px] font-medium text-success">
      {message}
    </p>
  );
}

/** Section is one block of a tab: a title, a line of help and the controls. */
export function Section({ title, help, action, children }: { title: string; help?: React.ReactNode; action?: React.ReactNode; children?: React.ReactNode }) {
  return (
    <section className="rounded-[14px] border border-border bg-surface p-4 sm:p-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 max-w-[620px]">
          <h2 className="text-[15px] leading-[22px] font-semibold">{title}</h2>
          {help && <p className="mt-0.5 text-[13px] text-muted">{help}</p>}
        </div>
        {action}
      </div>
      {children && <div className="mt-4">{children}</div>}
    </section>
  );
}
