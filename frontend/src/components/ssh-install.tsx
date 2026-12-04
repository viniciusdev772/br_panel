"use client";

import { Button, Description, Form, Input, Label, Spinner, TextArea, TextField } from "@heroui/react";
import { CircleCheck, CircleDashed, CircleX, Eye, EyeOff, ShieldCheck } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { FormError } from "@/components/form-error";
import { act, actStream, errorText } from "@/lib/api";

// "Tenho a senha ou chave": the panel logs into the new machine over SSH and installs the agent.
// Two calls to /servers/ssh/check (the host key to confirm, then the login and a look at the
// system) and one streamed /servers/ssh/install. The credential lives only in this component's
// state and in those requests; the server never stores it.

type Check = {
  ok: boolean;
  step?: "host_key" | "system";
  fingerprint?: string;
  system?: string;
  distro?: string;
  arch?: string;
  systemd?: boolean;
  root?: boolean;
  sudo?: boolean;
  ready?: boolean;
  need_passphrase?: boolean;
  warning?: string;
  error?: string;
};

type Phase = "form" | "confirm" | "summary" | "installing" | "waiting" | "done" | "failed";

/** Lines of the install stream: "==> text" are steps, the rest is log. */
function parseStream(text: string) {
  const lines = text.split("\n");
  const steps = lines.filter((l) => l.startsWith("==> ")).map((l) => l.slice(4).trim());
  const last = [...lines].reverse().find((l) => l.startsWith("[ok]") || l.startsWith("[erro]")) ?? "";
  return { steps, ok: last.startsWith("[ok]"), failed: last.startsWith("[erro]"), final: last.replace(/^\[(ok|erro)\]\s*/, "") };
}

