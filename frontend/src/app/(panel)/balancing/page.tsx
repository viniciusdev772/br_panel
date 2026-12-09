"use client";

import { Alert, Button, Label, ListBox, Modal, Select, Skeleton, Spinner } from "@heroui/react";
import {
  ArrowRight,
  ArrowUpRight,
  CheckCircle2,
  CircleX,
  Globe,
  Plus,
  RefreshCw,
  Trash2,
  TriangleAlert,
} from "lucide-react";
import Link from "next/link";
import { useEffect, useMemo, useState } from "react";
import useSWR from "swr";
import { Confirm } from "@/components/confirm";
import { CopyBox } from "@/components/copy-box";
import { FormError } from "@/components/form-error";
import { Done, Section } from "@/components/section";
import { errorText, getJSON } from "@/lib/api";
import { isEdgeOnNode, lbAddMember, lbRemoveMember, memberHealth, useLBList, type MemberHealth } from "@/lib/balancing";
import { ago } from "@/lib/format";
import type { AppInfo, LBGroupStatus, LBMemberStatus } from "@/lib/types";
import { EmptyTrafficPreview, TrafficDiagram } from "./traffic-diagram";

function groupSummary(g: LBGroupStatus): { text: string; tone: "success" | "warning" | "danger" } {
  const total = g.members.length;
  const active = g.members.filter((m) => m.in_dns).length;
  const out = g.members.filter((m) => memberHealth(m) === "out").length;
  const degraded = g.members.filter((m) => memberHealth(m) === "degraded").length;
  if (out > 0) return { text: `${active} de ${total} no DNS · ${out} fora`, tone: "danger" };
  if (degraded > 0) return { text: `${active} de ${total} no DNS · ${degraded} com falhas`, tone: "warning" };
  return { text: `${active} de ${total} ${total === 1 ? "servidor" : "servidores"} no DNS`, tone: "success" };
}

function HealthBadge({ m }: { m: LBMemberStatus }) {
  const h: MemberHealth = memberHealth(m);
  if (h === "healthy") {
    return (
      <span className="inline-flex items-center gap-1.5 rounded-full bg-surface-secondary px-2.5 py-0.5 text-[12.5px] font-medium text-success">
        <CheckCircle2 className="size-3.5 shrink-0" aria-hidden="true" />
        Saudável
      </span>
    );
  }
  if (h === "degraded") {
    return (
      <span className="inline-flex items-center gap-1.5 rounded-full bg-surface-secondary px-2.5 py-0.5 text-[12.5px] font-medium text-warning">
        <TriangleAlert className="size-3.5 shrink-0" aria-hidden="true" />
        Com falhas ({m.consecutive_failures}/3)
      </span>
    );
  }
  return (
    <span className="inline-flex items-center gap-1.5 rounded-full bg-surface-secondary px-2.5 py-0.5 text-[12.5px] font-medium text-danger">
      <CircleX className="size-3.5 shrink-0" aria-hidden="true" />
      Fora do DNS
    </span>
  );
}

const toneDot: Record<"success" | "warning" | "danger", string> = {
  success: "bg-success",
  warning: "bg-warning",
  danger: "bg-danger",
};

const toneText: Record<"success" | "warning" | "danger", string> = {
  success: "text-success",
  warning: "text-warning",
  danger: "text-danger",
};

