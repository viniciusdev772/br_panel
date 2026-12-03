"use client";

import { Button, Kbd, Modal, useOverlayState } from "@heroui/react";
import { Database, House, LayoutTemplate, Plus, Search, Server, Settings, Sparkles, Rocket, type LucideIcon } from "lucide-react";
import { useRouter } from "next/navigation";
import { useEffect, useId, useMemo, useRef, useState } from "react";
import useSWR from "swr";
import { getJSON } from "@/lib/api";
import type { AppInfo, DBInfo } from "@/lib/types";
import { OPEN_ASSISTANT } from "./assistant";

/** Dispatch this event on window to open the palette (the button of the header does). */
export const OPEN_PALETTE = "brpanel:palette";

type Entry = {
  id: string;
  group: string;
  label: string;
  hint?: string;
  icon: LucideIcon;
  /** Address to open. "/app/..." pages of the new interface go through the router when `soft`. */
  href?: string;
  soft?: boolean;
  run?: () => void;
};

const norm = (s: string) => s.normalize("NFD").replace(/\p{M}/gu, "").toLowerCase();

// Where a project and a database open. While the resource pages are not in the new interface yet,
// point these at the classic ones ("/apps/", "/databases/").
const PAGES = { apps: "/app/apps/", databases: "/app/databases/" };

type ServersDoc = { servers: { name: string; local: boolean }[] };

