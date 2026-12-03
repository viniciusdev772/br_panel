"use client";

import { Button } from "@heroui/react";
import { CircleCheck, CircleDashed, CircleX, ExternalLink, RefreshCw, TriangleAlert } from "lucide-react";
import { useState } from "react";
import useSWR from "swr";
import { CopyBox } from "@/components/copy-box";
import { FormError } from "@/components/form-error";
import { Done, Section, useRun } from "@/components/section";
import { act, errorText, getJSON } from "@/lib/api";
import type { AppDetail, MailCheck, MailItem, MailStep, MailView } from "@/lib/types";
import { appPath } from "./config";
import { MailBoxes } from "./mail-boxes";
import { MailRecords } from "./mail-records";

// The "E-mail" tab of an app made from the mail server template. It walks the person, in order, to a
// server that sends and receives without landing in spam: the panel does what it can (records in
// Cloudflare, certificate, setup) and says in plain words what only the person can do (PTR, port 25).

const stateView = {
  ok: { label: "Certo", cls: "text-success", Icon: CircleCheck },
  warn: { label: "Atenção", cls: "text-warning", Icon: TriangleAlert },
  error: { label: "Corrigir", cls: "text-danger", Icon: CircleX },
  skip: { label: "Não conferido", cls: "text-muted", Icon: CircleDashed },
} as const;

function StateMark({ state }: { state: MailItem["state"] }) {
  const v = stateView[state];
  return (
    <span className={`inline-flex shrink-0 items-center gap-1.5 text-[13px] font-medium ${v.cls}`}>
      <v.Icon className="size-4" aria-hidden="true" strokeWidth={2} />
      {v.label}
    </span>
  );
}

const worst = (items: MailItem[]): MailItem["state"] => {
  const ss = items.map((i) => (i.optional && i.state === "error" ? "warn" : i.state));
  if (ss.includes("error")) return "error";
  if (ss.includes("warn")) return "warn";
  if (ss.length && ss.every((s) => s === "skip")) return "skip";
  return "ok";
};

const stepGroups: { title: string; help: string; ids: (id: string) => boolean }[] = [
  {
    title: "Registros de DNS",
    help: "Dizem ao mundo para onde mandar o e-mail do seu domínio e provam que as mensagens são suas (SPF, DKIM, DMARC).",
    ids: (id) => ["dns-a", "mx", "spf", "spf-helo", "dkim", "dmarc"].includes(id),
  },
  { title: "DNS reverso (PTR)", help: "O provedor do servidor precisa apontar o IP de volta para o nome do servidor de e-mail. Sem isso o Gmail e o Outlook desconfiam.", ids: (id) => id === "ptr" || id === "helo" },
  { title: "Porta 25 de saída", help: "É por ela que o servidor entrega e-mail para os outros. Alguns provedores a bloqueiam.", ids: (id) => id === "outbound25" },
  { title: "Certificado (cadeado)", help: "Conexões seguras com o servidor de e-mail.", ids: (id) => id.startsWith("tls") && id !== "tls-rpt" },
  { title: "MTA-STS e configuração automática", help: "Recomendados: impedem que o e-mail recebido trafegue sem criptografia e ajudam os aplicativos a se configurarem.", ids: (id) => ["mta-sts", "tls-rpt", "srv"].includes(id) },
];

export function MailTab({ app }: { app: AppDetail }) {
  const base = `/api/v1${appPath(app.name)}/mail`;
  const { data: mail, error, mutate: refreshMail } = useSWR(base, getJSON<MailView>, { refreshInterval: 30000 });
  const { data: check, error: checkError, mutate: setCheck, isValidating } = useSWR(mail?.status === "ok" ? `${base}/check` : null, getJSON<MailCheck>, {
    revalidateOnFocus: false,
  });
  const [forcing, setForcing] = useState(false);
  const [forceError, setForceError] = useState("");

  const recheck = async () => {
    setForcing(true);
    setForceError("");
    try {
      await setCheck(await getJSON<MailCheck>(`${base}/check?force=1`), { revalidate: false });
    } catch (e) {
      setForceError(errorText(e));
    } finally {
      setForcing(false);
    }
  };

  if (error) return <FormError message={errorText(error)} />;
  if (!mail) return <p className="text-muted">Carregando…</p>;

  return (
    <div className="flex flex-col gap-6">
      <Summary app={app} mail={mail} check={check} checking={forcing || (isValidating && !check)} onRecheck={recheck} onChanged={() => void refreshMail()} />
      <FormError message={forceError || (checkError ? errorText(checkError) : "")} />
      {mail.status === "ok" && check && <Steps mail={mail} check={check} />}
      {mail.status === "ok" && <MailRecords app={app} mail={mail} onChanged={() => void refreshMail()} onRecheck={recheck} />}
      {mail.status === "ok" && <MailBoxes app={app} mail={mail} onChanged={() => void refreshMail()} />}
      {mail.status === "ok" && <Clients mail={mail} />}
      <Relay mail={mail} />
      <FinalTest mail={mail} />
      {check && <Technical check={check} />}
    </div>
  );
}