export default function BalancingPage() {
  const { data: groups, error, isValidating, mutate } = useLBList();
  const { data: apps } = useSWR("/api/apps", getJSON<AppInfo[]>);

  const [selectedDomain, setSelectedDomain] = useState("");
  const [addModalDomain, setAddModalDomain] = useState<string | null>(null);
  const [removing, setRemoving] = useState<{ domain: string; member: LBMemberStatus } | null>(null);
  const [done, setDone] = useState("");

  // Read optional ?domain=... from URL on mount (links from app page / servers page).
  useEffect(() => {
    const q = new URLSearchParams(window.location.search).get("domain");
    if (q) setSelectedDomain(q.toLowerCase());
  }, []);

  const list = groups ?? [];
  const activeGroup = useMemo(() => {
    if (list.length === 0) return null;
    return list.find((g) => g.domain === selectedDomain) ?? list[0];
  }, [list, selectedDomain]);

  // Leaders eligible to start a new balancing group (domain + edge=node on a remote server).
  const eligibleLeaders = useMemo(
    () => (apps ?? []).filter((a) => !!a.domain && !a.cloned_from && isEdgeOnNode(a)),
    [apps],
  );

  const loading = groups === undefined && !error;

  const pickDomain = (domain: string) => {
    setSelectedDomain(domain);
    const url = new URL(window.location.href);
    url.searchParams.set("domain", domain);
    window.history.replaceState(null, "", url.pathname + url.search);
  };

  return (
    <div className="flex flex-col gap-8">
      <header className="flex flex-wrap items-end justify-between gap-4">
        <div className="min-w-0">
          <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Balanceamento</h1>
          <p className="mt-1 max-w-[620px] text-muted">
            Divida as visitas de um domínio entre vários servidores pelo DNS, sem passar pelo servidor principal.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {list.length > 0 && (
            <Button variant="secondary" onPress={() => void mutate()} isPending={isValidating}>
              {({ isPending }) => (
                <>
                  {isPending ? <Spinner size="sm" color="current" /> : <RefreshCw className="size-4" />}
                  Atualizar
                </>
              )}
            </Button>
          )}
          <Button
            onPress={() => {
              setDone("");
              setAddModalDomain("");
            }}
          >
            <Plus className="size-4" />
            Adicionar ao balanceamento
          </Button>
        </div>
      </header>

      <Done message={done} />
      {error && <FormError message={errorText(error)} />}

      {loading ? (
        <BalancingSkeleton />
      ) : list.length === 0 ? (
        <EmptyBalancing
          eligibleLeaders={eligibleLeaders}
          onStart={(domain) => {
            setDone("");
            setAddModalDomain(domain);
          }}
        />
      ) : (
        <div className="flex flex-col gap-6">
          {list.length > 1 && (
            <div className="flex flex-wrap gap-2" role="tablist" aria-label="Domínios com balanceamento">
              {list.map((g) => {
                const isSelected = activeGroup?.domain === g.domain;
                const sum = groupSummary(g);
                return (
                  <button
                    key={g.domain}
                    type="button"
                    role="tab"
                    aria-selected={isSelected}
                    onClick={() => pickDomain(g.domain)}
                    className={`flex cursor-pointer items-center gap-2.5 rounded-[10px] border px-3.5 py-2 text-left text-[13.5px] transition-colors duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent ${
                      isSelected
                        ? "border-accent bg-accent-soft text-accent-soft-foreground font-semibold"
                        : "border-border bg-surface text-foreground hover:border-accent/60"
                    }`}
                  >
                    <span className={`size-2 shrink-0 rounded-full ${toneDot[sum.tone]}`} aria-hidden="true" />
                    <span className="mono">{g.domain}</span>
                    <span className="num text-[12px] text-muted">{g.members.filter((m) => m.in_dns).length}/{g.members.length}</span>
                  </button>
                );
              })}
            </div>
          )}

          {activeGroup && (
            <GroupView
              group={activeGroup}
              apps={apps ?? []}
              onAddMember={() => {
                setDone("");
                setAddModalDomain(activeGroup.domain);
              }}
              onRemoveMember={(member) => {
                setDone("");
                setRemoving({ domain: activeGroup.domain, member });
              }}
            />
          )}
        </div>
      )}

      <AddMemberModal
        open={addModalDomain !== null}
        lockedDomain={addModalDomain || ""}
        groups={list}
        apps={apps ?? []}
        onClose={() => setAddModalDomain(null)}
        onAdded={async (domain, msg) => {
          setDone(msg);
          pickDomain(domain);
          await mutate();
        }}
      />

      <Confirm
        open={!!removing}
        onClose={() => setRemoving(null)}
        title={`Remover ${removing?.member.app ?? ""} do balanceamento?`}
        confirmLabel="Remover membro"
        onConfirm={async () => {
          if (!removing) return;
          const res = await lbRemoveMember(removing.domain, removing.member.app);
          setDone(res.message || `${removing.member.app} removido do balanceamento de ${removing.domain}.`);
          await mutate();
        }}
      >
        <p>
          O IP de <strong>{removing?.member.node}</strong> (<code className="mono">{removing?.member.public_ip || "sem IP"}</code>) sai do endereço do domínio{" "}
          <strong className="mono">{removing?.domain}</strong> e o servidor deixa de responder por ele.
        </p>
        <p className="text-[13px] text-muted">O serviço em si não é apagado e continua rodando normalmente.</p>
      </Confirm>
    </div>
  );
}

