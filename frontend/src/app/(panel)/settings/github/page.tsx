"use client";

import { Button, Disclosure, Skeleton, Spinner } from "@heroui/react";
import { CircleCheck, CircleX, ExternalLink } from "lucide-react";
import Link from "next/link";
import { useState } from "react";
import useSWR, { mutate } from "swr";
import { CopyBox } from "@/components/copy-box";
import { FormError } from "@/components/form-error";
import { act, getJSON } from "@/lib/api";
import { Field, Outcome, Section, useAction } from "../parts";

// GET /api/v1/github (Go: internal/server/api_github.go): no key, no secret.
type GitHubView = {
  webhook_enabled: boolean;
  app_enabled: boolean;
  webhook_url: string;
  has_cloudflare: boolean;
  panel_domain: string;
  panel_ready: boolean;
  on_panel_domain: boolean;
  need_email: boolean;
  publishing: boolean;
  publish_error?: string;
  install_url?: string;
  settings_url?: string;
};

const KEY = "/api/v1/github";

export default function GitHubPage() {
  const { data: g } = useSWR(KEY, getJSON<GitHubView>, {
    // While the panel is being published (Nginx + SSL) the state changes by itself.
    refreshInterval: (d) => (d && d.panel_domain && !d.panel_ready && !d.publish_error ? 4000 : 0),
  });
  if (!g) return <Skeleton className="h-48 rounded-[14px]" />;
  return (
    <div className="flex flex-col gap-8">
      <Connect g={g} />
      <Manual g={g} />
    </div>
  );
}

function Connect({ g }: { g: GitHubView }) {
  return (
    <Section
      id="github"
      title="GitHub"
      intro="O painel cria um App no seu GitHub para publicar a cada push e clonar repositórios privados. Você só confirma lá."
    >
      <p className="flex items-center gap-2 font-medium">
        {g.app_enabled ? <CircleCheck className="size-4 text-success" aria-hidden="true" /> : <CircleX className="size-4 text-muted" aria-hidden="true" />}
        {g.app_enabled ? "Ligado" : "Ainda não ligado"}
      </p>
      {g.app_enabled ? <Connected g={g} /> : !g.panel_domain ? <NeedDomain g={g} /> : !g.panel_ready ? <Publishing g={g} /> : !g.on_panel_domain ? <MoveToDomain g={g} /> : <Create />}
    </Section>
  );
}

function Connected({ g }: { g: GitHubView }) {
  return (
    <>
      <p className="text-muted">O App está ligado. Falta instalá-lo em cada repositório que deve publicar sozinho.</p>
      <div className="flex flex-wrap gap-3">
        {g.install_url && (
          <a href={g.install_url} target="_blank" rel="noreferrer" className="no-underline">
            <Button type="button">
              Instalar nos repositórios
              <ExternalLink className="size-4" />
            </Button>
          </a>
        )}
        <Link href="/settings/#github" className="no-underline">
          <Button type="button" variant="ghost">
            Desligar, em Geral
          </Button>
        </Link>
      </div>
      <p className="text-[13.5px] text-muted">Depois, ligue “Publicar a cada push” no serviço.</p>
    </>
  );
}

function NeedDomain({ g }: { g: GitHubView }) {
  const [domain, setDomain] = useState("");
  const [email, setEmail] = useState("");
  const a = useAction();
  if (!g.has_cloudflare) {
    return (
      <p className="text-muted">
        O GitHub só entrega pushes a um endereço HTTPS público, então o painel precisa de um domínio próprio. Defina o domínio do painel em{" "}
        <Link href="/settings/#endereco" className="text-accent underline">
          Geral
        </Link>{" "}
        (com o DNS já apontando para este servidor) ou ligue a Cloudflare em Geral para o painel criar o registro DNS por você. Depois volte aqui.
      </p>
    );
  }
  return (
    <form
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault();
        a.run(async () => (await act("/github/domain", { domain: domain.trim().toLowerCase(), acme_email: g.need_email ? email.trim() : undefined }), mutate(KEY)), "Registro criado. Publicando o painel e emitindo o cadeado.");
      }}
    >
      <p className="text-muted">O GitHub só entrega pushes a um endereço HTTPS público. Como a Cloudflare está ligada, o painel cria o registro DNS, publica o painel e emite o cadeado.</p>
      <Field label="Domínio do painel" value={domain} onChange={setDomain} placeholder="painel.exemplo.com.br" hint="De uma zona da sua conta Cloudflare. O registro A aponta para este servidor." required />
      {g.need_email && <Field label="E-mail do Let's Encrypt" type="email" value={email} onChange={setEmail} autoComplete="email" required />}
      <div>
        <Button type="submit" isPending={a.busy}>
          Criar registro e publicar o painel
        </Button>
      </div>
      <Outcome error={a.error} done={a.done} />
    </form>
  );
}

