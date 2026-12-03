import type { ServerView } from "@/lib/types";

// What GET /api/v1/servers adds for the private network (internal/server/api_network.go, wgfirewall.go).
export type WGPeer = { name: string; via: "direct" | "hub"; handshake?: string; state: "ok" | "stale" | "never" };
export type WGView = { mode: "star" | "mesh"; state: "ok" | "stale" | "never" | "down"; handshake?: string; peers?: WGPeer[] };
export type FirewallView = { applied: boolean; backend?: "nft" | "iptables" | "none"; ufw?: boolean; ports: number; at?: string; warning?: string; error?: string; off?: boolean };

export type NetServer = ServerView & { latency_ms?: number; wg?: WGView; firewall?: FirewallView };
export type NetServersResponse = { servers: NetServer[]; pending: string[]; port: number; wg_mode?: "star" | "mesh" };

// GET /api/v1/servers/{name}/docker (internal/server/servers_docker.go)
export type ServerDocker = { contact: boolean; present: boolean; version?: string; error?: string };
