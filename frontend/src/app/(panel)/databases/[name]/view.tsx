"use client";

import { Button, Dropdown, Label, Skeleton, Tabs } from "@heroui/react";
import { ArrowLeft, ArrowRightLeft, ChevronDown, Play, RotateCw, Square, TriangleAlert } from "lucide-react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { useState } from "react";
import useSWR from "swr";
import { FormError } from "@/components/form-error";
import { ServiceBack } from "@/components/project-select";
import { Status, dbStatus } from "@/components/status";
import { act, errorText, getJSON } from "@/lib/api";
import { bytes, percent } from "@/lib/format";
import { useLive } from "@/lib/live";
import { Confirm, eolText, type DBDetail } from "../shared";
import { AdvancedTab } from "./advanced";
import { MoveDialog } from "./move";
import { BackupsTab } from "./backups";
import { ConnectTab } from "./connect";
import { DataTab } from "./data";
import { LogsTab } from "./logs";

/** nameFromPath reads the database name out of /databases/<name>/. */
function nameFromPath(path: string): string {
  const parts = path.split("/").filter(Boolean);
  const i = parts.indexOf("databases");
  return decodeURIComponent(parts[i + 1] ?? "");
}

export function DatabaseView() {
  const name = nameFromPath(usePathname());
  // The panel's rule for names (validate.Name): anything else (".." included) never reaches the API.
  const valid = /^[a-z][a-z0-9-]{1,31}$/.test(name);
  const { data, error, mutate } = useSWR(valid ? `/api/v1/databases/${encodeURIComponent(name)}` : null, getJSON<DBDetail>, { refreshInterval: 5000 });
  const { overview } = useLive();

  if (error || (!valid && name !== "_")) {
    return (
      <div className="flex flex-col gap-4">
        <Back />
        <p className="font-semibold">{!valid || errorText(error).includes("404") ? "Esse banco não existe." : "Não foi possível abrir este banco."}</p>
        <p className="text-muted">Ele pode ter sido excluído. Volte para a lista e escolha outro.</p>
      </div>
    );
  }
  if (!data) {
    return (
      <div className="flex flex-col gap-6">
        <Back />
        <Skeleton className="h-16 rounded-[14px]" />
        <Skeleton className="h-64 rounded-[14px]" />
      </div>
    );
  }

  const live = overview?.res[data.name];
  const status = dbStatus(live?.status ?? data.status, live?.state ?? data.state);
  const ready = data.status === "ready";

  return (
    <div className="flex flex-col gap-6">
      <ServiceBack project={data.project} href="/databases/" label="Bancos de dados" />
      <header className="flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <h1 className="truncate text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">{data.name}</h1>
          <p className="mt-1 text-muted">
            {data.label}
            {data.version ? ` ${data.version}` : ""}
            {data.runtime === "docker" ? " · contêiner" : ""} · porta {data.port}
          </p>
          <p className="text-[13px] text-muted">{data.node ? `Servidor: ${data.node}` : "Este servidor"}</p>
          <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1">
            <Status view={status} />
            {data.busy && <span className="text-[13px] text-warning">{data.busy === "move" ? "Mudança de servidor" : data.busy} em andamento…</span>}
            {live?.cpu != null && <span className="num text-[13px] text-muted">CPU {percent(live.cpu)}</span>}
            {live?.mem != null && <span className="num text-[13px] text-muted">RAM {bytes(live.mem)}</span>}
          </div>
        </div>
        {ready && <Manage db={data} onDone={() => mutate()} />}
      </header>

      {data.eol && (
        <p role="alert" className={`flex items-start gap-2 rounded-[10px] bg-surface-secondary p-3 text-[13px] ${data.eol === "ended" ? "text-danger" : "text-warning"}`}>
          <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
          <span>{eolText(data.eol, data.eol_date)}</span>
        </p>
      )}
      {data.status === "provisioning" &&<p className="rounded-[10px] bg-surface-secondary p-3 text-[13px]">Preparando o banco. Leva alguns segundos; a primeira vez do PostgreSQL e do MariaDB é a mais demorada.</p>}
      {data.status === "failed" && (
        <p className="rounded-[10px] bg-surface-secondary p-3 text-[13px] text-danger">
          Não foi possível preparar este banco. Veja o motivo em Logs → Preparação; depois exclua o banco e crie de novo.
        </p>
      )}

      <Tabs defaultSelectedKey="conectar">
        <Tabs.ListContainer className="overflow-x-auto">
          <Tabs.List aria-label="Seções do banco">
            {[
              ["conectar", "Como conectar"],
              ["backups", "Backups"],
              ["dados", "Dados"],
              ["logs", "Logs"],
              ["avancado", "Avançado"],
            ].map(([id, label]) => (
              <Tabs.Tab key={id} id={id}>
                {label}
                <Tabs.Indicator />
              </Tabs.Tab>
            ))}
          </Tabs.List>
        </Tabs.ListContainer>
        <Tabs.Panel className="pt-6" id="conectar">
          <ConnectTab db={data} />
        </Tabs.Panel>
        <Tabs.Panel className="pt-6" id="backups">
          <BackupsTab db={data} refresh={() => mutate()} />
        </Tabs.Panel>
        <Tabs.Panel className="pt-6" id="dados">
          <DataTab db={data} />
        </Tabs.Panel>
        <Tabs.Panel className="pt-6" id="logs">
          <LogsTab db={data} />
        </Tabs.Panel>
        <Tabs.Panel className="pt-6" id="avancado">
          <AdvancedTab db={data} refresh={() => mutate()} />
        </Tabs.Panel>
      </Tabs>
    </div>
  );
}

