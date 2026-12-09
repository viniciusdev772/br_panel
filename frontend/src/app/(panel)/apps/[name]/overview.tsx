"use client";

import { Button, Spinner } from "@heroui/react";
import { Eye, EyeOff, TriangleAlert } from "lucide-react";
import { useState } from "react";
import { CopyBox } from "@/components/copy-box";
import { FormError } from "@/components/form-error";
import { Section } from "@/components/section";
import { errorText, getJSON } from "@/lib/api";
import { ago, bytes, percent } from "@/lib/format";
import type { Resource } from "@/lib/live";
import type { AppDetail, AppSecrets, Login } from "@/lib/types";
import { UsageCharts } from "./usage";
import { CloneBanner, ClonesCard } from "./clones-card";
import { EdgeCard } from "./edge-card";

function duration(s: number): string {
  if (s < 60) return "menos de 1 minuto";
  if (s < 3600) return `${Math.floor(s / 60)} min`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ${Math.floor((s % 3600) / 60)} min`;
  return `${Math.floor(s / 86400)} d ${Math.floor((s % 86400) / 3600)} h`;
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="min-w-0">
      <dt className="text-[13px] text-muted">{label}</dt>
      <dd className="num mt-0.5 truncate text-[20px] leading-[28px] font-semibold">{value}</dd>
    </div>
  );
}

export function Overview({
  app,
  live,
  res,
  onTab,
  refresh,
}: {
  app: AppDetail;
  live?: Resource;
  res?: Record<string, Resource>;
  onTab: (tab: string) => void;
  refresh: () => unknown;
}) {
  const running = app.state === "active" || app.state === "running";
  return (
    <div className="flex flex-col gap-6">
      <CloneBanner app={app} refresh={refresh} />
      {app.port_note && (
        <p className="flex items-start gap-2 rounded-[10px] bg-surface-secondary p-3 text-[13px]">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
          <span>
            <strong>Porta.</strong> {app.port_note} O log da última publicação mostra onde o número aparece no código.
          </span>
        </p>
      )}
      {app.missing_env && app.missing_env.length > 0 && (
        <p className="flex items-start gap-2 rounded-[10px] bg-surface-secondary p-3 text-[13px]">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
          <span>
            O código usa {app.missing_env.map((v, i) => <span key={v}>{i > 0 && ", "}<code>{v}</code></span>)} e o serviço não define{app.missing_env.length > 1 ? "nenhuma delas" : "essa variável"}.{" "}
            <button type="button" onClick={() => onTab("variaveis")} className="cursor-pointer font-semibold text-accent hover:underline">
              Preencher em Variáveis
            </button>
          </span>
        </p>
      )}
      {app.monorepo && !app.root_dir && app.monorepo_apps && app.monorepo_apps.length > 0 && (
        <p className="rounded-[10px] bg-surface-secondary p-3 text-[13px]">
          Este repositório tem mais de um serviço ({app.monorepo_apps.map((p, i) => <span key={p}>{i > 0 && ", "}<code>{p}</code></span>)}). Este serviço publica a raiz. Para publicar uma pasta, crie outro serviço e escolha a pasta.
        </p>
      )}

      <Section title="Agora">
        <dl className="grid grid-cols-2 gap-x-6 gap-y-4 md:grid-cols-4">
          <Stat label="Processador" value={running ? percent(live?.cpu) : "—"} />
          <Stat label="Memória" value={running ? bytes(live?.mem) : "—"} />
          <Stat label="No ar há" value={running && app.service.uptime > 0 ? duration(app.service.uptime) : "—"} />
          <Stat label="Reinícios" value={String(app.service.restarts)} />
        </dl>
        <dl className="mt-5 grid gap-x-6 gap-y-2 border-t border-separator pt-4 text-[13px] sm:grid-cols-[auto_1fr]">
          <dt className="text-muted">Última publicação</dt>
          <dd>{app.last_deploy ? `${ago(app.last_deploy)} (${new Date(app.last_deploy).toLocaleString("pt-BR", { dateStyle: "short", timeStyle: "short" })})` : "ainda não publicado"}</dd>
          {app.runtime === "docker" ? (
            <>
              <dt className="text-muted">Versão no ar</dt>
              <dd>{app.active_release ? `v${app.active_release}` : "—"}</dd>
            </>
          ) : (
            <>
              <dt className="text-muted">Código</dt>
              <dd className="break-all">
                {app.repo ? app.repo.replace(/^https:\/\/github\.com\//, "").replace(/\.git$/, "") : "—"} <span className="text-muted">({app.branch})</span>
              </dd>
            </>
          )}
          <dt className="text-muted">Publicar sozinho</dt>
          <dd>{app.auto_deploy ? `ligado: cada novo envio em ${app.branch} publica` : "desligado"}</dd>
          {app.replicas > 1 && (
            <>
              <dt className="text-muted">Cópias</dt>
              <dd>{app.replicas}{app.autoscale.enabled ? " (ajustadas sozinhas)" : ""}</dd>
            </>
          )}
        </dl>
      </Section>

      <EdgeCard app={app} onTab={onTab} refresh={refresh} />

      <ClonesCard app={app} res={res} refresh={refresh} />

      <Section
        title="Uso do servidor"
        help="Quanto este serviço consumiu de processador e memória."
        action={
          <button type="button" onClick={() => onTab("monitoramento")} className="cursor-pointer text-[13.5px] font-medium text-accent hover:underline">
            Ver monitoramento completo
          </button>
        }
      >
        <UsageCharts name={app.name} compact />
      </Section>

      <Access app={app} />
    </div>
  );
}

/** Access is the "Como acessar" card: addresses, logins (secrets only when asked) and the next step. */
function Access({ app }: { app: AppDetail }) {
  if (app.access.length === 0 && app.logins.length === 0 && !app.guide) return null;
  return (
    <Section title="Como acessar">
      <div className="flex flex-col gap-5">
        {app.access.length > 0 && (
          <ul className="flex flex-col gap-4">
            {app.access.map((a) => (
              <li key={a.label + (a.url ?? a.local)} className="flex flex-col gap-1.5">
                <span className="text-[13px] font-medium">{a.label}</span>
                <CopyBox value={a.url ?? a.local ?? ""} />
                {a.note && <span className="text-[13px] text-muted">{a.note}</span>}
              </li>
            ))}
          </ul>
        )}
        {app.logins.length > 0 && <Logins app={app} />}
        {app.guide && <p className="text-[13px] text-muted">{app.guide}</p>}
      </div>
    </Section>
  );
}

function Logins({ app }: { app: AppDetail }) {
  const [secrets, setSecrets] = useState<Login[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const hasSecret = app.logins.some((l) => l.secret);

  const toggle = async () => {
    if (secrets) {
      setSecrets(null);
      return;
    }
    setLoading(true);
    setError("");
    try {
      setSecrets((await getJSON<AppSecrets>(`/api/v1/apps/${encodeURIComponent(app.name)}/secrets`)).logins);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setLoading(false);
    }
  };
  const shown = secrets ?? app.logins;

  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center justify-between gap-3">
        <h3 className="text-[13px] font-medium">Login</h3>
        {hasSecret && (
          <Button size="sm" variant="ghost" onPress={toggle} isPending={loading}>
            {({ isPending }) => (
              <>
                {isPending ? <Spinner size="sm" color="current" /> : secrets ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
                {secrets ? "Esconder" : "Mostrar senha"}
              </>
            )}
          </Button>
        )}
      </div>
      <FormError message={error} />
      <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-1.5 text-[13px]">
        {shown.map((l) => (
          <div key={l.label} className="contents">
            <dt className="text-muted">{l.label}</dt>
            <dd className="mono break-all">{l.secret && !secrets ? "••••••••••••" : l.value}</dd>
          </div>
        ))}
      </dl>
      <p className="text-[13px] text-muted">Vêm das variáveis do serviço: se você trocar a senha dentro do programa, aqui continua o valor inicial.</p>
    </div>
  );
}
