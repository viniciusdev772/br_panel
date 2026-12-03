"use client";

import { Switch } from "@heroui/react";
import { FormError } from "@/components/form-error";
import { act } from "@/lib/api";
import { Done, Section, useRun, type DBDetail } from "../shared";

/** ExtensionsSection turns PostgreSQL extensions on. One that is on stays on: turning it off would delete the data that uses it. */
export function ExtensionsSection({ db, refresh }: { db: DBDetail; refresh: () => unknown }) {
  const { busy, error, done, run } = useRun(refresh);
  const list = db.extensions_available ?? [];
  if (db.kind !== "postgres" || list.length === 0) return null;
  const on = new Set(db.extensions ?? []);
  const base = `/databases/${encodeURIComponent(db.name)}`;
  const disabled = db.status !== "ready" || !!db.busy;

  return (
    <Section title="Extensões" help="Recursos extras do PostgreSQL. Depois de ligada, uma extensão fica ligada: desligar apagaria os dados que dependem dela.">
      <div className="flex flex-col gap-4">
        {list.map((x) => {
          const enabled = on.has(x.id);
          return (
            <div key={x.id} className="flex flex-col gap-0.5">
              <Switch isSelected={enabled} isDisabled={enabled || disabled || busy !== ""} onChange={(v) => v && run(x.id, () => act(`${base}/extensions`, { extension: x.id }), `${x.label} ligada.`)}>
                <Switch.Content>
                  <Switch.Control>
                    <Switch.Thumb />
                  </Switch.Control>
                  {x.label}
                </Switch.Content>
              </Switch>
              <p className="ml-12 max-w-[560px] text-[13px] text-muted">
                {x.description}
                {!enabled && x.needs_restart && <span className="block text-warning">Ligar reinicia o banco por alguns segundos.</span>}
              </p>
            </div>
          );
        })}
        <FormError message={error} />
        <Done message={done} />
      </div>
    </Section>
  );
}
