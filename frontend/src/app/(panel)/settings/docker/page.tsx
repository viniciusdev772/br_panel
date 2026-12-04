"use client";

import { Button, Checkbox, Disclosure, Skeleton } from "@heroui/react";
import { CircleCheck, CircleX, Download, TriangleAlert } from "lucide-react";
import { useState } from "react";
import useSWR, { mutate } from "swr";
import { ConfirmButton } from "@/components/confirm-button";
import { FormError } from "@/components/form-error";
import { act, getJSON } from "@/lib/api";
import { ago, bytes } from "@/lib/format";
import { Field, Outcome, Section, useAction } from "../parts";
import { DaemonCard, SettingsCard } from "./config";
import { Objects } from "./objects";
import type { DockerDF, DockerExposure, DockerInfo } from "./types";

const INFO = "/api/docker";

export default function DockerPage() {
  const [fast, setFast] = useState(false);
  const { data: info } = useSWR(`${INFO}?log=1`, getJSON<DockerInfo>, { refreshInterval: fast ? 2000 : 0 });
  if (!info) {
    return (
      <div className="flex flex-col gap-8">
        <Skeleton className="h-40 rounded-[14px]" />
        <Skeleton className="h-40 rounded-[14px]" />
      </div>
    );
  }
  const installing = info.install.running;
  if (installing !== fast) setFast(installing);
  return (
    <div className="flex flex-col gap-8">
      <State info={info} />
      {info.running && <Exposure />}
      {info.running && <Cleanup />}
      <Registries info={info} />
      <section className="border-t border-separator pt-6">
        <Disclosure>
          <Disclosure.Heading>
            <Button slot="trigger" variant="ghost" className="-ml-3">
              <span className="text-[17px] font-semibold">Avançado</span>
              <Disclosure.Indicator />
            </Button>
          </Disclosure.Heading>
          <Disclosure.Content>
            <Disclosure.Body className="flex flex-col gap-10 pt-4">
              <p className="max-w-[640px] text-[14px] text-muted">Contêineres, imagens, volumes e redes do Docker, os ajustes do painel e o arquivo daemon.json. Só mexa aqui se souber o que está fazendo.</p>
              {info.running && <Objects />}
              <SettingsCard />
              <DaemonCard installed={info.installed} />
            </Disclosure.Body>
          </Disclosure.Content>
        </Disclosure>
      </section>
    </div>
  );
}

// ---- state and install ----