/** CommandPalette is the Ctrl+K / ⌘K search: projects, databases, servers and the fixed places. Mount it once. */
export function CommandPalette() {
  const state = useOverlayState();
  const { isOpen, open, toggle } = state;
  const router = useRouter();
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const listId = useId();
  const list = useRef<HTMLUListElement>(null);

  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "k") {
        e.preventDefault();
        toggle();
      }
    };
    window.addEventListener("keydown", key);
    window.addEventListener(OPEN_PALETTE, open);
    return () => {
      window.removeEventListener("keydown", key);
      window.removeEventListener(OPEN_PALETTE, open);
    };
  }, [open, toggle]);

  // Only fetch while it is open; the lists are the same ones the home screen keeps warm.
  const apps = useSWR(isOpen ? "/api/apps" : null, getJSON<AppInfo[]>);
  const dbs = useSWR(isOpen ? "/api/databases" : null, getJSON<DBInfo[]>);
  const servers = useSWR(isOpen ? "/api/v1/servers" : null, getJSON<ServersDoc>);

  const entries = useMemo<Entry[]>(() => {
    const out: Entry[] = [
      { id: "go-home", group: "Ir para", label: "Início", hint: "Seus projetos", icon: House, href: "/app/", soft: true },
      { id: "go-new", group: "Ir para", label: "Novo projeto", hint: "Publicar do GitHub", icon: Plus, href: "/app/new/", soft: true },
      { id: "go-templates", group: "Ir para", label: "Modelos prontos", hint: "n8n, WordPress, Grafana…", icon: LayoutTemplate, href: "/app/templates/", soft: true },
      { id: "go-servers", group: "Ir para", label: "Servidores", icon: Server, href: "/app/servers/", soft: true },
      { id: "go-settings", group: "Ir para", label: "Configurações", icon: Settings, href: "/settings" },
      { id: "assistant", group: "Ir para", label: "Perguntar ao assistente", icon: Sparkles, run: () => window.dispatchEvent(new Event(OPEN_ASSISTANT)) },
    ];
    for (const a of apps.data ?? []) {
      out.push({
        id: `app:${a.name}`,
        group: "Projetos",
        label: a.name,
        hint: a.domain || a.repo.replace(/^https?:\/\/(www\.)?github\.com\//, "").replace(/\.git$/, ""),
        icon: Rocket,
        href: `${PAGES.apps}${encodeURIComponent(a.name)}/`,
      });
    }
    for (const d of dbs.data ?? []) {
      out.push({
        id: `db:${d.name}`,
        group: "Bancos",
        label: d.name,
        hint: d.kind,
        icon: Database,
        href: `${PAGES.databases}${encodeURIComponent(d.name)}/`,
      });
    }
    for (const s of servers.data?.servers ?? []) {
      out.push({ id: `srv:${s.name}`, group: "Servidores", label: s.local ? "Este servidor" : s.name, hint: s.local ? "onde o painel roda" : undefined, icon: Server, href: "/app/servers/", soft: true });
    }
    return out;
  }, [apps.data, dbs.data, servers.data]);

  const shown = useMemo(() => {
    const q = norm(query.trim());
    if (!q) return entries.filter((e) => e.group === "Ir para" || e.group === "Projetos").slice(0, 14);
    const score = (e: Entry) => {
      const l = norm(e.label);
      if (l.startsWith(q)) return 0;
      if (l.includes(q)) return 1;
      return norm(`${e.hint ?? ""} ${e.group}`).includes(q) ? 2 : 3;
    };
    return entries
      .map((e) => [score(e), e] as const)
      .filter(([s]) => s < 3)
      .sort((a, b) => a[0] - b[0])
      .map(([, e]) => e)
      .slice(0, 30);
  }, [entries, query]);

  useEffect(() => setActive(0), [query, isOpen]);
  useEffect(() => {
    if (!isOpen) setQuery("");
  }, [isOpen]);
  useEffect(() => {
    list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
  }, [active, shown]);

  const go = (e: Entry) => {
    state.close();
    if (e.run) return e.run();
    if (!e.href) return;
    if (e.soft && e.href.startsWith("/app/")) router.push(e.href.slice(4));
    else window.location.assign(e.href);
  };

  const onKey = (ev: React.KeyboardEvent) => {
    if (ev.nativeEvent.isComposing) return;
    if (ev.key === "ArrowDown") {
      ev.preventDefault();
      setActive((i) => (shown.length ? (i + 1) % shown.length : 0));
    } else if (ev.key === "ArrowUp") {
      ev.preventDefault();
      setActive((i) => (shown.length ? (i - 1 + shown.length) % shown.length : 0));
    } else if (ev.key === "Home") {
      ev.preventDefault();
      setActive(0);
    } else if (ev.key === "End") {
      ev.preventDefault();
      setActive(Math.max(0, shown.length - 1));
    } else if (ev.key === "Enter" && shown[active]) {
      ev.preventDefault();
      go(shown[active]);
    }
  };

  const optionId = (i: number) => `${listId}-o${i}`;

  return (
    <Modal.Backdrop isOpen={isOpen} onOpenChange={state.setOpen}>
      <Modal.Container placement="top" size="lg">
        <Modal.Dialog aria-label="Buscar no painel" className="overflow-hidden p-0">
          <div className="flex items-center gap-3 border-b border-separator px-4">
            <Search className="size-4 shrink-0 text-muted" aria-hidden="true" />
            <input
              autoFocus
              type="text"
              role="combobox"
              aria-label="Buscar projetos, bancos, servidores e telas"
              aria-expanded="true"
              aria-controls={listId}
              aria-activedescendant={shown.length ? optionId(active) : undefined}
              aria-autocomplete="list"
              autoComplete="off"
              spellCheck={false}
              placeholder="Buscar projetos, bancos, servidores e telas"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={onKey}
              className="h-14 w-full bg-transparent text-[15px] text-foreground outline-none placeholder:text-muted"
            />
          </div>
          <ul ref={list} id={listId} role="listbox" aria-label="Resultados" className="max-h-[min(60dvh,420px)] overflow-y-auto p-2">
            {shown.length === 0 && (
              <li role="presentation" className="px-3 py-8 text-center text-muted">
                Nada encontrado para &quot;{query}&quot;.
              </li>
            )}
            {shown.map((e, i) => {
              const Icon = e.icon;
              const head = i === 0 || shown[i - 1].group !== e.group;
              return (
                <li key={e.id} role="presentation">
                  {head && (
                    <p role="presentation" className="px-3 pt-2 pb-1 text-[12px] font-medium text-muted">
                      {e.group}
                    </p>
                  )}
                  <div
                    id={optionId(i)}
                    role="option"
                    aria-selected={i === active}
                    onMouseMove={() => i !== active && setActive(i)}
                    onClick={() => go(e)}
                    className={`flex cursor-pointer items-center gap-3 rounded-[10px] px-3 py-2.5 ${i === active ? "bg-accent-soft text-accent-soft-foreground" : "text-foreground"}`}
                  >
                    <Icon className="size-4 shrink-0" aria-hidden="true" strokeWidth={1.75} />
                    <span className="min-w-0 flex-1 truncate font-medium">{e.label}</span>
                    {e.hint && <span className="hidden max-w-[40%] truncate text-[13px] text-muted sm:inline">{e.hint}</span>}
                  </div>
                </li>
              );
            })}
          </ul>
          <p className="hidden items-center gap-3 border-t border-separator px-4 py-2 text-[12px] text-muted sm:flex" aria-hidden="true">
            <span>
              <Kbd>↑</Kbd> <Kbd>↓</Kbd> navegar
            </span>
            <span>
              <Kbd>Enter</Kbd> abrir
            </span>
            <span>
              <Kbd>Esc</Kbd> fechar
            </span>
          </p>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}

/** PaletteButton is the visible way to open the palette: it shows the shortcut where there is a keyboard. */
export function PaletteButton({ className }: { className?: string }) {
  const [mac, setMac] = useState(false);
  useEffect(() => setMac(/Mac|iPhone|iPad/.test(navigator.platform)), []);
  return (
    <Button variant="secondary" size="sm" className={className} onPress={() => window.dispatchEvent(new Event(OPEN_PALETTE))} aria-label="Buscar no painel">
      <Search className="size-4" aria-hidden="true" />
      <span className="hidden sm:inline">Buscar</span>
      <span className="hidden text-[12px] text-muted lg:inline" aria-hidden="true">
        {mac ? "⌘K" : "Ctrl K"}
      </span>
    </Button>
  );
}
