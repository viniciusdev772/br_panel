"use client";

import { mutate as globalMutate } from "swr";
import useSWR from "swr";
import { act, getJSON, type FormValue, type Result } from "@/lib/api";

// GET /api/v1/settings (Go: internal/server/api_settings.go). Secrets never come back: only has_* flags.
export type SettingsView = {
  user: string;
  panel_url: string;
  has_domain: boolean;
  panel_domain: string;
  acme_email: string;
  public_ip: string;
  detected_ip: string;
  app_user: string;
  db_user: string;
  node_version: string;
  nginx_dir: string;
  acme_root: string;
  cert_dir: string;
  unit_dir: string;
  cluster_port: string;
  cluster_port_default: number;
  wg_mode: "star" | "mesh";
  wg_port: string; // "" = the default
  wg_port_default: number;
  wg_firewall: "on" | "off";
  cloudflare: { has_token: boolean; email: string };
  ai: { format: string; base_url: string; model: string; has_key: boolean };
  github: { app_id: string; has_key: boolean; has_webhook_secret: boolean; app_enabled: boolean; webhook_enabled: boolean; install_url?: string };
  checks: { name: string; ok: boolean; optional: boolean; hint: string }[];
  notify: { kinds: string[]; topics: { id: string; label: string; default: boolean }[] };
};

const KEY = "/api/v1/settings";

export function useSettings() {
  return useSWR(KEY, getJSON<SettingsView>);
}

/**
 * saveSettings posts the whole form to POST /settings. That route rewrites every field it reads
 * (an absent domain, e-mail, App ID or Cloudflare e-mail becomes empty), so every non-secret
 * field is sent back with its current value and `over` replaces only the section being edited.
 * Secrets are never sent unless the person typed a new one; an empty secret keeps the stored one.
 * The Go test TestSettingsScreenPostLosesNothing posts exactly this shape.
 */
export async function saveSettings(v: SettingsView, over: Record<string, FormValue> = {}): Promise<Result> {
  const base: Record<string, FormValue> = {
    panel_domain: v.panel_domain,
    acme_email: v.acme_email,
    public_ip: v.public_ip,
    app_user: v.app_user,
    node_version: v.node_version,
    nginx_dir: v.nginx_dir,
    acme_root: v.acme_root,
    cert_dir: v.cert_dir,
    unit_dir: v.unit_dir,
    db_user: v.db_user,
    cluster_port: v.cluster_port,
    cloudflare_email: v.cloudflare.email,
    github_app_id: v.github.app_id,
  };
  const res = await act("/settings", { ...base, ...over });
  await globalMutate(KEY);
  // A new password starts a new session (and a new CSRF token): read it before the next action.
  if (over.new_password) await globalMutate("/api/v1/session");
  return res;
}
