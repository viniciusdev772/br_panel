"use client";

import { Button, Skeleton } from "@heroui/react";
import { useState, type ReactNode } from "react";
import useSWR from "swr";
import { ConfirmButton } from "@/components/confirm-button";
import { FormError } from "@/components/form-error";
import { act, errorText, getJSON } from "@/lib/api";
import { ago, bytes } from "@/lib/format";
import type { DockerContainer, DockerImage, DockerNetwork, DockerVolume } from "./types";

type Kind = "containers" | "images" | "volumes" | "networks";
const kinds: { id: Kind; label: string }[] = [
  { id: "containers", label: "Contêineres" },
  { id: "images", label: "Imagens" },
  { id: "volumes", label: "Volumes" },
  { id: "networks", label: "Redes" },
];

const notes: Record<Kind, string> = {
  containers: "Contêineres de projetos e bancos do painel só mudam pela página deles. Os demais podem ser parados, iniciados e removidos aqui. Variáveis e comandos nunca aparecem.",
  images: "As imagens brpanel/… são as versões dos projetos (servem para voltar atrás) e só saem pela aba Versões do projeto.",
  volumes: "Volumes de projetos do painel somem junto com o projeto.",
  networks: "As redes brpanel-* isolam cada projeto e cada banco; o painel as cria e remove sozinho.",
};

/** Objects is the read-only inventory of the Engine, with the removals the panel allows. */
export function Objects() {
  const [kind, setKind] = useState<Kind>("containers");
  return (
    <section aria-labelledby="objetos-t" className="flex flex-col gap-4">
      <h3 id="objetos-t" className="text-[17px] font-semibold">
        O que existe no Docker
      </h3>
      <div role="group" aria-label="Tipo de objeto" className="flex flex-wrap gap-1">
        {kinds.map((k) => (
          <Button key={k.id} size="sm" variant={kind === k.id ? "primary" : "secondary"} aria-pressed={kind === k.id} onPress={() => setKind(k.id)}>
            {k.label}
          </Button>
        ))}
      </div>
      <List kind={kind} />
      <p className="max-w-[640px] text-[13px] text-muted">{notes[kind]}</p>
    </section>
  );
}

function List({ kind }: { kind: Kind }) {
  const { data, error, mutate } = useSWR(`/api/docker/${kind}`, getJSON<unknown[]>);
  const [msg, setMsg] = useState("");
  const [fail, setFail] = useState("");
  if (error) return <FormError message={errorText(error)} />;
  if (!data) return <Skeleton className="h-24 rounded-[14px]" />;
  const run = async (path: string, ok: string) => {
    setMsg("");
    setFail("");
    try {
      const r = await act(path);
      setMsg(r.message || ok);
      await mutate();
    } catch (e) {
      setFail(errorText(e));
    }
  };
  let rows: ReactNode[] = [];
  if (kind === "containers") {
    rows = (data as DockerContainer[]).map((c) => (
      <Row
        key={c.id}
        title={c.name}
        sub={`${c.image} · ${c.status}`}
        extra={c.managed ? `do painel${c.owner ? `: ${c.owner}` : ""}` : (c.ports ?? []).map((p) => (p.host_port ? `${p.host_port}→${p.container_port}` : `${p.container_port}`)).join(", ")}
        actions={
          c.managed ? null : (
            <>
              {c.state === "running" ? (
                <Button size="sm" variant="secondary" onPress={() => run(`/docker/containers/${c.id}/stop`, "Contêiner parado.")}>
                  Parar
                </Button>
              ) : (
                <Button size="sm" variant="secondary" onPress={() => run(`/docker/containers/${c.id}/start`, "Contêiner iniciado.")}>
                  Iniciar
                </Button>
              )}
              <Remove name={c.name} onConfirm={() => act(`/docker/containers/${c.id}/remove`).then(() => mutate())} />
            </>
          )
        }
      />
    ));
  } else if (kind === "images") {
    rows = (data as DockerImage[]).map((i) => (
      <Row
        key={i.id}
        title={i.tags[0] ?? `sem nome · ${i.id}`}
        sub={`${bytes(i.size)} · criada ${ago(new Date(i.created * 1000).toISOString())}${i.containers ? ` · usada por ${i.containers}` : ""}`}
        extra={i.protected ? "versão de projeto" : i.dangling ? "sem nome" : ""}
        actions={i.protected ? null : <Remove name={i.tags[0] ?? i.id} onConfirm={() => act(`/docker/images/${i.id}/remove`).then(() => mutate())} />}
      />
    ));
  } else if (kind === "volumes") {
    rows = (data as DockerVolume[]).map((v) => (
      <Row
        key={v.name}
        title={v.name}
        sub={`${v.size >= 0 ? bytes(v.size) : "tamanho desconhecido"}${v.created ? ` · criado ${ago(v.created)}` : ""}`}
        extra={v.owner ? `do projeto ${v.owner}` : v.in_use ? "em uso" : "sem uso"}
        actions={v.owner ? null : <Remove name={v.name} onConfirm={() => act(`/docker/volumes/${encodeURIComponent(v.name)}/remove`).then(() => mutate())} />}
      />
    ));
  } else {
    rows = (data as DockerNetwork[]).map((n) => (
      <Row
        key={n.id}
        title={n.name}
        sub={`${n.driver}${n.subnet ? ` · ${n.subnet}` : ""} · ${n.containers} contêiner(es)`}
        extra={n.managed ? "do painel" : n.internal ? "interna" : ""}
        actions={n.managed || ["bridge", "host", "none"].includes(n.name) ? null : <Remove name={n.name} onConfirm={() => act(`/docker/networks/${n.id}/remove`).then(() => mutate())} />}
      />
    ));
  }
  return (
    <div className="flex flex-col gap-3">
      {rows.length === 0 ? <p className="text-muted">Nada por aqui.</p> : <ul className="divide-y divide-separator rounded-[14px] border border-border">{rows}</ul>}
      <FormError message={fail} />
      {msg && (
        <p role="status" className="text-[13.5px] font-medium text-success">
          {msg}
        </p>
      )}
    </div>
  );
}

function Row({ title, sub, extra, actions }: { title: string; sub: string; extra?: string; actions: ReactNode }) {
  return (
    <li className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
      <div className="min-w-0 flex-1">
        <p className="truncate font-medium">{title}</p>
        <p className="truncate text-[13.5px] text-muted">{sub}</p>
        {extra && <p className="truncate text-[13px] text-muted">{extra}</p>}
      </div>
      {actions && <div className="flex shrink-0 items-center gap-1">{actions}</div>}
    </li>
  );
}

function Remove({ name, onConfirm }: { name: string; onConfirm: () => Promise<unknown> }) {
  return (
    <ConfirmButton label="Remover" title={`Remover ${name}?`} confirmLabel="Remover" onConfirm={onConfirm}>
      <p>Isso não pode ser desfeito. Se estiver em uso, o Docker recusa.</p>
    </ConfirmButton>
  );
}
