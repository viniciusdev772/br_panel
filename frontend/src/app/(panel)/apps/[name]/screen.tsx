"use client";

import { Button, Skeleton } from "@heroui/react";
import { ExternalLink, Maximize, RotateCw } from "lucide-react";
import { useRef, useState } from "react";
import useSWR from "swr";
import { FormError } from "@/components/form-error";
import { errorText, getJSON } from "@/lib/api";
import type { AppDetail } from "@/lib/types";

// The screen of an emulator or remote desktop, inside the panel. The page comes from the panel's
// own proxy (/tela/<app>/<token>/, internal/server/screen.go): the container is never opened to the
// internet, and the viewer runs sandboxed (no allow-same-origin), so it cannot act as the panel.

type ScreenLink = { url: string; hint?: string };

export function ScreenTab({ app }: { app: AppDetail }) {
  // A new signed link each time the tab opens; it lasts 12 hours.
  const { data, error, mutate } = useSWR(`/api/v1/apps/${encodeURIComponent(app.name)}/screen`, getJSON<ScreenLink>, { revalidateOnFocus: false });
  const frame = useRef<HTMLIFrameElement>(null);
  const [round, setRound] = useState(0);
  const running = app.service.state === "active";

  const fullscreen = () => {
    void frame.current?.requestFullscreen?.();
  };

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="max-w-[620px] text-[13px] text-muted">
          {data?.hint ?? "Clique na tela para usar o mouse e o teclado."} A tela vem direto do servidor, pelo painel: ninguém de fora acessa.
        </p>
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="secondary" onPress={fullscreen} isDisabled={!data}>
            <Maximize className="size-4" />
            Tela cheia
          </Button>
          <Button
            size="sm"
            variant="secondary"
            onPress={() => {
              void mutate();
              setRound((n) => n + 1);
            }}
          >
            <RotateCw className="size-4" />
            Recarregar
          </Button>
          {data && (
            <a href={data.url} target="_blank" rel="noopener noreferrer" className="inline-flex h-8 items-center gap-1.5 rounded-[10px] px-3 text-[13px] font-medium text-foreground no-underline hover:bg-default">
              <ExternalLink className="size-4" aria-hidden="true" />
              Abrir em outra aba
            </a>
          )}
        </div>
      </div>
      {!running && (
        <p className="rounded-[10px] bg-surface-secondary p-3 text-[13px]">
          O projeto não está rodando agora. Se acabou de ser instalado, espere a publicação terminar (o primeiro download pode levar vários minutos) e clique em Recarregar.
        </p>
      )}
      <FormError message={error ? errorText(error) : ""} />
      {!data && !error ? (
        <Skeleton className="aspect-video w-full rounded-[14px]" />
      ) : data ? (
        <iframe
          key={`${data.url}#${round}`}
          ref={frame}
          src={data.url}
          title={`Tela de ${app.name}`}
          // Same rules as the proxy's CSP: scripts yes, the panel's origin no.
          sandbox="allow-scripts allow-forms allow-pointer-lock allow-popups allow-downloads allow-modals"
          allow="fullscreen; clipboard-read; clipboard-write"
          allowFullScreen
          // On a phone the frame takes most of the height (16:9 would leave no room for the viewer's
          // dialogs); on wider screens it keeps the shape of a monitor.
          className="h-[70vh] min-h-[360px] w-full rounded-[14px] border border-border bg-black sm:aspect-video sm:h-auto"
        />
      ) : null}
    </div>
  );
}