function Publishing({ g }: { g: GitHubView }) {
  const a = useAction();
  if (g.publish_error) {
    return (
      <div className="flex flex-col gap-3">
        <FormError message={`Não foi possível emitir o cadeado de ${g.panel_domain}. ${g.publish_error}`} />
        <p className="text-[13.5px] text-muted">Confira se o DNS de {g.panel_domain} aponta para este servidor e se o e-mail do Let’s Encrypt está salvo em Geral. O Let’s Encrypt limita a 5 falhas por hora.</p>
        <div>
          <Button type="button" isPending={a.busy} onPress={() => a.run(async () => (await act("/github/publish"), mutate(KEY)), "Tentando de novo.")}>
            Tentar de novo
          </Button>
        </div>
        <Outcome error={a.error} done={a.done} />
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-3" aria-live="polite">
      <p className="flex items-center gap-2">
        <Spinner size="sm" aria-label="Publicando" />
        Publicando <b>{g.panel_domain}</b> e emitindo o cadeado.
      </p>
      <p className="text-[13.5px] text-muted">O painel espera o DNS propagar e tenta até 3 vezes; pode levar alguns minutos. Esta tela atualiza sozinha.</p>
    </div>
  );
}

function MoveToDomain({ g }: { g: GitHubView }) {
  return (
    <>
      <p className="text-muted">
        O painel já abre em <b>https://{g.panel_domain}</b>. Continue por lá (será preciso entrar de novo), porque o GitHub devolve você a esse endereço.
      </p>
      {g.settings_url && (
        <div>
          <a href={g.settings_url} className="no-underline">
            <Button type="button">
              Abrir em {g.panel_domain}
              <ExternalLink className="size-4" />
            </Button>
          </a>
        </div>
      )}
    </>
  );
}

function Create() {
  // The manifest form posts to github.com, which the CSP of every page of this interface forbids.
  // The panel serves one small page (/github/app/new) with the one exception, so this is a link.
  return (
    <>
      <p className="text-muted">Tudo pronto. O painel monta o App com aviso de push e permissão só de leitura do código; você confirma no GitHub e volta para cá sozinho.</p>
      <ol className="list-decimal pl-5 text-[14px] text-muted">
        <li>Clique em criar. Abre uma página do painel que leva você ao GitHub.</li>
        <li>No GitHub, confira o nome do App e confirme.</li>
        <li>O painel guarda a chave e o segredo. Depois é só instalar o App nos repositórios.</li>
      </ol>
      <div>
        <a href="/github/app/new" className="no-underline">
          <Button type="button">
            Criar o App no GitHub
            <ExternalLink className="size-4" />
          </Button>
        </a>
      </div>
    </>
  );
}

function Manual({ g }: { g: GitHubView }) {
  return (
    <section className="border-t border-separator pt-6">
      <Disclosure>
        <Disclosure.Heading>
          <Button slot="trigger" variant="ghost" className="-ml-3">
            <span className="text-[17px] font-semibold">Configuração manual (avançado)</span>
            <Disclosure.Indicator />
          </Button>
        </Disclosure.Heading>
        <Disclosure.Content>
          <Disclosure.Body className="flex max-w-[640px] flex-col gap-3 pt-4">
            <p className="text-muted">Prefere criar o App você mesmo? No GitHub: Settings, Developer settings, GitHub Apps, New GitHub App.</p>
            <p className="text-[14px] font-medium">Endereço do webhook (HTTPS público, content type application/json)</p>
            <CopyBox value={g.webhook_url} />
            <ul className="list-disc pl-5 text-[14px] text-muted">
              <li>Defina um segredo do webhook e salve o mesmo valor em Geral.</li>
              <li>Permissão do repositório: Contents, somente leitura. Evento: Push.</li>
              <li>Gere uma chave privada (.pem) e cole o conteúdo e o App ID em Geral.</li>
              <li>Instale o App nos repositórios e ligue “Publicar a cada push” no serviço.</li>
            </ul>
            <p className="text-[13.5px] text-muted">Webhook: {g.webhook_enabled ? "ativo" : "desligado"}.</p>
          </Disclosure.Body>
        </Disclosure.Content>
      </Disclosure>
    </section>
  );
}