function GroupView({
  group,
  apps,
  onAddMember,
  onRemoveMember,
}: {
  group: LBGroupStatus;
  apps: AppInfo[];
  onAddMember: () => void;
  onRemoveMember: (m: LBMemberStatus) => void;
}) {
  const sum = groupSummary(group);
  const memberIPs = new Set(group.members.map((m) => m.public_ip).filter(Boolean));
  const ipToNode = new Map(group.members.filter((m) => m.public_ip).map((m) => [m.public_ip!, m.node]));
  const foreignIPs = (group.dns_records ?? []).filter((ip) => !memberIPs.has(ip));
  const healthyIPs = group.members.filter((m) => m.in_dns && m.public_ip).map((m) => m.public_ip!);
  const leaderApp = apps.find((a) => a.name === group.leader);

  return (
    <div className="flex flex-col gap-6" aria-live="polite">
      {/* 1. Hand-crafted SVG Traffic Path Diagram */}
      <section className="rounded-[14px] border border-border bg-surface p-4 sm:p-5">
        <div className="mb-4 flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
              <h2 className="mono truncate text-[18px] leading-[26px] font-semibold text-foreground">{group.domain}</h2>
              <span className={`text-[13px] font-medium ${toneText[sum.tone]}`}>{sum.text}</span>
            </div>
            <p className="mt-0.5 text-[13px] text-muted">
              Os visitantes chegam direto aos servidores listados abaixo; o servidor principal só atualiza o DNS e verifica a saúde.
            </p>
          </div>
          <a
            href={`https://${group.domain}`}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center gap-1 text-[13px] font-semibold text-accent no-underline hover:underline"
          >
            Abrir site
            <ArrowUpRight className="size-3.5" aria-hidden="true" />
          </a>
        </div>

        <TrafficDiagram group={group} />

        <p className="mt-3 text-[12.5px] text-muted">
          A checagem acontece a cada 30 segundos: 3 falhas seguidas retiram o servidor do DNS e 2 respostas certas colocam de volta. O último servidor saudável nunca é retirado.
        </p>
      </section>

      {/* 2. Members table/list */}
      <Section
        title="Servidores neste domínio"
        help="Cada servidor atende o domínio diretamente com seu próprio HTTPS. O serviço principal só pode sair quando não houver mais clones no grupo."
        action={
          <Button size="sm" variant="secondary" onPress={onAddMember}>
            <Plus className="size-4" />
            Adicionar servidor
          </Button>
        }
      >
        <ul className="-my-1 divide-y divide-separator" aria-label={`Membros de ${group.domain}`}>
          {group.members.map((m) => {
            const h = memberHealth(m);
            const checked = m.last_check && new Date(m.last_check).getFullYear() > 2000;
            const lockedLeader = m.leader && group.members.length > 1;
            return (
              <li key={m.app} className="flex flex-col gap-2 py-3.5 first:pt-1 last:pb-1">
                <div className="flex flex-wrap items-start justify-between gap-3">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                      <a href={`/apps/${encodeURIComponent(m.app)}/`} className="font-semibold text-foreground no-underline hover:text-accent">
                        {m.app}
                      </a>
                      <span className="rounded-full border border-border px-2 py-px text-[11.5px] font-medium text-muted">
                        {m.leader ? "Principal" : "Clone"}
                      </span>
                      <HealthBadge m={m} />
                    </div>
                    <p className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[13px] text-muted">
                      <span>Servidor: <strong className="font-medium text-foreground">{m.node}</strong></span>
                      <span className="mono">{m.public_ip || "sem IP público"}</span>
                      <span className="num">
                        {checked ? `Última checagem ${ago(m.last_check)}` : "Aguardando checagem"}
                      </span>
                      {m.consecutive_failures > 0 && (
                        <span className="num text-warning">
                          {m.consecutive_failures} {m.consecutive_failures === 1 ? "falha seguida" : "falhas seguidas"}
                        </span>
                      )}
                    </p>
                  </div>

                  <Button
                    size="sm"
                    variant="ghost"
                    className="text-danger"
                    isDisabled={lockedLeader}
                    onPress={() => onRemoveMember(m)}
                    aria-label={`Remover ${m.app} do balanceamento`}
                  >
                    <Trash2 className="size-3.5" />
                    Remover
                  </Button>
                </div>

                {lockedLeader && (
                  <p className="text-[12.5px] text-muted">Remova os clones antes de retirar o serviço principal do balanceamento.</p>
                )}

                {m.last_error && (
                  <p className={`rounded-[10px] bg-surface-secondary px-3 py-2 text-[12.5px] ${h === "out" ? "text-danger" : "text-warning"}`}>
                    Último erro: {m.last_error}
                  </p>
                )}
              </li>
            );
          })}
        </ul>
        {leaderApp && (
          <p className="mt-4 border-t border-separator pt-3 text-[13px] text-muted">
            Precisa de mais uma cópia em outro servidor?{" "}
            <a href={`/apps/${encodeURIComponent(leaderApp.name)}/`} className="inline-flex items-center gap-1 font-semibold text-accent no-underline hover:underline">
              Criar clone em {leaderApp.name}
              <ArrowRight className="size-3.5" aria-hidden="true" />
            </a>
          </p>
        )}
      </Section>

      {/* 3. Live DNS A records */}
      <Section
        title="Endereços publicados no DNS"
        help="Mostra os IPs que o endereço do domínio responde agora no provedor de DNS, com cache curto de 120 segundos."
      >
        <div className="flex flex-col gap-4">
          {group.dns_error && <FormError message={group.dns_error} />}

          {group.dns_configured ? (
            group.dns_records && group.dns_records.length > 0 ? (
              <ul className="flex flex-wrap gap-2" aria-label="IPs atuais no DNS">
                {group.dns_records.map((ip) => {
                  const node = ipToNode.get(ip);
                  return (
                    <li
                      key={ip}
                      className={`inline-flex items-center gap-2 rounded-[10px] border px-3 py-1.5 text-[13px] ${
                        node ? "border-border bg-surface-secondary" : "border-warning/50 bg-surface-secondary"
                      }`}
                    >
                      <Globe className={`size-3.5 shrink-0 ${node ? "text-success" : "text-warning"}`} aria-hidden="true" />
                      <code className="mono font-medium text-foreground">{ip}</code>
                      <span className="text-[12px] text-muted">{node ?? "fora do painel"}</span>
                    </li>
                  );
                })}
              </ul>
            ) : (
              <p className="text-[13px] text-muted">Nenhum endereço encontrado no DNS para {group.domain} agora.</p>
            )
          ) : (
            <div className="flex flex-col gap-3">
              <p className="text-[13px] text-muted">
                A atualização automática de DNS não está configurada. Configure a Cloudflare em{" "}
                <Link href="/settings/" className="font-semibold text-accent no-underline hover:underline">
                  Configurações
                </Link>{" "}
                ou aponte o domínio manualmente para estes IPs:
              </p>
              {healthyIPs.length > 0 && <CopyBox value={healthyIPs.join("\n")} label="Copiar IPs" />}
            </div>
          )}

          {foreignIPs.length > 0 && (
            <Alert status="warning">
              <Alert.Indicator />
              <Alert.Content>
                <Alert.Title>Há IPs no DNS que o painel não controla</Alert.Title>
                <Alert.Description>
                  O endereço do domínio também aponta para{" "}
                  <code className="mono">{foreignIPs.join(", ")}</code>. O painel não remove IPs desconhecidos e esses endereços continuam recebendo visitas fora da checagem de saúde.
                </Alert.Description>
              </Alert.Content>
            </Alert>
          )}
        </div>
      </Section>
    </div>
  );
}

