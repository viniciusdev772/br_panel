"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";

const tabs = [
  { href: "/settings/", label: "Geral" },
  { href: "/settings/integrations/", label: "Integrações" },
  { href: "/settings/github/", label: "GitHub" },
  { href: "/settings/docker/", label: "Docker" },
  { href: "/settings/access/", label: "Acesso remoto" },
];

export default function SettingsLayout({ children }: { children: React.ReactNode }) {
  const path = usePathname().replace(/\/?$/, "/");
  return (
    <div className="flex flex-col gap-8">
      <header>
        <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Configurações</h1>
        <nav aria-label="Configurações" className="mt-4 flex gap-1 overflow-x-auto border-b border-separator">
          {tabs.map((t) => {
            const on = path.replace(/^\/app/, "") === t.href;
            return (
              <Link
                key={t.href}
                href={t.href}
                aria-current={on ? "page" : undefined}
                className={`-mb-px shrink-0 border-b-2 px-3 py-2 no-underline transition-colors ${on ? "border-accent font-semibold text-foreground" : "border-transparent text-muted hover:text-foreground"}`}
              >
                {t.label}
              </Link>
            );
          })}
        </nav>
      </header>
      {children}
    </div>
  );
}
