"use client";

import { Button, Checkbox, Label, ListBox, Modal, Select, Skeleton, Switch, Tabs } from "@heroui/react";
import { BellRing, ChevronLeft, Pencil, Plus, RotateCcw, Trash2 } from "lucide-react";
import Link from "next/link";
import { useState } from "react";
import useSWR from "swr";
import { ConfirmButton } from "@/components/confirm-button";
import { FormError } from "@/components/form-error";
import { act, getJSON } from "@/lib/api";
import { fmt, describeRule, metricUnit, ruleMetrics, secs, type AlertItem, type AlertRule, type AlertsResponse } from "@/lib/metrics";
import { Field, Outcome, useAction } from "../../settings/parts";
import { ActiveAlerts, targetInfo } from "../parts";

type Channel = { id: number; name: string; kind: string; enabled: boolean };

export default function AlertsPage() {
  const alerts = useSWR("/api/v1/alerts", getJSON<AlertsResponse>, { refreshInterval: 30000, shouldRetryOnError: false });
  const rules = useSWR("/api/v1/alerts/rules", getJSON<{ rules: AlertRule[] | null } | AlertRule[]>, { shouldRetryOnError: false });
  const channels = useSWR("/api/notify", getJSON<Channel[]>, { shouldRetryOnError: false });
  const list = Array.isArray(rules.data) ? rules.data : (rules.data?.rules ?? []);
  const active = alerts.data?.active ?? [];
  const history = alerts.data?.history ?? [];

  return (
    <div className="flex flex-col gap-6">
      <header>
        <Link href="/monitoring/" className="inline-flex items-center gap-1 text-[13.5px] text-muted no-underline hover:text-foreground">
          <ChevronLeft className="size-4" aria-hidden="true" />
          Monitoramento
        </Link>
        <h1 className="mt-2 text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Alertas</h1>
        <p className="mt-1 max-w-[620px] text-muted">O painel avisa quando algo passa do limite por tempo suficiente, e de novo quando volta ao normal. Os avisos saem pelos canais que você escolher.</p>
      </header>

      {channels.data && channels.data.filter((c) => c.enabled).length === 0 && (
        <p className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-[12px] border border-warning/50 px-4 py-3">
          <BellRing className="size-4 shrink-0 text-warning" aria-hidden="true" />
          <span className="min-w-0 flex-1">Nenhum canal de aviso ligado: os alertas aparecem só aqui.</span>
          <Link href="/settings/integrations/#avisos" className="font-medium text-accent hover:underline">
            Adicionar e-mail ou Telegram
          </Link>
        </p>
      )}

      <Tabs defaultSelectedKey="ativos">
        <Tabs.ListContainer className="overflow-x-auto">
          <Tabs.List aria-label="Alertas">
            <Tabs.Tab id="ativos" className="whitespace-nowrap">
              Ativos{active.length > 0 ? ` (${active.length})` : ""}
              <Tabs.Indicator />
            </Tabs.Tab>
            <Tabs.Tab id="historico" className="whitespace-nowrap">
              Histórico
              <Tabs.Indicator />
            </Tabs.Tab>
            <Tabs.Tab id="regras" className="whitespace-nowrap">
              Regras
              <Tabs.Indicator />
            </Tabs.Tab>
          </Tabs.List>
        </Tabs.ListContainer>
        <Tabs.Panel className="pt-6" id="ativos">
          {!alerts.data && !alerts.error ? <Skeleton className="h-20 rounded-[14px]" /> : <ActiveAlerts alerts={active} />}
        </Tabs.Panel>
        <Tabs.Panel className="pt-6" id="historico">
          <History items={history} loading={!alerts.data && !alerts.error} />
        </Tabs.Panel>
        <Tabs.Panel className="pt-6" id="regras">
          <Rules rules={list} loading={!rules.data && !rules.error} channels={channels.data ?? []} reload={() => rules.mutate()} />
        </Tabs.Panel>
      </Tabs>
    </div>
  );
}

