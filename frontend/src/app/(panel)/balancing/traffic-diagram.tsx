"use client";

import { useId } from "react";
import { memberHealth, type MemberHealth } from "@/lib/balancing";
import { ago } from "@/lib/format";
import type { LBGroupStatus, LBMemberStatus } from "@/lib/types";

function cut(text: string, max: number): string {
  return text.length > max ? `${text.slice(0, max - 1)}…` : text;
}

function stateLabel(h: MemberHealth): string {
  if (h === "healthy") return "No DNS";
  if (h === "degraded") return "Com falhas";
  return "Fora do DNS";
}

function stateClasses(h: MemberHealth) {
  if (h === "healthy") {
    return {
      card: "lb-card-ok",
      fill: "lb-ok-fill",
      stroke: "lb-ok-stroke",
      soft: "lb-ok-soft",
    };
  }
  if (h === "degraded") {
    return {
      card: "lb-card-warn",
      fill: "lb-warn-fill",
      stroke: "lb-warn-stroke",
      soft: "lb-warn-soft",
    };
  }
  return {
    card: "lb-card-out",
    fill: "lb-out-fill",
    stroke: "lb-out-stroke",
    soft: "lb-out-soft",
  };
}

function subtitleOf(m: LBMemberStatus, h: MemberHealth): string {
  if (h === "out") return m.consecutive_failures > 0 ? `${m.consecutive_failures} falhas seguidas` : "Retirado do endereço";
  if (h === "degraded") return `${m.consecutive_failures || 1} de 3 falhas seguidas`;
  if (m.last_check && new Date(m.last_check).getFullYear() > 2000) return `Checado ${ago(m.last_check)}`;
  return "Aguardando checagem";
}

/**
 * TrafficDiagram draws the live path of visitor traffic in hand-crafted SVG:
 * Visitors -> Domain DNS -> App servers (each with name, public IP and live health pulse),
 * keeping the main panel server visibly outside the traffic path (control plane only).
 * Uses theme tokens and CSS classes only (no inline style attributes) and stops pulses under
 * prefers-reduced-motion.
 */
export function TrafficDiagram({ group }: { group: LBGroupStatus }) {
  const uid = useId().replace(/:/g, "");
  const members = group.members;
  const activeCount = members.filter((m) => m.in_dns).length;

  const ariaSummary = [
    `Caminho do tráfego para ${group.domain}.`,
    `Visitantes acessam o DNS do domínio com ${activeCount} de ${members.length} servidores ativos:`,
    ...members.map((m) => {
      const h = memberHealth(m);
      return `${m.node} (${m.app}, IP ${m.public_ip || "indisponível"}, ${stateLabel(h)})`;
    }),
    "O servidor principal fica fora do caminho do tráfego e apenas atualiza o DNS e verifica a saúde.",
  ].join(" ");

  return (
    <div className="lb-canvas overflow-hidden rounded-[12px] border border-border">
      <DesktopDiagram uid={uid} group={group} activeCount={activeCount} ariaSummary={ariaSummary} />
      <MobileDiagram uid={uid} group={group} activeCount={activeCount} ariaSummary={ariaSummary} />
    </div>
  );
}

