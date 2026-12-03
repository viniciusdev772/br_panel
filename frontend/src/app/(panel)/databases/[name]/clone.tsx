"use client";

import { Button, Description, Input, Label, Spinner, TextField } from "@heroui/react";
import { useState } from "react";
import { FormError } from "@/components/form-error";
import { act, errorText } from "@/lib/api";
import { dbHref, Section, type DBDetail } from "../shared";

/** nameFromLocation reads the new database out of the "/databases/<name>#tab" the clone answers with. */
function nameFromLocation(loc: string | undefined, fallback: string): string {
  const m = /^\/databases\/([^/#?]+)/.exec(loc ?? "");
  return m ? decodeURIComponent(m[1]) : fallback;
}

/**
 * CloneForm copies a database into a NEW one: from now (no backup) or from one of its backups.
 * The original is never touched. On success it takes the user to the new database.
 */
export function CloneForm({ db, backup, backupLabel, onClose }: { db: DBDetail; backup?: string; backupLabel?: string; onClose: () => void }) {
  const [name, setName] = useState(`${db.name}-copia`);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      const res = await act(`/databases/${encodeURIComponent(db.name)}/clone`, { new_name: name.trim(), backup });
      window.location.assign(dbHref(nameFromLocation(res.location, name.trim())));
    } catch (e) {
      setError(errorText(e));
      setBusy(false);
    }
  };

  return (
    <Section
      title={backup ? `Restaurar o backup de ${backupLabel} num banco novo` : "Clonar este banco"}
      help={
        backup
          ? "Cria um banco novo com os dados deste backup. O banco original não é tocado."
          : "Cria um banco novo com uma cópia dos dados de agora. O banco original não é tocado e continua funcionando."
      }
    >
      <form
        className="flex max-w-[420px] flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          void submit();
        }}
      >
        <TextField value={name} onChange={setName} isRequired autoComplete="off" name="new_name">
          <Label>Nome do banco novo</Label>
          <Input />
          <Description>Letras minúsculas, números e hífen. Não pode ser o nome de outro banco ou projeto.</Description>
        </TextField>
        <FormError message={error} />
        <div className="flex gap-2">
          <Button type="submit" isDisabled={!name.trim()} isPending={busy}>
            {({ isPending }) => (
              <>
                {isPending && <Spinner color="current" size="sm" />}
                {backup ? "Restaurar num banco novo" : "Clonar"}
              </>
            )}
          </Button>
          <Button variant="ghost" onPress={onClose} isDisabled={busy}>
            Cancelar
          </Button>
        </div>
      </form>
    </Section>
  );
}
