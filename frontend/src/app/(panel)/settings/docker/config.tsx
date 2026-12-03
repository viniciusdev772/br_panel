"use client";

import { Button, Checkbox, Label, ListBox, Select, Skeleton } from "@heroui/react";
import { useEffect, useState } from "react";
import useSWR from "swr";
import { ConfirmButton } from "@/components/confirm-button";
import { FormError } from "@/components/form-error";
import { act, errorText, getJSON } from "@/lib/api";
import { Field, Outcome, useAction } from "../parts";
import type { DaemonPreview, DockerSettings } from "./types";

const KEY = "/api/v1/docker/settings";

function Block({ title, intro, children }: { title: string; intro?: string; children: React.ReactNode }) {
  return (
    <div className="flex max-w-[560px] flex-col gap-4">
      <div>
        <h3 className="text-[17px] font-semibold">{title}</h3>
        {intro && <p className="mt-1 text-[14px] text-muted">{intro}</p>}
      </div>
      {children}
    </div>
  );
}

/** SettingsCard edits the docker_* settings (POST /docker/settings). */
export function SettingsCard() {
  const { data: v, mutate } = useSWR(KEY, getJSON<DockerSettings>);
  const [f, setF] = useState<Record<string, string>>({});
  const [meta, setMeta] = useState(true);
  const a = useAction();
  useEffect(() => {
    if (!v) return;
    setF({
      docker_socket: v.socket,
      docker_keep_releases: v.keep_releases,
      docker_health_timeout: v.health_timeout,
      docker_drain_seconds: v.drain_seconds,
      docker_pids_limit: v.pids_limit,
      docker_max_builds: v.max_builds,
      docker_prune: v.prune,
      docker_prune_hours: v.prune_hours,
      docker_image_prefix: v.image_prefix,
      docker_host_subnet: v.host_subnet,
    });
    setMeta(v.block_metadata);
  }, [v]);
  if (!v) return <Skeleton className="h-40 rounded-[14px]" />;
  const set = (k: string) => (x: string) => setF((o) => ({ ...o, [k]: x }));
  const e = v.effective;
  return (
    <Block title="Ajustes do painel" intro="Em branco vale o padrão, mostrado em cada campo.">
      <form
        className="flex flex-col gap-4"
        onSubmit={(ev) => {
          ev.preventDefault();
          a.run(async () => (await act("/docker/settings", { ...f, docker_block_metadata: meta }), mutate()), "Ajustes do Docker salvos.");
        }}
      >
        <Field label="Caminho do socket do Docker" value={f.docker_socket ?? ""} onChange={set("docker_socket")} placeholder={e.socket} />
        <Field label="Versões guardadas por projeto" value={f.docker_keep_releases ?? ""} onChange={set("docker_keep_releases")} placeholder={String(e.keep_releases)} hint="Imagens mantidas para voltar atrás (1 a 20)." />
        <Field label="Tempo para ficar saudável (segundos)" value={f.docker_health_timeout ?? ""} onChange={set("docker_health_timeout")} placeholder={String(e.health_timeout)} />
        <Field label="Tempo de escoamento (segundos)" value={f.docker_drain_seconds ?? ""} onChange={set("docker_drain_seconds")} placeholder={String(e.drain_seconds)} hint="Quanto o contêiner antigo continua no ar depois da troca." />
        <Field label="Limite de processos por contêiner" value={f.docker_pids_limit ?? ""} onChange={set("docker_pids_limit")} placeholder={String(e.pids_limit)} />
        <Field label="Builds de imagem ao mesmo tempo" value={f.docker_max_builds ?? ""} onChange={set("docker_max_builds")} placeholder={String(e.max_builds)} />
        <Select value={f.docker_prune || "weekly"} onChange={(k) => set("docker_prune")(String(k))}>
          <Label>Limpeza automática</Label>
          <Select.Trigger>
            <Select.Value />
            <Select.Indicator />
          </Select.Trigger>
          <Select.Popover>
            <ListBox>
              {[
                ["weekly", "Semanal"],
                ["daily", "Diária"],
                ["off", "Desligada"],
              ].map(([id, name]) => (
                <ListBox.Item key={id} id={id} textValue={name}>
                  {name}
                  <ListBox.ItemIndicator />
                </ListBox.Item>
              ))}
            </ListBox>
          </Select.Popover>
        </Select>
        <Field label="Idade mínima do que é limpo (horas)" value={f.docker_prune_hours ?? ""} onChange={set("docker_prune_hours")} placeholder={String(e.prune_hours)} />
        <Field label="Prefixo das imagens base (opcional)" value={f.docker_image_prefix ?? ""} onChange={set("docker_image_prefix")} hint="Só para Dockerfiles gerados pelo painel. Ex.: mirror.gcr.io/library/" />
        <Field label="Rede privada para bancos do servidor (opcional)" value={f.docker_host_subnet ?? ""} onChange={set("docker_host_subnet")} hint="Bloco privado de /16 a /24. Vazio = escolhido no primeiro uso." />
        <Checkbox isSelected={meta} onChange={setMeta}>
          <Checkbox.Content>
            <Checkbox.Control>
              <Checkbox.Indicator />
            </Checkbox.Control>
            Bloquear o endereço de metadados da nuvem (169.254.169.254) para os contêineres
          </Checkbox.Content>
        </Checkbox>
        <div>
          <Button type="submit" isPending={a.busy}>
            Salvar ajustes
          </Button>
        </div>
        <Outcome error={a.error} done={a.done} />
      </form>
    </Block>
  );
}