function Summary({
  app,
  mail,
  check,
  checking,
  onRecheck,
  onChanged,
}: {
  app: AppDetail;
  mail: MailView;
  check?: MailCheck;
  checking: boolean;
  onRecheck: () => void;
  onChanged: () => void;
}) {
  const { busy, error, done, run } = useRun(onChanged);
  const [steps, setSteps] = useState<MailStep[]>([]);
  const [password, setPassword] = useState("");

  const provision = () =>
    run(
      "provision",
      async () => {
        const res = await act(`${appPath(app.name)}/mail/provision`);
        const r = res as typeof res & { steps?: MailStep[] };
        setSteps(r.steps ?? []);
        setPassword(res.token ?? "");
        return res;
      },
      "Servidor de e-mail configurado.",
    );

  let title: string;
  let body: string;
  let tone: "success" | "warning" | "danger" | "muted" = "muted";
  if (mail.status === "unreachable") {
    title = "O servidor de e-mail não respondeu";
    body = mail.message || "Confira se a aplicação está no ar (aba Visão geral).";
    tone = "danger";
  } else if (mail.status === "not_provisioned") {
    title = "Falta configurar o servidor";
    body = "O servidor está no ar, mas ainda não conhece o seu domínio. O painel faz isso sozinho: cria o domínio, a assinatura (DKIM) e as regras básicas.";
    tone = "warning";
  } else if (!check) {
    title = "Conferindo…";
    body = "O painel está olhando o DNS, as portas e o certificado.";
  } else if (check.summary.ready) {
    title = "Pronto para enviar e receber";
    body =
      check.summary.warn > 0
        ? `Nada obrigatório falta. Há ${check.summary.warn} recomendação(ões) abaixo para melhorar a nota. Faça o teste final no fim da página.`
        : "Tudo certo. Faça o teste final no fim da página para ver a sua nota.";
    tone = "success";
  } else {
    title = `Falta resolver ${check.summary.error} ${check.summary.error === 1 ? "coisa" : "coisas"}`;
    body = "Siga os passos abaixo, na ordem. Depois de cada um, use Conferir de novo.";
    tone = "danger";
  }
  const Icon = tone === "success" ? CircleCheck : tone === "danger" ? CircleX : tone === "warning" ? TriangleAlert : CircleDashed;
  const cls = { success: "text-success", warning: "text-warning", danger: "text-danger", muted: "text-muted" }[tone];

  return (
    <Section
      title={mail.hostname}
      help={`Servidor de e-mail do domínio ${mail.domain}`}
      action={
        mail.status === "ok" ? (
          <Button variant="primary" isPending={checking} onPress={onRecheck}>
            <RefreshCw className="size-4" aria-hidden="true" />
            Conferir de novo
          </Button>
        ) : mail.status === "not_provisioned" ? (
          <Button variant="primary" isPending={busy === "provision"} onPress={provision}>
            Configurar o servidor
          </Button>
        ) : (
          <Button variant="secondary" onPress={onChanged}>
            Tentar de novo
          </Button>
        )
      }
    >
      <div className="flex flex-col gap-3">
        <p className={`flex items-center gap-2 text-[17px] font-semibold ${cls}`}>
          <Icon className="size-5 shrink-0" aria-hidden="true" />
          {title}
        </p>
        <p className="max-w-[640px] text-[13px] text-muted">{body}</p>
        {check && mail.status === "ok" && (
          <p className="text-[12px] text-muted">
            Conferido às {new Date(check.at).toLocaleTimeString("pt-BR", { hour: "2-digit", minute: "2-digit" })}
            {check.cached ? " (resultado guardado por 1 minuto)" : ""}.
          </p>
        )}
        <FormError message={error} />
        <Done message={done} />
        {steps.length > 0 && (
          <ul className="flex flex-col gap-1 text-[13px]">
            {steps.map((s) => (
              <li key={s.name}>
                <span className={s.state === "error" ? "text-danger" : s.state === "warning" || s.state === "pending" ? "text-warning" : "text-success"}>{s.state === "error" ? "Falhou" : s.state === "pending" ? "Pendente" : s.state === "warning" ? "Atenção" : "Feito"}</span>
                {" · "}
                {s.name}
                {s.detail ? <span className="text-muted"> — {s.detail}</span> : null}
              </li>
            ))}
          </ul>
        )}
        {password && (
          <div className="flex flex-col gap-2">
            <p className="text-[13px] font-semibold">Guarde agora: esta senha de postmaster@{mail.domain} não aparece de novo.</p>
            <CopyBox value={password} />
          </div>
        )}
      </div>
    </Section>
  );
}

