"use client";

import { Button, Spinner, Switch } from "@heroui/react";
import { Link2, LinkIcon, Play, Plus, RefreshCw, Terminal, Trash2 } from "lucide-react";
import { useRef, useState } from "react";
import { Confirm } from "@/components/confirm";
import { CopyBox } from "@/components/copy-box";
import { Field } from "@/components/field";
import { FormError } from "@/components/form-error";
import { Done, useRun } from "@/components/section";
import { act, errorText, postText } from "@/lib/api";
import { ago } from "@/lib/format";
import type { AppDetail, Task } from "@/lib/types";
import { appPath } from "./config";

// The technical parts of "Configurações → Avançado": the deploy URL for CI, the console of a Docker
// app and the scheduled tasks. They are plain sections here; the parent folds them in a <details>.

function Title({ children, help }: { children: React.ReactNode; help?: React.ReactNode }) {
  return (
    <div>
      <h3 className="text-[15px] leading-[22px] font-semibold">{children}</h3>
      {help && <p className="mt-0.5 max-w-[620px] text-[13px] text-muted">{help}</p>}
    </div>
  );
}

/** DeployHook turns on the secret address CI calls to publish the project. */
export function DeployHook({ app, refresh }: { app: AppDetail; refresh: () => unknown }) {
  const { busy, error, done, run } = useRun(refresh);
  const [secret, setSecret] = useState("");
  const [regen, setRegen] = useState(false);
  const [off, setOff] = useState(false);
  const url = `${app.hook_base}/hooks/deploy`;

  const call = (action: "create" | "regenerate" | "off", id: string) =>
    run(id, async () => {
      const res = await act(`${appPath(app.name)}/hook`, { action });
      setSecret(res.token ?? "");
      return res;
    });

  return (
    <div className="flex flex-col gap-3">
      <Title help="Um endereço secreto que publica o serviço quando recebe um POST. Use no fim do pipeline do GitHub Actions, GitLab CI etc.">URL de publicação (para CI)</Title>
      <FormError message={error} />
      <Done message={done} />
      {secret && (
        <div className="flex flex-col gap-3 rounded-[10px] bg-surface-secondary p-3">
          <p className="text-[13px] font-medium">Copie agora: o segredo não será mostrado de novo.</p>
          <p className="text-[13px] text-muted">Recomendado (o segredo vai no cabeçalho, não no endereço):</p>
          <CopyBox value={`curl -fsS -X POST -H "Authorization: Bearer ${secret}" ${url}`} />
          <p className="text-[13px] text-muted">Se a ferramenta não deixa mudar cabeçalhos, o segredo pode ir no caminho:</p>
          <CopyBox value={`curl -fsS -X POST ${url}/${secret}`} />
          <p className="text-[13px] text-muted">
            Acrescente <code>?clean=1</code> ao endereço para publicar do zero.
          </p>
        </div>
      )}
      <div className="flex flex-wrap items-center gap-2">
        {app.hook_on ? (
          <>
            <span className="inline-flex items-center gap-1.5 text-[13px] font-medium text-success">
              <Link2 className="size-4" aria-hidden="true" />
              Ativa
            </span>
            <Button size="sm" variant="secondary" onPress={() => setRegen(true)}>
              <RefreshCw className="size-4" />
              Gerar novo segredo
            </Button>
            <Button size="sm" variant="ghost" className="text-danger" onPress={() => setOff(true)}>
              Desativar
            </Button>
          </>
        ) : (
          <Button size="sm" variant="secondary" isPending={busy === "create"} onPress={() => call("create", "create")}>
            <LinkIcon className="size-4" />
            Ativar
          </Button>
        )}
      </div>
      <Confirm open={regen} onClose={() => setRegen(false)} title="Gerar um novo segredo?" confirmLabel="Gerar novo segredo" danger={false} onConfirm={() => call("regenerate", "regenerate")}>
        <p>O segredo atual deixa de funcionar na hora. Atualize o pipeline com o novo.</p>
      </Confirm>
      <Confirm open={off} onClose={() => setOff(false)} title="Desativar a URL de publicação?" confirmLabel="Desativar" onConfirm={() => call("off", "off")}>
        <p>Quem a usa passa a receber 404.</p>
      </Confirm>
    </div>
  );
}

