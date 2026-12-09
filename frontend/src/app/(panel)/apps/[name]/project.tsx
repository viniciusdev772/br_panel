"use client";

import { Skeleton, Tabs } from "@heroui/react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { useEffect, useRef, useState } from "react";
import useSWR from "swr";
import { DeployProgress } from "@/components/deploy-progress";
import { ServiceBack } from "@/components/project-select";
import { Status, appStatus } from "@/components/status";
import { ApiError, getJSON } from "@/lib/api";
import { useLive } from "@/lib/live";
import type { AppDetail } from "@/lib/types";
import { Manage, OpenSite } from "./header";
import { DomainsTab } from "./domains";
import { EnvTab } from "./env";
import { FilesTab } from "./files";
import { LogsTab } from "./logs";
import { MailTab } from "./mail";
import { Overview } from "./overview";
import { ReleasesTab } from "./releases";
import { UsageCharts } from "./usage";
import { ScreenTab } from "./screen";
import { SettingsTab } from "./settings";

// The project page of the new interface: header, publication progress (while it runs or after it
// failed) and the tabs. Everything comes from GET /api/v1/apps/{name}; changes go through the same
// routes the classic page posts to.

const tabs = [
  ["geral", "Visão geral"],
  ["monitoramento", "Monitoramento"],
  ["publicacoes", "Publicações"],
  ["variaveis", "Variáveis"],
  ["dominios", "Domínios"],
  ["arquivos", "Arquivos"],
  ["logs", "Logs"],
  ["configuracoes", "Configurações"],
] as const;

// Only apps made from the mail server template get the "E-mail" tab, right after the overview.
const mailTab = ["email", "E-mail"] as const;
// Emulators and remote desktops (app.screen) get the "Tela" tab, right after the overview.
const screenTab = ["tela", "Tela"] as const;
const tabIds: string[] = [...tabs.map((t) => t[0]), mailTab[0], screenTab[0]];

