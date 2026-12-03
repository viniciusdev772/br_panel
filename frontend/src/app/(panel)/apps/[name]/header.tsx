"use client";

import { Button, Dropdown, Label, Spinner } from "@heroui/react";
import { ArrowUpRight, ChevronDown, Hammer, Play, RotateCw, Square } from "lucide-react";
import { useState } from "react";
import { Confirm } from "@/components/confirm";
import { FormError } from "@/components/form-error";
import { errorText } from "@/lib/api";
import type { AppDetail } from "@/lib/types";
import { serviceAction } from "./config";

/** OpenSite is the main action of the page (open the site) next to "Publicar de novo". */
export function OpenSite({ app, onTab }: { app: AppDetail; onTab: (tab: string) => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const publish = async () => {
    setBusy(true);
    setError("");
    try {
      await serviceAction(app.name, "deploy");
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      {app.address && app.status === "deployed" ? (
        <a href={app.address} target="_blank" rel="noopener noreferrer" className="no-underline">
          <Button>
            Abrir site
            <ArrowUpRight className="size-4" />
          </Button>
        </a>
      ) : app.status === "deployed" ? (
        <Button onPress={() => onTab("dominios")}>Adicionar domínio</Button>
      ) : null}
      <Button variant="secondary" onPress={publish} isDisabled={app.deploying} isPending={busy}>
        {({ isPending }) => (
          <>
            {isPending ? <Spinner size="sm" color="current" /> : <RotateCw className="size-4" />}
            Publicar de novo
          </>
        )}
      </Button>
      {error && (
        <div className="w-full">
          <FormError message={error} />
        </div>
      )}
    </>
  );
}

/** Manage is the "Gerenciar" menu: restart, stop or start, and publishing from scratch. */
export function Manage({ app, onDone }: { app: AppDetail; onDone: () => void }) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmStop, setConfirmStop] = useState(false);
  const [confirmClean, setConfirmClean] = useState(false);
  const running = app.state === "active" || app.state === "running";
  const docker = app.runtime === "docker";

  const run = async (action: "start" | "stop" | "restart" | "deploy-clean") => {
    setBusy(true);
    setError("");
    try {
      await serviceAction(app.name, action);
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
              else if (key === "deploy-clean") setConfirmClean(true);
              else void run(key as "start" | "restart");
            }}
            disabledKeys={[...(running ? ["start"] : ["stop", "restart"]), ...(app.deploying ? ["deploy-clean"] : [])]}
          >
            <Dropdown.Item id="restart" textValue="Reiniciar">
              <RotateCw className="size-4" aria-hidden="true" />
              <Label>Reiniciar</Label>
            </Dropdown.Item>
            {running ? (
              <Dropdown.Item id="stop" textValue="Parar" variant="danger">
                <Square className="size-4" aria-hidden="true" />
                <Label>Parar</Label>
              </Dropdown.Item>
            ) : (
              <Dropdown.Item id="start" textValue="Iniciar">
                <Play className="size-4" aria-hidden="true" />
                <Label>Iniciar</Label>
              </Dropdown.Item>
            )}
            {!docker ? (
              <Dropdown.Item id="deploy-clean" textValue="Publicar do zero">
                <Hammer className="size-4" aria-hidden="true" />
                <Label>Publicar do zero</Label>
              </Dropdown.Item>
            ) : null}
          </Dropdown.Menu>
        </Dropdown.Popover>
      </Dropdown>
      <FormError message={error} />
      <Confirm open={confirmStop} onClose={() => setConfirmStop(false)} title={`Parar ${app.name}?`} confirmLabel="Parar projeto" onConfirm={() => serviceAction(app.name, "stop").then(onDone)}>
        <p>O site sai do ar até você iniciar de novo. Nada é apagado.</p>
      </Confirm>
      <Confirm
        open={confirmClean}
        onClose={() => setConfirmClean(false)}
        title="Publicar do zero?"
        confirmLabel="Publicar do zero"
        danger={false}
        onConfirm={() => serviceAction(app.name, "deploy-clean").then(onDone)}
      >
        <p>
          O código baixado, as dependências instaladas e o cache deste projeto são apagados e tudo é refeito. Demora mais que uma publicação normal e o site pode oscilar durante a construção. As pastas guardadas não são apagadas.
        </p>
      </Confirm>
    </div>
  );
}
