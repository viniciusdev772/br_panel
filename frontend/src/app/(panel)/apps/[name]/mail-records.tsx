"use client";

import { Button } from "@heroui/react";
import { Check, Copy, Download } from "lucide-react";
import { useState } from "react";
import { FormError } from "@/components/form-error";
import { Done, Section, useRun } from "@/components/section";
import { act } from "@/lib/api";
import type { AppDetail, MailDNSItem, MailRecord, MailView } from "@/lib/types";
import { appPath } from "./config";

/** CopyIcon is a small button that copies one literal and says so. */
function CopyIcon({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <Button
      size="sm"
      variant="ghost"
      isIconOnly
      aria-label={copied ? "Copiado" : label}
      onPress={async () => {
        try {
          await navigator.clipboard.writeText(value);
          setCopied(true);
          setTimeout(() => setCopied(false), 2000);
        } catch {
          // no clipboard (plain HTTP): the text stays selectable
        }
      }}
    >
      {copied ? <Check className="size-4 text-success" /> : <Copy className="size-4" />}
    </Button>
  );
}

// What each record is for, in plain words.
const purposeText: Record<string, string> = {
  mx: "Para onde vai o e-mail do domínio",
  spf: "Quem pode enviar em nome do domínio",
  dkim: "Assinatura das mensagens",
  dmarc: "O que fazer com mensagens falsas",
  "mta-sts": "Exigir conexão segura",
  "tls-rpt": "Relatórios de conexão segura",
  srv: "Configuração automática (portas)",
  autoconfig: "Configuração automática (aplicativos)",
  caa: "Quem pode emitir o certificado",
  other: "Endereço do servidor",
};

const stateText: Record<MailDNSItem["state"], string> = { created: "Criado", updated: "Atualizado", ok: "Já estava certo", refused: "Não foi possível" };

function valueOf(r: MailRecord) {
  if (r.type === "MX") return r.value;
  if (r.type === "SRV") return `${r.priority ?? 0} ${r.value}`;
  return r.value;
}

