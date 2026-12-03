"use client";

import { Button } from "@heroui/react";
import { ArrowUpRight, Database, House, LayoutTemplate, LogOut, Plus, Server, Settings, Sparkles, type LucideIcon } from "lucide-react";
import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import type { ReactNode } from "react";
import { act } from "@/lib/api";
import { AssistantButton, OPEN_ASSISTANT } from "./assistant";
import { CommandPalette, PaletteButton } from "./command-palette";
import { Logo } from "./logo";
import { ThemeToggle } from "./theme-toggle";

// bottom: also on the phone bar (five slots with "Novo projeto"); the rest stays in Ctrl+K and the desktop bar.
type NavItem = { href: string; label: string; short?: string; icon: LucideIcon; bottom?: boolean };

// Screens join this list as they move to the new interface (docs/adr/0009).
const nav: NavItem[] = [
  { href: "/", label: "Início", icon: House, bottom: true },
  { href: "/databases/", label: "Bancos de dados", short: "Bancos", icon: Database, bottom: true },
  { href: "/servers/", label: "Servidores", icon: Server, bottom: true },
  { href: "/templates/", label: "Modelos prontos", short: "Modelos", icon: LayoutTemplate },
  { href: "/settings/", label: "Configurações", short: "Ajustes", icon: Settings, bottom: true },
];

// Still on the classic pages: plain links, outside /app.
const classic = [{ href: "/", label: "Interface clássica" }];

function active(path: string, href: string) {
  return href === "/" ? path === "/" : path.startsWith(href.replace(/\/$/, ""));
}

/** Shell is the frame of every signed-in screen: side bar on desktop, top and bottom bars on phones. */
export function Shell({ user, children }: { user?: string; children: ReactNode }) {
  const path = usePathname();
  const router = useRouter();

  const logout = async () => {
    try {
      await act("/logout");
    } finally {
      router.replace("/login/");
    }
  };

  return (
    <div className="min-h-dvh lg:grid lg:grid-cols-[240px_1fr]">
      <aside className="sticky top-0 hidden h-dvh flex-col gap-6 border-r border-separator px-4 py-5 lg:flex">
        <Link href="/" className="px-2" aria-label="BR Panel, início">
          <Logo />
        </Link>
        <Link href="/new/" className="no-underline" aria-current={path.startsWith("/new") ? "page" : undefined}>
          <Button fullWidth className="justify-start">
            <Plus className="size-4" />
            Novo projeto
          </Button>
        </Link>
        <nav aria-label="Principal" className="flex flex-col gap-0.5">
          {nav.map((item) => (
            <NavLink key={item.href} item={item} current={active(path, item.href)} />
          ))}
        </nav>
        <div className="flex flex-col gap-0.5">
          {classic.map((c) => (
            <a key={c.href} href={c.href} className="flex items-center justify-between rounded-[10px] px-3 py-2 text-muted no-underline transition-colors hover:bg-default hover:text-foreground">
              {c.label}
              <ArrowUpRight className="size-3.5" aria-hidden="true" />
            </a>
          ))}
        </div>
        <div className="flex flex-col gap-2">
          <PaletteButton />
          <AssistantButton />
        </div>
        <div className="mt-auto flex items-center justify-between gap-2 border-t border-separator pt-4">
          <span className="truncate px-2 text-[13px] text-muted">{user}</span>
          <span className="flex">
            <ThemeToggle />
            <Button isIconOnly variant="ghost" size="sm" aria-label="Sair" onPress={logout}>
              <LogOut className="size-4" />
            </Button>
          </span>
        </div>
      </aside>

      <header className="sticky top-0 z-10 flex h-14 items-center justify-between border-b border-separator bg-background/90 px-4 backdrop-blur lg:hidden">
        <Link href="/" aria-label="BR Panel, início">
          <Logo />
        </Link>
        <span className="flex items-center gap-1">
          <PaletteButton />
          <Button isIconOnly variant="ghost" size="sm" aria-label="Abrir o assistente" onPress={() => window.dispatchEvent(new Event(OPEN_ASSISTANT))}>
            <Sparkles className="size-4" />
          </Button>
          <ThemeToggle />
          <Button isIconOnly variant="ghost" size="sm" aria-label="Sair" onPress={logout}>
            <LogOut className="size-4" />
          </Button>
        </span>
      </header>
      <CommandPalette />

      <main className="mx-auto w-full max-w-[1120px] px-4 pt-6 pb-28 sm:px-6 lg:px-10 lg:pt-10 lg:pb-16">{children}</main>

      <nav aria-label="Principal" className="fixed inset-x-0 bottom-0 z-10 flex h-16 items-stretch justify-around border-t border-separator bg-background lg:hidden">
        {nav.filter((item) => item.bottom).map((item) => (
          <BottomLink key={item.href} item={item} current={active(path, item.href)} />
        ))}
        <Link
          href="/new/"
          aria-current={path.startsWith("/new") ? "page" : undefined}
          className="flex flex-1 flex-col items-center justify-center gap-1 text-[12px] font-medium text-accent no-underline"
        >
          <Plus className="size-5" aria-hidden="true" />
          Novo projeto
        </Link>
      </nav>
    </div>
  );
}

function NavLink({ item, current }: { item: NavItem; current: boolean }) {
  const Icon = item.icon;
  return (
    <Link
      href={item.href}
      aria-current={current ? "page" : undefined}
      className={`flex items-center gap-3 rounded-[10px] px-3 py-2 font-medium no-underline transition-colors duration-150 ${
        current ? "bg-accent-soft text-accent-soft-foreground" : "text-muted hover:bg-default hover:text-foreground"
      }`}
    >
      <Icon className="size-[18px]" aria-hidden="true" strokeWidth={1.75} />
      {item.label}
    </Link>
  );
}

function BottomLink({ item, current }: { item: NavItem; current: boolean }) {
  const Icon = item.icon;
  return (
    <Link
      href={item.href}
      aria-current={current ? "page" : undefined}
      className={`flex flex-1 flex-col items-center justify-center gap-1 text-[12px] font-medium no-underline ${current ? "text-accent" : "text-muted"}`}
    >
      <Icon className="size-5" aria-hidden="true" strokeWidth={1.75} />
      {item.short ?? item.label}
    </Link>
  );
}
