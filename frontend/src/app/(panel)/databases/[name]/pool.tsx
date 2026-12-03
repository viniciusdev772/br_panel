"use client";

import { Switch } from "@heroui/react";
import useSWR from "swr";
import { CopyBox } from "@/components/copy-box";
import { FormError } from "@/components/form-error";
import { act, getJSON } from "@/lib/api";
import { Done, Section, useRun, type DBDetail, type PoolInfo } from "../shared";

/** PoolSection is the PgBouncer switch: one shared set of connections for apps that open many. */
export function PoolSection({ db, refresh }: { db: DBDetail; refresh: () => unknown }) {
  const url = `/api/v1/databases/${encodeURIComponent(db.name)}/pool`;
  const { data, mutate } = useSWR(db.kind === "postgres" ? url : null, getJSON<PoolInfo>, { refreshInterval: (d) => (d?.busy || d?.status === "provisioning" ? 2000 : 0) });
  const { busy, error, done, run } = useRun(async () => {
    await mutate();
    await refresh();
  });
  if (db.kind !== "postgres" || !data || !data.possible) return null;

  const ref = "${{" + db.name + ".POOL_URL}}";
  const working = busy !== "" || data.busy || data.status === "provisioning";
  const state = data.error || data.status === "failed" ? `Não foi possível ligar: ${data.error || "veja o log do banco"}` : data.status === "provisioning" ? "Ligando… leva alguns instantes." : data.enabled ? `Ligado na porta ${data.port}.` : "";

  return (
    <Section title="Pooler de conexões" help="Use quando sua aplicação abre muitas conexões (serverless, muitos processos). O pooler junta as conexões e o banco aguenta mais gente ao mesmo tempo.">
      <div className="flex flex-col gap-4">
        <Switch
          isSelected={data.enabled}
          isDisabled={working || db.status !== "ready"}
          onChange={(on) => run("pool", () => act(`/databases/${encodeURIComponent(db.name)}/pool`, { enabled: on ? "on" : "off" }))}
        >
          <Switch.Content>
            <Switch.Control>
              <Switch.Thumb />
            </Switch.Control>
            Usar o pooler
          </Switch.Content>
        </Switch>
        {state && <p className={`text-[13px] ${data.error || data.status === "failed" ? "text-danger" : "text-muted"}`}>{state}</p>}
        {data.enabled && data.status === "ready" && (
          <div className="flex max-w-[620px] flex-col gap-2">
            <p className="text-[13px] text-muted">Nas suas apps, troque a referência do banco por esta (o painel preenche o endereço e a senha):</p>
            <CopyBox value={ref} />
            <p className="text-[13px] text-muted">Funciona no modo transação: não use comandos que dependem de uma conexão fixa (como LISTEN ou tabelas temporárias) por ele.</p>
          </div>
        )}
        <FormError message={error} />
        <Done message={done} />
      </div>
    </Section>
  );
}