export function Project() {
  const path = usePathname();
  const name = decodeURIComponent(path.split("/").filter(Boolean)[1] ?? "");
  const valid = /^[a-z][a-z0-9-]{1,31}$/.test(name);
  const { data: app, error, mutate } = useSWR(valid ? `/api/v1/apps/${encodeURIComponent(name)}` : null, getJSON<AppDetail>, { refreshInterval: 10000 });
  const { overview } = useLive();
  const [tab, setTab] = useState("geral");
  const [placed, setPlaced] = useState("");

  // "Vai rodar em servidor X…": left by the new-project wizard when the server was chosen by the panel.
  useEffect(() => {
    try {
      const k = `brp-placed:${name}`;
      const m = sessionStorage.getItem(k);
      if (m) {
        setPlaced(m);
        sessionStorage.removeItem(k);
      }
    } catch {
      // storage blocked
    }
  }, [name]);

  // The address may carry the tab (#variaveis): the Início links and the classic page use it.
  useEffect(() => {
    const fromHash = () => {
      const h = window.location.hash.replace("#", "");
      if (tabIds.includes(h)) setTab(h);
    };
    fromHash();
    window.addEventListener("hashchange", fromHash);
    return () => window.removeEventListener("hashchange", fromHash);
  }, []);
  const pick = (key: string) => {
    setTab(key);
    window.history.replaceState(null, "", `#${key}`);
  };

  // The progress block stays after a publication that was seen running, to show how it ended.
  const sawDeploy = useRef(false);
  if (app?.deploying) sawDeploy.current = true;

  if (!valid || (error instanceof ApiError && error.status === 404)) {
    return (
      <div className="max-w-[640px]">
        <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Serviço não encontrado</h1>
        <p className="mt-2 text-muted">
          Não há um serviço chamado <code>{name || "—"}</code> neste painel.{" "}
          <Link href="/" className="font-semibold text-accent no-underline hover:underline">
            Voltar ao início
          </Link>
        </p>
      </div>
    );
  }

  const live = overview?.res[name];
  const status = app ? appStatus(live?.status ?? app.status, live?.state ?? app.state, app.node ?? "") : null;
  const showProgress = !!app && (app.status !== "deployed" || sawDeploy.current);

  return (
    <div className="mx-auto flex w-full max-w-[960px] flex-col gap-6">
      <ServiceBack project={app?.project} href="/" label="Projetos" />

      <header className="flex flex-wrap items-start justify-between gap-x-6 gap-y-4">
        <div className="min-w-0">
          <h1 className="truncate text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">{name}</h1>
          {app && status ? (
            <div className="mt-1 flex flex-col gap-1">
              <p className="flex flex-wrap items-center gap-x-4 gap-y-1">
                <Status view={status} />
                {app.address ? (
                  <a href={app.address} target="_blank" rel="noopener noreferrer" className="truncate text-[13px] font-medium text-accent no-underline hover:underline">
                    {app.domain}
                  </a>
                ) : (
                  <span className="text-[13px] text-muted">Sem endereço próprio</span>
                )}
              </p>
              <p className="text-[13px] text-muted">
                {app.node ? `Servidor: ${app.node}` : "Este servidor"}
                {app.runtime === "docker" ? " · contêiner" : ""}
                {app.edge === "node" && app.node ? " · entrada direta" : ""}
                {app.cloned_from ? (
                  <>
                    {" · clone de "}
                    <a href={`/apps/${encodeURIComponent(app.cloned_from)}/`} className="font-medium text-accent no-underline hover:underline">
                      {app.cloned_from}
                    </a>
                  </>
                ) : null}
              </p>
              {app.node && (live?.state ?? app.state) === "unknown" && (
                <p className="max-w-[560px] text-[13px] text-muted">
                  O painel não consegue falar com o servidor {app.node} agora e volta sozinho quando ele responder. O serviço provavelmente continua rodando lá. Causas comuns: o servidor está sem memória (um emulador ou outro serviço usando tudo: veja a memória em Servidores), desligado ou sem internet. Se não voltar em alguns minutos, reinicie o agente no servidor com <code>systemctl restart brpanel-agent</code>.
                </p>
              )}
            </div>
          ) : (
            <Skeleton className="mt-2 h-5 w-48 rounded-md" />
          )}
        </div>
        {app && (
          <div className="flex flex-wrap items-center gap-2">
            <OpenSite app={app} onTab={pick} />
            <Manage app={app} onDone={() => void mutate()} />
          </div>
        )}
      </header>

      {error && !(error instanceof ApiError && error.status === 404) ? (
        <p className="text-danger">Não foi possível carregar o serviço. Recarregue a página.</p>
      ) : !app ? (
        <Skeleton className="h-72 rounded-[14px]" />
      ) : (
        <>
          {placed && <p className="rounded-[10px] bg-surface-secondary p-3 text-[13px]" role="status">{placed}</p>}
          {showProgress && <DeployProgress app={app} onChange={() => void mutate()} />}

          <Tabs selectedKey={tab} onSelectionChange={(k) => pick(String(k))}>
            <Tabs.ListContainer className="overflow-x-auto">
              <Tabs.List aria-label="Seções do serviço">
                {(app.template === "stalwart" ? [tabs[0], mailTab, ...tabs.slice(1)] : app.screen ? [tabs[0], screenTab, ...tabs.slice(1)] : tabs).map(([id, label]) => (
                  <Tabs.Tab key={id} id={id} className="whitespace-nowrap">
                    {label}
                    {id === "variaveis" && app.missing_env && app.missing_env.length > 0 && <span className="ml-1.5 size-1.5 rounded-full bg-warning" aria-label="faltam variáveis" />}
                    <Tabs.Indicator />
                  </Tabs.Tab>
                ))}
              </Tabs.List>
            </Tabs.ListContainer>
            <Tabs.Panel className="pt-6" id="geral">
              <Overview app={app} live={live} res={overview?.res} onTab={pick} refresh={() => mutate()} />
            </Tabs.Panel>
            <Tabs.Panel className="pt-6" id="monitoramento">
              <UsageCharts name={app.name} />
            </Tabs.Panel>
            {app.screen && (
              <Tabs.Panel className="pt-6" id="tela">
                <ScreenTab app={app} />
              </Tabs.Panel>
            )}
            {app.template === "stalwart" && (
              <Tabs.Panel className="pt-6" id="email">
                <MailTab app={app} />
              </Tabs.Panel>
            )}
            <Tabs.Panel className="pt-6" id="publicacoes">
              <ReleasesTab app={app} refresh={() => mutate()} />
            </Tabs.Panel>
            <Tabs.Panel className="pt-6" id="variaveis">
              <EnvTab app={app} refresh={() => mutate()} />
            </Tabs.Panel>
            <Tabs.Panel className="pt-6" id="dominios">
              <DomainsTab app={app} refresh={() => mutate()} />
            </Tabs.Panel>
            <Tabs.Panel className="pt-6" id="arquivos">
              <FilesTab app={app} refresh={() => mutate()} />
            </Tabs.Panel>
            <Tabs.Panel className="pt-6" id="logs">
              <LogsTab app={app} />
            </Tabs.Panel>
            <Tabs.Panel className="pt-6" id="configuracoes">
              <SettingsTab app={app} refresh={() => mutate()} />
            </Tabs.Panel>
          </Tabs>
        </>
      )}
    </div>
  );
}