export function SshInstall({ name, known, onClose, onJoined, onLock }: { name: string; known: string[]; onClose: () => void; onJoined: () => void; onLock: (locked: boolean) => void }) {
  const [phase, setPhase] = useState<Phase>("form");
  const [host, setHost] = useState("");
  const [user, setUser] = useState("root");
  const [port, setPort] = useState("22");
  const [password, setPassword] = useState("");
  const [showPass, setShowPass] = useState(false);
  const [key, setKey] = useState("");
  const [useKey, setUseKey] = useState(false);
  const [keyPass, setKeyPass] = useState("");
  const [needPass, setNeedPass] = useState(false);
  const [fp, setFp] = useState("");
  const [info, setInfo] = useState<Check | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [log, setLog] = useState("");
  const abort = useRef<AbortController | null>(null);
  const joined = known.includes(name);

  const creds = useMemo(
    () => ({ host: host.trim(), port: port.trim() || "22", user: user.trim() || "root", password: useKey ? "" : password, key: useKey ? key : "", key_passphrase: useKey ? keyPass : "" }),
    [host, port, user, password, key, useKey, keyPass],
  );
  const stream = parseStream(log);

  // After "[ok]" the agent still has to dial the panel: look for it until it shows up.
  useEffect(() => {
    if (phase !== "waiting") return;
    if (joined) {
      setPhase("done");
      return;
    }
    const t = setInterval(onJoined, 3000);
    return () => clearInterval(t);
  }, [phase, joined, onJoined]);

  useEffect(() => () => abort.current?.abort(), []);

  // The name cannot change once the connection started.
  useEffect(() => {
    onLock(phase !== "form");
  }, [phase, onLock]);

  const wipe = () => {
    setPassword("");
    setKey("");
    setKeyPass("");
  };

  const hostKey = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!/^[a-z][a-z0-9-]{1,31}$/.test(name)) return setError("O nome do servidor deve ter de 2 a 32 letras minúsculas, números e -, começando com letra.");
    if (!creds.host) return setError("Informe o endereço do servidor.");
    if (useKey ? !key.trim() : !password) return setError(useKey ? "Cole a chave privada." : "Informe a senha.");
    setBusy(true);
    setError("");
    try {
      // The key goes along so the panel can say whether it is encrypted before the fingerprint step.
      const r = (await act("/servers/ssh/check", { host: creds.host, port: creds.port, user: creds.user, key: creds.key, key_passphrase: creds.key_passphrase })) as unknown as Check;
      if (r.need_passphrase) {
        setNeedPass(true);
        setError("Esta chave é protegida por uma frase. Digite a frase da chave para continuar.");
        return;
      }
      setFp(r.fingerprint ?? "");
      setPhase("confirm");
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  const system = async () => {
    setBusy(true);
    setError("");
    try {
      const r = (await act("/servers/ssh/check", { ...creds, fingerprint: fp })) as unknown as Check;
      setInfo(r);
      setPhase("summary");
    } catch (err) {
      setError(errorText(err));
      setPhase("form");
    } finally {
      setBusy(false);
    }
  };

  const install = async () => {
    setPhase("installing");
    setError("");
    setLog("");
    const ctl = new AbortController();
    abort.current = ctl;
    try {
      const text = await actStream("/servers/ssh/install", { ...creds, fingerprint: fp, name }, setLog, ctl.signal);
      wipe();
      const s = parseStream(text);
      if (s.ok) {
        setPhase("waiting");
        onJoined();
      } else {
        setError(s.final || "A instalação não terminou. Veja o registro abaixo.");
        setPhase("failed");
      }
    } catch (err) {
      if (ctl.signal.aborted) return;
      setError(errorText(err));
      setPhase("failed");
    }
  };

  const back = () => {
    setError("");
    setPhase("form");
  };

  return (
    <>
      <div className="flex flex-col gap-4">
        <FormError message={error} />

        {phase === "form" && (
          <Form id="ssh-form" className="flex flex-col gap-4" onSubmit={hostKey}>
            <TextField isRequired name="host" value={host} onChange={setHost} autoFocus>
              <Label>Endereço do servidor</Label>
              <Input className="mono" placeholder="203.0.113.10" autoComplete="off" spellCheck={false} />
              <Description>O IP ou o nome da VPS que quer ligar.</Description>
            </TextField>

            {!useKey ? (
              <TextField name="password" type={showPass ? "text" : "password"} value={password} onChange={setPassword}>
                <Label>Senha do servidor</Label>
                <div className="flex items-center gap-2">
                  <Input className="flex-1" autoComplete="new-password" spellCheck={false} />
                  <Button type="button" variant="secondary" isIconOnly aria-label={showPass ? "Esconder a senha" : "Mostrar a senha"} onPress={() => setShowPass((v) => !v)}>
                    {showPass ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
                  </Button>
                </div>
                <Description>A senha é usada só agora e não fica guardada.</Description>
              </TextField>
            ) : (
              <TextField name="key" value={key} onChange={setKey}>
                <Label>Chave privada</Label>
                <TextArea className="mono min-h-32" rows={6} placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" autoComplete="off" spellCheck={false} />
                <Description>A chave é usada só agora e não fica guardada.</Description>
              </TextField>
            )}
            {useKey && needPass && (
              <TextField name="key_passphrase" type="password" value={keyPass} onChange={setKeyPass} isRequired autoFocus>
                <Label>Frase da chave</Label>
                <Input autoComplete="new-password" spellCheck={false} />
                <Description>A frase que protege a chave privada. Também não fica guardada.</Description>
              </TextField>
            )}
            <button type="button" className="self-start text-[13px] font-semibold text-accent hover:underline" onClick={() => setUseKey((v) => !v)}>
              {useKey ? "Usar senha em vez de chave" : "Usar chave em vez de senha"}
            </button>

            <details className="rounded-[10px] border border-border px-3 py-2">
              <summary className="cursor-pointer text-[13px] font-medium">Avançado</summary>
              <div className="mt-3 grid gap-3 sm:grid-cols-2">
                <TextField name="user" value={user} onChange={setUser}>
                  <Label>Usuário</Label>
                  <Input className="mono" autoComplete="off" spellCheck={false} />
                </TextField>
                <TextField name="port" value={port} onChange={setPort} inputMode="numeric">
                  <Label>Porta SSH</Label>
                  <Input className="mono" autoComplete="off" />
                </TextField>
              </div>
            </details>
          </Form>
        )}

        {phase === "confirm" && (
          <div className="flex flex-col gap-3">
            <p className="flex items-start gap-2 font-medium">
              <ShieldCheck className="mt-0.5 size-5 shrink-0 text-accent" aria-hidden="true" />
              Confirme que é o seu servidor
            </p>
            <code className="block rounded-[10px] border border-border bg-surface-secondary p-3 break-all select-all">{fp}</code>
            <p className="text-[13px] text-muted">
              Esta é a impressão digital que o servidor mostrou. Para conferir, rode no próprio servidor: <code className="break-all">ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub</code>. Se for igual, continue.
            </p>
          </div>
        )}

        {phase === "summary" && info && (
          <div className="flex flex-col gap-3">
            <dl className="divide-y divide-separator rounded-[14px] border border-border bg-surface">
              <Row term="Sistema">{[info.distro || info.system, info.arch].filter(Boolean).join(" · ") || "—"}</Row>
              <Row term="Acesso">{info.root ? "administrador (root)" : info.sudo ? "com sudo" : "sem permissão de administrador"}</Row>
              <Row term="systemd">{info.systemd ? "sim" : "não"}</Row>
            </dl>
            {info.warning ? (
              <p className="flex items-start gap-2 text-warning">
                <CircleX className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
                {info.warning}
              </p>
            ) : (
              <p className="flex items-start gap-2">
                <CircleCheck className="mt-0.5 size-4 shrink-0 text-success" aria-hidden="true" />
                Tudo certo para instalar. Leva cerca de um minuto.
              </p>
            )}
          </div>
        )}

        {(phase === "installing" || phase === "waiting" || phase === "done" || phase === "failed") && (
          <div className="flex flex-col gap-3">
            <ol className="flex flex-col gap-2" aria-live="polite">
              {stream.steps.map((s, i) => {
                const last = i === stream.steps.length - 1;
                const running = last && phase === "installing";
                return (
                  <li key={`${i}-${s}`} className="flex items-start gap-2">
                    {running ? (
                      <Spinner size="sm" className="mt-0.5" aria-hidden="true" />
                    ) : last && phase === "failed" ? (
                      <CircleX className="mt-0.5 size-4 shrink-0 text-danger" aria-hidden="true" />
                    ) : (
                      <CircleCheck className="mt-0.5 size-4 shrink-0 text-success" aria-hidden="true" />
                    )}
                    <span>{s}</span>
                  </li>
                );
              })}
              {phase === "installing" && stream.steps.length === 0 && (
                <li className="flex items-center gap-2 text-muted">
                  <Spinner size="sm" aria-hidden="true" />
                  Conectando ao servidor…
                </li>
              )}
              {phase === "waiting" && (
                <li className="flex items-center gap-2 text-muted">
                  <Spinner size="sm" aria-hidden="true" />
                  Esperando o servidor se ligar ao painel…
                </li>
              )}
              {phase === "done" && (
                <li className="flex items-start gap-2 font-medium">
                  <CircleCheck className="mt-0.5 size-5 shrink-0 text-success" aria-hidden="true" />
                  Pronto. {name} já aparece na lista com o uso de processador, memória e disco.
                </li>
              )}
            </ol>
            {log && (
              <details className="rounded-[10px] border border-border px-3 py-2">
                <summary className="cursor-pointer text-[13px] font-medium">Ver o registro completo</summary>
                <pre className="mono mt-2 max-h-56 overflow-auto text-[12px] leading-[18px] whitespace-pre-wrap break-all">{log}</pre>
              </details>
            )}
            {phase === "waiting" && (
              <p className="flex items-start gap-2 rounded-[10px] bg-surface-secondary p-3 text-[13px] text-muted">
                <CircleDashed className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
                Se demorar: libere a porta do painel para entrada neste servidor, no firewall da hospedagem.
              </p>
            )}
          </div>
        )}
      </div>

      <div className="mt-6 flex flex-wrap justify-end gap-2">
        {phase === "form" && (
          <>
            <Button variant="ghost" onPress={onClose}>
              Cancelar
            </Button>
            <Button type="submit" form="ssh-form" isPending={busy}>
              {({ isPending }) => (
                <>
                  {isPending && <Spinner color="current" size="sm" />}
                  Conectar
                </>
              )}
            </Button>
          </>
        )}
        {phase === "confirm" && (
          <>
            <Button variant="ghost" onPress={back}>
              Voltar
            </Button>
            <Button onPress={system} isPending={busy}>
              {({ isPending }) => (
                <>
                  {isPending && <Spinner color="current" size="sm" />}
                  É o meu servidor
                </>
              )}
            </Button>
          </>
        )}
        {phase === "summary" && (
          <>
            <Button variant="ghost" onPress={back}>
              Voltar
            </Button>
            <Button onPress={install} isDisabled={!info?.ready}>
              Instalar
            </Button>
          </>
        )}
        {phase === "installing" && (
          <Button variant="ghost" onPress={onClose}>
            Fechar (continua em segundo plano)
          </Button>
        )}
        {phase === "waiting" && <Button onPress={onClose}>Ainda não, fechar</Button>}
        {phase === "done" && <Button onPress={onClose}>Fechar</Button>}
        {phase === "failed" && (
          <>
            <Button variant="ghost" onPress={onClose}>
              Fechar
            </Button>
            <Button onPress={back}>Tentar de novo</Button>
          </>
        )}
      </div>
    </>
  );
}

function Row({ term, children }: { term: string; children: React.ReactNode }) {
  return (
    <div className="flex gap-4 px-4 py-3">
      <dt className="w-24 shrink-0 text-[13px] font-medium text-muted">{term}</dt>
      <dd className="min-w-0 flex-1">{children}</dd>
    </div>
  );
}
