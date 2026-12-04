"use client";

import { AlertDialog, Button, Checkbox, Disclosure, Label, ListBox, Modal, Select, Skeleton } from "@heroui/react";
import { BellRing, CloudUpload, Pause, Play, Plus, Send, Trash2 } from "lucide-react";
import { useState } from "react";
import useSWR from "swr";
import { FormError } from "@/components/form-error";
import { act, errorText, getJSON } from "@/lib/api";
import { useSettings } from "../data";
import { Field, Outcome, useAction } from "../parts";

type Channel = { id: number; name: string; kind: string; target: string; topics: string[]; apps: string[]; enabled: boolean; broken?: boolean };
type Target = { id: number; name: string; endpoint: string; region: string; bucket: string; prefix: string; keep: number; apps: string[]; dbs: string[]; broken?: boolean };

export default function IntegrationsPage() {
  return (
    <div className="flex flex-col gap-12">
      <Notices />
      <Copies />
    </div>
  );
}

function Block({ id, title, intro, add, children }: { id: string; title: string; intro: string; add: React.ReactNode; children: React.ReactNode }) {
  return (
    <section id={id} aria-labelledby={`${id}-t`} className="scroll-mt-6">
      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <div className="max-w-[560px]">
          <h2 id={`${id}-t`} className="text-[17px] leading-6 font-semibold">
            {title}
          </h2>
          <p className="mt-1 text-[14px] leading-[22px] text-muted">{intro}</p>
        </div>
        {add}
      </div>
      {children}
    </section>
  );
}

function Empty({ icon, text }: { icon: React.ReactNode; text: string }) {
  return (
    <div className="flex items-center gap-3 rounded-[14px] border border-dashed border-border px-4 py-5 text-muted">
      {icon}
      <span>{text}</span>
    </div>
  );
}

function Remove({ what, warn, onConfirm }: { what: string; warn: string; onConfirm: () => Promise<void> }) {
  const [error, setError] = useState("");
  return (
    <AlertDialog>
      <Button size="sm" variant="ghost" className="text-danger" aria-label={`Remover ${what}`}>
        <Trash2 className="size-4" />
        Remover
      </Button>
      <AlertDialog.Backdrop>
        <AlertDialog.Container>
          <AlertDialog.Dialog className="sm:max-w-[420px]">
            {({ close }) => (
              <>
                <AlertDialog.Header>
                  <AlertDialog.Icon status="danger" />
                  <AlertDialog.Heading>Remover {what}?</AlertDialog.Heading>
                </AlertDialog.Header>
                <AlertDialog.Body className="flex flex-col gap-3">
                  <p>{warn}</p>
                  <FormError message={error} />
                </AlertDialog.Body>
                <AlertDialog.Footer>
                  <Button variant="ghost" slot="close">
                    Cancelar
                  </Button>
                  <Button
                    variant="danger"
                    onPress={async () => {
                      try {
                        await onConfirm();
                        close();
                      } catch (e) {
                        setError(errorText(e));
                      }
                    }}
                  >
                    Remover
                  </Button>
                </AlertDialog.Footer>
              </>
            )}
          </AlertDialog.Dialog>
        </AlertDialog.Container>
      </AlertDialog.Backdrop>
    </AlertDialog>
  );
}

// ---- Avisos ----

const kindNames: Record<string, string> = { email: "E-mail (SMTP)", discord: "Discord", slack: "Slack", telegram: "Telegram", ntfy: "ntfy", webhook: "Webhook (JSON)" };

