"use client";

import { Skeleton } from "@heroui/react";
import { ArrowUpRight } from "lucide-react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import useSWR from "swr";
import { DeployProgress } from "@/components/deploy-progress";
import { Status, appStatus } from "@/components/status";
import { ApiError, getJSON } from "@/lib/api";
import type { AppInfo } from "@/lib/types";

// The project page of the new interface. For now it is only the publication progress the
// "Novo projeto" assistant leads to; everything else is still on the classic page ("Gerenciar").

export function Project() {
  const path = usePathname();
  const name = decodeURIComponent(path.split("/").filter(Boolean)[1] ?? "");
  const valid = /^[a-z][a-z0-9-]{1,31}$/.test(name);
  const { data: app, error, mutate } = useSWR(valid ? `/api/apps/${name}` : null, getJSON<AppInfo>);

  if (!valid || (error instanceof ApiError && error.status === 404)) {
    return (
      <div className="max-w-[640px]">
        <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">Projeto não encontrado</h1>
        <p className="mt-2 text-muted">
          Não há um projeto chamado <code>{name || "—"}</code> neste painel.{" "}
          <Link href="/" className="font-semibold text-accent no-underline hover:underline">
            Voltar ao início
          </Link>
        </p>
      </div>
    );
  }

  return (
    <div className="mx-auto flex max-w-[720px] flex-col gap-8">
      <header className="flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
        <div className="min-w-0">
          <h1 className="truncate text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">{name}</h1>
          {app ? (
            <p className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1">
              <Status view={appStatus(app.status, app.state)} />
              <span className="truncate text-[13px] text-muted">{app.repo.replace(/^https:\/\/github\.com\//, "").replace(/\.git$/, "")}</span>
            </p>
          ) : (
            <Skeleton className="mt-2 h-5 w-48 rounded-md" />
          )}
        </div>
        <a href={`/apps/${encodeURIComponent(name)}`} className="inline-flex items-center gap-1 text-[13px] font-semibold text-accent no-underline hover:underline">
          Gerenciar na interface clássica
          <ArrowUpRight className="size-3.5" aria-hidden="true" />
        </a>
      </header>

      {error && !(error instanceof ApiError && error.status === 404) ? (
        <p className="text-danger">Não foi possível carregar o projeto. Recarregue a página.</p>
      ) : !app ? (
        <Skeleton className="h-72 rounded-[14px]" />
      ) : (
        <DeployProgress app={app} onChange={() => void mutate()} />
      )}
    </div>
  );
}