function EmptyBalancing({
  eligibleLeaders,
  onStart,
}: {
  eligibleLeaders: AppInfo[];
  onStart: (domain: string) => void;
}) {
  return (
    <div className="flex flex-col gap-6">
      <section className="flex flex-col gap-5 rounded-[14px] border border-border bg-surface p-5 sm:p-6">
        <div className="max-w-[640px]">
          <h2 className="text-[20px] leading-[28px] font-semibold">Nenhum domínio com balanceamento ainda</h2>
          <p className="mt-1 text-muted">
            Quando um site precisa aguentar mais visitas ou continuar no ar se um servidor cair, você espalha cópias por servidores diferentes e o DNS divide o tráfego entre eles.
          </p>
        </div>

        <EmptyTrafficPreview />

        <ol className="grid gap-3 border-t border-separator pt-5 sm:grid-cols-3">
          <li className="flex flex-col gap-1 rounded-[10px] bg-surface-secondary p-3.5">
            <span className="text-[13px] font-semibold text-foreground">1. Ative a entrada direta</span>
            <span className="text-[13px] text-muted">Na página do serviço, troque Entrada do tráfego para Direto no servidor da app.</span>
          </li>
          <li className="flex flex-col gap-1 rounded-[10px] bg-surface-secondary p-3.5">
            <span className="text-[13px] font-semibold text-foreground">2. Crie um clone</span>
            <span className="text-[13px] text-muted">Clone o serviço para outro servidor usando a imagem pronta, sem reconstruir.</span>
          </li>
          <li className="flex flex-col gap-1 rounded-[10px] bg-surface-secondary p-3.5">
            <span className="text-[13px] font-semibold text-foreground">3. Ligue o balanceamento</span>
            <span className="text-[13px] text-muted">Adicione os servidores aqui: o painel publica os IPs no DNS e monitora a saúde.</span>
          </li>
        </ol>

        {eligibleLeaders.length > 0 ? (
          <div className="flex flex-wrap items-center gap-3">
            <Button onPress={() => onStart(eligibleLeaders[0].domain)}>
              <Plus className="size-4" />
              Iniciar com {eligibleLeaders[0].domain}
            </Button>
            <span className="text-[13px] text-muted">
              {eligibleLeaders.length === 1
                ? "1 serviço pronto com entrada direta."
                : `${eligibleLeaders.length} serviços prontos com entrada direta.`}
            </span>
          </div>
        ) : (
          <p className="text-[13px] text-muted">
            Ainda não há serviço em outro servidor com entrada direta ligada. Abra um serviço em{" "}
            <Link href="/" className="font-semibold text-accent no-underline hover:underline">
              Projetos
            </Link>{" "}
            para ativar a entrada direta.
          </p>
        )}
      </section>
    </div>
  );
}

