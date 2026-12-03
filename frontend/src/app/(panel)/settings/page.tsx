"use client";

import { AlertDialog, Button, Disclosure, Label, ListBox, Select, Skeleton } from "@heroui/react";
import { CircleCheck, CircleX, TriangleAlert } from "lucide-react";
import Link from "next/link";
import { useState } from "react";
import useSWR from "swr";
import { act, getJSON } from "@/lib/api";
import { bytes } from "@/lib/format";
import { saveSettings, useSettings, type SettingsView } from "./data";
import { Field, Outcome, Section, useAction } from "./parts";
import { PrivateNetwork } from "./network";

export default function SettingsPage() {
  const { data: v } = useSettings();
  if (!v) {
    return (
      <div className="flex flex-col gap-8">
        <Skeleton className="h-40 rounded-[14px]" />
        <Skeleton className="h-40 rounded-[14px]" />
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-8">
      <Account v={v} />
      <Address v={v} />
      <GitHub v={v} />
      <Assistant v={v} />
      <Cloudflare v={v} />
      <BuildCache />
      <System v={v} />
      <PrivateNetwork v={v} />
    </div>
  );
}

function Account({ v }: { v: SettingsView }) {
  const [cur, setCur] = useState("");
  const [next, setNext] = useState("");
  const [again, setAgain] = useState("");
  const a = useAction();
  return (
    <Section
      id="conta"
      title="Conta"
      intro={
        <>
          Você entra como <b className="text-foreground">{v.user}</b>. Ao trocar a senha, os outros acessos são encerrados.
        </>
      }
      busy={a.busy}
      saveLabel="Trocar senha"
      onSubmit={async () => {
        const ok = await a.run(() => saveSettings(v, { current_password: cur, new_password: next, new_password2: again }), "Senha trocada.");
        if (ok) (setCur(""), setNext(""), setAgain(""));
      }}
    >
      <Field label="Senha atual" type="password" autoComplete="current-password" value={cur} onChange={setCur} required />
      <Field label="Nova senha" type="password" autoComplete="new-password" value={next} onChange={setNext} hint="Pelo menos 12 caracteres." required />
      <Field label="Repita a nova senha" type="password" autoComplete="new-password" value={again} onChange={setAgain} required />
      <Outcome error={a.error} done={a.done} />
    </Section>
  );
}

function Address({ v }: { v: SettingsView }) {
  const [domain, setDomain] = useState(v.panel_domain);
  const [email, setEmail] = useState(v.acme_email);
  const a = useAction();
  return (
    <Section
      id="endereco"
      title="Endereço do painel"
      intro="Com um domínio próprio o painel passa a abrir em https://seu-dominio, com cadeado. Isso também é preciso para o GitHub avisar de cada push."
      busy={a.busy}
      onSubmit={() => a.run(() => saveSettings(v, { panel_domain: domain, acme_email: email }), "Salvo. Se mudou o domínio, o painel está sendo publicado; pode levar alguns minutos.")}
    >
      <Field label="Domínio do painel (opcional)" value={domain} onChange={setDomain} placeholder="painel.exemplo.com.br" hint="O DNS desse nome precisa apontar para este servidor. Em branco, o painel continua pelo endereço do servidor." />
      <Field
        label="E-mail para o certificado (opcional)"
        value={email}
        onChange={setEmail}
        type="email"
        autoComplete="email"
        hint="O Let's Encrypt usa para emitir e renovar o cadeado sozinho, no painel e nos domínios dos projetos."
      />
      <Outcome error={a.error} done={a.done} />
    </Section>
  );
}

function GitHub({ v }: { v: SettingsView }) {
  const g = v.github;
  const on = g.app_enabled;
  const a = useAction();
  return (
    <Section
      id="github"
      title="GitHub"
      intro="Publica sozinho a cada push e deixa clonar repositórios privados."
      action={
        <>
          <Link href="/settings/github/" className="no-underline">
            <Button variant={on ? "secondary" : "primary"} type="button">
              {on ? "Gerenciar" : "Ligar ao GitHub"}
            </Button>
          </Link>
          {on && (
            <AlertDialog>
              <Button variant="ghost" className="text-danger" type="button">
                Desligar
              </Button>
              <AlertDialog.Backdrop>
                <AlertDialog.Container>
                  <AlertDialog.Dialog className="sm:max-w-[420px]">
                    {({ close }) => (
                      <>
                        <AlertDialog.Header>
                          <AlertDialog.Icon status="danger" />
                          <AlertDialog.Heading>Desligar o GitHub?</AlertDialog.Heading>
                        </AlertDialog.Header>
                        <AlertDialog.Body>
                          <p>O painel esquece o App e a chave. Os projetos continuam no ar, mas deixam de publicar sozinhos e de clonar repositórios privados.</p>
                        </AlertDialog.Body>
                        <AlertDialog.Footer>
                          <Button variant="ghost" slot="close">
                            Cancelar
                          </Button>
                          <Button
                            variant="danger"
                            onPress={async () => {
                              await a.run(() => saveSettings(v, { clear_github: true }), "GitHub desligado.");
                              close();
                            }}
                          >
                            Desligar
                          </Button>
                        </AlertDialog.Footer>
                      </>
                    )}
                  </AlertDialog.Dialog>
                </AlertDialog.Container>
              </AlertDialog.Backdrop>
            </AlertDialog>
          )}
        </>
      }
    >
      <p className="flex items-center gap-2 font-medium">
        {on ? <CircleCheck className="size-4 text-success" aria-hidden="true" /> : <CircleX className="size-4 text-muted" aria-hidden="true" />}
        {on ? "Ligado" : "Ainda não ligado"}
      </p>
      {on && g.install_url && (
        <p className="text-muted">
          Falta algum repositório?{" "}
          <a href={g.install_url} className="text-accent underline">
            Instale o App nele
          </a>
          .
        </p>
      )}
      {!on && <p className="text-muted">O painel monta o App no GitHub por você; você só confirma lá. É preciso ter um domínio do painel.</p>}
      <Outcome error={a.error} done={a.done} />
    </Section>
  );
}

const providers = [
  { id: "openrouter", name: "OpenRouter", format: "chat", url: "https://openrouter.ai/api/v1", model: "anthropic/claude-sonnet-4.5" },
  { id: "openai", name: "OpenAI", format: "chat", url: "https://api.openai.com/v1", model: "" },
  { id: "anthropic", name: "Anthropic", format: "messages", url: "https://api.anthropic.com/v1", model: "" },
  { id: "ollama", name: "Servidor local (Ollama)", format: "chat", url: "http://localhost:11434/v1", model: "" },
  { id: "other", name: "Outro", format: "chat", url: "", model: "" },
];

const formats = [
  { id: "chat", name: "Chat Completions (o mais comum)" },
  { id: "responses", name: "Responses" },
  { id: "messages", name: "Messages (Anthropic)" },
];

function Assistant({ v }: { v: SettingsView }) {
  const found = providers.find((p) => p.id !== "other" && p.url === v.ai.base_url);
  const [prov, setProv] = useState(found?.id ?? "other");
  const [format, setFormat] = useState(v.ai.format || "chat");
  const [url, setUrl] = useState(v.ai.base_url);
  const [model, setModel] = useState(v.ai.model);
  const [key, setKey] = useState("");
  const a = useAction();
  const pick = (id: string) => {
    setProv(id);
    const p = providers.find((x) => x.id === id);
    if (p && id !== "other") {
      setFormat(p.format);
      setUrl(p.url);
    }
  };
  return (
    <Section
      id="ia"
      title="Assistente de IA"
      intro="Um assistente que opera o painel por você. Ele só faz mudanças depois que você aprova. O texto da conversa, com trechos de logs, vai para o provedor escolhido."
      busy={a.busy}
      onSubmit={async () => {
        const ok = await a.run(() => saveSettings(v, { ai_format: format, ai_base_url: url, ai_model: model, ai_key: key }), model ? "Assistente ligado." : "Salvo. Sem modelo, o assistente fica desligado.");
        if (ok) setKey("");
      }}
      action={
        v.ai.has_key || v.ai.model ? (
          <Button
            type="button"
            variant="ghost"
            className="text-danger"
            onPress={() => a.run(() => saveSettings(v, { ai_model: "", clear_ai: true }), "Assistente desligado e chave removida.")}
          >
            Remover chave e desligar
          </Button>
        ) : undefined
      }
    >
      <Select value={prov} onChange={(k) => pick(String(k))}>
        <Label>Provedor</Label>
        <Select.Trigger>
          <Select.Value />
          <Select.Indicator />
        </Select.Trigger>
        <Select.Popover>
          <ListBox>
            {providers.map((p) => (
              <ListBox.Item key={p.id} id={p.id} textValue={p.name}>
                {p.name}
                <ListBox.ItemIndicator />
              </ListBox.Item>
            ))}
          </ListBox>
        </Select.Popover>
      </Select>
      <Field label="Modelo" value={model} onChange={setModel} placeholder={providers.find((p) => p.id === prov)?.model || "nome do modelo"} hint="Precisa aceitar chamada de ferramentas. Em branco, o assistente fica desligado." />
      <Field
        label="Chave da API"
        type="password"
        value={key}
        onChange={setKey}
        hint={v.ai.has_key ? "Chave salva. Preencha só para trocar." : "Pode ficar em branco num servidor local."}
        placeholder={v.ai.has_key ? "••••••••••••" : ""}
      />
      {prov === "other" && (
        <>
          <Field label="Endereço da API" value={url} onChange={setUrl} placeholder="https://…/v1" />
          <Select value={format} onChange={(k) => setFormat(String(k))}>
            <Label>Formato da API</Label>
            <Select.Trigger>
              <Select.Value />
              <Select.Indicator />
            </Select.Trigger>
            <Select.Popover>
              <ListBox>
                {formats.map((f) => (
                  <ListBox.Item key={f.id} id={f.id} textValue={f.name}>
                    {f.name}
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                ))}
              </ListBox>
            </Select.Popover>
          </Select>
        </>
      )}
      <Outcome error={a.error} done={a.done} />
    </Section>
  );
}

function Cloudflare({ v }: { v: SettingsView }) {
  const [email, setEmail] = useState(v.cloudflare.email);
  const [token, setToken] = useState("");
  const a = useAction();
  return (
    <Section
      id="cloudflare"
      title="Cloudflare (opcional)"
      intro="Ao publicar um projeto com domínio, o painel cria o registro DNS sozinho antes de emitir o cadeado. O domínio precisa estar na sua conta Cloudflare."
      busy={a.busy}
      onSubmit={async () => {
        const ok = await a.run(() => saveSettings(v, { cloudflare_email: email, cloudflare_token: token }), "Cloudflare conferida e salva.");
        if (ok) setToken("");
      }}
      action={
        v.cloudflare.has_token ? (
          <Button type="button" variant="ghost" className="text-danger" onPress={() => a.run(() => saveSettings(v, { clear_cloudflare: true }), "Cloudflare removida.")}>
            Remover
          </Button>
        ) : undefined
      }
    >
      <Field
        label="Chave ou token da Cloudflare"
        type="password"
        value={token}
        onChange={setToken}
        placeholder={v.cloudflare.has_token ? "••••••••••••" : ""}
        hint={v.cloudflare.has_token ? "Credencial salva. Preencha só para trocar." : "Prefira um token restrito com o modelo \"Editar DNS da zona\"."}
      />
      <Field label="E-mail da conta (só para a Global API Key)" type="email" autoComplete="email" value={email} onChange={setEmail} hint="Com um token restrito, deixe em branco." />
      <Outcome error={a.error} done={a.done} />
    </Section>
  );
}

type CacheInfo = {
  dir: string;
  total: number;
  items: { name: string; label: string; bytes: number }[];
  // Each other server keeps its own cache; one that did not answer carries `error`.
  servers?: { node: string; total: number; error?: string }[];
};

function BuildCache() {
  const { data, mutate } = useSWR("/api/cache", getJSON<CacheInfo>);
  const a = useAction();
  const items = (data?.items ?? []).filter((i) => i.bytes > 0);
  const go = (path: string, form: Record<string, string> = {}) =>
    a.run(async () => {
      const r = await act(path, form);
      await mutate();
      return r;
    });
  return (
    <Section
      id="cache"
      title="Cache de builds"
      intro="Os pacotes que os builds baixam (npm, pip, Go e outros) ficam numa pasta só, para cada um ser baixado uma vez."
      action={
        <>
          <Button type="button" variant="secondary" isDisabled={a.busy} onPress={() => go("/cache/prune", { days: "30" })}>
            Limpar os antigos
          </Button>
          <Button type="button" variant="ghost" className="text-danger" isDisabled={a.busy} onPress={() => go("/cache/clear")}>
            Limpar tudo
          </Button>
        </>
      }
    >
      <p>
        {data?.servers && data.servers.length > 0 ? "Neste servidor ocupa " : "Ocupa "}
        <b>{data ? bytes(data.total) : "…"}</b>
        {items.length > 0 && <span className="text-muted"> · {items.map((i) => `${i.label} ${bytes(i.bytes)}`).join(" · ")}</span>}
      </p>
      {data?.servers && data.servers.length > 0 && (
        <ul className="flex flex-col gap-1" aria-label="Cache em cada servidor">
          {data.servers.map((s) => (
            <li key={s.node} className="flex flex-wrap gap-x-2">
              <span className="font-medium">{s.node}</span>
              {s.error ? <span className="text-warning">sem resposta: {s.error}</span> : <span className="text-muted">{bytes(s.total)}</span>}
            </li>
          ))}
        </ul>
      )}
      <p className="text-muted">“Os antigos” são os pacotes que nenhum build usa há 30 dias. Limpar tudo faz o próximo build de cada projeto baixar tudo de novo.</p>
      <Outcome error={a.error} done={a.done} />
    </Section>
  );
}

function System({ v }: { v: SettingsView }) {
  const [f, setF] = useState({
    public_ip: v.public_ip,
    app_user: v.app_user,
    db_user: v.db_user,
    node_version: v.node_version,
    nginx_dir: v.nginx_dir,
    acme_root: v.acme_root,
    cert_dir: v.cert_dir,
    unit_dir: v.unit_dir,
    cluster_port: v.cluster_port,
  });
  const set = (k: keyof typeof f) => (x: string) => setF((o) => ({ ...o, [k]: x }));
  const a = useAction();
  const bad = v.checks.filter((c) => !c.ok);
  return (
    <section id="sistema" className="border-t border-separator pt-8">
      <Disclosure>
        <Disclosure.Heading>
          <Button slot="trigger" variant="ghost" className="-ml-3">
            <span className="text-[17px] font-semibold">Sistema (avançado)</span>
            <Disclosure.Indicator />
          </Button>
        </Disclosure.Heading>
        <Disclosure.Content>
          <Disclosure.Body className="pt-4">
            <form
              className="flex max-w-[560px] flex-col gap-4"
              onSubmit={(e) => {
                e.preventDefault();
                a.run(() => saveSettings(v, f), "Salvo. Mudar a porta dos outros servidores exige reiniciar o painel.");
              }}
            >
              <p className="text-muted">Os padrões servem para Ubuntu e Debian com Nginx, Certbot e systemd. Só mude se o seu servidor for diferente.</p>
              <ul className="flex flex-col gap-1.5" aria-label="Verificação do servidor">
                {v.checks.map((c) => (
                  <li key={c.name} className="flex items-start gap-2">
                    {c.ok ? <CircleCheck className="mt-0.5 size-4 shrink-0 text-success" aria-hidden="true" /> : c.optional ? <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" /> : <CircleX className="mt-0.5 size-4 shrink-0 text-danger" aria-hidden="true" />}
                    <span>
                      {c.name}
                      {!c.ok && <span className="text-muted"> — {c.hint}</span>}
                    </span>
                  </li>
                ))}
              </ul>
              {bad.length === 0 && <p className="text-muted">Tudo o que o painel precisa está instalado.</p>}
              <Field label="IP público do servidor" value={f.public_ip} onChange={set("public_ip")} hint={`Usado nos endereços automáticos (nome.IP.sslip.io). Em branco, o painel usa ${v.detected_ip || "o IP da placa de rede"}. Preencha em nuvens atrás de NAT (AWS, Google Cloud, Oracle).`} />
              <Field label="Usuário que roda os projetos" value={f.app_user} onChange={set("app_user")} hint="Ex.: brapps. Criado se não existir; roda sem privilégios de root." />
              <Field label="Usuário que roda os bancos" value={f.db_user} onChange={set("db_user")} hint="Criado ao adicionar o primeiro banco." />
              <Field label="Versão do Node.js" value={f.node_version} onChange={set("node_version")} hint="Ex.: 24, 22, 20.18.1 ou lts/*. Ao mudar, o painel instala a nova versão em segundo plano." />
              <Field label="Pasta dos sites do Nginx" value={f.nginx_dir} onChange={set("nginx_dir")} />
              <Field label="Pasta do desafio do Let's Encrypt (ACME)" value={f.acme_root} onChange={set("acme_root")} />
              <Field label="Pasta dos certificados" value={f.cert_dir} onChange={set("cert_dir")} />
              <Field label="Pasta das units do systemd" value={f.unit_dir} onChange={set("unit_dir")} />
              <Field label="Porta dos outros servidores" value={f.cluster_port} onChange={set("cluster_port")} placeholder={String(v.cluster_port_default)} hint="Onde os agentes de outras VPS se ligam (TCP). Só abre depois do primeiro convite." />
              <div className="flex flex-wrap items-center gap-3">
                <Button type="submit" isPending={a.busy}>
                  Salvar
                </Button>
              </div>
              <Outcome error={a.error} done={a.done} />
            </form>
          </Disclosure.Body>
        </Disclosure.Content>
      </Disclosure>
    </section>
  );
}
