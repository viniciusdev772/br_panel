"use client";

import { Button, Skeleton } from "@heroui/react";
import { ArrowRight, Database, Plus } from "lucide-react";
import Link from "next/link";
import { useEffect, useRef } from "react";
import useSWR from "swr";
import { Status, dbStatus } from "@/components/status";
import { getJSON } from "@/lib/api";
import { useLive } from "@/lib/live";
import type { DBInfo } from "@/lib/types";
import { dbHref } from "./shared";

const names: Record<string, string> = { postgres: "PostgreSQL", mysql: "MySQL / MariaDB", mariadb: "MariaDB", mongodb: "MongoDB", redis: "Redis" };

export default function DatabasesPage() {
  const { data, mutate } = useSWR("/api/databases", getJSON<DBInfo[]>, { refreshInterval: 20000 });
  const { overview } = useLive();

  // A database appeared or disappeared (CLI, assistant): reload the list.
  const known = overview ? Object.entries(overview.res).filter(([, r]) => r.type === "db").map(([n]) => n).sort().join(",") : "";
  const seen = useRef("");
  useEffect(() => {
    if (seen.current && seen.current !== known) void mutate();
    seen.current = known;
  }, [known, mutate]);

  return (
    <div className="flex flex-col gap-8">
      <header className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Bancos de dados</h1>
          <p className="mt-1 max-w-[560px] text-muted">Onde seus serviços guardam informações: clientes, pedidos, cadastros.</p>
        </div>
        <Link href="/databases/new/" className="no-underline">
          <Button>
            <Plus className="size-4" />
            Criar banco
          </Button>
        </Link>
      </header>

      {!data ? (
        <Skeleton className="h-40 rounded-[14px]" />
      ) : data.length === 0 ? (
        <div className="flex flex-col items-start gap-3 rounded-[14px] border border-dashed border-border px-5 py-8">
          <Database className="size-6 text-muted" aria-hidden="true" />
          <p className="font-semibold">Você ainda não tem nenhum banco.</p>
          <p className="max-w-[520px] text-muted">Se o seu serviço precisa guardar dados, crie um banco aqui. Em seguida o painel mostra como ligar o serviço a ele, sem copiar senha.</p>
        </div>
      ) : (
        <ul className="divide-y divide-separator overflow-hidden rounded-[14px] border border-border bg-surface">
          {data.map((d) => {
            const r = overview?.res[d.name];
            const used = d.used_by?.length ? `usado por ${d.used_by.join(", ")}` : "ainda não usado por nenhum serviço";
            return (
              <li key={d.name}>
                <a href={dbHref(d.name)} className="group flex items-center gap-4 px-4 py-3.5 text-foreground no-underline transition-colors duration-150 hover:bg-surface-secondary sm:px-5">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                      <span className="truncate font-semibold">{d.name}</span>
                      <Status view={dbStatus(r?.status ?? d.status, r?.state ?? d.state)} />
                    </div>
                    <p className="mt-0.5 truncate text-[13px] text-muted">
                      {names[d.kind] ?? d.kind}
                      {d.runtime === "docker" ? " · contêiner" : ""} · {used}
                    </p>
                  </div>
                  {d.public && <span className="hidden text-[13px] font-medium text-warning sm:block">Acesso externo ligado</span>}
                  <ArrowRight className="size-4 text-muted opacity-0 transition-opacity group-hover:opacity-100" aria-hidden="true" />
                </a>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}