function Notices() {
  const { data, mutate } = useSWR("/api/notify", getJSON<Channel[]>);
  const [adding, setAdding] = useState(false);
  const a = useAction();
  const run = (path: string, ok: string) =>
    a.run(async () => {
      const r = await act(path);
      await mutate();
      return { ...r, message: r.message || ok };
    });
  return (
    <Block
      id="avisos"
      title="Avisos"
      intro="Receba uma mensagem quando uma publicação termina ou falha, um backup não conclui ou um projeto cai. O envio é em segundo plano: se o serviço de mensagens estiver fora do ar, o painel não é afetado."
      add={
        <Button onPress={() => setAdding(true)}>
          <Plus className="size-4" />
          Adicionar canal
        </Button>
      }
    >
      <div className="flex flex-col gap-3">
        <Outcome error={a.error} done={a.done} />
        {!data ? (
          <Skeleton className="h-20 rounded-[14px]" />
        ) : data.length === 0 ? (
          <Empty icon={<BellRing className="size-5" aria-hidden="true" />} text="Nenhum canal ainda. Adicione o Discord, Slack, Telegram, ntfy ou um webhook." />
        ) : (
          <ul className="divide-y divide-separator rounded-[14px] border border-border">
            {data.map((c) => (
              <li key={c.id} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                <div className="min-w-0">
                  <p className="font-medium">
                    {c.name} <span className="font-normal text-muted">· {kindNames[c.kind] ?? c.kind}{!c.enabled && " · pausado"}</span>
                  </p>
                  <p className="truncate text-[13.5px] text-muted">
                    {c.target} · {c.apps.length ? `só de ${c.apps.join(", ")}` : "de todos os projetos e bancos"}
                  </p>
                </div>
                <div className="flex flex-wrap items-center gap-1">
                  <Button size="sm" variant="ghost" isDisabled={c.broken || a.busy} onPress={() => run(`/notify/${c.id}/test`, "Mensagem de teste enviada.")}>
                    <Send className="size-4" />
                    Testar
                  </Button>
                  <Button size="sm" variant="ghost" isDisabled={a.busy} onPress={() => run(`/notify/${c.id}/toggle`, c.enabled ? "Canal pausado." : "Canal ativado.")}>
                    {c.enabled ? <Pause className="size-4" /> : <Play className="size-4" />}
                    {c.enabled ? "Pausar" : "Ativar"}
                  </Button>
                  <Remove
                    what={`o canal ${c.name}`}
                    warn="Os avisos deste canal param de chegar."
                    onConfirm={async () => {
                      await act(`/notify/${c.id}/delete`);
                      await mutate();
                    }}
                  />
                </div>
              </li>
            ))}
          </ul>
        )}
      </div>
      <AddChannel open={adding} onClose={() => setAdding(false)} onAdded={() => mutate()} />
    </Block>
  );
}

