"use client";

import { Button, Spinner } from "@heroui/react";
import { Check, Copy, Eye, EyeOff } from "lucide-react";
import { useState } from "react";
import { CopyBox } from "@/components/copy-box";
import { FormError } from "@/components/form-error";
import { errorText, getJSON } from "@/lib/api";
import { Section, type DBDetail, type Secrets } from "../shared";
import { UsersSection } from "./users";

const urlVar: Record<string, string> = { postgres: "DATABASE_URL", mysql: "DATABASE_URL", mongodb: "MONGO_URL", redis: "REDIS_URL" };

export function ConnectTab({ db }: { db: DBDetail }) {
  // The password and the strings that carry it are only fetched when the user asks to see them.
  const [secrets, setSecrets] = useState<Secrets | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  const load = async (): Promise<Secrets | null> => {
    if (secrets) return secrets;
    setLoading(true);
    setError("");
    try {
      const s = await getJSON<Secrets>(`/api/v1/databases/${encodeURIComponent(db.name)}/secrets`);
      setSecrets(s);
      return s;
    } catch (e) {
      setError(errorText(e));
      return null;
    } finally {
      setLoading(false);
    }
  };

  const mainVar = urlVar[db.kind] ?? "DATABASE_URL";
  const main = db.refs.find((r) => r.endsWith("." + mainVar + "}}")) ?? db.refs[0];
  const host = db.public ? (db.public_host ?? db.host) : db.host;

  return (
    <div className="flex flex-col gap-6">
      <Section
        title="Para os serviços deste painel"
        help="Cole esta linha em Variáveis do serviço. Na hora de publicar, o painel troca pelo endereço e pela senha de verdade, então você nunca precisa copiá-los."
      >
        <div className="flex flex-col gap-4">
          {main && <CopyBox value={`${mainVar}=${main}`} />}
          {db.used_by.length > 0 ? (
            <p className="text-[13px] text-muted">
              Já usado por{" "}
              {db.used_by.map((a, i) => (
                <span key={a}>
                  {i > 0 && ", "}
                  <a href={`/apps/${encodeURIComponent(a)}`} className="font-medium text-accent no-underline hover:underline">
                    {a}
                  </a>
                </span>
              ))}
              .
            </p>
          ) : (
            <p className="text-[13px] text-muted">Nenhum serviço usa este banco ainda.</p>
          )}
          {db.runtime === "docker" && db.container_host && (
            <p className="text-[13px] text-muted">
              Serviços em contêiner conversam com ele pelo nome <code>{db.container_host}</code>, numa rede só deles. O painel já cuida disso quando você usa a linha acima.
            </p>
          )}
          {db.refs.length > 1 && (
            <details>
              <summary className="cursor-pointer text-[13px] font-medium text-accent select-none">Ver todas as variáveis disponíveis</summary>
              <ul className="mt-3 flex flex-col gap-2">
                {db.refs.map((r) => (
                  <li key={r}>
                    <CopyBox value={r} />
                  </li>
                ))}
              </ul>
            </details>
          )}
        </div>
      </Section>

      <Section
        title="Para conectar de fora do painel"
        help={
          db.public
            ? "Use estes dados em um programa no seu computador ou em outro servidor."
            : db.node
              ? `Este banco roda no servidor ${db.node} e só aceita conexões da rede privada entre os seus servidores. O endereço abaixo é o privado.`
              : "Hoje o banco só aceita conexões do próprio servidor. Para conectar de fora, ligue o acesso externo em Avançado."
        }
      >
        <dl className="grid grid-cols-1 items-center gap-x-6 gap-y-0.5 sm:grid-cols-[auto_1fr] sm:gap-y-2.5">
          <Row label="Endereço" value={host} />
          <Row label="Porta" value={String(db.port)} />
          <Row label="Usuário" value={db.username} />
          {db.database && <Row label="Banco" value={db.database} />}
          <SecretRow label="Senha" load={async () => (await load())?.password ?? ""} loaded={secrets?.password} />
        </dl>
        <FormError message={error} />

        <div className="mt-6 flex flex-col gap-3">
          <h3 className="text-[13px] font-semibold">Endereços de conexão completos</h3>
          <p className="text-[13px] text-muted">Vêm com a senha dentro. Ficam escondidos até você pedir.</p>
          <dl className="grid grid-cols-1 items-center gap-x-6 gap-y-0.5 sm:grid-cols-[auto_1fr] sm:gap-y-2.5">
            {db.connections
              .filter((c) => c.secret && c.label !== "Senha")
              .map((c) => (
                <SecretRow key={c.label} label={c.label} mono load={async () => (await load())?.connections.find((x) => x.label === c.label)?.value ?? ""} loaded={secrets?.connections.find((x) => x.label === c.label)?.value} />
              ))}
            <SecretRow label="Pelo terminal" mono load={async () => (await load())?.console ?? ""} loaded={secrets?.console} />
          </dl>
          {loading && (
            <p className="flex items-center gap-2 text-[13px] text-muted">
              <Spinner size="sm" aria-hidden="true" />
              Buscando…
            </p>
          )}
        </div>
      </Section>

      <UsersSection db={db} />
    </div>
  );
}

function Row({ label, value }: { label: string; value: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <>
      <dt className="text-[13px] text-muted">{label}</dt>
      <dd className="mb-2 flex min-w-0 items-center gap-2 sm:mb-0">
        <code className="min-w-0 break-all select-all">{value}</code>
        <Button
          isIconOnly
          size="sm"
          variant="ghost"
          aria-label={`Copiar ${label.toLowerCase()}`}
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
          {copied ? <Check className="size-4" /> : <Copy className="size-4" />}
        </Button>
      </dd>
    </>
  );
}

/** SecretRow shows a hidden value; seeing or copying it fetches it on demand. */
function SecretRow({ label, load, loaded, mono }: { label: string; load: () => Promise<string>; loaded?: string; mono?: boolean }) {
  const [shown, setShown] = useState(false);
  const [copied, setCopied] = useState(false);
  const toggle = async () => {
    if (!shown) await load();
    setShown(!shown);
  };
  const copy = async () => {
    const v = loaded ?? (await load());
    if (!v) return;
    try {
      await navigator.clipboard.writeText(v);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      // no clipboard (plain HTTP): show it so it can be selected
      setShown(true);
    }
  };
  return (
    <>
      <dt className="self-start text-[13px] text-muted sm:pt-2">{label}</dt>
      <dd className="mb-2 flex min-w-0 items-start gap-1 sm:mb-0">
        <code className={`min-w-0 flex-1 pt-1.5 ${shown ? "break-all select-all" : "whitespace-nowrap select-none"} ${mono ? "text-[12px]" : ""}`}>{shown && loaded ? loaded : "••••••••••••"}</code>
        <Button isIconOnly size="sm" variant="ghost" aria-label={shown ? `Esconder ${label.toLowerCase()}` : `Mostrar ${label.toLowerCase()}`} onPress={toggle}>
          {shown ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
        </Button>
        <Button isIconOnly size="sm" variant="ghost" aria-label={`Copiar ${label.toLowerCase()}`} onPress={copy}>
          {copied ? <Check className="size-4" /> : <Copy className="size-4" />}
        </Button>
      </dd>
    </>
  );
}