/** DaemonCard previews and applies the additive merge into daemon.json. */
export function DaemonCard({ installed }: { installed: boolean }) {
  const [pool, setPool] = useState(true);
  const [mirror, setMirror] = useState(false);
  const [pv, setPv] = useState<DaemonPreview | null>(null);
  const [pvErr, setPvErr] = useState("");
  const a = useAction();
  const r = useAction();
  const q = `mirror=${mirror ? 1 : 0}&pool=${pool ? 1 : 0}`;
  const preview = async () => {
    setPvErr("");
    try {
      setPv(await getJSON<DaemonPreview>(`/api/v1/docker/daemon?${q}`));
    } catch (e) {
      setPv(null);
      setPvErr(errorText(e));
    }
  };
  return (
    <Block
      title="daemon.json do Docker"
      intro="O painel só acrescenta o que falta (live-restore, rotação de logs, limite de arquivos, limpeza do cache de build) e nunca troca algo que você já definiu. Antes de gravar, valida e guarda uma cópia do arquivo."
    >
      <Checkbox isSelected={pool} onChange={setPool}>
        <Checkbox.Content>
          <Checkbox.Control>
            <Checkbox.Indicator />
          </Checkbox.Control>
          Escolher uma faixa de rede privada livre para as redes dos projetos
        </Checkbox.Content>
      </Checkbox>
      <Checkbox isSelected={mirror} onChange={setMirror}>
        <Checkbox.Content>
          <Checkbox.Control>
            <Checkbox.Indicator />
          </Checkbox.Control>
          Usar o espelho mirror.gcr.io (evita o limite de downloads do Docker Hub)
        </Checkbox.Content>
      </Checkbox>
      <div className="flex flex-wrap gap-3">
        <Button variant="secondary" onPress={preview} isDisabled={!installed}>
          Ver mudanças
        </Button>
        <Button isPending={a.busy} isDisabled={!installed} onPress={() => a.run(async () => (await act("/docker/daemon", { action: "apply", pool, mirror }), setPv(null)), "daemon.json atualizado.")}>
          Aplicar
        </Button>
      </div>
      <FormError message={pvErr} />
      <Outcome error={a.error} done={a.done} />
      {pv &&
        (pv.uptodate ? (
          <p className="text-muted">O daemon.json já tem tudo o que o painel queria: nada a mudar.</p>
        ) : (
          <div className="flex flex-col gap-2">
            <p>
              <b>Seria adicionado:</b> {pv.changes.join(", ")}
              {pv.pool_base ? ` (faixa ${pv.pool_base})` : ""}.
            </p>
            {pv.restart.length > 0 && <p className="text-[13.5px] text-muted">Dependem de reiniciar o Docker: {pv.restart.join(", ")}.</p>}
            <pre className="mono max-h-64 overflow-auto rounded-[10px] border border-border bg-surface-secondary p-3 text-[12.5px]">{pv.text}</pre>
          </div>
        ))}
      <div className="flex flex-wrap items-center gap-3 border-t border-separator pt-4">
        <ConfirmButton
          label="Reiniciar o Docker"
          title="Reiniciar o Docker?"
          confirmLabel="Reiniciar"
          isDisabled={!installed}
          onConfirm={async () => {
            const res = await act("/docker/daemon", { action: "restart", confirm: "1" });
            r.run(async () => res, "Docker reiniciado.");
          }}
        >
          <p>Com o live-restore ligado os contêineres continuam no ar; sem ele, todos reiniciam.</p>
        </ConfirmButton>
        <Outcome error={r.error} done={r.done} />
      </div>
    </Block>
  );
}