function AddMemberModal({
  open,
  lockedDomain,
  groups,
  apps,
  onClose,
  onAdded,
}: {
  open: boolean;
  lockedDomain: string;
  groups: LBGroupStatus[];
  apps: AppInfo[];
  onClose: () => void;
  onAdded: (domain: string, msg: string) => Promise<void>;
}) {
  // Domains that can receive a member: existing groups + leaders with domain and edge=node.
  const leaders = useMemo(
    () => apps.filter((a) => !!a.domain && !a.cloned_from && isEdgeOnNode(a)),
    [apps],
  );
  const domainOptions = useMemo(() => {
    const map = new Map<string, { domain: string; leader: string }>();
    for (const g of groups) map.set(g.domain, { domain: g.domain, leader: g.leader });
    for (const l of leaders) {
      if (!map.has(l.domain)) map.set(l.domain, { domain: l.domain, leader: l.name });
    }
    return [...map.values()];
  }, [groups, leaders]);

  const [domain, setDomain] = useState(lockedDomain);
  const [appName, setAppName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const activeDomain = lockedDomain || (domainOptions.some((d) => d.domain === domain) ? domain : domainOptions[0]?.domain ?? "");
  const chosenLeader = domainOptions.find((d) => d.domain === activeDomain)?.leader ?? "";
  const existingGroup = groups.find((g) => g.domain === activeDomain);
  const alreadyInGroup = new Set(existingGroup?.members.map((m) => m.app) ?? []);
  const usedNodes = new Set(existingGroup?.members.map((m) => m.node) ?? []);

  // Candidates: the leader itself (if not yet in the group) or any clone of the leader on another server with edge=node.
  const candidates = useMemo(() => {
    if (!chosenLeader) return [];
    return apps
      .filter((a) => (a.name === chosenLeader || a.cloned_from === chosenLeader) && !alreadyInGroup.has(a.name))
      .map((a) => {
        const edgeOk = isEdgeOnNode(a);
        const sameServer = !!a.node && usedNodes.has(a.node);
        let hint = a.node ? `servidor ${a.node}` : "este servidor";
        let disabled = false;
        if (!edgeOk) {
          hint = "ative entrada direta em outro servidor";
          disabled = true;
        } else if (sameServer) {
          hint = `o servidor ${a.node} já está no grupo`;
          disabled = true;
        }
        return { app: a, hint, disabled };
      });
  }, [apps, chosenLeader, alreadyInGroup, usedNodes]);

  const validApp = candidates.some((c) => c.app.name === appName && !c.disabled)
    ? appName
    : candidates.find((c) => !c.disabled)?.app.name ?? "";

  useEffect(() => {
    if (!open) return;
    setDomain(lockedDomain || domainOptions[0]?.domain || "");
    setAppName("");
    setError("");
  }, [open, lockedDomain, domainOptions]);

  const close = () => {
    if (busy) return;
    onClose();
  };

  const submit = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!activeDomain || !validApp) return;
    setBusy(true);
    setError("");
    try {
      const res = await lbAddMember(activeDomain, validApp);
      onClose();
      await onAdded(activeDomain, res.message || `${validApp} adicionado ao balanceamento de ${activeDomain}.`);
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal.Backdrop isOpen={open} onOpenChange={(o) => !o && close()}>
      <Modal.Container scroll="outside">
        <Modal.Dialog className="sm:max-w-[480px]">
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Icon className="bg-accent-soft text-accent-soft-foreground">
              <Globe className="size-5" />
            </Modal.Icon>
            <Modal.Heading>{lockedDomain ? `Adicionar servidor a ${lockedDomain}` : "Adicionar ao balanceamento"}</Modal.Heading>
            <p className="text-[13px] text-muted">
              Escolha o domínio e o serviço ou clone que vai ajudar a atender as visitas.
            </p>
          </Modal.Header>
          <Modal.Body className="p-1">
            {domainOptions.length === 0 ? (
              <div className="flex flex-col gap-3 text-[13.5px] text-muted">
                <p>
                  Para iniciar o balanceamento, o serviço principal precisa rodar em outro servidor e estar com{" "}
                  <strong className="text-foreground">Entrada do tráfego: Direto no servidor da app</strong>.
                </p>
                <Link href="/" className="font-semibold text-accent no-underline hover:underline" onClick={close}>
                  Escolher um serviço em Projetos
                </Link>
              </div>
            ) : (
              <form id="lb-add-member" className="flex flex-col gap-4" onSubmit={submit}>
                <FormError message={error} />

                {!lockedDomain && (
                  <Select aria-label="Domínio" value={activeDomain} onChange={(v) => setDomain(String(v))}>
                    <Label>Domínio</Label>
                    <Select.Trigger>
                      <Select.Value />
                      <Select.Indicator />
                    </Select.Trigger>
                    <Select.Popover>
                      <ListBox>
                        {domainOptions.map((d) => (
                          <ListBox.Item key={d.domain} id={d.domain} textValue={d.domain}>
                            <span className="mono">{d.domain}</span>
                            <span className="ml-2 text-[12px] text-muted">{d.leader}</span>
                            <ListBox.ItemIndicator />
                          </ListBox.Item>
                        ))}
                      </ListBox>
                    </Select.Popover>
                  </Select>
                )}

                {candidates.length === 0 ? (
                  <div className="flex flex-col gap-2 rounded-[10px] bg-surface-secondary p-3.5 text-[13px] text-muted">
                    <p>Não há nenhum clone livre de {chosenLeader} para adicionar a este domínio.</p>
                    <a
                      href={`/apps/${encodeURIComponent(chosenLeader)}/`}
                      className="font-semibold text-accent no-underline hover:underline"
                    >
                      Criar um clone em {chosenLeader}
                    </a>
                  </div>
                ) : (
                  <Select aria-label="Serviço ou clone" value={validApp} onChange={(v) => setAppName(String(v))}>
                    <Label>Serviço ou clone</Label>
                    <Select.Trigger>
                      <Select.Value />
                      <Select.Indicator />
                    </Select.Trigger>
                    <Select.Popover>
                      <ListBox>
                        {candidates.map((c) => (
                          <ListBox.Item key={c.app.name} id={c.app.name} textValue={c.app.name} isDisabled={c.disabled}>
                            <span>{c.app.name}</span>
                            <span className="ml-2 text-[12px] text-muted">{c.hint}</span>
                            <ListBox.ItemIndicator />
                          </ListBox.Item>
                        ))}
                      </ListBox>
                    </Select.Popover>
                  </Select>
                )}

                <p className="text-[12.5px] text-muted">
                  O painel configura o servidor de destino, atualiza os IPs no DNS e emite o certificado HTTPS lá. Pode levar alguns instantes.
                </p>

                {busy && (
                  <p className="text-[13px] text-muted" role="status" aria-live="polite">
                    Configurando servidor, DNS e certificado HTTPS…
                  </p>
                )}
              </form>
            )}
          </Modal.Body>
          <Modal.Footer className="flex-wrap">
            <Button variant="ghost" onPress={close} isDisabled={busy}>
              Cancelar
            </Button>
            {domainOptions.length > 0 && (
              <Button type="submit" form="lb-add-member" isPending={busy} isDisabled={!validApp}>
                {({ isPending }) => (
                  <>
                    {isPending && <Spinner size="sm" color="current" />}
                    {isPending ? "Adicionando…" : "Adicionar ao grupo"}
                  </>
                )}
              </Button>
            )}
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}

function BalancingSkeleton() {
  return (
    <div className="flex flex-col gap-6" aria-busy="true" aria-label="Carregando balanceamento">
      <Skeleton className="h-72 rounded-[14px]" />
      <Skeleton className="h-44 rounded-[14px]" />
      <Skeleton className="h-28 rounded-[14px]" />
    </div>
  );
}