function DesktopDiagram({
  uid,
  group,
  activeCount,
  ariaSummary,
}: {
  uid: string;
  group: LBGroupStatus;
  activeCount: number;
  ariaSummary: string;
}) {
  const members = group.members;
  const count = Math.max(members.length, 1);
  const cardH = 76;
  const gap = 16;
  const topPad = 28;
  const stackH = count * cardH + (count - 1) * gap;
  const midY = topPad + stackH / 2;

  const dividerY = topPad + stackH + 30;
  const panelY = dividerY + 24;
  const totalH = panelY + 86;

  // Horizontal coordinates inside viewBox 0..880
  const visitorsX = 24;
  const visitorsW = 152;
  const visitorsRight = visitorsX + visitorsW; // 176

  const dnsX = 258;
  const dnsW = 186;
  const dnsRight = dnsX + dnsW; // 444
  const dnsCenterX = dnsX + dnsW / 2; // 351

  const serverX = 564;
  const serverW = 292;
  const serverCenterX = serverX + serverW / 2; // 710

  const panelW = 266;
  const panelX = dnsCenterX - panelW / 2; // 218
  const panelRight = panelX + panelW; // 484

  const patternId = `lb-dots-d-${uid}`;

  return (
    <svg
      viewBox={`0 0 880 ${totalH}`}
      className="hidden h-auto w-full select-none sm:block"
      role="img"
      aria-label={ariaSummary}
    >
      <defs>
        <pattern id={patternId} width="20" height="20" patternUnits="userSpaceOnUse">
          <circle cx="2" cy="2" r="1" className="lb-dot" />
        </pattern>
      </defs>

      <rect x="0" y="0" width="880" height={totalH} fill={`url(#${patternId})`} />

      {/* 1. Visitors -> DNS connector */}
      <g>
        <line x1={visitorsRight} y1={midY} x2={dnsX - 6} y2={midY} className="lb-accent-stroke" strokeWidth="2" strokeOpacity="0.28" />
        <line
          x1={visitorsRight}
          y1={midY}
          x2={dnsX - 6}
          y2={midY}
          className="lb-accent-stroke lb-flow-fast"
          strokeWidth="2"
          strokeDasharray="6 14"
          strokeLinecap="round"
        />
        <circle cx={visitorsRight} cy={midY} r="3" className="lb-accent-fill" />
        <path d={`M ${dnsX - 10} ${midY - 4} L ${dnsX - 3} ${midY} L ${dnsX - 10} ${midY + 4}`} fill="none" className="lb-accent-stroke" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round" />
        <text x={(visitorsRight + dnsX) / 2} y={midY - 10} textAnchor="middle" fontSize="10.5" fontWeight="600" className="lb-muted">
          HTTPS
        </text>
      </g>

      {/* 2. DNS -> Servers connectors */}
      {members.map((m, i) => {
        const sy = topPad + i * (cardH + gap) + cardH / 2;
        const h = memberHealth(m);
        const cls = stateClasses(h);
        const c1x = dnsRight + 58;
        const c2x = serverX - 58;
        const path = `M ${dnsRight} ${midY} C ${c1x} ${midY}, ${c2x} ${sy}, ${serverX - 6} ${sy}`;
        const mx = (dnsRight + serverX) / 2;
        const my = (midY + sy) / 2;

        return (
          <g key={`link-${m.app}`}>
            {h === "out" ? (
              <>
                <path d={path} fill="none" className={cls.stroke} strokeWidth="1.75" strokeDasharray="4 5" strokeOpacity="0.55" />
                <circle cx={mx} cy={my} r="9" className="lb-card-out" strokeWidth="1.25" />
                <path
                  d={`M ${mx - 3.2} ${my - 3.2} L ${mx + 3.2} ${my + 3.2} M ${mx + 3.2} ${my - 3.2} L ${mx - 3.2} ${my + 3.2}`}
                  fill="none"
                  className={cls.stroke}
                  strokeWidth="1.75"
                  strokeLinecap="round"
                />
              </>
            ) : (
              <>
                <path
                  d={path}
                  fill="none"
                  className={cls.stroke}
                  strokeWidth="2"
                  strokeOpacity={h === "healthy" ? "0.28" : "0.35"}
                  strokeDasharray={h === "degraded" ? "4 4" : undefined}
                />
                <path
                  d={path}
                  fill="none"
                  className={`${cls.stroke} ${h === "healthy" ? "lb-flow-fast" : "lb-flow-slow"}`}
                  strokeWidth="2.2"
                  strokeDasharray={h === "healthy" ? "6 14" : "5 15"}
                  strokeLinecap="round"
                />
                <path
                  d={`M ${serverX - 10} ${sy - 4} L ${serverX - 3} ${sy} L ${serverX - 10} ${sy + 4}`}
                  fill="none"
                  className={cls.stroke}
                  strokeWidth="1.75"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                />
              </>
            )}
            <circle cx={dnsRight} cy={midY} r="3" className="lb-accent-fill" />
            <circle cx={serverX} cy={sy} r="3" className={cls.fill} />
          </g>
        );
      })}

      {/* 3. Station 1: Visitors */}
      <g transform={`translate(${visitorsX}, ${midY - 38})`}>
        <rect x="0" y="0" width={visitorsW} height="76" rx="12" className="lb-card" strokeWidth="1" />
        <circle cx="24" cy="25" r="11" className="lb-accent-soft" />
        {/* Globe icon */}
        <circle cx="24" cy="25" r="6" fill="none" className="lb-accent-stroke" strokeWidth="1.4" />
        <ellipse cx="24" cy="25" rx="2.8" ry="6" fill="none" className="lb-accent-stroke" strokeWidth="1.2" />
        <line x1="18.2" y1="25" x2="29.8" y2="25" className="lb-accent-stroke" strokeWidth="1.2" />
        <text x="42" y="29" fontSize="13.5" fontWeight="600" className="lb-text">
          Visitantes
        </text>
        <text x="14" y="56" fontSize="11" className="lb-mono">
          {cut(group.domain, 19)}
        </text>
      </g>

      {/* 4. Station 2: DNS */}
      <g transform={`translate(${dnsX}, ${midY - 46})`}>
        <rect x="0" y="0" width={dnsW} height="92" rx="12" className="lb-card-accent" strokeWidth="1.25" />
        <circle cx="24" cy="25" r="11" className="lb-accent-soft" />
        {/* Split / routing icon */}
        <path
          d="M 19 25 L 23 25 L 27 21 M 23 25 L 27 29 M 25.5 21 L 28.5 21 L 28.5 24 M 25.5 29 L 28.5 29 L 28.5 26"
          fill="none"
          className="lb-accent-stroke"
          strokeWidth="1.4"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        <text x="42" y="29" fontSize="13.5" fontWeight="600" className="lb-text">
          DNS do domínio
        </text>
        <text x="14" y="52" fontSize="11.5" className="lb-muted">
          Cache 120 s · {activeCount} {activeCount === 1 ? "IP ativo" : "IPs ativos"}
        </text>
        <rect x="14" y="63" width={group.dns_configured ? 96 : 80} height="18" rx="9" className="lb-accent-soft" />
        <text x={14 + (group.dns_configured ? 48 : 40)} y="75.5" textAnchor="middle" fontSize="10.5" fontWeight="600" className="lb-accent-fill">
          {group.dns_configured ? "DNS automático" : "DNS manual"}
        </text>
      </g>

      {/* 5. Station 3: App servers */}
      {members.map((m, i) => {
        const y = topPad + i * (cardH + gap);
        const h = memberHealth(m);
        const cls = stateClasses(h);
        const pillText = stateLabel(h);
        const pillW = h === "healthy" ? 58 : h === "degraded" ? 74 : 78;

        return (
          <g key={m.app} transform={`translate(${serverX}, ${y})`}>
            <rect x="0" y="0" width={serverW} height={cardH} rx="12" className={cls.card} strokeWidth="1.15" />
            <rect x="0" y="12" width="3.5" height={cardH - 24} rx="2" className={cls.fill} />

            {/* Live health indicator dot with gentle pulse */}
            {h !== "out" && <circle cx="20" cy="24" r="4.5" className={`${cls.fill} lb-beacon`} />}
            <circle cx="20" cy="24" r="4.5" className={cls.fill} />

            <text x="33" y="28" fontSize="13.5" fontWeight="600" className="lb-text">
              {cut(m.node || "servidor", 17)}
            </text>

            {/* State pill */}
            <rect x={serverW - pillW - 12} y="13" width={pillW} height="20" rx="10" className={cls.soft} />
            <text x={serverW - pillW / 2 - 12} y="26.5" textAnchor="middle" fontSize="10.5" fontWeight="600" className={cls.fill}>
              {pillText}
            </text>

            {/* App + Public IP */}
            <text x="16" y="48" fontSize="11.5" className="lb-mono">
              {cut(m.public_ip || "sem IP público", 18)}
              {" · "}
              {cut(m.app, 16)}
            </text>

            {/* Role + health check time */}
            <text x="16" y="64" fontSize="11" className="lb-muted">
              {m.leader ? "Principal" : "Clone"}
              {" · "}
              {cut(subtitleOf(m, h), 30)}
            </text>
          </g>
        );
      })}

      {/* 6. Divider separating control plane from traffic path */}
      <line x1="24" y1={dividerY} x2="856" y2={dividerY} className="lb-sep-stroke" strokeWidth="1" strokeDasharray="5 5" />
      <rect x="24" y={dividerY - 10} width="184" height="20" rx="10" className="lb-divider-bg" />
      <text x="116" y={dividerY + 4} textAnchor="middle" fontSize="11" fontWeight="600" className="lb-muted">
        Fora do caminho do tráfego
      </text>

      {/* 7. Control lines from main panel server (NOT carrying visitor traffic) */}
      <g>
        {/* Panel -> DNS */}
        <line
          x1={dnsCenterX}
          y1={panelY}
          x2={dnsCenterX}
          y2={midY + 48}
          className="lb-control-stroke"
          strokeWidth="1.35"
          strokeDasharray="3 4"
        />
        <path
          d={`M ${dnsCenterX - 3.5} ${midY + 53} L ${dnsCenterX} ${midY + 47} L ${dnsCenterX + 3.5} ${midY + 53}`}
          fill="none"
          className="lb-control-stroke"
          strokeWidth="1.35"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        <text x={dnsCenterX + 10} y={panelY - 10} textAnchor="start" fontSize="10.5" className="lb-muted">
          atualiza o DNS
        </text>

        {/* Panel -> Servers health checks */}
        <path
          d={`M ${panelRight} ${panelY + 32} L ${serverCenterX} ${panelY + 32} L ${serverCenterX} ${topPad + stackH + 4}`}
          fill="none"
          className="lb-control-stroke"
          strokeWidth="1.35"
          strokeDasharray="3 4"
        />
        <path
          d={`M ${serverCenterX - 3.5} ${topPad + stackH + 9} L ${serverCenterX} ${topPad + stackH + 3} L ${serverCenterX + 3.5} ${topPad + stackH + 9}`}
          fill="none"
          className="lb-control-stroke"
          strokeWidth="1.35"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        <text x={(panelRight + serverCenterX) / 2} y={panelY + 24} textAnchor="middle" fontSize="10.5" className="lb-muted">
          checa saúde a cada 30 s
        </text>
      </g>

      {/* 8. Main panel server box (outside the path) */}
      <g transform={`translate(${panelX}, ${panelY})`}>
        <rect x="0" y="0" width={panelW} height="64" rx="12" className="lb-card-panel" strokeWidth="1" strokeDasharray="4 3" />
        <circle cx="24" cy="32" r="11" className="lb-accent-soft" />
        {/* Server stack icon */}
        <rect x="18.5" y="26.5" width="11" height="4.5" rx="1.2" fill="none" className="lb-accent-stroke" strokeWidth="1.3" />
        <rect x="18.5" y="33" width="11" height="4.5" rx="1.2" fill="none" className="lb-accent-stroke" strokeWidth="1.3" />
        <text x="44" y="28" fontSize="12.5" fontWeight="600" className="lb-text">
          Servidor principal (painel)
        </text>
        <text x="44" y="45" fontSize="11.5" className="lb-muted">
          Não recebe visitas deste domínio
        </text>
      </g>
    </svg>
  );
}