function lasted(a: AlertItem): string {
  const s = secs(a.resolved) - secs(a.started);
  if (!(s > 0)) return "";
  if (s < 3600) return `durou ${Math.max(1, Math.round(s / 60))} min`;
  if (s < 86400) return `durou ${Math.round(s / 3600)} h`;
  return `durou ${Math.round(s / 86400)} dias`;
}

function History({ items, loading }: { items: AlertItem[]; loading: boolean }) {
  if (loading) return <Skeleton className="h-20 rounded-[14px]" />;
  if (items.length === 0) return <p className="rounded-[14px] border border-dashed border-border px-4 py-5 text-muted">Nenhum alerta resolvido ainda.</p>;
  const fmtDate = (s: number) => new Date(s * 1000).toLocaleString("pt-BR", { dateStyle: "short", timeStyle: "short" });
  return (
    <ul className="divide-y divide-separator rounded-[14px] border border-border bg-surface">
      {items.map((a) => {
        const t = targetInfo(a.target);
        const u = metricUnit(a.metric);
        return (
          <li key={a.id} className="flex flex-wrap items-start justify-between gap-x-4 gap-y-1 px-4 py-3">
            <div className="min-w-0">
              <p className="font-medium">
                {a.rule_name} <span className="font-normal text-muted">· {a.severity === "critical" ? "crítico" : "aviso"}</span>
              </p>
              <p className="text-[13.5px] text-muted">
                <a href={t.href} className="text-accent hover:underline">
                  {t.name}
                </a>{" "}
                · {a.message || `${fmt(a.value, u)} (limite ${fmt(a.threshold, u)})`}
              </p>
            </div>
            <p className="num text-[13px] text-muted">
              {fmtDate(secs(a.started))}
              {a.resolved ? ` · ${lasted(a)}` : " · ainda ativo"}
            </p>
          </li>
        );
      })}
    </ul>
  );
}

function Rules({ rules, loading, channels, reload }: { rules: AlertRule[]; loading: boolean; channels: Channel[]; reload: () => void }) {
  const [editing, setEditing] = useState<AlertRule | "new" | null>(null);
  const a = useAction();
  const run = (fn: () => Promise<unknown>, ok: string) =>
    a.run(async () => {
      const r = (await fn()) as { message?: string };
      await reload();
      return { ...r, message: r?.message || ok };
    });
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="max-w-[560px] text-[14px] text-muted">As regras prontas já cobrem o essencial. Desligue as que não servem e ajuste o limite e o tempo.</p>
        <div className="flex flex-wrap items-center gap-2">
          <ConfirmButton
            danger={false}
            label={
              <>
                <RotateCcw className="size-4" />
                Restaurar padrões
              </>
            }
            title="Restaurar as regras prontas?"
            confirmLabel="Restaurar"
            onConfirm={() => run(() => act("/alerts/rules/defaults"), "Regras prontas restauradas.")}
          >
            <p>As regras prontas voltam aos limites originais e ligadas. As regras que você criou não mudam.</p>
          </ConfirmButton>
          <Button onPress={() => setEditing("new")}>
            <Plus className="size-4" />
            Nova regra
          </Button>
        </div>
      </div>
      <Outcome error={a.error} done={a.done} />
      {loading ? (
        <Skeleton className="h-40 rounded-[14px]" />
      ) : rules.length === 0 ? (
        <p className="rounded-[14px] border border-dashed border-border px-4 py-5 text-muted">Nenhuma regra. Use “Restaurar padrões” para trazer as regras prontas.</p>
      ) : (
        <ul className="divide-y divide-separator rounded-[14px] border border-border bg-surface">
          {rules.map((r) => (
            <li key={r.id} className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-4 py-3">
              <div className="flex min-w-0 flex-1 items-center gap-3">
                <Switch aria-label={`${r.enabled ? "Desligar" : "Ligar"} ${r.name}`} isSelected={r.enabled} onChange={() => run(() => act(`/alerts/rules/${r.id}/toggle`), r.enabled ? "Regra desligada." : "Regra ligada.")}>
                  <Switch.Control>
                    <Switch.Thumb />
                  </Switch.Control>
                </Switch>
                <div className={`min-w-0 ${r.enabled ? "" : "opacity-60"}`}>
                  <p className="font-medium">
                    {r.name}
                    <span className={`ml-2 text-[12.5px] font-normal ${r.severity === "critical" ? "text-danger" : "text-warning"}`}>{r.severity === "critical" ? "crítico" : "aviso"}</span>
                  </p>
                  <p className="text-[13.5px] text-muted">{describeRule(r)}</p>
                </div>
              </div>
              <div className="flex items-center gap-1">
                <Button size="sm" variant="ghost" onPress={() => setEditing(r)}>
                  <Pencil className="size-4" />
                  Editar
                </Button>
                {!r.builtin && (
                  <ConfirmButton label={<><Trash2 className="size-4" />Remover</>} title={`Remover a regra ${r.name}?`} confirmLabel="Remover" onConfirm={() => run(() => act(`/alerts/rules/${r.id}/delete`), "Regra removida.")}>
                    <p>O histórico dos alertas dela continua.</p>
                  </ConfirmButton>
                )}
              </div>
            </li>
          ))}
        </ul>
      )}
      <p className="text-[13.5px] text-muted">
        Os avisos chegam pelos canais de <Link href="/settings/integrations/#avisos" className="text-accent hover:underline">Configurações, Integrações</Link> (e-mail, Telegram, Discord e outros).
      </p>
      {editing && <RuleDialog rule={editing === "new" ? null : editing} channels={channels} onClose={() => setEditing(null)} onSaved={reload} />}
    </div>
  );
}