function Back() {
  return (
    <Link href="/databases/" className="inline-flex w-fit items-center gap-1.5 text-[13px] text-muted no-underline hover:text-foreground">
      <ArrowLeft className="size-4" aria-hidden="true" />
      Bancos de dados
    </Link>
  );
}

/** Manage is the "Gerenciar" menu: start, stop, restart. */
function Manage({ db, onDone }: { db: DBDetail; onDone: () => void }) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmStop, setConfirmStop] = useState(false);
  const [moving, setMoving] = useState(false);
  const running = db.state === "active" || db.state === "running";

  const control = async (action: "start" | "stop" | "restart") => {
    setBusy(true);
    setError("");
    try {
      await act(`/databases/${encodeURIComponent(db.name)}/${action}`);
      onDone();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex flex-col items-end gap-2">
      <Dropdown>
        <Button variant="secondary" isPending={busy}>
          Gerenciar
          <ChevronDown className="size-4" aria-hidden="true" />
        </Button>
        <Dropdown.Popover>
          <Dropdown.Menu
            onAction={(key) => {
              if (key === "stop") setConfirmStop(true);
              else if (key === "move") setMoving(true);
              else void control(key as "start" | "restart");
            }}
            disabledKeys={[...(running ? ["start"] : ["stop", "restart"]), ...(db.busy ? ["move"] : [])]}
          >
            <Dropdown.Item id="start" textValue="Iniciar">
              <Play className="size-4" aria-hidden="true" />
              <Label>Iniciar</Label>
            </Dropdown.Item>
            <Dropdown.Item id="restart" textValue="Reiniciar">
              <RotateCw className="size-4" aria-hidden="true" />
              <Label>Reiniciar</Label>
            </Dropdown.Item>
            <Dropdown.Item id="move" textValue="Mudar de servidor">
              <ArrowRightLeft className="size-4" aria-hidden="true" />
              <Label>Mudar de servidor</Label>
            </Dropdown.Item>
            <Dropdown.Item id="stop" textValue="Parar" variant="danger">
              <Square className="size-4" aria-hidden="true" />
              <Label>Parar</Label>
            </Dropdown.Item>
          </Dropdown.Menu>
        </Dropdown.Popover>
      </Dropdown>
      <FormError message={error} />
      <MoveDialog db={db} open={moving} onClose={() => setMoving(false)} onDone={onDone} />
      <Confirm open={confirmStop} onClose={() => setConfirmStop(false)} title={`Parar ${db.name}?`} confirmLabel="Parar banco" onConfirm={async () => {
          await act(`/databases/${encodeURIComponent(db.name)}/stop`);
          onDone();
        }}>
        <p>Os serviços ligados a este banco perdem o acesso até você iniciar de novo.</p>
      </Confirm>
    </div>
  );
}