/** MobileDiagram stacks the same traffic flow vertically so names and IPs stay legible at 360px. */
function MobileDiagram({
  uid,
  group,
  activeCount,
  ariaSummary,
}: {
  uid: string;
  group: LBGroupStatus;
  activeCount: number;
  ariaSummary: string;
}) {
  const members = group.members;
  const cardH = 68;
  const gap = 12;
  const visitorsY = 16;
  const dnsY = 104;
  const serversStartY = 204;
  const serversH = members.length * cardH + Math.max(0, members.length - 1) * gap;
  const dividerY = serversStartY + serversH + 22;
  const panelY = dividerY + 22;
  const totalH = panelY + 76;
  const patternId = `lb-dots-m-${uid}`;

  return (
    <svg
      viewBox={`0 0 340 ${totalH}`}
      className="block h-auto w-full select-none sm:hidden"
      role="img"
      aria-label={ariaSummary}
    >
      <defs>
        <pattern id={patternId} width="18" height="18" patternUnits="userSpaceOnUse">
          <circle cx="2" cy="2" r="1" className="lb-dot" />
        </pattern>
      </defs>
      <rect x="0" y="0" width="340" height={totalH} fill={`url(#${patternId})`} />

      {/* Visitors */}
      <g transform={`translate(16, ${visitorsY})`}>
        <rect x="0" y="0" width="308" height="58" rx="12" className="lb-card" strokeWidth="1" />
        <text x="16" y="25" fontSize="13.5" fontWeight="600" className="lb-text">
          Visitantes
        </text>
        <text x="16" y="44" fontSize="11.5" className="lb-mono">
          {cut(group.domain, 34)}
        </text>
      </g>

      {/* Connector Visitors -> DNS */}
      <line x1="170" y1={visitorsY + 58} x2="170" y2={dnsY - 4} className="lb-accent-stroke" strokeWidth="2" strokeOpacity="0.3" />
      <line x1="170" y1={visitorsY + 58} x2="170" y2={dnsY - 4} className="lb-accent-stroke lb-flow-fast" strokeWidth="2" strokeDasharray="5 12" strokeLinecap="round" />

      {/* DNS */}
      <g transform={`translate(16, ${dnsY})`}>
        <rect x="0" y="0" width="308" height="68" rx="12" className="lb-card-accent" strokeWidth="1.25" />
        <text x="16" y="26" fontSize="13.5" fontWeight="600" className="lb-text">
          DNS do domínio
        </text>
        <text x="16" y="47" fontSize="11.5" className="lb-muted">
          Cache 120 s · {activeCount} de {members.length} {activeCount === 1 ? "IP ativo" : "IPs ativos"} · {group.dns_configured ? "automático" : "manual"}
        </text>
      </g>

      {/* Connector DNS -> servers list */}
      <line x1="170" y1={dnsY + 68} x2="170" y2={serversStartY - 4} className="lb-ok-stroke" strokeWidth="2" strokeOpacity="0.35" />
      <line x1="170" y1={dnsY + 68} x2="170" y2={serversStartY - 4} className="lb-ok-stroke lb-flow-fast" strokeWidth="2" strokeDasharray="5 12" strokeLinecap="round" />

      {/* Server cards */}
      {members.map((m, i) => {
        const y = serversStartY + i * (cardH + gap);
        const h = memberHealth(m);
        const cls = stateClasses(h);
        const pillText = stateLabel(h);
        const pillW = h === "healthy" ? 58 : h === "degraded" ? 74 : 78;
        return (
          <g key={m.app} transform={`translate(16, ${y})`}>
            <rect x="0" y="0" width="308" height={cardH} rx="12" className={cls.card} strokeWidth="1.1" />
            <rect x="0" y="10" width="3.5" height={cardH - 20} rx="2" className={cls.fill} />
            {h !== "out" && <circle cx="20" cy="23" r="4.5" className={`${cls.fill} lb-beacon`} />}
            <circle cx="20" cy="23" r="4.5" className={cls.fill} />
            <text x="32" y="27" fontSize="13.5" fontWeight="600" className="lb-text">
              {cut(m.node || "servidor", 19)}
            </text>
            <rect x={308 - pillW - 12} y="12" width={pillW} height="20" rx="10" className={cls.soft} />
            <text x={308 - pillW / 2 - 12} y="25.5" textAnchor="middle" fontSize="10.5" fontWeight="600" className={cls.fill}>
              {pillText}
            </text>
            <text x="16" y="48" fontSize="11.5" className="lb-mono">
              {cut(m.public_ip || "sem IP", 18)} · {cut(m.app, 18)}
            </text>
          </g>
        );
      })}

      {/* Divider */}
      <line x1="16" y1={dividerY} x2="324" y2={dividerY} className="lb-sep-stroke" strokeWidth="1" strokeDasharray="5 5" />
      <rect x="74" y={dividerY - 10} width="192" height="20" rx="10" className="lb-divider-bg" />
      <text x="170" y={dividerY + 4} textAnchor="middle" fontSize="11" fontWeight="600" className="lb-muted">
        Fora do caminho do tráfego
      </text>

      {/* Main panel server */}
      <g transform={`translate(16, ${panelY})`}>
        <rect x="0" y="0" width="308" height="58" rx="12" className="lb-card-panel" strokeWidth="1" strokeDasharray="4 3" />
        <text x="16" y="25" fontSize="12.5" fontWeight="600" className="lb-text">
          Servidor principal (painel)
        </text>
        <text x="16" y="43" fontSize="11.5" className="lb-muted">
          Só atualiza o DNS e checa a saúde a cada 30 s
        </text>
      </g>
    </svg>
  );
}

/** EmptyTrafficPreview shows a clean schematic example when no load-balancing group exists yet. */
export function EmptyTrafficPreview() {
  const sample: LBGroupStatus = {
    domain: "exemplo.com.br",
    leader: "site",
    created_at: "",
    dns_configured: true,
    members: [
      {
        app: "site",
        node: "servidor-1",
        public_ip: "203.0.113.10",
        leader: true,
        position: 0,
        healthy: true,
        in_dns: true,
        consecutive_failures: 0,
      },
      {
        app: "site-servidor-2",
        node: "servidor-2",
        public_ip: "203.0.113.20",
        leader: false,
        position: 1,
        healthy: true,
        in_dns: true,
        consecutive_failures: 0,
      },
    ],
  };

  return (
    <div className="flex flex-col gap-2">
      <p className="text-[12.5px] font-medium text-muted">Exemplo de como o tráfego circula com dois servidores</p>
      <TrafficDiagram group={sample} />
    </div>
  );
}