const simpleKinds = new Set(["threshold"]);

function RuleDialog({ rule, channels, onClose, onSaved }: { rule: AlertRule | null; channels: Channel[]; onClose: () => void; onSaved: () => void }) {
  const a = useAction();
  const isNew = !rule;
  const [name, setName] = useState(rule?.name ?? "");
  const [targetKind, setTargetKind] = useState<"host" | "app" | "db">(rule?.target_kind ?? "host");
  const [target, setTarget] = useState(rule?.target.replace(/^(host|app|db):/, "") ?? "");
  const [metric, setMetric] = useState(rule?.metric ?? "cpu.used");
  const [op, setOp] = useState<">" | "<">(rule?.op ?? ">");
  const [threshold, setThreshold] = useState(String(rule?.threshold ?? 90));
  const [minutes, setMinutes] = useState(String(Math.round((rule?.for_seconds ?? 300) / 60)));
  const [severity, setSeverity] = useState<"warn" | "critical">(rule?.severity ?? "warn");
  const [chosen, setChosen] = useState<number[]>(rule?.channels ?? []);
  const [enabled, setEnabled] = useState(rule?.enabled ?? true);
  const kind = rule?.kind ?? "threshold";
  const metrics = ruleMetrics[targetKind];
  const unitHint = { disk_fill: "horas até encher", cert: "dias até vencer", restart_loop: "reinícios" }[kind as string] ?? (metricUnit(metric) === "%" ? "em %" : "");
  const withTime = kind === "threshold" || kind === "offline" || kind === "restart_loop";

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const ok = await a.run(
      () =>
        act("/alerts/rules", {
          id: rule ? String(rule.id) : undefined,
          name,
          kind,
          target_kind: targetKind,
          target: target.trim() ? `${targetKind}:${target.trim()}` : "",
          metric: simpleKinds.has(kind) ? metric : rule?.metric,
          label: rule?.label,
          op: simpleKinds.has(kind) ? op : rule?.op,
          threshold,
          for_seconds: withTime ? String(Math.round(Number(minutes) * 60)) : String(rule?.for_seconds ?? 0),
          severity,
          channels: chosen.map(String),
          enabled,
        }),
      "Regra salva.",
    );
    if (ok) {
      onSaved();
      onClose();
    }
  };

  return (
    <Modal.Backdrop isOpen onOpenChange={(o) => !o && onClose()}>
      <Modal.Container scroll="outside">
        <Modal.Dialog className="sm:max-w-[520px]">
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Icon className="bg-accent-soft text-accent-soft-foreground">
              <BellRing className="size-5" />
            </Modal.Icon>
            <Modal.Heading>{isNew ? "Nova regra de alerta" : "Editar regra"}</Modal.Heading>
          </Modal.Header>
          <Modal.Body className="p-1">
            <form id="regra" className="flex flex-col gap-4" onSubmit={submit}>
              <FormError message={a.error} />
              {rule && <p className="text-[13.5px] text-muted">{describeRule(rule)}</p>}
              <Field label="Nome da regra" value={name} onChange={setName} required placeholder="Processador alto" />
              {isNew && (
                <>
                  <Pick label="O que vigiar" value={targetKind} onChange={(v) => { setTargetKind(v as typeof targetKind); setMetric(ruleMetrics[v as typeof targetKind][0].id); }} options={[["host", "Um servidor"], ["app", "Um serviço"], ["db", "Um banco de dados"]]} />
                  <Field label="Qual" value={target} onChange={setTarget} hint="O nome. Vazio vale para todos." />
                  <Pick label="Medida" value={metric} onChange={(v) => { setMetric(v); const o = metrics.find((m) => m.id === v)?.op; if (o) setOp(o); else if (v !== metric) setOp(">"); }} options={metrics.map((m) => [m.id, m.label])} />
                  <Pick label="Avisar quando estiver" value={op} onChange={(v) => setOp(v as ">" | "<")} options={[[">", "acima do limite"], ["<", "abaixo do limite"]]} />
                </>
              )}
              {kind !== "oom" && <Field label={`Limite${unitHint ? ` (${unitHint})` : ""}`} type="number" value={threshold} onChange={setThreshold} required />}
              {withTime && <Field label="Por quanto tempo (minutos)" type="number" value={minutes} onChange={setMinutes} hint="Evita avisar por um pico rápido." required />}
              <Pick label="Gravidade" value={severity} onChange={(v) => setSeverity(v as typeof severity)} options={[["warn", "Aviso"], ["critical", "Crítico (avisa de novo a cada hora)"]]} />
              <fieldset className="flex flex-col gap-2">
                <legend className="mb-1 text-[14px] font-medium">Avisar por</legend>
                {channels.length === 0 ? (
                  <p className="text-[13px] text-muted">Nenhum canal criado ainda. Veja Configurações, Integrações.</p>
                ) : (
                  <>
                    <p className="text-[13px] text-muted">Sem marcar nada, vai para todos os canais.</p>
                    {channels.map((c) => (
                      <Checkbox key={c.id} isSelected={chosen.includes(c.id)} onChange={(on) => setChosen((o) => (on ? [...o, c.id] : o.filter((x) => x !== c.id)))}>
                        <Checkbox.Content>
                          <Checkbox.Control>
                            <Checkbox.Indicator />
                          </Checkbox.Control>
                          {c.name}
                          <span className="text-muted"> · {{ email: "E-mail", telegram: "Telegram", discord: "Discord", slack: "Slack", ntfy: "ntfy", webhook: "Webhook" }[c.kind] ?? c.kind}</span>
                        </Checkbox.Content>
                      </Checkbox>
                    ))}
                  </>
                )}
              </fieldset>
              <Switch isSelected={enabled} onChange={setEnabled}>
                <Switch.Content>
                  <Switch.Control>
                    <Switch.Thumb />
                  </Switch.Control>
                  Regra ligada
                </Switch.Content>
              </Switch>
            </form>
          </Modal.Body>
          <Modal.Footer>
            <Button variant="ghost" onPress={onClose}>
              Cancelar
            </Button>
            <Button type="submit" form="regra" isPending={a.busy}>
              Salvar regra
            </Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}

function Pick({ label, value, onChange, options }: { label: string; value: string; onChange: (v: string) => void; options: (readonly [string, string])[] }) {
  return (
    <Select value={value} onChange={(k) => onChange(String(k))}>
      <Label>{label}</Label>
      <Select.Trigger>
        <Select.Value />
        <Select.Indicator />
      </Select.Trigger>
      <Select.Popover>
        <ListBox>
          {options.map(([id, text]) => (
            <ListBox.Item key={id} id={id} textValue={text}>
              {text}
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </Select.Popover>
    </Select>
  );
}
