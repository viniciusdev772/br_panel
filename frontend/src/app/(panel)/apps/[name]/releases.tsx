"use client";

import { Button } from "@heroui/react";
import { History, Trash2 } from "lucide-react";
import { useState } from "react";
import useSWR from "swr";
import { Confirm } from "@/components/confirm";
import { FormError } from "@/components/form-error";
import { Done, Section, useRun } from "@/components/section";
import { act, getText } from "@/lib/api";
import type { AppDetail, ReleaseRow } from "@/lib/types";
import { appPath } from "./config";

const when = (iso: string) => new Date(iso).toLocaleString("pt-BR", { dateStyle: "short", timeStyle: "short" });

const statusLabel: Record<string, string> = {
  active: "No ar",
  retired: "Anterior",
  failed: "Falhou",
  building: "Construindo",
  pruned: "Sem imagem guardada",
};

export function ReleasesTab({ app, refresh }: { app: AppDetail; refresh: () => unknown }) {
  const { busy, error, done, run } = useRun(refresh);
  const [back, setBack] = useState<ReleaseRow | null>(null);
  const [drop, setDrop] = useState<ReleaseRow | null>(null);
  const docker = app.runtime === "docker";

  return (
    <div className="flex flex-col gap-6">
      <FormError message={error} />
      <Done message={done} />

      {docker ? (
        <Section
          title="Versões"
          help="Cada publicação guarda a imagem e a configuração que rodaram. Voltar para uma versão sobe a antiga ao lado da atual e só troca quando ela estiver saudável; nada é baixado nem construído de novo. A próxima publicação usa a configuração de hoje."
        >
          {app.releases.length === 0 ? (
            <p className="text-muted">Nenhuma versão ainda: elas aparecem a cada publicação.</p>
          ) : (
            <ul className="-my-1 divide-y divide-separator">
              {app.releases.map((r) => (
                <li key={r.seq} className="flex flex-wrap items-center gap-x-4 gap-y-2 py-3">
                  <div className="min-w-0 flex-1">
                    <p className="flex flex-wrap items-center gap-x-2 font-medium">
                      <span className="num">v{r.seq}</span>
                      <span className={`text-[13px] font-medium ${r.status === "active" ? "text-success" : r.status === "failed" ? "text-danger" : "text-muted"}`}>{statusLabel[r.status] ?? r.status}</span>
                    </p>
                    <p className="text-[13px] text-muted">
                      {when(r.created)} · {r.reason}
                      {r.commit ? ` · ${r.commit}${r.commit_msg ? ` ${r.commit_msg}` : ""}` : ""}
                    </p>
                    {r.error && <p className="text-[13px] text-danger">{r.error}</p>}
                  </div>
                  {r.can_rollback && (
                    <div className="flex items-center gap-1">
                      <Button size="sm" variant="secondary" onPress={() => setBack(r)} isDisabled={app.deploying}>
                        <History className="size-4" />
                        Voltar para esta versão
                      </Button>
                      <Button size="sm" variant="ghost" className="text-danger" onPress={() => setDrop(r)} aria-label={`Remover a versão v${r.seq}`}>
                        <Trash2 className="size-4" />
                      </Button>
                    </div>
                  )}
                </li>
              ))}
            </ul>
          )}
        </Section>
      ) : (
        <Section title="Versões anteriores" help="Neste serviço o código é refeito a cada publicação, então não há versões guardadas. Para voltar atrás, publique de novo um commit antigo ou use um serviço em contêiner.">
          <p className="text-[13px]">
            {app.last_deploy ? `Última publicação em ${when(app.last_deploy)}.` : "Ainda não foi publicado."}
          </p>
        </Section>
      )}

      <DeployLog app={app} />

      <Confirm
        open={!!back}
        onClose={() => setBack(null)}
        title={`Voltar para a versão v${back?.seq}?`}
        confirmLabel="Voltar para esta versão"
        danger={false}
        onConfirm={() => run("rollback", () => act(`${appPath(app.name)}/rollback`, { seq: back?.seq }))}
      >
        <p>A versão atual continua no ar até a antiga ficar saudável.</p>
      </Confirm>
      <Confirm
        open={!!drop}
        onClose={() => setDrop(null)}
        title={`Remover a versão v${drop?.seq}?`}
        confirmLabel="Remover versão"
        onConfirm={() => run("release-delete", () => act(`${appPath(app.name)}/release-delete`, { seq: drop?.seq }))}
      >
        <p>A versão e a imagem dela são apagadas. Não será mais possível voltar para ela.</p>
      </Confirm>
      <span className="sr-only" aria-live="polite">
        {busy ? "Trabalhando…" : ""}
      </span>
    </div>
  );
}

/** DeployLog is the log of the last publication (text of the deploy log file). */
function DeployLog({ app }: { app: AppDetail }) {
  const base = `${appPath(app.name)}/log`;
  const { data, error } = useSWR(`${base}?kind=deploy&lines=400`, getText, { refreshInterval: app.deploying ? 3000 : 0 });
  return (
    <section aria-labelledby="log-ultima" className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 id="log-ultima" className="text-[15px] font-semibold">
          Log da última publicação
        </h2>
        <a href={`${base}?kind=deploy&lines=5000&download=1`} download className="text-[13px] font-semibold text-accent no-underline hover:underline">
          Baixar
        </a>
      </div>
      <pre tabIndex={0} aria-label="Log da última publicação" className="mono max-h-[420px] overflow-auto rounded-[14px] border border-border bg-surface-secondary p-4 whitespace-pre-wrap break-all">
        {error ? "Não foi possível ler o log agora." : data === undefined ? "Carregando…" : data.trim() || "Nenhuma publicação registrada ainda."}
      </pre>
    </section>
  );
}
