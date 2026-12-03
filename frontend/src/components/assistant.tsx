"use client";

import { Button, Drawer, Spinner, TextArea, useOverlayState } from "@heroui/react";
import { Check, ShieldQuestion, Sparkles, Terminal, Trash2, X } from "lucide-react";
import { Fragment, useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { useSession } from "@/lib/session";

// The assistant of the panel (POST /ai/chat). The browser keeps the conversation and sends it back
// each time; the server answers with JSON lines: text, call, result, confirm, state, error.

/** Dispatch this event on window to open the drawer from anywhere (the command palette does). */
export const OPEN_ASSISTANT = "brpanel:assistant";

type Call = { id: string; name: string; args?: unknown; out?: string; done?: boolean };
type Msg = { role: "user" | "assistant"; text?: string; calls?: Call[] };
type Event = { t: string; id?: string; name?: string; text?: string; cmd?: string; messages?: Msg[] };
type Confirm = { id: string; cmd: string };

type Item =
  | { key: string; kind: "user" | "assistant" | "error"; text: string }
  | { key: string; kind: "call"; id: string; label: string; out: string; bad: boolean };

const storeKey = "brpanel-ai-sheet";
const bad = (s: string) => /^(ERRO|RECUSADO)/.test(s);
let seq = 0;
const nextKey = () => `i${++seq}`;

function load(): Msg[] {
  try {
    const v = JSON.parse(sessionStorage.getItem(storeKey) ?? "[]");
    if (!Array.isArray(v) || v.length === 0) return [];
    const last = v[v.length - 1] as Msg;
    // A call still waiting for approval cannot be answered after a reload.
    if (last.role === "assistant" && (last.calls ?? []).some((c) => !c.done)) v.pop();
    return v as Msg[];
  } catch {
    return [];
  }
}

function itemsOf(hist: Msg[]): Item[] {
  const out: Item[] = [];
  for (const m of hist) {
    if (m.role === "user") {
      out.push({ key: nextKey(), kind: "user", text: m.text ?? "" });
      continue;
    }
    if (m.text) out.push({ key: nextKey(), kind: "assistant", text: m.text });
    for (const c of m.calls ?? []) {
      const args = c.args && typeof c.args === "object" ? JSON.stringify(c.args) : "";
      out.push({ key: nextKey(), kind: "call", id: c.id, label: c.name + (args && args !== "{}" ? " " + args : ""), out: c.out || "(sem saída)", bad: bad(c.out ?? "") });
    }
  }
  return out;
}

/** The page the user is on, in the classic path form the server understands for context. */
function pageNow(): string {
  return window.location.pathname.replace(/^\/app(?=\/)/, "") || "/";
}

function suggestions(path: string): { t: string; q: string }[] {
  const app = /^\/apps\/([^/]+)/.exec(path)?.[1];
  if (app && app !== "_" && app !== "new") {
    return [
      { t: "Por que a publicação falhou?", q: `Analise a última publicação do projeto "${app}": leia o log, ache a causa e diga como corrigir.` },
      { t: "O site está no ar?", q: `Teste se o projeto "${app}" responde e me diga o estado dele (serviço, porta, logs recentes).` },
    ];
  }
  return [
    { t: "Resumo do servidor", q: "Dê um resumo do servidor: projetos, bancos, o que está com problema e o que devo olhar primeiro." },
    { t: "Publicar um projeto", q: "Quero publicar um projeto a partir de um repositório Git. Me guie e pergunte só o que for preciso." },
    { t: "Algo está com problema?", q: "Veja todos os projetos e bancos e me diga se algum está com problema, com a causa provável." },
  ];
}

/** Text with `code`, **bold** and code fences, built as React nodes (never as HTML). */
function Rich({ text }: { text: string }) {
  const parts = text.split(/```[a-z]*\n?/);
  return (
    <>
      {parts.map((part, i) => {
        if (i % 2) {
          return (
            <pre key={i} className="my-2 overflow-x-auto rounded-[10px] bg-surface-secondary p-3 text-[12.5px] leading-5">
              {part.replace(/\n$/, "")}
            </pre>
          );
        }
        const t = (i > 0 ? part.replace(/^\n+/, "") : part).replace(i < parts.length - 1 ? /\n+$/ : /$^/, "");
        return (
          <Fragment key={i}>
            {t.split(/(`[^`\n]+`|\*\*[^*\n]+\*\*)/).map((tok, j): ReactNode => {
              if (/^`[^`]+`$/.test(tok)) return <code key={j}>{tok.slice(1, -1)}</code>;
              if (/^\*\*[^*]+\*\*$/.test(tok)) return <strong key={j}>{tok.slice(2, -2)}</strong>;
              return tok;
            })}
          </Fragment>
        );
      })}
    </>
  );
}

/** AssistantButton is the header button plus the side drawer with the conversation. */
export function AssistantButton({ className }: { className?: string }) {
  const state = useOverlayState();
  const { data: session } = useSession();
  const { open } = state;

  useEffect(() => {
    window.addEventListener(OPEN_ASSISTANT, open);
    return () => window.removeEventListener(OPEN_ASSISTANT, open);
  }, [open]);

  return (
    <>
      <Button variant="secondary" size="sm" className={className} onPress={state.open} aria-haspopup="dialog">
        <Sparkles className="size-4" aria-hidden="true" />
        Assistente
      </Button>
      <Drawer.Backdrop isOpen={state.isOpen} onOpenChange={state.setOpen}>
        <Drawer.Content placement="right">
          <Drawer.Dialog aria-label="Assistente" className="w-[92vw] sm:w-[460px]">
            <Drawer.CloseTrigger />
            <Chat ready={!!session?.aiReady} csrf={session?.csrf ?? ""} active={state.isOpen} />
          </Drawer.Dialog>
        </Drawer.Content>
      </Drawer.Backdrop>
    </>
  );
}

function Chat({ ready, csrf, active }: { ready: boolean; csrf: string; active: boolean }) {
  const [items, setItems] = useState<Item[]>([]);
  const [busy, setBusy] = useState(false);
  const [pending, setPending] = useState<Confirm[]>([]);
  const [draft, setDraft] = useState("");
  const [path, setPath] = useState("/");
  const hist = useRef<Msg[]>([]);
  const live = useRef<string | null>(null); // key of the assistant bubble being streamed
  const end = useRef<HTMLDivElement>(null);
  const abort = useRef<AbortController | null>(null);

  useEffect(() => {
    hist.current = load();
    setItems(itemsOf(hist.current));
  }, []);
  useEffect(() => {
    if (active) setPath(pageNow());
  }, [active]);
  useEffect(() => {
    end.current?.scrollIntoView({ block: "end" });
  }, [items, pending]);
  useEffect(() => () => abort.current?.abort(), []);

  const push = (it: Item) => setItems((l) => [...l, it]);
  const patch = (key: string, f: (i: Item) => Item) => setItems((l) => l.map((i) => (i.key === key ? f(i) : i)));

  const handle = useCallback((e: Event, pend: Confirm[]) => {
    switch (e.t) {
      case "text": {
        if (!live.current) {
          live.current = nextKey();
          const key = live.current;
          push({ key, kind: "assistant", text: e.text ?? "" });
        } else {
          patch(live.current, (i) => (i.kind === "assistant" ? { ...i, text: i.text + (e.text ?? "") } : i));
        }
        break;
      }
      case "call":
        live.current = null;
        push({ key: nextKey(), kind: "call", id: e.id ?? "", label: e.cmd || e.name || "", out: "executando…", bad: false });
        break;
      case "result":
        setItems((l) => l.map((i) => (i.kind === "call" && i.id === e.id ? { ...i, out: e.text || "(sem saída)", bad: bad(e.text ?? "") } : i)));
        break;
      case "confirm":
        pend.push({ id: e.id ?? "", cmd: e.cmd ?? "" });
        setItems((l) => l.map((i) => (i.kind === "call" && i.id === e.id ? { ...i, out: "aguardando a sua aprovação" } : i)));
        break;
      case "state":
        hist.current = e.messages ?? hist.current;
        try {
          sessionStorage.setItem(storeKey, JSON.stringify(hist.current));
        } catch {
          // storage blocked or full: the conversation just does not survive a reload
        }
        break;
      case "error":
        push({ key: nextKey(), kind: "error", text: e.text ?? "O assistente falhou." });
        break;
    }
  }, []);

  const post = useCallback(
    async (approve: Record<string, boolean> = {}) => {
      setBusy(true);
      setPending([]);
      live.current = null;
      const ctl = new AbortController();
      abort.current = ctl;
      const pend: Confirm[] = [];
      try {
        const body = new URLSearchParams({ payload: JSON.stringify({ messages: hist.current, approve, page: pageNow() }) });
        const r = await fetch("/ai/chat", {
          method: "POST",
          credentials: "same-origin",
          signal: ctl.signal,
          headers: { Accept: "application/x-ndjson, application/json", "Content-Type": "application/x-www-form-urlencoded", "X-CSRF-Token": csrf },
          body,
        });
        const type = r.headers.get("Content-Type") ?? "";
        if (!type.includes("ndjson") || !r.body) {
          const j = type.includes("json") ? ((await r.json()) as { error?: string }) : null;
          throw new Error(j?.error || (r.status === 401 ? "Sua sessão terminou. Recarregue a página." : `O painel respondeu ${r.status}.`));
        }
        const reader = r.body.getReader();
        const dec = new TextDecoder();
        let buf = "";
        const line = (s: string) => {
          if (!s.trim()) return;
          try {
            handle(JSON.parse(s) as Event, pend);
          } catch {
            // a half line: ignore
          }
        };
        for (;;) {
          const { done, value } = await reader.read();
          if (done) break;
          buf += dec.decode(value, { stream: true });
          const lines = buf.split("\n");
          buf = lines.pop() ?? "";
          lines.forEach(line);
        }
        line(buf);
      } catch (e) {
        if (!ctl.signal.aborted) push({ key: nextKey(), kind: "error", text: e instanceof Error && e.message ? e.message : "Sem conexão com o painel." });
      } finally {
        setBusy(false);
        live.current = null;
        setPending(pend);
      }
    },
    [csrf, handle],
  );

  const say = (text: string) => {
    const t = text.trim();
    if (!t || busy || !ready) return;
    hist.current = [...hist.current, { role: "user", text: t }];
    push({ key: nextKey(), kind: "user", text: t });
    setDraft("");
    void post();
  };

  const answer = (yes: boolean) => {
    const map: Record<string, boolean> = {};
    pending.forEach((p) => (map[p.id] = yes));
    void post(map);
  };

  const clear = () => {
    if (busy) return;
    hist.current = [];
    setItems([]);
    setPending([]);
    try {
      sessionStorage.removeItem(storeKey);
    } catch {
      // nothing to remove
    }
  };

  return (
    <>
      <Drawer.Header className="flex-row items-center justify-between gap-2 pr-12">
        <Drawer.Heading className="flex items-center gap-2">
          <Sparkles className="size-4" aria-hidden="true" />
          Assistente
        </Drawer.Heading>
        {items.length > 0 && (
          <Button size="sm" variant="ghost" onPress={clear} isDisabled={busy}>
            <Trash2 className="size-3.5" />
            Nova conversa
          </Button>
        )}
      </Drawer.Header>
      <Drawer.Body className="flex flex-col gap-3">
        {!ready ? (
          <div className="flex flex-col gap-3">
            <p>O assistente ainda não está configurado. Escolha um modelo de IA e informe a chave em Configurações.</p>
            <div>
              <a href="/settings">
                <Button>Abrir Configurações</Button>
              </a>
            </div>
          </div>
        ) : (
          <>
            {items.length === 0 && (
              <div className="flex flex-col gap-3">
                <p className="text-muted">Pergunte em português. Eu posso olhar seus projetos, ler logs e explicar o que houve. Antes de mudar qualquer coisa no servidor, eu peço a sua aprovação.</p>
                <div className="flex flex-wrap gap-2">
                  {suggestions(path).map((s) => (
                    <button key={s.t} type="button" onClick={() => say(s.q)} className="rounded-full border border-border px-3.5 py-1.5 text-[13.5px] font-medium text-foreground transition-colors duration-150 hover:bg-default">
                      {s.t}
                    </button>
                  ))}
                </div>
              </div>
            )}
            <div role="log" aria-live="polite" aria-label="Conversa" className="flex flex-col gap-3">
              {items.map((i) => (
                <Bubble key={i.key} item={i} />
              ))}
            </div>
            {busy && (
              <p className="flex items-center gap-2 text-[13px] text-muted" role="status">
                <Spinner size="sm" aria-hidden="true" />
                Pensando…
              </p>
            )}
            {pending.length > 0 && !busy && (
              <div role="alertdialog" aria-label="Aprovação" className="flex flex-col gap-3 rounded-[12px] border border-warning p-4">
                <p className="flex items-center gap-2 font-semibold">
                  <ShieldQuestion className="size-4 shrink-0" aria-hidden="true" />
                  {pending.length > 1 ? `O assistente quer executar ${pending.length} ações` : "O assistente quer executar uma ação"}
                </p>
                {pending.map((p) => (
                  <pre key={p.id} className="overflow-x-auto rounded-[10px] bg-surface-secondary p-3 text-[12.5px] leading-5 whitespace-pre-wrap">
                    {p.cmd}
                  </pre>
                ))}
                <div className="flex flex-wrap justify-end gap-2">
                  <Button variant="ghost" onPress={() => answer(false)}>
                    <X className="size-4" />
                    Recusar
                  </Button>
                  <Button onPress={() => answer(true)}>
                    <Check className="size-4" />
                    Aprovar e executar
                  </Button>
                </div>
              </div>
            )}
            <div ref={end} />
          </>
        )}
      </Drawer.Body>
      {ready && (
        <Drawer.Footer className="flex-col items-stretch gap-2">
          <form
            className="flex flex-col gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              say(draft);
            }}
          >
            <TextArea
              aria-label="Sua mensagem"
              placeholder="Escreva aqui. Enter envia, Shift+Enter pula linha."
              value={draft}
              rows={2}
              fullWidth
              autoFocus
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  say(draft);
                }
              }}
            />
            <div className="flex justify-end">
              <Button type="submit" isDisabled={busy || pending.length > 0 || !draft.trim()}>
                Enviar
              </Button>
            </div>
          </form>
        </Drawer.Footer>
      )}
    </>
  );
}

function Bubble({ item }: { item: Item }) {
  if (item.kind === "user") {
    return <p className="ml-8 self-end rounded-[12px] bg-accent-soft px-3.5 py-2.5 whitespace-pre-wrap text-accent-soft-foreground">{item.text}</p>;
  }
  if (item.kind === "error") {
    return (
      <p role="alert" className="rounded-[12px] border border-danger px-3.5 py-2.5 text-danger">
        {item.text}
      </p>
    );
  }
  if (item.kind === "call") {
    return (
      <details className="rounded-[10px] border border-separator">
        <summary className="flex cursor-pointer items-center gap-2 px-3 py-2 text-[13px] text-muted">
          <Terminal className="size-3.5 shrink-0" aria-hidden="true" />
          <span className={`min-w-0 truncate ${item.bad ? "text-danger" : ""}`}>{item.label}</span>
        </summary>
        <pre className="max-h-60 overflow-auto border-t border-separator p-3 text-[12px] leading-5 whitespace-pre-wrap">{item.out}</pre>
      </details>
    );
  }
  return (
    <div className="whitespace-pre-wrap [&_code]:rounded [&_code]:bg-surface-secondary [&_code]:px-1 [&_code]:text-[0.92em]">
      <Rich text={item.text} />
    </div>
  );
}