/** Console runs one command inside the container and shows the output as it arrives. */
export function Console({ app }: { app: AppDetail }) {
  const [cmd, setCmd] = useState("");
  const [instance, setInstance] = useState("0");
  const [service, setService] = useState("");
  const [argv, setArgv] = useState(false);
  const [out, setOut] = useState<string | null>(null);
  const [running, setRunning] = useState(false);
  const [error, setError] = useState("");
  const box = useRef<HTMLPreElement>(null);
  const compose = app.source === "compose";

  const exec = async () => {
    setRunning(true);
    setError("");
    setOut("");
    try {
      await postText(`${appPath(app.name)}/exec`, { cmd, argv, instance: !compose && app.replicas > 1 ? instance : undefined, service: compose ? service : undefined }, (t) => {
        setOut(t);
        if (box.current) box.current.scrollTop = box.current.scrollHeight;
      });
    } catch (e) {
      setOut(null);
      setError(errorText(e));
    } finally {
      setRunning(false);
    }
  };

  return (
    <div className="flex flex-col gap-3">
      <Title help="Roda um comando dentro do contêiner e mostra a saída (até 100 segundos). Não é um terminal: serve para migrações e diagnósticos, como ls /app.">Console</Title>
      <div className="flex max-w-[620px] flex-col gap-4">
        <Field label="Comando" value={cmd} onChange={setCmd} mono placeholder="ls /app" hint="Interpretado por sh -c (pipes e && funcionam)." />
        {compose && <Field label="Serviço" value={service} onChange={setService} hint="Nome do serviço do arquivo compose. Vazio usa o serviço de entrada." />}
        {!compose && app.replicas > 1 && <Field label="Cópia (a primeira é 0)" type="number" value={instance} onChange={setInstance} />}
        <Switch isSelected={argv} onChange={setArgv}>
          <Switch.Content>
            <Switch.Control>
              <Switch.Thumb />
            </Switch.Control>
            Sem shell (para imagens que não têm sh)
          </Switch.Content>
        </Switch>
        <FormError message={error} />
        <div>
          <Button variant="secondary" onPress={exec} isDisabled={!cmd.trim()} isPending={running}>
            {({ isPending }) => (
              <>
                {isPending ? <Spinner size="sm" color="current" /> : <Terminal className="size-4" />}
                Executar
              </>
            )}
          </Button>
        </div>
      </div>
      {out !== null && (
        <pre ref={box} tabIndex={0} aria-label="Saída do comando" className="mono max-h-[320px] overflow-auto rounded-[10px] border border-border bg-surface-secondary p-3 whitespace-pre-wrap break-all">
          {out || "Executando…"}
        </pre>
      )}
    </div>
  );
}

const when = (iso?: string) => (iso ? new Date(iso).toLocaleString("pt-BR", { dateStyle: "short", timeStyle: "short" }) : "");

function taskState(t: Task): { text: string; tone: string } {
  if (t.running) return { text: "rodando", tone: "text-warning" };
  if (!t.enabled) return { text: "desligada", tone: "text-muted" };
  if (!t.last_run) return { text: "nunca rodou", tone: "text-muted" };
  return t.last_ok ? { text: "deu certo", tone: "text-success" } : { text: "falhou", tone: "text-danger" };
}

