"use client";

import { AlertDialog, Button, Spinner } from "@heroui/react";
import { PackageOpen } from "lucide-react";
import Link from "next/link";
import { useState } from "react";
import { FormError } from "@/components/form-error";
import { ServerSelect, serverChoices } from "@/components/server-select";
import { act, errorText } from "@/lib/api";
import type { ServerView } from "@/lib/types";

/** A drain answer: what goes away and what stays (with the reason), read from the panel's sentence. */
export type DrainReport = { moving: string[]; staying: string[]; empty: boolean };

/** parseDrain reads "Esvaziando: a, b vão para outro servidor… Ficam: x (motivo); y (motivo). O resultado…". */
export function parseDrain(msg: string): DrainReport {
  if (/já está vazio/i.test(msg)) return { moving: [], staying: [], empty: true };
  const m = /^Esvaziando: (.*?) vão para/.exec(msg);
  const moving = m ? m[1].split(", ").filter(Boolean) : [];
  const s = /Ficam: (.*?)\.(?: O resultado|$)/s.exec(msg);
  // the reasons hold commas but not "; ", which is the panel's separator
  const staying = s ? s[1].split("; ").filter(Boolean) : [];
  return { moving, staying, empty: false };
}

/** DrainServer is the "Esvaziar" button of a remote server's card, with its confirmation and report. */
export function DrainServer({ s, servers, onDone }: { s: ServerView; servers: ServerView[]; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [to, setTo] = useState("auto");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [report, setReport] = useState<DrainReport | null>(null);

  const choices = [{ id: "auto", label: "Automático" }, ...serverChoices(servers, { exclude: s.name })];
  const close = () => {
    setOpen(false);
    setError("");
    setReport(null);
    setTo("auto");
  };
  const run = async () => {
    setBusy(true);
    setError("");
    try {
      const res = await act(`/servers/${encodeURIComponent(s.name)}/drain`, { to: to === "auto" ? undefined : to });
      setReport(parseDrain(res.message ?? ""));
      onDone();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <Button size="sm" variant="ghost" onPress={() => setOpen(true)} isDisabled={!s.online}>
        <PackageOpen className="size-4" />
        Esvaziar
      </Button>
      <AlertDialog.Backdrop isOpen={open} onOpenChange={(o) => !o && close()}>
        <AlertDialog.Container>
          <AlertDialog.Dialog className="sm:max-w-[480px]">
            <AlertDialog.Header>
              <AlertDialog.Icon status="warning" />
              <AlertDialog.Heading>{report ? `Esvaziando ${s.name}` : `Esvaziar ${s.name}?`}</AlertDialog.Heading>
            </AlertDialog.Header>
            <AlertDialog.Body className="flex flex-col gap-4">
              {report ? (
                <DrainResult r={report} />
              ) : (
                <>
                  <p>O painel move os projetos deste servidor para outro, um de cada vez. Cada um sobe no destino e só depois sai daqui, sem tirar o site do ar. O que não puder mover fica, e você vê o motivo.</p>
                  <ServerSelect label="Para onde levar" value={to} onChange={setTo} choices={choices} />
                  <FormError message={error} />
                </>
              )}
            </AlertDialog.Body>
            <AlertDialog.Footer>
              {report ? (
                <Button onPress={close}>Fechar</Button>
              ) : (
                <>
                  <Button variant="ghost" onPress={close}>
                    Cancelar
                  </Button>
                  <Button onPress={run} isPending={busy}>
                    {({ isPending }) => (
                      <>
                        {isPending && <Spinner size="sm" color="current" />}
                        Esvaziar servidor
                      </>
                    )}
                  </Button>
                </>
              )}
            </AlertDialog.Footer>
          </AlertDialog.Dialog>
        </AlertDialog.Container>
      </AlertDialog.Backdrop>
    </>
  );
}

function DrainResult({ r }: { r: DrainReport }) {
  if (r.empty) return <p>Este servidor já está vazio. Pode removê-lo.</p>;
  return (
    <div className="flex flex-col gap-4">
      {r.moving.length > 0 && (
        <section>
          <h3 className="text-[14px] font-semibold">Vão para outro servidor</h3>
          <ul className="mt-1 list-disc pl-5">
            {r.moving.map((n) => (
              <li key={n}>{n}</li>
            ))}
          </ul>
        </section>
      )}
      {r.staying.length > 0 && (
        <section>
          <h3 className="text-[14px] font-semibold">Ficam aqui</h3>
          <ul className="mt-1 list-disc pl-5">
            {r.staying.map((n) => (
              <li key={n}>{n}</li>
            ))}
          </ul>
        </section>
      )}
      {r.moving.length > 0 && (
        <p className="text-[13px] text-muted">
          A mudança continua em segundo plano. O resultado de cada projeto aparece em{" "}
          <Link href="/#acoes" className="font-semibold text-accent no-underline hover:underline">
            Últimas ações
          </Link>
          .
        </p>
      )}
    </div>
  );
}
