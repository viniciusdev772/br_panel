"use client";

import { Alert, Button, Spinner } from "@heroui/react";
import { useState } from "react";
import useSWR from "swr";
import { FormError } from "@/components/form-error";
import { Done, Section } from "@/components/section";
import { ServerSelect, serverChoices } from "@/components/server-select";
import { act, errorText, getJSON } from "@/lib/api";
import type { AppDetail, ServersResponse } from "@/lib/types";
import { appPath } from "./config";

/**
 * MoveApp moves the project to another linked server (POST /apps/{name}/move). Kept folders, Docker
 * and templates move too; only a Compose app is refused (and the panel says why). When it accepts, the
 * project is published on the new server and only then leaves the old one, which the progress
 * block above the tabs follows.
 */
export function MoveApp({ app, refresh }: { app: AppDetail; refresh: () => unknown }) {
  const { data } = useSWR("/api/v1/servers", getJSON<ServersResponse>);
  const here = app.node || "local";
  const choices = serverChoices(data?.servers, { exclude: here });
  const [to, setTo] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");

  if (!data || choices.length === 0) return null;
  const hasFolders = app.mounts.some((m) => m.kind === "volume" || m.kind === "bind");
  const hasBind = app.mounts.some((m) => m.kind === "bind");
  const compose = app.runtime === "docker" && app.source === "compose";
  const composeText = "Apps Docker com origem Compose ainda só funcionam em \"Este servidor\". Para usar outro servidor, crie o projeto de novo lá com imagem, Dockerfile ou detecção automática.";
  const target = choices.some((c) => c.id === to) ? to : choices[0].id;

  const move = async () => {
    setBusy(true);
    setError("");
    setDone("");
    try {
      const res = await act(`${appPath(app.name)}/move`, { node: target });
      setDone(res.message || "Mudança de servidor iniciada.");
      // The publication starts a moment after the answer: look a few times so the progress block shows up.
      for (const wait of [0, 1500, 4000]) {
        setTimeout(() => void refresh(), wait);
      }
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Section
      title="Mover para outro servidor"
      help={`Hoje o projeto está em ${app.node ? app.node : "este servidor"}. Ele é publicado no servidor novo e só depois sai do antigo, sem tirar o site do ar. Bancos de dados não vão junto. Projetos com contêiner e modelos prontos também podem mudar.`}
    >
      <div className="flex max-w-[520px] flex-col gap-4">
        {compose && (
          <Alert status="warning">
            <Alert.Indicator />
            <Alert.Content>
              <Alert.Title>Este projeto não muda de servidor</Alert.Title>
              <Alert.Description>{composeText}</Alert.Description>
            </Alert.Content>
          </Alert>
        )}
        {hasFolders && !compose && (
          <Alert status="warning">
            <Alert.Indicator />
            <Alert.Content>
              <Alert.Title>O projeto fica parado durante a cópia</Alert.Title>
              <Alert.Description>
                A aplicação fica parada enquanto as pastas são copiadas; a cópia é conferida e a pasta antiga só é apagada depois que tudo der certo.
                {hasBind && " As \"pastas do servidor\" não são copiadas: elas precisam existir no servidor de destino, com o mesmo caminho."}
              </Alert.Description>
            </Alert.Content>
          </Alert>
        )}
        <ServerSelect label="Servidor de destino" value={target} onChange={setTo} choices={choices} />
        <FormError message={error} />
        <div className="flex flex-wrap items-center gap-3">
          <Button variant="secondary" onPress={move} isPending={busy} isDisabled={compose}>
            {({ isPending }) => (
              <>
                {isPending && <Spinner size="sm" color="current" />}
                Mover projeto
              </>
            )}
          </Button>
          <Done message={done} />
        </div>
      </div>
    </Section>
  );
}