function AddChannel({ open, onClose, onAdded }: { open: boolean; onClose: () => void; onAdded: () => void }) {
  const { data: s } = useSettings();
  const [name, setName] = useState("");
  const [kind, setKind] = useState("discord");
  const [url, setUrl] = useState("");
  const [token, setToken] = useState("");
  const [chat, setChat] = useState("");
  const [priv, setPriv] = useState(false);
  const [topics, setTopics] = useState<string[]>([]);
  const [apps, setApps] = useState("");
  const a = useAction();
  // E-mail (SMTP): POST /notify takes host, port, user, password, from, to, tls (starttls|tls|none) and private (internal/server/notify.go).
  const [smtp, setSmtp] = useState({ host: "", port: "587", user: "", from: "", to: "", tls: "starttls" });
  const isMail = kind === "email";
  const wantsURL = kind !== "telegram" && !isMail;
  const close = () => {
    onClose();
    a.clear();
  };
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const mail = isMail ? { host: smtp.host, port: smtp.port, user: smtp.user, password: token, from: smtp.from, to: smtp.to, tls: smtp.tls } : {};
    const ok = await a.run(() => act("/notify", { name, kind, url: wantsURL ? url : "", token: isMail ? "" : token, chat: kind === "telegram" ? chat : "", private: priv && (kind === "ntfy" || kind === "webhook" || isMail), topics, apps, ...mail }), "Canal criado. Use Testar para ver a mensagem chegar.");
    if (ok) {
      onAdded();
      setName("");
      setUrl("");
      setToken("");
      setChat("");
      onClose();
    }
  };
  return (
    <Modal.Backdrop isOpen={open} onOpenChange={(o) => !o && close()}>
      <Modal.Container scroll="outside">
        <Modal.Dialog className="sm:max-w-[520px]">
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Icon className="bg-accent-soft text-accent-soft-foreground">
              <BellRing className="size-5" />
            </Modal.Icon>
            <Modal.Heading>Adicionar canal de avisos</Modal.Heading>
          </Modal.Header>
          <Modal.Body className="p-1">
            <form id="novo-canal" className="flex flex-col gap-4" onSubmit={submit}>
              <FormError message={a.error} />
              <Field label="Nome do canal" value={name} onChange={setName} placeholder="equipe-discord" hint="Letras minúsculas, números e -." required />
              <Select value={kind} onChange={(k) => setKind(String(k))}>
                <Label>Onde enviar</Label>
                <Select.Trigger>
                  <Select.Value />
                  <Select.Indicator />
                </Select.Trigger>
                <Select.Popover>
                  <ListBox>
                    {[...new Set(["email", ...(s?.notify.kinds ?? Object.keys(kindNames))])].map((k) => (
                      <ListBox.Item key={k} id={k} textValue={kindNames[k] ?? k}>
                        {kindNames[k] ?? k}
                        <ListBox.ItemIndicator />
                      </ListBox.Item>
                    ))}
                  </ListBox>
                </Select.Popover>
              </Select>
              {wantsURL && (
                <Field
                  label={kind === "ntfy" ? "Endereço do tópico" : "Endereço do webhook"}
                  value={url}
                  onChange={setUrl}
                  placeholder={{ discord: "https://discord.com/api/webhooks/…", slack: "https://hooks.slack.com/services/…", ntfy: "https://ntfy.sh/seu-topico", webhook: "https://…" }[kind]}
                  required
                />
              )}
              {isMail && (
                <>
                  <div className="grid gap-4 sm:grid-cols-[1fr_120px]">
                    <Field label="Servidor de e-mail (SMTP)" value={smtp.host} onChange={(v) => setSmtp((o) => ({ ...o, host: v }))} placeholder="smtp.exemplo.com" required />
                    <Field label="Porta" type="number" value={smtp.port} onChange={(v) => setSmtp((o) => ({ ...o, port: v }))} required />
                  </div>
                  <Select
                    value={smtp.tls}
                    onChange={(k) => {
                      setSmtp((o) => ({ ...o, tls: String(k), port: k === "tls" ? "465" : k === "starttls" ? "587" : o.port }));
                      if (k === "none") setPriv(true); // the backend refuses no-TLS unless the server is marked private
                    }}
                  >
                    <Label>Segurança da conexão</Label>
                    <Select.Trigger>
                      <Select.Value />
                      <Select.Indicator />
                    </Select.Trigger>
                    <Select.Popover>
                      <ListBox>
                        {(
                          [
                            ["starttls", "STARTTLS (porta 587)"],
                            ["tls", "TLS direto (porta 465)"],
                            ["none", "Sem criptografia (só rede privada)"],
                          ] as const
                        ).map(([id, text]) => (
                          <ListBox.Item key={id} id={id} textValue={text}>
                            {text}
                            <ListBox.ItemIndicator />
                          </ListBox.Item>
                        ))}
                      </ListBox>
                    </Select.Popover>
                  </Select>
                  <Field label="Usuário" value={smtp.user} onChange={(v) => setSmtp((o) => ({ ...o, user: v }))} autoComplete="off" />
                  <Field label="Senha" type="password" value={token} onChange={setToken} autoComplete="new-password" />
                  <Field label="Remetente" value={smtp.from} onChange={(v) => setSmtp((o) => ({ ...o, from: v }))} placeholder="painel@exemplo.com" required />
                  <Field label="Destinatários" value={smtp.to} onChange={(v) => setSmtp((o) => ({ ...o, to: v }))} placeholder="voce@exemplo.com, equipe@exemplo.com" hint="Separe por vírgula." required />
                </>
              )}
              {kind === "telegram" && (
                <>
                  <Field label="Token do bot" type="password" value={token} onChange={setToken} required />
                  <Field label="Chat" value={chat} onChange={setChat} hint="O número do chat ou @canal." required />
                </>
              )}
              <p className="text-[13px] text-muted">O endereço, a senha e o token ficam guardados criptografados e nunca aparecem de novo.</p>
              <Disclosure>
                <Disclosure.Heading>
                  <Button slot="trigger" variant="ghost" size="sm" className="-ml-2">
                    Avançado
                    <Disclosure.Indicator />
                  </Button>
                </Disclosure.Heading>
                <Disclosure.Content>
                  <Disclosure.Body className="flex flex-col gap-4 pt-2">
                    <fieldset className="flex flex-col gap-2">
                      <legend className="mb-1 text-[14px] font-medium">Assuntos</legend>
                      <p className="text-[13px] text-muted">Sem marcar nada, o canal recebe os padrões (tudo, menos “backup concluído”).</p>
                      {(s?.notify.topics ?? []).map((t) => (
                        <Checkbox key={t.id} isSelected={topics.includes(t.id)} onChange={(on) => setTopics((o) => (on ? [...o, t.id] : o.filter((x) => x !== t.id)))}>
                          <Checkbox.Content>
                            <Checkbox.Control>
                              <Checkbox.Indicator />
                            </Checkbox.Control>
                            {t.label}
                          </Checkbox.Content>
                        </Checkbox>
                      ))}
                    </fieldset>
                    <Field label="Só destes projetos ou bancos" value={apps} onChange={setApps} hint="Nomes separados por vírgula. Vazio = todos." />
                    {kind === "ntfy" && <Field label="Token do tópico (se for protegido)" type="password" value={token} onChange={setToken} />}
                    {(kind === "ntfy" || kind === "webhook" || isMail) && (
                      <Checkbox isSelected={priv} onChange={setPriv}>
                        <Checkbox.Content>
                          <Checkbox.Control>
                            <Checkbox.Indicator />
                          </Checkbox.Control>
                          Servidor meu, em rede privada (aceita endereços internos{isMail ? " e conexão sem criptografia" : " e http"})
                        </Checkbox.Content>
                      </Checkbox>
                    )}
                  </Disclosure.Body>
                </Disclosure.Content>
              </Disclosure>
            </form>
          </Modal.Body>
          <Modal.Footer>
            <Button variant="ghost" onPress={close}>
              Cancelar
            </Button>
            <Button type="submit" form="novo-canal" isPending={a.busy}>
              Adicionar canal
            </Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}

