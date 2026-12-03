"use client";

import { Spinner } from "@heroui/react";
import { useRouter } from "next/navigation";
import { useEffect, type ReactNode } from "react";
import { useSession, type Session } from "@/lib/session";

type Need = "signed-in" | "signed-out" | "setup";

/** where says which screen a session belongs on, or null when it is already on the right one. */
function where(s: Session, need: Need): string | null {
  if (!s.configured) return need === "setup" ? null : "/setup/";
  if (need === "setup") return s.authenticated ? "/" : "/login/";
  if (!s.authenticated) return need === "signed-out" ? null : "/login/";
  return need === "signed-in" ? null : "/";
}

/** Gate shows children only to the right kind of visitor and sends everyone else where they belong. */
export function Gate({ need, children }: { need: Need; children: (s: Session) => ReactNode }) {
  const { data, error } = useSession();
  const router = useRouter();
  const target = data ? where(data, need) : null;

  useEffect(() => {
    if (target) router.replace(target);
  }, [target, router]);

  if (error) {
    return (
      <div className="grid min-h-dvh place-items-center p-6 text-center">
        <div className="max-w-sm">
          <p className="font-semibold">Não foi possível falar com o painel.</p>
          <p className="mt-1 text-muted">Confira sua conexão e recarregue a página.</p>
        </div>
      </div>
    );
  }
  if (!data || target) {
    return (
      <div className="grid min-h-dvh place-items-center" aria-busy="true">
        <Spinner aria-label="Carregando" />
      </div>
    );
  }
  return <>{children(data)}</>;
}
