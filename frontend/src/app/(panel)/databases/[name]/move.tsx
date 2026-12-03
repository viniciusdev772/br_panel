"use client";

import { Button } from "@heroui/react";
import { ArrowRightLeft } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import useSWR from "swr";
import { ServerSelect, serverChoices } from "@/components/server-select";
import { act, getJSON, getText } from "@/lib/api";
import type { ServersResponse } from "@/lib/types";
import { Confirm, Section, type DBDetail } from "../shared";

/** MoveDialog asks which server the database goes to and starts the copy. */
export function MoveDialog({ db, open, onClose, onDone }: { db: DBDetail; open: boolean; onClose: () => void; onDone: () => void }) {
  const servers = useSWR(open ? "/api/v1/servers" : null, getJSON<ServersResponse>);
  const here = db.node ? db.node : "local";
  const choices = serverChoices(servers.data?.servers, { exclude: here, onlyPrivate: true });
  const [to, setTo] = useState("");
  const target = choices.some((c) => c.id === to) ? to : (choices[0]?.id ?? "");

  return (
    <Confirm
      open={open}
      onClose={onClose}
      title={`Mudar ${db.name} de servidor`}
      confirmLabel="Mover banco"
      danger={false}
      onConfirm={async () => {
        if (!target) throw new Error("Escolha o servidor de destino.");
        await act(`/databases/${encodeURIComponent(db.name)}/move`, { node: target });
        onDone();
      }}
    >
      {servers.data && choices.length === 0 ? (
        <p>Não há outro servidor ligado à rede privada. Adicione um em Servidores antes de mover o banco.</p>
      ) : (
        <>
          <ServerSelect label="Mover para" value={target} onChange={setTo} choices={choices} className="w-full" />
          <p className="text-[13px]">O painel cria o banco no servidor novo, copia os dados e troca o endereço nas aplicações. O banco antigo só é apagado depois que tudo der certo.</p>
          {db.used_by.length > 0 ? (
            <div className="rounded-[10px] bg-surface-secondary p-3 text-[13px]">
              <p className="font-medium">Estas aplicações ficam paradas durante a cópia e são publicadas de novo no fim:</p>
              <ul className="mt-1 list-disc pl-5">
                {db.used_by.map((a) => (
                  <li key={a}>{a}</li>
                ))}
              </ul>
            </div>
          ) : (
            <p className="text-[13px] text-muted">Nenhuma aplicação do painel usa este banco.</p>
          )}
        </>
      )}
    </Confirm>
  );
}

/** MoveSection is the "Mudar de servidor" block of the advanced tab, with the progress while it runs. */
export function MoveSection({ db, refresh }: { db: DBDetail; refresh: () => unknown }) {
  const [open, setOpen] = useState(false);
  const moving = db.busy === "move";
  return (
    <Section
      title="Mudar de servidor"
      help={`Hoje o banco roda em ${db.node ? `${db.node}` : "este servidor"}. Mover copia os dados para outro servidor, publica de novo as aplicações que o usam e só então apaga o antigo. Se algo falhar, o banco antigo continua como estava.`}
      action={
        <Button variant="secondary" isDisabled={moving || db.status !== "ready" || !!db.busy} onPress={() => setOpen(true)}>
          <ArrowRightLeft className="size-4" />
          Mover
        </Button>
      }
    >
      {moving && <MoveProgress name={db.name} />}
      <MoveDialog db={db} open={open} onClose={() => setOpen(false)} onDone={() => void refresh()} />
    </Section>
  );
}

/** MoveProgress follows the log of the copy. */
function MoveProgress({ name }: { name: string }) {
  const { data } = useSWR(`/databases/${encodeURIComponent(name)}/log?kind=setup&lines=40`, getText, { refreshInterval: 3000 });
  const ref = useRef<HTMLPreElement>(null);
  useEffect(() => {
    if (ref.current) ref.current.scrollTop = ref.current.scrollHeight;
  }, [data]);
  return (
    <div className="flex flex-col gap-2">
      <p role="status" className="text-[13px] font-medium text-warning">
        Mudando de servidor… as aplicações que usam este banco ficam paradas até terminar.
      </p>
      <pre ref={ref} aria-label="Andamento da mudança" className="max-h-48 overflow-auto rounded-[10px] bg-surface-secondary p-3 font-mono text-[12px] leading-[18px] whitespace-pre-wrap">
        {data || "Começando…"}
      </pre>
    </div>
  );
}
