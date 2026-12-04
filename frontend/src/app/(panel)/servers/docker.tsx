"use client";

import { Button, Spinner } from "@heroui/react";
import { CircleCheck, Container } from "lucide-react";
import { useRef, useState, useEffect } from "react";
import useSWR from "swr";
import { FormError } from "@/components/form-error";
import { actStream, errorText, getJSON } from "@/lib/api";
import type { ServerDocker } from "./types";

/** DockerOnServer shows whether the server runs Docker and, if not, installs it through its agent. */
export function DockerOnServer({ name, online }: { name: string; online: boolean }) {
  const { data, mutate } = useSWR(online ? `/api/v1/servers/${encodeURIComponent(name)}/docker` : null, getJSON<ServerDocker>, { revalidateOnFocus: false });
  const [busy, setBusy] = useState(false);
  const [log, setLog] = useState("");
  const [error, setError] = useState("");
  const [done, setDone] = useState("");
  const abort = useRef<AbortController | null>(null);
  useEffect(() => () => abort.current?.abort(), []);

  if (!online || !data?.contact) return null;

  const install = async () => {
    setBusy(true);
    setError("");
    setDone("");
    setLog("");
    const ctl = new AbortController();
    abort.current = ctl;
    try {
      const text = await actStream(`/servers/${encodeURIComponent(name)}/docker-install`, {}, setLog, ctl.signal);
      const last = [...text.split("\n")].reverse().find((l) => l.startsWith("[ok]") || l.startsWith("[erro]")) ?? "";
      if (last.startsWith("[ok]")) {
        setDone(last.replace(/^\[ok\]\s*/, ""));
        await mutate();
      } else {
        setError(last.replace(/^\[erro\]\s*/, "") || "A instalação não terminou. Veja o registro abaixo.");
      }
    } catch (e) {
      if (!ctl.signal.aborted) setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  if (data.present && !done) {
    return (
      <p className="flex items-center gap-1.5 text-[13px] text-muted">
        <Container className="size-4" aria-hidden="true" />
        Docker {data.version ? `versão ${data.version}` : "instalado"}
      </p>
    );
  }
  return (
    <div className="flex flex-col gap-2 rounded-[10px] bg-surface-secondary p-3 text-[13px]" aria-live="polite">
      {data.error && !done && <p className="text-warning">{data.error}</p>}
      {!data.error && !done && (
        <p>
          <strong>Sem Docker.</strong> <span className="text-muted">Para publicar serviços em contêiner neste servidor, o painel instala o Docker por você. Leva alguns minutos.</span>
        </p>
      )}
      {done && (
        <p className="flex items-center gap-1.5 text-success">
          <CircleCheck className="size-4" aria-hidden="true" />
          {done}
        </p>
      )}
      {!done && !data.error && (
        <div>
          <Button size="sm" variant="secondary" onPress={install} isPending={busy}>
            {({ isPending }) => (
              <>
                {isPending && <Spinner size="sm" color="current" />}
                {isPending ? "Instalando…" : "Instalar o Docker"}
              </>
            )}
          </Button>
        </div>
      )}
      <FormError message={error} />
      {log && (
        <details open={!!error}>
          <summary className="cursor-pointer font-medium">Ver o registro</summary>
          <pre className="mono mt-2 max-h-48 overflow-auto text-[12px] leading-[18px] whitespace-pre-wrap break-all">{log}</pre>
        </details>
      )}
    </div>
  );
}