function Steps({ mail, check }: { mail: MailView; check: MailCheck }) {
  return (
    <Section title="Passo a passo até a nota 10" help="Na ordem em que costuma travar. Cada passo diz o que está certo e o que fazer.">
      <ol className="flex flex-col divide-y divide-border">
        {stepGroups.map((g, n) => {
          const items = check.items.filter((i) => g.ids(i.id));
          const state = worst(items);
          return (
            <li key={g.title} className="flex flex-col gap-2 py-4 first:pt-0 last:pb-0">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-[14px] font-semibold">
                  {n + 1}. {g.title}
                </h3>
                <StateMark state={state} />
              </div>
              <p className="max-w-[640px] text-[13px] text-muted">{g.help}</p>
              <ul className="flex flex-col gap-2">
                {items
                  .filter((i) => i.state !== "ok" || items.length === 1)
                  .map((i) => (
                    <li key={i.id} className="text-[13px]">
                      <p className="font-medium">
                        {i.title}
                        {i.optional ? <span className="font-normal text-muted"> (recomendado)</span> : null}
                      </p>
                      <p className="text-muted">{i.detail}</p>
                      {i.fix && i.state !== "ok" && <p className="mt-0.5">{i.fix}</p>}
                      {i.link && (
                        <a href={i.link} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 font-medium text-accent no-underline hover:underline">
                          Abrir página do provedor
                          <ExternalLink className="size-3.5" aria-hidden="true" />
                        </a>
                      )}
                    </li>
                  ))}
                {state === "ok" && items.length > 1 && <li className="text-[13px] text-muted">Todos os {items.length} itens conferidos estão certos.</li>}
              </ul>
              {n === 1 && state !== "ok" && <PTRRequest mail={mail} check={check} />}
              {n === 2 && state === "error" && <Port25Help mail={mail} check={check} />}
            </li>
          );
        })}
      </ol>
    </Section>
  );
}

function PTRRequest({ mail, check }: { mail: MailView; check: MailCheck }) {
  const ip = mail.ptr?.ip || check.ip;
  const text = check.provider?.ticket || `Please set the PTR/rDNS of ${ip} to ${mail.hostname}. The A record already exists.`;
  return (
    <div className="flex flex-col gap-2">
      <p className="text-[13px] font-semibold">Texto pronto para pedir ao provedor{check.provider ? ` (${check.provider.name})` : ""}</p>
      <CopyBox value={text} />
      {check.provider?.ptr_link && !check.items.some((i) => i.id === "ptr" && i.link === check.provider?.ptr_link) && (
        <a href={check.provider.ptr_link} target="_blank" rel="noopener noreferrer" className="inline-flex w-fit items-center gap-1 text-[13px] font-medium text-accent no-underline hover:underline">
          Abrir o lugar do provedor para pedir
          <ExternalLink className="size-3.5" aria-hidden="true" />
        </a>
      )}
      <p className="text-[12px] text-muted">O painel não consegue criar o PTR: só quem controla o IP (o provedor do servidor) pode. Crie o registro A de {mail.hostname} antes de pedir.</p>
    </div>
  );
}

function Port25Help({ mail, check }: { mail: MailView; check: MailCheck }) {
  const p = check.provider;
  return (
    <div className="flex flex-col gap-1 text-[13px]">
      <p className="font-semibold">O que fazer</p>
      <ul className="ml-4 list-disc text-muted">
        <li>{p?.port25_how || "Peça a liberação da porta 25 de saída ao provedor do servidor."}</li>
        <li>Ou envie por um relay (serviço de envio) pela porta 587: o recebimento continua direto no seu servidor. {mail.relay ? `Relay atual: ${mail.relay.host}.` : "Veja “Relay de envio” mais abaixo."}</li>
      </ul>
      {p?.port25_link && (
        <a href={p.port25_link} target="_blank" rel="noopener noreferrer" className="inline-flex w-fit items-center gap-1 font-medium text-accent no-underline hover:underline">
          Abrir a página do provedor
          <ExternalLink className="size-3.5" aria-hidden="true" />
        </a>
      )}
    </div>
  );
}