/** LiveRestore turns live-restore on (or off) in daemon.json; the Engine reloads it without stopping anything. */
function LiveRestore({ on }: { on: boolean }) {
  const a = useAction();
  const set = (v: boolean) =>
    a.run(async () => (await act("/docker/daemon", { action: "live-restore", on: v ? "1" : "0" }), mutate(`${INFO}?log=1`)), v ? "live-restore ligado." : "live-restore desligado.");
  if (on) {
    return (
      <div className="flex flex-wrap items-center gap-3 text-[14px]">
        <span className="text-muted">Reiniciar o Docker mantém os contêineres no ar.</span>
        <ConfirmButton
          label="Desligar o live-restore"
          title="Desligar o live-restore?"
          confirmLabel="Desligar"
          onConfirm={async () => {
            await set(false);
          }}
        >
          <p>Sem ele, toda vez que o Docker reiniciar (atualização, reinício manual) todos os contêineres param junto.</p>
        </ConfirmButton>
        <Outcome error={a.error} done={a.done} />
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-2 rounded-[10px] bg-surface-secondary p-3">
      <p className="flex gap-2 text-[14px] text-warning">
        <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
        <span>O live-restore está desligado: reiniciar ou atualizar o Docker derruba todos os contêineres.</span>
      </p>
      <div className="flex flex-wrap items-center gap-3">
        <Button type="button" isPending={a.busy} onPress={() => set(true)}>
          Ligar o live-restore
        </Button>
        <span className="text-[13px] text-muted">Grava no daemon.json (com cópia de segurança) e recarrega o Docker sem parar nada.</span>
      </div>
      <Outcome error={a.error} done={a.done} />
    </div>
  );
}

function State({ info }: { info: DockerInfo }) {
  const a = useAction();
  const installing = info.install.running;
  const label = installing ? "Instalando…" : info.installed ? "Conferir o Docker" : "Instalar o Docker";
  const warnings = info.warnings ?? [];
  return (
    <Section
      id="estado"
      title="Docker"
      intro="Opcional: serve para rodar serviços e bancos em contêiner. O que já roda sem Docker continua igual."
      action={
        <Button
          type="button"
          isPending={installing || a.busy}
          variant={info.installed ? "secondary" : "primary"}
          onPress={() => a.run(async () => (await act("/docker/install"), mutate(`${INFO}?log=1`)), "Pedido enviado.")}
        >
          <Download className="size-4" />
          {label}
        </Button>
      }
    >
      <p className="flex items-center gap-2 font-medium">
        {info.running ? <CircleCheck className="size-4 text-success" aria-hidden="true" /> : info.installed ? <TriangleAlert className="size-4 text-warning" aria-hidden="true" /> : <CircleX className="size-4 text-muted" aria-hidden="true" />}
        {info.running ? `Rodando · versão ${info.version}` : info.installed ? "Instalado, mas sem resposta" : "Não instalado"}
      </p>
      {info.running && (
        <dl className="grid gap-x-6 gap-y-1 text-[14px] sm:grid-cols-[auto_1fr]">
          <dt className="text-muted">Contêineres</dt>
          <dd>
            {info.containers_running} rodando de {info.containers} · {info.images} imagens
          </dd>
          <dt className="text-muted">Build de imagens</dt>
          <dd>{info.buildx ? "disponível" : "falta o plugin buildx"}</dd>
          <dt className="text-muted">Docker Compose</dt>
          <dd>{info.compose ? "disponível" : "falta o plugin compose"}</dd>
          <dt className="text-muted">Reiniciar sem derrubar</dt>
          <dd>{info.live_restore ? "sim (live-restore ligado)" : "não: reiniciar o Docker derruba os contêineres"}</dd>
        </dl>
      )}
      {info.running && <LiveRestore on={info.live_restore} />}
      {warnings.filter((w) => !w.startsWith("live-restore")).map((w) => (
        <p key={w} className="flex gap-2 text-[14px] text-warning">
          <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
          <span>{w}</span>
        </p>
      ))}
      <FormError message={info.install.error} />
      {info.install.log && (
        <pre className="mono max-h-64 overflow-auto rounded-[10px] border border-border bg-surface-secondary p-3 text-[12.5px] whitespace-pre-wrap" aria-label="Registro da instalação">
          {info.install.log}
        </pre>
      )}
      <Outcome error={a.error} done={a.done} />
      <p className="text-[13px] text-muted">
        {info.installed
          ? "Só confere versão e plugins e diz o que falta; não remove pacotes."
          : "Instala com o script oficial da Docker (get.docker.com); se ele falhar, pelo repositório oficial, conferindo a chave. Nunca remove pacotes."}{" "}
        O acesso ao socket do Docker equivale a ser root no servidor: só o painel o usa.
      </p>
    </Section>
  );
}

// ---- open ports ----

function Exposure() {
  const { data } = useSWR("/api/docker/exposure", getJSON<DockerExposure>);
  const ports = data?.ports ?? [];
  return (
    <Section id="portas" title="Portas abertas para a internet" intro="Contêineres que escutam em todas as interfaces. O Docker passa por cima do firewall do servidor nessas portas.">
      {!data ? (
        <Skeleton className="h-16 rounded-[14px]" />
      ) : ports.length === 0 ? (
        <p className="text-muted">Nenhuma porta de contêiner está aberta para a internet.</p>
      ) : (
        <ul className="divide-y divide-separator rounded-[14px] border border-border">
          {ports.map((p, i) => (
            <li key={i} className="flex flex-wrap items-center justify-between gap-2 px-4 py-3">
              <span className="font-medium">{p.owner || p.container}</span>
              <span className="mono text-[13px] text-muted">
                {p.port.host_port}/{p.port.proto} → {p.port.container_port}
              </span>
            </li>
          ))}
        </ul>
      )}
      {data?.warning && <p className="text-[14px] text-warning">{data.warning}</p>}
      {data && <p className="text-[13px] text-muted">Firewall (ufw): {data.ufw}.</p>}
    </Section>
  );
}

// ---- cleanup ----

const scopes = [
  { id: "images", label: "Imagens sem nome (restos de builds antigos)" },
  { id: "cache", label: "Cache de build" },
  { id: "containers", label: "Contêineres parados do painel (versões antigas de serviços)" },
  { id: "all-images", label: "Também imagens que nenhum contêiner usa" },
];

function Cleanup() {
  const { data: df, mutate: refresh } = useSWR("/api/docker/df", getJSON<DockerDF>);
  const [picked, setPicked] = useState<string[]>(["images", "cache", "containers"]);
  const a = useAction();
  const v = useAction();
  return (
    <Section
      id="limpeza"
      title="Limpeza"
      intro="Libera disco sem tocar nas versões guardadas dos serviços (usadas para voltar atrás). A limpeza espera enquanto houver publicação em andamento."
      onSubmit={() => a.run(async () => (await act("/docker/prune", { scope: picked }), refresh()), "Limpeza concluída.")}
      busy={a.busy}
      saveLabel="Limpar agora"
    >
      {df ? (
        <dl className="grid gap-x-6 gap-y-1 text-[14px] sm:grid-cols-[auto_1fr]">
          <dt className="text-muted">Imagens</dt>
          <dd>
            {bytes(df.images_bytes)} <span className="text-muted">({df.images})</span>
          </dd>
          <dt className="text-muted">Volumes</dt>
          <dd>
            {bytes(df.volumes_bytes)} <span className="text-muted">({df.volumes})</span>
          </dd>
          <dt className="text-muted">Cache de build</dt>
          <dd>{bytes(df.build_cache_bytes)}</dd>
          <dt className="text-muted">Disco livre</dt>
          <dd>
            {bytes(df.disk_free_bytes)} de {bytes(df.disk_total_bytes)}
          </dd>
          <dt className="text-muted">Limpeza automática</dt>
          <dd>
            {df.prune_mode === "off" ? "desligada" : df.prune_mode === "daily" ? "diária" : "semanal"}
            {df.last_prune ? ` · última ${ago(new Date(df.last_prune * 1000).toISOString())}` : ""}
          </dd>
        </dl>
      ) : (
        <Skeleton className="h-24 rounded-[14px]" />
      )}
      <fieldset className="flex flex-col gap-2">
        <legend className="mb-1 text-[14px] font-medium">O que limpar</legend>
        {scopes.map((s) => (
          <Checkbox key={s.id} isSelected={picked.includes(s.id)} onChange={(on) => setPicked((p) => (on ? [...p, s.id] : p.filter((x) => x !== s.id)))}>
            <Checkbox.Content>
              <Checkbox.Control>
                <Checkbox.Indicator />
              </Checkbox.Control>
              {s.label}
            </Checkbox.Content>
          </Checkbox>
        ))}
      </fieldset>
      <Outcome error={a.error} done={a.done} />
      <div className="flex flex-wrap items-center gap-3 border-t border-separator pt-4">
        <ConfirmButton
          label="Apagar volumes sem uso"
          title="Apagar os volumes sem uso?"
          confirmLabel="Apagar volumes"
          onConfirm={async () => {
            const res = await act("/docker/prune", { scope: ["volumes"], confirm: "1" });
            v.run(async () => res, "Volumes apagados.");
            refresh();
          }}
        >
          <p>Remove os volumes que nenhum contêiner usa. Os dados deles são perdidos para sempre. Volumes de serviços do painel ficam de fora.</p>
        </ConfirmButton>
        <Outcome error={v.error} done={v.done} />
      </div>
    </Section>
  );
}

// ---- registries ----

function Registries({ info }: { info: DockerInfo }) {
  const [name, setName] = useState("");
  const [server, setServer] = useState("");
  const [user, setUser] = useState("");
  const [pass, setPass] = useState("");
  const a = useAction();
  const list = info.registries ?? [];
  return (
    <Section
      id="registros"
      title="Registros de imagens"
      intro="Só para imagens privadas (GitHub, Docker Hub…). Imagens públicas não precisam. A senha fica criptografada e nunca mais aparece."
      busy={a.busy}
      saveLabel="Salvar registro"
      onSubmit={async () => {
        const ok = await a.run(async () => (await act("/docker/registries", { name, server, username: user, password: pass }), mutate(`${INFO}?log=1`)), `Registro ${name} salvo.`);
        if (ok) (setName(""), setServer(""), setUser(""), setPass(""));
      }}
    >
      {list.length === 0 ? (
        <p className="text-muted">Nenhum registro salvo.</p>
      ) : (
        <ul className="divide-y divide-separator rounded-[14px] border border-border">
          {list.map((g) => (
            <li key={g.id} className="flex items-center justify-between gap-3 px-4 py-3">
              <div className="min-w-0">
                <p className="font-medium">{g.name}</p>
                <p className="truncate text-[13.5px] text-muted">
                  {g.server} · {g.username}
                  {g.used > 0 ? ` · usado por ${g.used} serviço(s)` : ""}
                </p>
              </div>
              <ConfirmButton label="Remover" title={`Remover o registro ${g.name}?`} confirmLabel="Remover" onConfirm={async () => (await act(`/docker/registries/${g.id}/delete`), mutate(`${INFO}?log=1`))}>
                <p>A senha salva é apagada. Se algum serviço ainda usa este registro, o painel recusa.</p>
              </ConfirmButton>
            </li>
          ))}
        </ul>
      )}
      <Field label="Nome" value={name} onChange={setName} placeholder="ghcr" hint="Como o serviço vai se referir a ele: a-z, 0-9 e -." required />
      <Field label="Endereço" value={server} onChange={setServer} placeholder="ghcr.io" hint="Só o host, como ghcr.io ou registry.example.com:5000." required />
      <Field label="Usuário" value={user} onChange={setUser} required />
      <Field label="Senha ou token" type="password" autoComplete="new-password" value={pass} onChange={setPass} hint="GitHub: token com read:packages. Docker Hub: token de acesso." required />
      <Outcome error={a.error} done={a.done} />
    </Section>
  );
}
