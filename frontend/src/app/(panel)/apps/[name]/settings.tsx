"use client";

import { Button, Spinner, Switch } from "@heroui/react";
import { Trash2 } from "lucide-react";
import { useState } from "react";
import { Confirm } from "@/components/confirm";
import { Field } from "@/components/field";
import { FormError } from "@/components/form-error";
import { ProjectSection } from "@/components/project-select";
import { Done, Section } from "@/components/section";
import { act, errorText } from "@/lib/api";
import type { AppDetail } from "@/lib/types";
import { Console, DeployHook, Tasks } from "./advanced";
import { appPath, saveConfig, serviceAction } from "./config";
import { ContainerSettings, WhereIsEverything } from "./container";
import { MoveApp } from "./move";

const text = (n: number) => (n ? String(n) : "");
const num = (s: string) => Number.parseInt(s.trim(), 10) || 0;

function Toggle({ on, onChange, children }: { on: boolean; onChange: (v: boolean) => void; children: React.ReactNode }) {
  return (
    <Switch isSelected={on} onChange={onChange}>
      <Switch.Content>
        <Switch.Control>
          <Switch.Thumb />
        </Switch.Control>
        {children}
      </Switch.Content>
    </Switch>
  );
}

export function SettingsTab({ app, refresh }: { app: AppDetail; refresh: () => unknown }) {
  const docker = app.runtime === "docker";
  // A Docker app has no project folder nor commands of its own (the container section has its
  // paths, from the repository root); only the automatic source still uses them to make its Dockerfile.
  const usesFolder = !docker || app.source === "auto";
  const fromRepo = !!app.repo;
  const [f, setF] = useState({
    branch: app.branch,
    build: app.build_cmd,
    start: app.start_cmd,
    root: app.root_dir,
    auto: app.auto_deploy,
    replicas: String(app.replicas || 1),
    scale: app.autoscale.enabled,
    min: String(app.autoscale.min || 1),
    max: String(app.autoscale.max || 4),
    cpuTarget: String(app.autoscale.cpu || 60),
    port: text(app.port),
    mem: text(app.memory_mb),
    cpu: text(app.cpu_percent),
    rate: text(app.rate_limit),
    watch: app.watch_paths,
  });
  const set = <K extends keyof typeof f>(k: K, v: (typeof f)[K]) => setF((c) => ({ ...c, [k]: v }));
  const [publish, setPublish] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");
  const [del, setDel] = useState(false);

  const save = async () => {
    setSaving(true);
    setError("");
    setDone("");
    try {
      const res = await saveConfig(app, {
        branch: f.branch.trim(),
        ...(usesFolder ? { build_cmd: f.build.trim(), start_cmd: f.start.trim() } : {}),
        root_dir: f.root.trim(),
        watch_paths: f.watch,
        auto_deploy: f.auto,
        replicas: num(f.replicas) || 1,
        autoscale: f.scale,
        scale_min: num(f.min),
        scale_max: num(f.max),
        scale_cpu: num(f.cpuTarget),
        port: num(f.port),
        memory_mb: num(f.mem),
        cpu_percent: num(f.cpu),
        rate_limit: num(f.rate),
      });
      if (publish) {
        await serviceAction(app.name, "deploy");
        setDone("Configurações salvas. Publicando de novo…");
      } else {
        setDone(res.message ?? "Configurações salvas.");
      }
      await refresh();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="flex flex-col gap-6">
      <WhereIsEverything app={app} />

      {(usesFolder || fromRepo) && (
        <Section
          title="Como publicar"
          help={
            docker
              ? app.source === "auto"
                ? "O painel monta o contêiner com estes comandos. Vazios: ele descobre sozinho pelo tipo do código."
                : "De onde vem o código. O que roda no contêiner fica na seção Contêiner, logo abaixo."
              : "Os comandos que o painel definiu ao analisar o código. Mude só se souber o que está fazendo."
          }
        >
          <div className="flex max-w-[620px] flex-col gap-4">
            {usesFolder && <Field label="Comando para construir" value={f.build} onChange={(v) => set("build", v)} mono placeholder="npm run build" hint="Roda depois de baixar o código. Pode ficar vazio se não há o que construir." />}
            {usesFolder && <Field label="Comando para iniciar" value={f.start} onChange={(v) => set("start", v)} mono placeholder="npm start" hint="Use $PORT e $HOST: o painel define os dois." />}
            {usesFolder && <Field label="Pasta do código" value={f.root} onChange={(v) => set("root", v)} mono placeholder="apps/site" hint="Só para repositórios com mais de um serviço. Vazio publica a raiz." />}
            {fromRepo && <Field label="Branch" value={f.branch} onChange={(v) => set("branch", v)} mono placeholder="main" hint="O ramo do repositório que vai ao ar." />}
            {fromRepo && (
              <Toggle on={f.auto} onChange={(v) => set("auto", v)}>
                Publicar sozinho a cada envio ao GitHub
              </Toggle>
            )}
          </div>
        </Section>
      )}

      {docker && <ContainerSettings app={app} refresh={refresh} />}

      <Section title="Cópias e ajuste automático" help="Mais cópias atendem mais gente ao mesmo tempo e trocam uma de cada vez a cada publicação, sem tirar o site do ar.">
        <div className="flex max-w-[520px] flex-col gap-4">
          <Field label="Cópias do serviço" type="number" value={f.replicas} onChange={(v) => set("replicas", v)} hint="1 já basta para a maioria dos sites." />
          <Toggle on={f.scale} onChange={(v) => set("scale", v)}>
            Ajustar sozinho (mais cópias quando o uso sobe)
          </Toggle>
          {f.scale && (
            <div className="grid gap-4 sm:grid-cols-3">
              <Field label="Mínimo de cópias" type="number" value={f.min} onChange={(v) => set("min", v)} />
              <Field label="Máximo de cópias" type="number" value={f.max} onChange={(v) => set("max", v)} />
              <Field label="Meta de processador (%)" type="number" value={f.cpuTarget} onChange={(v) => set("cpuTarget", v)} />
            </div>
          )}
        </div>
      </Section>

      <details className="rounded-[14px] border border-border bg-surface p-4 sm:p-5">
        <summary className="cursor-pointer text-[15px] font-semibold select-none">Avançado: limites e portas</summary>
        <div className="mt-4 grid max-w-[620px] gap-4 sm:grid-cols-2">
          <Field label={docker ? "Porta no servidor" : "Porta"} type="number" value={f.port} onChange={(v) => set("port", v)} hint={docker ? "Por onde o domínio chega ao contêiner. Fixa depois da primeira publicação; a porta de dentro da caixa fica na seção Contêiner." : "Vazio: o painel escolhe uma livre."} />
          <Field label="Limite de requisições por segundo" type="number" value={f.rate} onChange={(v) => set("rate", v)} hint="Por visitante. Vazio: sem limite." />
          <Field label="Memória por cópia (MB)" type="number" value={f.mem} onChange={(v) => set("mem", v)} hint="Vazio: sem limite." />
          <Field label="Processador por cópia (%)" type="number" value={f.cpu} onChange={(v) => set("cpu", v)} hint="100 = um núcleo. Vazio: sem limite." />
          {usesFolder && <Field className="sm:col-span-2" label="Outras pastas que também publicam" value={f.watch} onChange={(v) => set("watch", v)} multiline rows={2} mono hint="Uma por linha. Só em repositórios com mais de um serviço." />}
        </div>
      </details>

      <div className="flex flex-col gap-4 rounded-[14px] border border-border bg-surface p-4 sm:p-5">
        <FormError message={error} />
        <Toggle on={publish} onChange={setPublish}>
          Publicar de novo logo depois de salvar
        </Toggle>
        <div className="flex flex-wrap items-center gap-3">
          <Button onPress={save} isPending={saving}>
            {({ isPending }) => (
              <>
                {isPending && <Spinner size="sm" color="current" />}
                {publish ? "Salvar e publicar" : "Salvar configurações"}
              </>
            )}
          </Button>
          <Done message={done} />
        </div>
      </div>

      <ProjectSection service={app.name} kind="app" current={app.project ?? ""} refresh={refresh} />

      <MoveApp app={app} refresh={refresh} />

      <details className="rounded-[14px] border border-border bg-surface p-4 sm:p-5">
        <summary className="cursor-pointer text-[15px] font-semibold select-none">Avançado: publicar por CI, console e tarefas agendadas</summary>
        <div className="mt-4 flex flex-col gap-6">
          <DeployHook app={app} refresh={refresh} />
          {docker && <Console app={app} />}
          <Tasks app={app} refresh={refresh} />
        </div>
      </details>

      <section className="flex flex-wrap items-start justify-between gap-3 rounded-[14px] border border-danger/40 bg-surface p-4 sm:p-5">
        <div className="max-w-[620px]">
          <h2 className="text-[15px] font-semibold">Excluir serviço</h2>
          <p className="mt-0.5 text-[13px] text-muted">
            Para o serviço e remove o endereço, os arquivos, as pastas guardadas e as cópias{docker ? ", as imagens e as versões anteriores" : ""}. Não tem volta.
          </p>
        </div>
        <Button variant="danger-soft" onPress={() => setDel(true)}>
          <Trash2 className="size-4" />
          Excluir
        </Button>
      </section>

      <Confirm
        open={del}
        onClose={() => setDel(false)}
        title={`Excluir ${app.name}?`}
        confirmLabel="Excluir para sempre"
        typeName={app.name}
        onConfirm={async () => {
          await act(`${appPath(app.name)}/delete`);
          window.location.assign("/");
        }}
      >
        <p>O serviço sai do ar e tudo o que é dele neste servidor é apagado.</p>
      </Confirm>
    </div>
  );
}
