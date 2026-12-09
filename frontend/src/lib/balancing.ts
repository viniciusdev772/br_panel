// Edge routing, ready-image clones and DNS load balancing (docs/adr/0011).
// Reads: GET /api/lb, GET /api/lb/{domain}, GET /api/v1/settings.
// Mutations: POST /apps/{name}/clone|test|promote|delete, POST /lb/{domain}/add|remove.

import useSWR from "swr";
import { act, getJSON, postJSON, type Result } from "./api";
import type { CloneTestResult, LBGroupStatus, LBMemberStatus, PanelNetworkInfo } from "./types";

export type EdgeMode = "panel" | "node";
export type MemberHealth = "healthy" | "degraded" | "out";

export const appNameRe = /^[a-z][a-z0-9-]{1,31}$/;
export const appNameHint = "De 2 a 32 letras minúsculas, números e -, começando com letra.";

/** edgeMode normalizes AppInfo.edge ("" or "panel" -> "panel", "node" -> "node"). */
export function edgeMode(edge?: string): EdgeMode {
  return edge === "node" ? "node" : "panel";
}

/** isEdgeOnNode reports whether Nginx and HTTPS live on the app's own remote server. */
export function isEdgeOnNode(app: { edge?: string; node?: string }): boolean {
  return app.edge === "node" && !!app.node;
}

/** suggestCloneName matches deploy.suggestCloneName on the backend: "<src>-<to>", max 32 chars. */
export function suggestCloneName(src: string, toNode: string): string {
  const suffix = toNode && toNode !== "local" ? toNode : "local";
  let name = `${src}-${suffix}`.toLowerCase().replace(/[^a-z0-9-]/g, "-");
  if (name.length > 32) name = name.slice(0, 32).replace(/-+$/, "");
  return name;
}

/** memberHealth classifies one load-balancing member into the three visual states. */
export function memberHealth(m: LBMemberStatus): MemberHealth {
  if (!m.in_dns) return "out";
  if (!m.healthy || m.consecutive_failures > 0) return "degraded";
  return "healthy";
}

/** useLBList keeps all configured DNS load-balancing groups fresh. */
export function useLBList(enabled = true) {
  return useSWR(enabled ? "/api/lb" : null, getJSON<LBGroupStatus[]>, { refreshInterval: 15000 });
}

/** useLBGroup keeps a single DNS load-balancing group fresh. */
export function useLBGroup(domain: string | null) {
  return useSWR(domain ? `/api/lb/${encodeURIComponent(domain)}` : null, getJSON<LBGroupStatus>, { refreshInterval: 10000 });
}

/** usePanelNetwork reads the panel's public IP and Cloudflare DNS availability. */
export function usePanelNetwork(enabled = true) {
  return useSWR(enabled ? "/api/v1/settings" : null, getJSON<PanelNetworkInfo>);
}

/** cloneApp creates a ready-image clone of a Docker app on another server (POST /apps/{name}/clone). */
export function cloneApp(name: string, to: string, cloneName?: string): Promise<Result> {
  const data: Record<string, string> = { to };
  if (cloneName && cloneName.trim()) data.name = cloneName.trim();
  return act(`/apps/${encodeURIComponent(name)}/clone`, data);
}

/** testAppClone probes a clone privately on its own server (POST /apps/{name}/test). */
export function testAppClone(name: string): Promise<CloneTestResult> {
  return postJSON<CloneTestResult>(`/apps/${encodeURIComponent(name)}/test`);
}

/** promoteAppClone transfers the origin's domain(s) to a healthy clone (POST /apps/{name}/promote). */
export function promoteAppClone(name: string): Promise<Result> {
  return act(`/apps/${encodeURIComponent(name)}/promote`);
}

/** discardClone deletes a clone app and its shipped image without touching the origin. */
export function discardClone(name: string): Promise<Result> {
  return act(`/apps/${encodeURIComponent(name)}/delete`);
}

/** lbAddMember adds the leader or one of its clones to the DNS load-balancing group of domain. */
export function lbAddMember(domain: string, app: string): Promise<Result> {
  return act(`/lb/${encodeURIComponent(domain)}/add`, { app });
}

/** lbRemoveMember removes a member from the DNS load-balancing group of domain. */
export function lbRemoveMember(domain: string, app: string): Promise<Result> {
  return act(`/lb/${encodeURIComponent(domain)}/remove`, { app });
}