// ---- Cópias externas (S3) ----

type Preset = { id: string; name: string; extra?: { label: string; placeholder: string; hint: string; initial?: string }; endpoint: (x: string) => string; region: (x: string) => string; pathStyle: boolean; keyHint: string };

const presets: Preset[] = [
  {
    id: "r2",
    name: "Cloudflare R2",
    extra: { label: "ID da conta Cloudflare", placeholder: "a1b2c3…", hint: "Está no painel do R2, ao lado do nome do bucket." },
    endpoint: (x) => `https://${x.trim() || "ID-DA-CONTA"}.r2.cloudflarestorage.com`,
    region: () => "auto",
    pathStyle: true,
    keyHint: "No R2: Gerenciar tokens de API, com permissão de leitura e escrita no bucket.",
  },
  {
    id: "aws",
    name: "AWS S3",
    extra: { label: "Região do bucket", placeholder: "us-east-1", hint: "Ex.: us-east-1, sa-east-1.", initial: "us-east-1" },
    endpoint: (x) => `https://s3.${x.trim() || "us-east-1"}.amazonaws.com`,
    region: (x) => x.trim() || "us-east-1",
    pathStyle: false,
    keyHint: "Chave de acesso de um usuário IAM com acesso só a esse bucket.",
  },
  {
    id: "b2",
    name: "Backblaze B2",
    extra: { label: "Região do bucket", placeholder: "us-west-004", hint: "Aparece no endereço S3 do bucket, ex.: us-west-004.", initial: "us-west-004" },
    endpoint: (x) => `https://s3.${x.trim() || "us-west-004"}.backblazeb2.com`,
    region: (x) => x.trim() || "us-west-004",
    pathStyle: true,
    keyHint: "No B2: Application Keys, restrita ao bucket.",
  },
  { id: "other", name: "MinIO ou outro", endpoint: () => "", region: () => "us-east-1", pathStyle: true, keyHint: "Chaves de acesso do seu servidor S3." },
];