export function MailRecords({ app, mail, onChanged, onRecheck }: { app: AppDetail; mail: MailView; onChanged: () => void; onRecheck: () => void }) {
  const { busy, error, done, run } = useRun(onChanged);
  const [items, setItems] = useState<MailDNSItem[]>([]);
  const base = `${appPath(app.name)}/mail`;
  const missingExtras = (mail.extras ?? []).filter((e) => !e.added);
  const [autoconfig, setAutoconfig] = useState(false);

  const createInCloudflare = () =>
    run("cf", async () => {
      const res = await act(`${base}/dns`);
      setItems((res as typeof res & { items?: MailDNSItem[] }).items ?? []);
      onRecheck();
      return res;
    });

  return (
    <Section
      title="Registros a criar no DNS"
      help="São os endereços que fazem o mundo achar o seu servidor e confiar nele. Crie todos no painel onde o domínio é gerenciado (e deixe a nuvem laranja da Cloudflare desligada, só DNS)."
      action={
        <div className="flex flex-wrap items-center gap-2">
          {mail.cloudflare ? (
            <Button variant="primary" isPending={busy === "cf"} onPress={createInCloudflare}>
              Criar na Cloudflare
            </Button>
          ) : null}
          <a
            href={`/api/v1${base}/zone`}
            download
            className="inline-flex h-9 items-center gap-1.5 rounded-[10px] border border-border px-3 text-[13px] font-medium text-foreground no-underline hover:bg-surface-secondary"
          >
            <Download className="size-4" aria-hidden="true" />
            Baixar como arquivo de zona
          </a>
        </div>
      }
    >
      <div className="flex flex-col gap-4">
        <FormError message={error} />
        <Done message={done} />
        {!mail.cloudflare && (
          <p className="text-[13px] text-muted">
            A integração com a Cloudflare não está ligada. Copie os registros um a um ou baixe o arquivo de zona (formato BIND) para importar no seu provedor de DNS.
          </p>
        )}
        {items.length > 0 && (
          <ul className="flex flex-col gap-1 text-[13px]" aria-label="Resultado na Cloudflare">
            {items.map((i, n) => (
              <li key={n}>
                <span className={i.state === "refused" ? "font-medium text-danger" : "font-medium text-success"}>{stateText[i.state]}</span> · {i.type} {i.name}
                {i.detail ? <span className="text-muted"> — {i.detail}</span> : null}
              </li>
            ))}
          </ul>
        )}

        <div role="table" aria-label="Registros de DNS" className="flex flex-col">
          <div role="row" className="hidden grid-cols-[56px_minmax(0,1fr)_minmax(0,1.6fr)] gap-3 border-b border-border pb-2 text-[12px] font-semibold text-muted sm:grid">
            <span role="columnheader">Tipo</span>
            <span role="columnheader">Nome</span>
            <span role="columnheader">Valor</span>
          </div>
          {mail.records.map((r, n) => (
            <div key={`${r.type}${r.name}${r.value}${n}`} role="row" className="grid gap-x-3 gap-y-1 border-b border-border py-3 text-[13px] last:border-b-0 sm:grid-cols-[56px_minmax(0,1fr)_minmax(0,1.6fr)]">
              <span role="cell" className="font-mono font-semibold">
                {r.type}
              </span>
              <span role="cell" className="flex min-w-0 flex-col">
                <span className="mt-1 text-[11px] font-semibold text-muted sm:hidden">Nome</span>
                <span className="flex items-start gap-1">
                  <code className="min-w-0 flex-1 break-all select-all">{r.name}</code>
                  <CopyIcon value={r.name} label={`Copiar o nome ${r.name}`} />
                </span>
              </span>
              <span role="cell" className="flex min-w-0 flex-col gap-1">
                <span className="text-[11px] font-semibold text-muted sm:hidden">Valor</span>
                <span className="flex items-start gap-1">
                  <code className="min-w-0 flex-1 break-all select-all">{valueOf(r)}</code>
                  <CopyIcon value={r.type === "SRV" ? `${r.priority ?? 0} ${r.value}` : r.value} label={`Copiar o valor do registro ${r.type}`} />
                </span>
                {r.type === "MX" && <span className="text-muted">prioridade {r.priority ?? 10} (se o painel pedir à parte)</span>}
                <span className="text-muted">{purposeText[r.purpose] ?? purposeText.other}</span>
                {r.chunks && r.chunks.length > 1 && (
                  <details className="text-muted">
                    <summary className="cursor-pointer select-none">Valor longo: ver em {r.chunks.length} pedaços</summary>
                    <p className="mt-1">Alguns painéis de DNS pedem o texto dividido em pedaços de até 255 caracteres. Cole cada pedaço, na ordem.</p>
                    <ol className="mt-1 flex flex-col gap-1">
                      {r.chunks.map((c, i) => (
                        <li key={i} className="flex items-start gap-1">
                          <code className="min-w-0 flex-1 break-all select-all">{c}</code>
                          <CopyIcon value={c} label={`Copiar o pedaço ${i + 1}`} />
                        </li>
                      ))}
                    </ol>
                  </details>
                )}
              </span>
            </div>
          ))}
        </div>

        {mail.ptr && (
          <p className="text-[13px] text-muted">
            Além disso, o provedor do servidor precisa criar o DNS reverso (PTR): {mail.ptr.ip} → {mail.ptr.name}. Veja o passo 2 acima. Esse não é criado pela Cloudflare.
          </p>
        )}

        {mail.extras && mail.extras.length > 0 && (
          <div className="flex flex-col gap-2 border-t border-border pt-4">
            <h3 className="text-[14px] font-semibold">MTA-STS e configuração automática</h3>
            <p className="max-w-[640px] text-[13px] text-muted">
              O painel precisa servir os endereços <b>mta-sts.{mail.domain}</b> (e, se quiser, autoconfig e autodiscover) com certificado. Os registros CNAME destes nomes estão na lista acima; o painel cria o certificado depois que o DNS responde.
            </p>
            <ul className="flex flex-col gap-1 text-[13px]">
              {mail.extras.map((e) => (
                <li key={e.name}>
                  <code>{e.name}</code> · {e.added ? <span className="text-success">adicionado à aplicação</span> : <span className="text-muted">ainda não adicionado</span>}
                </li>
              ))}
            </ul>
            {missingExtras.length > 0 && (
              <div className="flex flex-wrap items-center gap-3">
                <label className="flex items-center gap-2 text-[13px]">
                  <input type="checkbox" checked={autoconfig} onChange={(e) => setAutoconfig(e.target.checked)} className="size-4 accent-[var(--accent)]" />
                  Incluir autoconfig e autodiscover
                </label>
                <Button variant="secondary" isPending={busy === "extras"} onPress={() => run("extras", () => act(`${base}/extras`, { autoconfig }))}>
                  Adicionar à aplicação
                </Button>
              </div>
            )}
          </div>
        )}
      </div>
    </Section>
  );
}
