"use client";

import { Button } from "@heroui/react";
import { Trash2 } from "lucide-react";
import { useState } from "react";
import { ConfirmButton } from "@/components/confirm-button";
import { CopyBox } from "@/components/copy-box";
import { Field } from "@/components/field";
import { FormError } from "@/components/form-error";
import { Done, Section, useRun } from "@/components/section";
import { act } from "@/lib/api";
import type { AppDetail, MailView } from "@/lib/types";
import { appPath } from "./config";

export function MailBoxes({ app, mail, onChanged }: { app: AppDetail; mail: MailView; onChanged: () => void }) {
  const { busy, error, done, run } = useRun(onChanged);
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [shown, setShown] = useState<{ email: string; password: string } | null>(null);
  const base = `${appPath(app.name)}/mail/accounts`;

  const create = () =>
    run("create", async () => {
      const res = await act(base, { name: name.trim().toLowerCase(), password });
      setShown({ email: `${name.trim().toLowerCase()}@${mail.domain}`, password: res.token ?? password });
      setName("");
      setPassword("");
      return res;
    });

  return (
    <Section title="Caixas de e-mail" help="Cada pessoa ou serviço que envia e recebe e-mail precisa de uma caixa. O endereço é a caixa seguida de @ e o domínio.">
      <div className="flex flex-col gap-4">
        <FormError message={error} />
        <Done message={done} />
        {shown && (
          <div className="flex flex-col gap-2 rounded-[10px] bg-surface-secondary p-3" role="status">
            <p className="text-[13px] font-semibold">Guarde agora: a senha de {shown.email} não aparece de novo.</p>
            <CopyBox value={shown.password} />
          </div>
        )}
        <ul className="flex flex-col divide-y divide-border">
          {mail.mailboxes.length === 0 && <li className="py-2 text-[13px] text-muted">Nenhuma caixa ainda.</li>}
          {mail.mailboxes.map((b) => (
            <li key={b.name} className="flex flex-wrap items-center justify-between gap-2 py-2 text-[13px]">
              <span className="min-w-0 break-all font-medium">
                {b.email}
                {b.protected && <span className="ml-2 font-normal text-muted">(padrão do servidor, não se apaga)</span>}
              </span>
              {!b.protected && (
                <ConfirmButton
                  label={
                    <>
                      <Trash2 className="size-4" aria-hidden="true" />
                      Apagar
                    </>
                  }
                  title={`Apagar ${b.email}?`}
                  confirmLabel="Apagar a caixa"
                  onConfirm={async () => {
                    await act(`${base}/${encodeURIComponent(b.name)}/delete`);
                    onChanged();
                  }}
                >
                  <p className="text-[13px]">A caixa e todas as mensagens dela serão apagadas. Isso não pode ser desfeito.</p>
                </ConfirmButton>
              )}
            </li>
          ))}
        </ul>
        <div className="flex flex-col gap-3 border-t border-border pt-4 sm:max-w-[420px]">
          <Field label="Nova caixa" value={name} onChange={(v) => setName(v.toLowerCase())} placeholder="ana" hint={`O endereço fica ${name || "ana"}@${mail.domain}`} />
          <Field label="Senha (opcional)" type="password" value={password} onChange={setPassword} autoComplete="new-password" hint="Em branco, o painel gera uma senha forte e mostra uma vez." />
          <div>
            <Button variant="secondary" isDisabled={!name.trim()} isPending={busy === "create"} onPress={create}>
              Criar caixa
            </Button>
          </div>
        </div>
      </div>
    </Section>
  );
}