/** Tasks are the commands the panel runs on a schedule (cron style). */
export function Tasks({ app, refresh }: { app: AppDetail; refresh: () => unknown }) {
  const { busy, error, done, run } = useRun(refresh);
  const [name, setName] = useState("");
  const [schedule, setSchedule] = useState("");
  const [command, setCommand] = useState("");
  const [timeout, setTimeoutValue] = useState("");
  const [drop, setDrop] = useState<Task | null>(null);
  const base = `${appPath(app.name)}/jobs`;

  return (
    <div className="flex flex-col gap-3">
      <Title help={`Comandos que rodam sozinhos num horário, no estilo cron: limpeza, relatórios, migrações. ${app.runtime === "docker" ? "Rodam dentro do contêiner (precisa de /bin/sh na imagem)." : "Rodam na pasta do código, com as variáveis do serviço."} Vale o horário do servidor.`}>Tarefas agendadas</Title>
      <FormError message={error} />
      <Done message={done} />
      {app.tasks.length === 0 ? (
        <p className="text-[13px] text-muted">Nenhuma tarefa ainda. Por exemplo, 0 3 * * * roda todo dia às 3h.</p>
      ) : (
        <ul className="divide-y divide-separator">
          {app.tasks.map((t) => {
            const st = taskState(t);
            return (
              <li key={t.id} className="py-3">
                <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
                  <div className="min-w-0 flex-1">
                    <p className="flex flex-wrap items-center gap-x-2 font-medium">
                      {t.name} <code className="text-[12.5px] font-normal">{t.schedule}</code>
                      <span className={`text-[13px] font-medium ${st.tone}`}>{st.text}</span>
                    </p>
                    <p className="mono truncate text-muted">{t.command}</p>
                    <p className="text-[13px] text-muted">
                      {t.last_run ? `Última: ${ago(t.last_run)}` : "Nunca rodou"}
                      {t.next ? ` · Próxima: ${when(t.next)}` : ""} · limite {t.timeout} s
                    </p>
                  </div>
                  <div className="flex items-center gap-1">
                    <Button size="sm" variant="secondary" isDisabled={t.running} isPending={busy === `run${t.id}`} onPress={() => run(`run${t.id}`, () => act(`${base}/${t.id}/run`))}>
                      <Play className="size-4" />
                      Rodar agora
                    </Button>
                    <Button size="sm" variant="ghost" isPending={busy === `toggle${t.id}`} onPress={() => run(`toggle${t.id}`, () => act(`${base}/${t.id}/toggle`))}>
                      {t.enabled ? "Desligar" : "Ligar"}
                    </Button>
                    <Button isIconOnly size="sm" variant="ghost" className="text-danger" aria-label={`Remover a tarefa ${t.name}`} onPress={() => setDrop(t)}>
                      <Trash2 className="size-4" />
                    </Button>
                  </div>
                </div>
                {t.runs.length > 0 && (
                  <details className="mt-2">
                    <summary className="cursor-pointer text-[13px] font-medium text-accent select-none">Histórico recente</summary>
                    <ul className="mt-2 flex flex-col gap-3">
                      {t.runs.map((r) => (
                        <li key={r.started}>
                          <p className="num text-[13px]">
                            {when(r.started)} · {r.running ? "rodando" : r.exit === 0 ? "deu certo" : r.exit === 124 ? "tempo esgotado" : r.exit < 0 ? "não executou" : `saída ${r.exit}`}
                          </p>
                          {r.output && <pre className="mono mt-1 max-h-40 overflow-auto rounded-[10px] border border-border bg-surface-secondary p-3 whitespace-pre-wrap break-all">{r.output}</pre>}
                        </li>
                      ))}
                    </ul>
                  </details>
                )}
              </li>
            );
          })}
        </ul>
      )}
      <details>
        <summary className="cursor-pointer text-[13px] font-semibold text-accent select-none">Adicionar tarefa</summary>
        <div className="mt-4 flex max-w-[520px] flex-col gap-4">
          <Field label="Nome" value={name} onChange={setName} placeholder="limpeza" hint="Letras minúsculas, números, - e _." />
          <Field label="Quando (cron)" value={schedule} onChange={setSchedule} mono placeholder="0 3 * * *" hint="Cinco campos: minuto hora dia mês dia-da-semana. Ex.: */15 * * * * (a cada 15 min) ou @daily." />
          <Field label="Comando" value={command} onChange={setCommand} multiline rows={3} mono hint="Roda com sh -c. Até 2000 caracteres; para algo longo, coloque um script no código." />
          <Field label="Tempo limite (segundos)" type="number" value={timeout} onChange={setTimeoutValue} hint="Vazio = 600. Máximo 3600." />
          <div>
            <Button
              isDisabled={!name.trim() || !schedule.trim() || !command.trim()}
              isPending={busy === "add"}
              onPress={() =>
                run("add", async () => {
                  const res = await act(base, { name: name.trim(), schedule: schedule.trim(), command: command.trim(), timeout: timeout.trim() });
                  setName("");
                  setSchedule("");
                  setCommand("");
                  setTimeoutValue("");
                  return res;
                })
              }
            >
              <Plus className="size-4" />
              Adicionar
            </Button>
          </div>
        </div>
      </details>
      <Confirm open={!!drop} onClose={() => setDrop(null)} title={`Remover ${drop?.name}?`} confirmLabel="Remover tarefa" onConfirm={() => run("del", () => act(`${base}/${drop?.id}/delete`))}>
        <p>A tarefa e o histórico dela são apagados.</p>
      </Confirm>
    </div>
  );
}