function Clients({ mail }: { mail: MailView }) {
  const rows: [string, string][] = [
    ["Servidor (entrada e saída)", mail.hostname],
    ["Receber (IMAP, com SSL)", "porta 993"],
    ["Enviar (SMTP, com SSL)", "porta 465"],
    ["Enviar (SMTP, STARTTLS)", "porta 587"],
    ["Usuário", `o e-mail completo, como ana@${mail.domain}`],
    ["Senha", "a da caixa de e-mail"],
  ];
  return (
    <Section title="Configurar no celular ou no Outlook" help="Use estes dados ao adicionar a conta no aplicativo de e-mail.">
      <dl className="grid gap-x-6 gap-y-2 text-[13px] sm:grid-cols-[220px_1fr]">
        {rows.map(([k, v]) => (
          <div key={k} className="contents">
            <dt className="text-muted">{k}</dt>
            <dd className="font-medium break-all">{v}</dd>
          </div>
        ))}
      </dl>
      {mail.webmail && (
        <p className="mt-3 text-[13px]">
          Também dá para ler pelo navegador:{" "}
          <a href={mail.webmail} target="_blank" rel="noopener noreferrer" className="font-medium text-accent no-underline hover:underline">
            {mail.webmail.replace("https://", "")}
          </a>
        </p>
      )}
    </Section>
  );
}

function Relay({ mail }: { mail: MailView }) {
  return (
    <Section title="Relay de envio (só se a porta 25 estiver bloqueada)" help="Um relay é um serviço que entrega os e-mails por você, pela porta 587. Use se o provedor do servidor não libera a porta 25 de saída.">
      <div className="flex flex-col gap-2 text-[13px]">
        {mail.relay ? (
          <p>
            Relay ligado: <b>{mail.relay.host}</b>, porta {mail.relay.port}
            {mail.relay.user ? `, usuário ${mail.relay.user}` : ""}.
          </p>
        ) : (
          <p className="text-muted">Nenhum relay configurado: o servidor entrega direto.</p>
        )}
        <p className="text-muted">
          Para ligar, abra a aba <b>Variáveis</b> desta aplicação e preencha MAIL_RELAY_HOST, MAIL_RELAY_PORT, MAIL_RELAY_USER e MAIL_RELAY_PASSWORD. Publique de novo e use “Conferir de novo”. Inclua o serviço no SPF do domínio (o painel mescla ao criar os registros).
        </p>
        <button
          type="button"
          className="w-fit cursor-pointer text-[13px] font-medium text-accent hover:underline"
          onClick={() => {
            window.location.hash = "variaveis";
          }}
        >
          Ir para as variáveis
        </button>
      </div>
    </Section>
  );
}

function FinalTest({ mail }: { mail: MailView }) {
  return (
    <Section title="Teste final" help="Mostra como os grandes provedores veem as suas mensagens.">
      <ol className="ml-4 flex list-decimal flex-col gap-2 text-[13px]">
        <li>
          Crie uma caixa e, num aplicativo de e-mail ou no webmail, envie uma mensagem para o endereço que o{" "}
          <a href="https://www.mail-tester.com/" target="_blank" rel="noopener noreferrer" className="font-medium text-accent no-underline hover:underline">
            mail-tester.com
          </a>{" "}
          mostra na página. Escreva um texto de verdade (assunto e algumas frases), não só uma imagem.
        </li>
        <li>Volte ao mail-tester e veja a nota: 10/10 é o objetivo, e ele diz o que ainda tira pontos.</li>
        <li>
          Para uma segunda opinião, mande uma mensagem para <code>check-auth@verifier.port25.com</code>: ele responde com o resultado de SPF, DKIM e DMARC.
        </li>
      </ol>
      <p className="mt-3 max-w-[640px] text-[13px] text-muted">
        IP novo precisa de reputação: comece com poucas dezenas de mensagens por dia, para quem costuma responder, e dobre a cada 2 ou 3 dias. Mandar muito de uma vez faz o Gmail e o Outlook mandarem para o spam. Ajuda ter um endereço de {`postmaster@${mail.domain}`} lido de verdade.
      </p>
    </Section>
  );
}

function Technical({ check }: { check: MailCheck }) {
  return (
    <details className="rounded-[14px] border border-border bg-surface p-4 sm:p-5">
      <summary className="cursor-pointer text-[15px] font-semibold select-none">Avançado: todas as conferências</summary>
      <ul className="mt-3 flex flex-col gap-3">
        {check.items.map((i) => (
          <li key={i.id} className="text-[13px]">
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
              <StateMark state={i.state} />
              <code>{i.id}</code>
              <span className="font-medium">{i.title}</span>
            </div>
            <p className="mt-0.5 text-muted">{i.detail}</p>
            {i.fix && i.state !== "ok" && <p>{i.fix}</p>}
          </li>
        ))}
      </ul>
      <p className="mt-3 text-[12px] text-muted">IP público conferido: {check.ip}</p>
    </details>
  );
}