function Copies() {
  const { data, mutate } = useSWR("/api/backup-targets", getJSON<Target[]>);
  const [adding, setAdding] = useState(false);
  const a = useAction();
  const test = (id: number) =>
    a.run(async () => {
      const r = await act(`/backup-targets/${id}/test`);
      return r;
    }, "Teste concluído: o painel conseguiu gravar e apagar um arquivo no bucket.");
  return (
    <Block
      id="copias"
      title="Cópias externas"
      intro="Além de guardar os backups no servidor, o painel pode mandar uma cópia para um armazenamento na nuvem compatível com S3. Se o envio falhar, o backup continua no servidor e você recebe um aviso. Depois de criar o destino, escolha-o na aba de armazenamento de cada projeto ou banco."
      add={
        <Button onPress={() => setAdding(true)}>
          <Plus className="size-4" />
          Adicionar destino
        </Button>
      }
    >
      <div className="flex flex-col gap-3">
        <Outcome error={a.error} done={a.done} />
        {!data ? (
          <Skeleton className="h-20 rounded-[14px]" />
        ) : data.length === 0 ? (
          <Empty icon={<CloudUpload className="size-5" aria-hidden="true" />} text="Nenhum destino ainda. Cloudflare R2, AWS S3, Backblaze B2 e MinIO funcionam." />
        ) : (
          <ul className="divide-y divide-separator rounded-[14px] border border-border">
            {data.map((t) => {
              const users = [...t.apps, ...t.dbs];
              return (
                <li key={t.id} className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                  <div className="min-w-0">
                    <p className="font-medium">
                      {t.name} <span className="font-normal text-muted">· bucket {t.bucket}{t.prefix && ` · pasta ${t.prefix}`}</span>
                    </p>
                    <p className="truncate text-[13.5px] text-muted">
                      {t.endpoint} · guarda as últimas {t.keep} de cada
                      {t.broken && " · segredo ilegível, recrie o destino"}
                    </p>
                    <p className="text-[13.5px] text-muted">{users.length ? `Usado por ${users.join(", ")}` : "Nenhum projeto ou banco usa este destino ainda"}</p>
                  </div>
                  <div className="flex items-center gap-1">
                    <Button size="sm" variant="ghost" isDisabled={t.broken || a.busy} onPress={() => test(t.id)}>
                      <Send className="size-4" />
                      Testar
                    </Button>
                    <Remove
                      what={`o destino ${t.name}`}
                      warn="Os arquivos que já estão no bucket continuam lá. Projetos e bancos que usavam este destino voltam a guardar os backups só neste servidor."
                      onConfirm={async () => {
                        await act(`/backup-targets/${t.id}/delete`);
                        await mutate();
                      }}
                    />
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </div>
      <AddTarget open={adding} onClose={() => setAdding(false)} onAdded={() => mutate()} />
    </Block>
  );
}

function AddTarget({ open, onClose, onAdded }: { open: boolean; onClose: () => void; onAdded: () => void }) {
  const [presetId, setPresetId] = useState("r2");
  const preset = presets.find((p) => p.id === presetId) ?? presets[0];
  const [name, setName] = useState("nuvem");
  const [extra, setExtra] = useState("");
  const [bucket, setBucket] = useState("");
  const [access, setAccess] = useState("");
  const [secret, setSecret] = useState("");
  // Advanced: null = follow the preset, a string = the person edited it.
  const [endpoint, setEndpoint] = useState<string | null>(null);
  const [region, setRegion] = useState<string | null>(null);
  const [prefix, setPrefix] = useState("");
  const [keep, setKeep] = useState("");
  const [pathStyle, setPathStyle] = useState<boolean | null>(null);
  const a = useAction();

  const pick = (id: string) => {
    setPresetId(id);
    setExtra(presets.find((p) => p.id === id)?.extra?.initial ?? "");
    setEndpoint(null);
    setRegion(null);
    setPathStyle(null);
  };
  const ep = endpoint ?? preset.endpoint(extra);
  const rg = region ?? preset.region(extra);
  const ps = pathStyle ?? preset.pathStyle;
  const close = () => {
    onClose();
    a.clear();
  };
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    const ok = await a.run(() => act("/backup-targets", { name, endpoint: ep, region: rg, bucket, prefix, access_key: access, secret_key: secret, keep, path_style: ps }), "Destino criado. Use Testar para conferir o acesso.");
    if (ok) {
      onAdded();
      setBucket("");
      setAccess("");
      setSecret("");
      onClose();
    }
  };
  return (
    <Modal.Backdrop isOpen={open} onOpenChange={(o) => !o && close()}>
      <Modal.Container scroll="outside">
        <Modal.Dialog className="sm:max-w-[520px]">
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Icon className="bg-accent-soft text-accent-soft-foreground">
              <CloudUpload className="size-5" />
            </Modal.Icon>
            <Modal.Heading>Adicionar destino de cópias</Modal.Heading>
          </Modal.Header>
          <Modal.Body className="p-1">
            <form id="novo-destino" className="flex flex-col gap-4" onSubmit={submit}>
              <FormError message={a.error} />
              <Select value={presetId} onChange={(k) => pick(String(k))}>
                <Label>Onde ficam as cópias</Label>
                <Select.Trigger>
                  <Select.Value />
                  <Select.Indicator />
                </Select.Trigger>
                <Select.Popover>
                  <ListBox>
                    {presets.map((p) => (
                      <ListBox.Item key={p.id} id={p.id} textValue={p.name}>
                        {p.name}
                        <ListBox.ItemIndicator />
                      </ListBox.Item>
                    ))}
                  </ListBox>
                </Select.Popover>
              </Select>
              {preset.extra && <Field label={preset.extra.label} value={extra} onChange={setExtra} placeholder={preset.extra.placeholder} hint={preset.extra.hint} required />}
              <Field label="Bucket" value={bucket} onChange={setBucket} required />
              <Field label="Chave de acesso" value={access} onChange={setAccess} hint={preset.keyHint} required />
              <Field label="Chave secreta" type="password" value={secret} onChange={setSecret} hint="Guardada criptografada; não aparece de novo." required />
              <Field label="Nome do destino" value={name} onChange={setName} hint="Letras minúsculas, números e -. É o nome que você escolhe nos projetos e bancos." required />
              <Disclosure>
                <Disclosure.Heading>
                  <Button slot="trigger" variant="ghost" size="sm" className="-ml-2">
                    Avançado
                    <Disclosure.Indicator />
                  </Button>
                </Disclosure.Heading>
                <Disclosure.Content>
                  <Disclosure.Body className="flex flex-col gap-4 pt-2">
                    <Field label="Endereço do servidor S3" value={ep} onChange={setEndpoint} required />
                    <Field label="Região" value={rg} onChange={setRegion} />
                    <Field label="Pasta dentro do bucket" value={prefix} onChange={setPrefix} placeholder="painel/servidor1" hint="Opcional." />
                    <Field label="Quantas cópias guardar de cada projeto ou banco" value={keep} onChange={setKeep} placeholder="14" hint="De 1 a 365. O painel só apaga arquivos dentro de apps/NOME e db/NOME." />
                    <Checkbox isSelected={ps} onChange={setPathStyle}>
                      <Checkbox.Content>
                        <Checkbox.Control>
                          <Checkbox.Indicator />
                        </Checkbox.Control>
                        Endereço no estilo servidor/bucket (marque para MinIO, R2 e B2; desmarque para AWS)
                      </Checkbox.Content>
                    </Checkbox>
                  </Disclosure.Body>
                </Disclosure.Content>
              </Disclosure>
            </form>
          </Modal.Body>
          <Modal.Footer>
            <Button variant="ghost" onPress={close}>
              Cancelar
            </Button>
            <Button type="submit" form="novo-destino" isPending={a.busy}>
              Adicionar destino
            </Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}
