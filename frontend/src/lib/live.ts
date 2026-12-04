"use client";

import { useEffect, useState } from "react";

// One Server-Sent Events stream per tab (GET /api/v1/events), instead of polling every few seconds.
// The browser reconnects by itself; the stream is closed while the tab is hidden.

export type Resource = {
  type: "app" | "db";
  state: string; // systemd ActiveState or container state
  status: string; // deploy/provisioning status
  cpu: number | null;
  mem: number | null;
};

export type HostStats = {
  mem_total: number;
  mem_used: number;
  load: [number, number, number];
  uptime: number;
  disk_total: number;
  disk_used: number;
  cpus: number;
  // What the server offers to emulators (sysinfo.Virt); absent when an older agent answered.
  virt?: { arch: string; kvm: boolean; cpu_flag: boolean; in_vm: boolean };
};

export type PanelEvent = {
  ts: string;
  kind: string;
  resource: string;
  message: string;
  level?: "info" | "warn" | "error";
};

export type Overview = {
  host: HostStats;
  res: Record<string, Resource>;
  cache: number;
  events: PanelEvent[] | null;
};

export type LogChunk = { text: string; deploying: boolean; status: string; reset?: boolean };

type Options = { app?: string; onLog?: (chunk: LogChunk) => void };

/** useLive keeps the overview fresh and, with an app name, streams its deploy log. */
export function useLive({ app, onLog }: Options = {}) {
  const [overview, setOverview] = useState<Overview | null>(null);
  const [connected, setConnected] = useState(false);

  useEffect(() => {
    let es: EventSource | null = null;
    const open = () => {
      if (es || document.hidden) return;
      es = new EventSource("/api/v1/events" + (app ? "?app=" + encodeURIComponent(app) : ""));
      es.addEventListener("ready", () => setConnected(true));
      es.addEventListener("overview", (e) => setOverview(JSON.parse((e as MessageEvent).data)));
      es.addEventListener("log", (e) => onLog?.(JSON.parse((e as MessageEvent).data)));
      es.onerror = () => setConnected(false);
    };
    const close = () => {
      es?.close();
      es = null;
    };
    const onVisibility = () => (document.hidden ? close() : open());
    open();
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      document.removeEventListener("visibilitychange", onVisibility);
      close();
    };
    // onLog is intentionally left out: a new callback on each render must not reopen the stream.
  }, [app]); // eslint-disable-line react-hooks/exhaustive-deps

  return { overview, connected };
}
