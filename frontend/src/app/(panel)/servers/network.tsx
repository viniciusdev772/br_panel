"use client";

import { ShieldAlert, ShieldCheck, ShieldOff } from "lucide-react";
import { ago } from "@/lib/format";
import type { FirewallView, NetServer, WGView } from "./types";

const tunnel: Record<WGView["state"], { text: (age: string) => string; tone: string }> = {
  ok: { text: () => "Conectado", tone: "text-success" },
  stale: { text: (age) => (age ? `Sem sinal ${age}` : "Sem sinal"), tone: "text-warning" },
  never: { text: () => "Nunca conectou", tone: "text-warning" },
  down: { text: () => "Fora do ar", tone: "text-danger" },
};

const valid = (iso?: string) => !!iso && new Date(iso).getFullYear() > 2000;

/** Network is the private network line of a server card: tunnel state, last contact, latency and, in a mesh, the peers. */
export function Network({ s }: { s: NetServer }) {
  const wg = s.wg;
  if (!wg && !s.latency_ms) return null;
  const t = wg ? tunnel[wg.state] : null;
  const age = valid(wg?.handshake) ? ago(wg?.handshake) : "";
  return (
    <div className="flex flex-col gap-2 text-[13px]">
      <p className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="text-muted">Rede privada</span>
        {t && (
          <span className={`font-medium ${t.tone}`}>
            {t.text(age)}
            {wg?.state === "ok" && age ? <span className="font-normal text-muted"> · último contato {age}</span> : null}
          </span>
        )}
        {s.latency_ms ? <span className="text-muted">{s.latency_ms} ms</span> : null}
      </p>
      {wg?.peers && wg.peers.length > 0 && (
        <ul className="flex flex-col gap-1" aria-label="Conexões com os outros servidores">
          {wg.peers.map((p) => (
            <li key={p.name} className="flex flex-wrap items-center justify-between gap-x-3">
              <span>{p.name === "local" ? "Este servidor" : p.name}</span>
              <span className={p.via === "hub" ? "text-warning" : "text-muted"}>
                {p.via === "hub" ? "passa pelo servidor principal" : "direto"}
                {p.state !== "ok" ? ` · ${p.state === "never" ? "nunca conectou" : "sem sinal"}` : ""}
              </span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

/** FirewallBadge is the seal of the automatic firewall, with the detail folded away. */
export function FirewallBadge({ f }: { f?: FirewallView }) {
  if (!f) return null;
  let tone = "text-success";
  let label = "Firewall aplicado";
  let Icon = ShieldCheck;
  if (f.off) {
    tone = "text-muted";
    label = "Firewall desligado";
    Icon = ShieldOff;
  } else if (f.error) {
    tone = "text-danger";
    label = "Firewall com erro";
    Icon = ShieldAlert;
  } else if (f.warning) {
    tone = "text-warning";
    label = "Firewall com aviso";
    Icon = ShieldAlert;
  } else if (!f.applied) {
    tone = "text-muted";
    label = "Firewall ainda não aplicado";
    Icon = ShieldOff;
  }
  const detail = [
    f.off ? "Você desligou o firewall automático em Configurações. Os servidores ficam como estão." : "",
    f.applied && !f.off ? `${f.ports} ${f.ports === 1 ? "porta aberta" : "portas abertas"} na rede privada${f.backend && f.backend !== "none" ? ` (${f.backend}${f.ufw ? ", com ufw" : ""})` : ""}.` : "",
    f.applied && valid(f.at) ? `Aplicado ${ago(f.at)}.` : "",
    f.warning ?? "",
    f.error ?? "",
  ].filter(Boolean);
  return (
    <details className="text-[13px]">
      <summary className={`inline-flex cursor-pointer items-center gap-1.5 font-medium ${tone}`}>
        <Icon className="size-4" aria-hidden="true" />
        {label}
      </summary>
      <div className="mt-1.5 flex flex-col gap-1 text-muted">
        {detail.map((d) => (
          <p key={d}>{d}</p>
        ))}
        {detail.length === 0 && <p>Sem detalhes.</p>}
      </div>
    </details>
  );
}
