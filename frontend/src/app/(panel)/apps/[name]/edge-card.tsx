"use client";

import { Alert, Button, Spinner, Switch } from "@heroui/react";
import { ArrowRight, CircleDashed, Globe, Lock, Server } from "lucide-react";
import Link from "next/link";
import { useEffect, useId, useState } from "react";
import useSWR from "swr";
import { Choice, type ChoiceOption } from "@/components/choice";
import { CopyBox } from "@/components/copy-box";
import { FormError } from "@/components/form-error";
import { Done, Section } from "@/components/section";
import { errorText, getJSON } from "@/lib/api";
import { edgeMode, useLBList, usePanelNetwork, type EdgeMode } from "@/lib/balancing";
import type { AppDetail, ServersResponse } from "@/lib/types";
import { saveConfig, serviceAction } from "./config";

/**
 * EdgeCard explains where HTTP/HTTPS traffic enters for this app ("Entrada do tráfego"), shows
 * the public IP the domain points to, and lets the user switch between the main panel server and
 * the app's own remote server (docs/adr/0011).
 */
export function EdgeCard({ app, onTab, refresh }: { app: AppDetail; onTab: (tab: string) => void; refresh: () => unknown }) {
  const headingId = useId();
  const { data: servers } = useSWR("/api/v1/servers", getJSON<ServersResponse>);
  const { data: panelNet } = usePanelNetwork();
  const { data: lbGroups } = useLBList(!!app.domain);

  const saved: EdgeMode = edgeMode(app.edge);
  const [selected, setSelected] = useState<EdgeMode>(saved);
  const [deployNow, setDeployNow] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");

  useEffect(() => {
    setSelected(saved);
  }, [saved]);

  const remote = !!app.node;
  const hasDomain = !!app.domain;
  const canUseNode = remote && hasDomain;

  const panelIP = panelNet?.public_ip || panelNet?.detected_ip || "";
  const appServer = remote ? servers?.servers.find((s) => !s.local && s.name === app.node) : undefined;
  const nodeIP = appServer?.public_ip || "";

  const activeIP = saved === "node" && remote ? nodeIP : panelIP;
  const activeServerLabel = saved === "node" && remote ? app.node : "Servidor principal";
  const nextIP = selected === "node" && remote ? nodeIP : panelIP;

  const lbGroup = hasDomain ? lbGroups?.find((g) => g.domain === app.domain) : undefined;
  const changed = selected !== saved;

  const options: ChoiceOption[] = [
    {
      value: "panel",
      title: "Pelo servidor principal",
      text: "As visitas chegam ao servidor principal e seguem pela rede privada até a aplicação.",
      icon: Server,
      disabled: !!lbGroup && saved === "node",
    },
    {
      value: "node",
      title: "Direto no servidor da app",
      text: !remote
        ? "Disponível quando o serviço roda em outro servidor ligado ao painel."
        : !hasDomain
          ? "Adicione um domínio antes de ativar a entrada direta."
          : `O servidor ${app.node} recebe as visitas e cuida do HTTPS sem passar pelo servidor principal.`,
      icon: Globe,
      recommended: canUseNode,
      disabled: !canUseNode,
    },
  ];

  const save = async () => {
    setBusy(true);
    setError("");
    setDone("");
    try {
      const res = await saveConfig(app, { edge: selected });
      if (deployNow) {
        await serviceAction(app.name, "deploy");
        setDone(
          selected === "node"
            ? "Entrada direta salva. Publicando para apontar o endereço do domínio e emitir o HTTPS."
            : "Entrada pelo servidor principal salva. Publicando para aplicar a mudança.",
        );
      } else {
        setDone(res.message ?? "Entrada do tráfego salva. Publique de novo para aplicar.");
      }
      await refresh();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Section
      title="Entrada do tráfego"
      help="Define qual servidor recebe as visitas do endereço do domínio e emite o certificado HTTPS."
      action={
        lbGroup ? (
          <Link href={`/balancing/?domain=${encodeURIComponent(lbGroup.domain)}`} className="inline-flex items-center gap-1 text-[13px] font-semibold text-accent no-underline hover:underline">
            Ver balanceamento
            <ArrowRight className="size-3.5" aria-hidden="true" />
          </Link>
        ) : undefined
      }
    >
      <div className="flex flex-col gap-5">
        <div className="flex flex-col gap-3 rounded-[10px] bg-surface-secondary p-3.5 sm:p-4">
          <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
            <div className="min-w-0">
              <p className="text-[12.5px] font-medium text-muted">Endereço do domínio</p>
              {hasDomain ? (
                <p className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-1">
                  <span className="mono font-medium text-foreground">{app.domain}</span>
                  {app.auto_address ? (
                    <span className="inline-flex items-center gap-1 text-[12.5px] text-muted">
                      <CircleDashed className="size-3.5" aria-hidden="true" />
                      Endereço temporário (HTTP)
                    </span>
                  ) : app.ssl ? (
                    <span className="inline-flex items-center gap-1 text-[12.5px] font-medium text-success">
                      <Lock className="size-3.5" aria-hidden="true" />
                      HTTPS ativo
                    </span>
                  ) : (
                    <span className="inline-flex items-center gap-1 text-[12.5px] text-warning">
                      <CircleDashed className="size-3.5" aria-hidden="true" />
                      Aguardando HTTPS
                    </span>
                  )}
                </p>
              ) : (
                <p className="mt-0.5 text-[13.5px] text-muted">Este serviço ainda não tem um domínio configurado.</p>
              )}
            </div>
            {!hasDomain && (
              <Button size="sm" variant="secondary" onPress={() => onTab("dominios")}>
                Adicionar domínio
              </Button>
            )}
          </div>

          {hasDomain && (
            <div className="flex flex-col gap-1.5 border-t border-separator pt-3">
              <p className="text-[12.5px] font-medium text-muted">
                IP público para onde o DNS aponta ({activeServerLabel})
              </p>
              {activeIP ? (
                <CopyBox value={activeIP} label="Copiar IP" />
              ) : (
                <p className="text-[13px] text-muted">
                  IP público ainda não detectado para {activeServerLabel}. Confira em{" "}
                  <Link href={saved === "node" ? "/servers/" : "/settings/"} className="font-semibold text-accent no-underline hover:underline">
                    {saved === "node" ? "Servidores" : "Configurações"}
                  </Link>
                  .
                </p>
              )}
            </div>
          )}
        </div>

        <div className="flex flex-col gap-3">
          <p id={headingId} className="text-[13px] font-medium text-muted">
            Por onde o tráfego entra
          </p>
          <Choice name="entrada-trafego" labelledBy={headingId} options={options} value={selected} onChange={(v) => setSelected(v as EdgeMode)} />
        </div>

        {lbGroup && (
          <p className="text-[13px] text-muted">
            Este domínio está no balanceamento com {lbGroup.members.length} {lbGroup.members.length === 1 ? "servidor" : "servidores"}. Para voltar ao servidor principal, remova os membros em{" "}
            <Link href={`/balancing/?domain=${encodeURIComponent(lbGroup.domain)}`} className="font-semibold text-accent no-underline hover:underline">
              Balanceamento
            </Link>
            .
          </p>
        )}

        {selected === "node" && canUseNode && (changed || !app.ssl) && (
          <Alert status="warning">
            <Alert.Indicator />
            <Alert.Content>
              <Alert.Title>O endereço do domínio passa a apontar para {app.node}</Alert.Title>
              <Alert.Description>
                {nextIP ? (
                  <>
                    O DNS passa a apontar para <code className="mono">{nextIP}</code> e a emissão do certificado HTTPS no servidor pode levar alguns minutos.
                  </>
                ) : (
                  "O DNS passa a apontar para o IP público deste servidor e a emissão do certificado HTTPS pode levar alguns minutos."
                )}
              </Alert.Description>
            </Alert.Content>
          </Alert>
        )}

        <FormError message={error} />

        {changed && (
          <div className="flex flex-col gap-3 border-t border-separator pt-4">
            <Switch isSelected={deployNow} onChange={setDeployNow}>
              <Switch.Content>
                <Switch.Control>
                  <Switch.Thumb />
                </Switch.Control>
                Publicar de novo agora para aplicar a mudança
              </Switch.Content>
            </Switch>
            <div className="flex flex-wrap items-center gap-3">
              <Button onPress={save} isPending={busy} isDisabled={app.deploying}>
                {({ isPending }) => (
                  <>
                    {isPending && <Spinner size="sm" color="current" />}
                    {deployNow ? "Salvar e aplicar" : "Salvar entrada"}
                  </>
                )}
              </Button>
              <Button variant="ghost" onPress={() => setSelected(saved)} isDisabled={busy}>
                Cancelar
              </Button>
            </div>
          </div>
        )}

        <Done message={done} />
      </div>
    </Section>
  );
}
