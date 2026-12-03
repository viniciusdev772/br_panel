"use client";

import { Button, Card, Spinner } from "@heroui/react";
import { ArrowUpRight, Circle, CircleCheck, CircleX, LoaderCircle, RotateCw } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { act, errorText, getText } from "@/lib/api";
import { failureOf, lastLine, phaseOf, phases, siteURL } from "@/lib/deploy-log";
import { useLive, type LogChunk } from "@/lib/live";
import type { AppInfo } from "@/lib/types";
import { FormError } from "./form-error";

const maxLog = 400 << 10; // what stays on screen; the full log is a download away

function clock(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

/**
 * DeployProgress follows a publication live (SSE log of /api/v1/events?app=): the four steps
 * "Baixando o código → Instalando → Construindo → No ar", read from the deploy log; on success the
 * site's address, on failure the reason in plain words with "Tentar de novo".
 */
export function DeployProgress({ app, onChange }: { app: AppInfo; onChange: () => void }) {
  const [log, setLog] = useState("");
  const [status, setStatus] = useState(app.status);
  const [deploying, setDeploying] = useState(app.deploying);
  const [startedAt, setStartedAt] = useState(() => Date.now());
  const [now, setNow] = useState(() => Date.now());
  const [showLog, setShowLog] = useState(false);
  const [retryError, setRetryError] = useState("");
  const [retrying, setRetrying] = useState(false);
  const first = useRef(true);
  const lastStatus = useRef(app.status);
  const changed = useRef(onChange);
  useEffect(() => {
    changed.current = onChange;
  }, [onChange]);
  const logBox = useRef<HTMLPreElement>(null);

  // The stream sends the whole log only when it joins a running deploy; otherwise read what is there.
  useEffect(() => {
    if (app.deploying) return;
    getText(`/apps/${encodeURIComponent(app.name)}/log?kind=deploy&lines=2000`)
      .then((t) => setLog((cur) => (cur ? cur : t)))
      .catch(() => {});
    // Only once, for the app this block was opened for.
  }, [app.name]); // eslint-disable-line react-hooks/exhaustive-deps

  // Called with the first render's closure (useLive keeps one stream): only refs and setters here.
  const onLog = (c: LogChunk) => {
    const joined = first.current && c.deploying;
    first.current = false;
    if (c.reset || joined) {
      setLog(c.text);
      if (c.reset) setStartedAt(Date.now());
    } else if (c.text) {
      setLog((cur) => {
        const next = cur + c.text;
        return next.length > maxLog ? next.slice(next.length - maxLog) : next;
      });
    }
    setDeploying(c.deploying);
    setStatus(c.status);
    if (lastStatus.current !== c.status) {
      lastStatus.current = c.status;
      changed.current();
    }
  };
  useLive({ app: app.name, onLog });

  useEffect(() => {
    if (!deploying) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [deploying]);

  useEffect(() => {
    if (showLog && logBox.current) logBox.current.scrollTop = logBox.current.scrollHeight;
  }, [log, showLog]);

  const retry = async () => {
    setRetrying(true);
    setRetryError("");
    try {
      await act(`/apps/${encodeURIComponent(app.name)}/deploy`);
      setDeploying(true);
      setStatus("deploying");
      setStartedAt(Date.now());
      setNow(Date.now());
    } catch (e) {
      setRetryError(errorText(e));
    } finally {
      setRetrying(false);
    }
  };

  const failed = !deploying && status === "failed";
  const done = !deploying && status === "deployed";
  const phase = done ? phases.length : phaseOf(log, deploying ? "deploying" : status);
  const url = siteURL(app.domain);
  const failure = failed ? failureOf(log) : null;

  return (
    <div className="flex flex-col gap-6">
      <Card>
        <Card.Content className="flex flex-col gap-6">
          <div aria-live="polite">
            {done ? (
              <>
                <h2 className="text-[20px] leading-[28px] font-semibold">{url ? "Seu site está no ar" : "Seu projeto está rodando"}</h2>
                <p className="mt-1 text-pretty text-muted">
                  {url ? (
                    <>
                      Já dá para abrir em <code className="break-all">{app.domain}</code>.
                      {app.domain.endsWith(".sslip.io") && " É um endereço temporário: quando quiser, troque por um domínio seu."}
                    </>
                  ) : (
                    `Ele atende na porta ${app.port} deste servidor. Para ter um endereço público, adicione um domínio.`
                  )}
                </p>
              </>
            ) : failed ? (
              <>
                <h2 className="text-[20px] leading-[28px] font-semibold">A publicação não deu certo</h2>
                <p className="mt-1 text-pretty">{failure!.title}</p>
              </>
            ) : deploying ? (
              <>
                <h2 className="text-[20px] leading-[28px] font-semibold">Publicando {app.name}…</h2>
                <p className="mt-1 text-pretty text-muted">
                  <span className="num">{clock(now - startedAt)}</span> · Costuma levar de 1 a 3 minutos; na primeira vez demora mais, porque as dependências são baixadas.
                </p>
              </>
            ) : (
              <>
                <h2 className="text-[20px] leading-[28px] font-semibold">Ainda não publicado</h2>
                <p className="mt-1 text-muted">Publique para colocar o projeto no ar.</p>
              </>
            )}
          </div>

          <ol className="flex flex-col gap-3" aria-label="Etapas da publicação">
            {phases.map((label, i) => {
              const state = i < phase ? "done" : i === phase && failed ? "failed" : i === phase && deploying ? "current" : "pending";
              const Icon = state === "done" ? CircleCheck : state === "failed" ? CircleX : state === "current" ? LoaderCircle : Circle;
              const tone = state === "done" ? "text-success" : state === "failed" ? "text-danger" : state === "current" ? "text-accent" : "text-muted";
              return (
                <li key={label} className="flex items-start gap-3" aria-current={state === "current" ? "step" : undefined}>
                  <Icon className={`mt-0.5 size-5 shrink-0 ${tone} ${state === "current" ? "animate-spin motion-reduce:animate-none" : ""}`} aria-hidden="true" strokeWidth={2} />
                  <div className="min-w-0 flex-1">
                    <p className={state === "pending" ? "text-muted" : "font-medium"}>
                      {label}
                      <span className="sr-only">
                        {state === "done" ? " (concluído)" : state === "failed" ? " (falhou)" : state === "current" ? " (em andamento)" : ""}
                      </span>
                    </p>
                    {state === "current" && lastLine(log) && <p className="mono mt-0.5 truncate text-muted">{lastLine(log)}</p>}
                  </div>
                </li>
              );
            })}
          </ol>

          {failure && (failure.detail || failure.tail.length > 0) && (
            <div className="flex flex-col gap-2">
              {failure.detail && failure.detail !== failure.title && <p className="text-[13px] text-muted">Motivo informado pelo painel: {failure.detail}</p>}
              {failure.tail.length > 0 && (
                <pre className="mono max-h-48 overflow-auto rounded-[10px] border border-border bg-surface-secondary p-3 whitespace-pre-wrap break-all">{failure.tail.join("\n")}</pre>
              )}
            </div>
          )}

          <FormError message={retryError} />

          <div className="flex flex-wrap items-center gap-3">
            {done && url && (
              <a href={url} target="_blank" rel="noopener noreferrer" className="no-underline">
                <Button>
                  Abrir site
                  <ArrowUpRight className="size-4" />
                </Button>
              </a>
            )}
            {done && !url && (
              <a href={`/app/apps/${encodeURIComponent(app.name)}/#dominios`} className="no-underline">
                <Button>Adicionar domínio</Button>
              </a>
            )}
            {(failed || (!deploying && !done)) && (
              <Button onPress={retry} isPending={retrying}>
                {({ isPending }) => (
                  <>
                    {isPending ? <Spinner size="sm" color="current" /> : <RotateCw className="size-4" />}
                    {failed ? "Tentar de novo" : "Publicar"}
                  </>
                )}
              </Button>
            )}
            <Button variant={failed ? "secondary" : "ghost"} onPress={() => setShowLog(!showLog)} aria-expanded={showLog} aria-controls="log-publicacao">
              {showLog ? "Esconder o log" : failed ? "Ver o log completo" : "Ver o log"}
            </Button>
          </div>
        </Card.Content>
      </Card>

      {showLog && (
        <section aria-label="Log da publicação" className="flex flex-col gap-2">
          <pre
            id="log-publicacao"
            ref={logBox}
            tabIndex={0}
            className="mono max-h-[60vh] overflow-auto rounded-[14px] border border-border bg-surface-secondary p-4 whitespace-pre-wrap break-all"
          >
            {log || "O log ainda está vazio."}
          </pre>
          <a href={`/apps/${encodeURIComponent(app.name)}/log?kind=deploy&lines=5000&download=1`} className="self-start text-[13px] font-semibold text-accent no-underline hover:underline">
            Baixar o log
          </a>
        </section>
      )}
    </div>
  );
}
