"use client";

import { Button, Disclosure, SearchField, Skeleton } from "@heroui/react";
import { Check, Copy } from "lucide-react";
import { useMemo, useState } from "react";
import useSWR from "swr";
import { FormError } from "@/components/form-error";
import { errorText, getJSON } from "@/lib/api";

// GET /api/v1/cli-catalog (Go: internal/server/api_cli.go): the single source of --help and the guide.
type Cmd = { name: string; usage: string; summary: string; aliases?: string[]; danger?: boolean; flags?: { name: string; value?: string; desc: string }[]; examples?: string[] };
type Catalog = { count: number; prompt: string; groups: { name: string; cmds: Cmd[] }[] };

function useCopy() {
  const [done, setDone] = useState("");
  const copy = async (key: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setDone(key);
      setTimeout(() => setDone(""), 2000);
    } catch {
      // no clipboard (plain HTTP): the text stays selectable
    }
  };
  return { done, copy };
}

/** AgentPrompt is the block pasted into an AI agent's system prompt, with one-click copy. */
export function AgentPrompt() {
  const { data, error } = useSWR("/api/v1/cli-catalog", getJSON<Catalog>);
  const { done, copy } = useCopy();
  if (error) return <FormError message={errorText(error)} />;
  if (!data) return <Skeleton className="h-32 rounded-[14px]" />;
  return (
    <div className="flex flex-col gap-3">
      <p className="text-muted">Cole este bloco no prompt do sistema de qualquer agente. São poucas regras, e cada resposta do comando começa com OK: ou ERRO: e traz linhas DICA: com o próximo passo.</p>
      <pre className="mono max-h-72 overflow-auto rounded-[10px] border border-border bg-surface-secondary p-3 text-[12.5px] whitespace-pre-wrap">{data.prompt}</pre>
      <div>
        <Button variant="secondary" onPress={() => copy("prompt", data.prompt)}>
          {done === "prompt" ? <Check className="size-4" /> : <Copy className="size-4" />}
          {done === "prompt" ? "Copiado" : "Copiar o prompt"}
        </Button>
      </div>
    </div>
  );
}

/** CommandList is the searchable catalog of CLI commands. */
export function CommandList() {
  const { data, error } = useSWR("/api/v1/cli-catalog", getJSON<Catalog>);
  const [q, setQ] = useState("");
  const { done, copy } = useCopy();
  const groups = useMemo(() => {
    if (!data) return [];
    const t = q.trim().toLowerCase();
    return data.groups
      .map((g) => ({ ...g, cmds: g.cmds.filter((c) => !t || `${c.name} ${c.summary} ${(c.aliases ?? []).join(" ")}`.toLowerCase().includes(t)) }))
      .filter((g) => g.cmds.length > 0);
  }, [data, q]);
  if (error) return <FormError message={errorText(error)} />;
  if (!data) return <Skeleton className="h-32 rounded-[14px]" />;
  return (
    <div className="flex flex-col gap-4">
      <p className="text-muted">
        São <b className="text-foreground">{data.count} comandos</b>. Qualquer um responde em JSON com <code>--json</code>; os que apagam dados exigem <code>--yes</code>; <code>--wait</code> espera a publicação terminar.
      </p>
      <SearchField value={q} onChange={setQ} aria-label="Buscar comando" className="max-w-[420px]">
        <SearchField.Group>
          <SearchField.SearchIcon />
          <SearchField.Input placeholder="Buscar: deploy, logs, banco…" />
          <SearchField.ClearButton />
        </SearchField.Group>
      </SearchField>
      {groups.length === 0 && <p className="text-muted">Nenhum comando com esse texto.</p>}
      {groups.map((g) => (
        <section key={g.name} aria-label={g.name}>
          <h3 className="mb-2 text-[15px] font-semibold">{g.name}</h3>
          <ul className="divide-y divide-separator rounded-[14px] border border-border">
            {g.cmds.map((c) => (
              <li key={c.name} className="px-4 py-3">
                <div className="flex items-start gap-2">
                  <code className="min-w-0 flex-1 break-words">{c.usage}</code>
                  <Button isIconOnly size="sm" variant="ghost" aria-label={`Copiar o exemplo de ${c.name}`} onPress={() => copy(c.name, c.examples?.[0] ?? c.usage)}>
                    {done === c.name ? <Check className="size-4" /> : <Copy className="size-4" />}
                  </Button>
                </div>
                <p className="mt-1 text-[14px] text-muted">
                  {c.summary}
                  {c.danger && " Pede --yes."}
                </p>
                {((c.flags?.length ?? 0) > 0 || (c.examples?.length ?? 0) > 0 || (c.aliases?.length ?? 0) > 0) && (
                  <Disclosure className="mt-1">
                    <Disclosure.Heading>
                      <Button slot="trigger" size="sm" variant="ghost" className="-ml-2">
                        Detalhes
                        <Disclosure.Indicator />
                      </Button>
                    </Disclosure.Heading>
                    <Disclosure.Content>
                      <Disclosure.Body className="flex flex-col gap-2 pt-1 text-[13.5px]">
                        {(c.aliases?.length ?? 0) > 0 && <p className="text-muted">Também funciona: {c.aliases!.map((a) => `brpanel ${a}`).join(", ")}</p>}
                        {c.flags && c.flags.length > 0 && (
                          <dl className="grid gap-x-4 gap-y-1 sm:grid-cols-[auto_1fr]">
                            {c.flags.map((f) => (
                              <div key={f.name} className="contents">
                                <dt>
                                  <code>
                                    --{f.name}
                                    {f.value ? ` ${f.value}` : ""}
                                  </code>
                                </dt>
                                <dd className="text-muted">{f.desc}</dd>
                              </div>
                            ))}
                          </dl>
                        )}
                        {c.examples && c.examples.length > 0 && <pre className="mono overflow-auto rounded-[10px] bg-surface-secondary p-2.5 text-[12.5px] whitespace-pre-wrap">{c.examples.join("\n")}</pre>}
                      </Disclosure.Body>
                    </Disclosure.Content>
                  </Disclosure>
                )}
              </li>
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}
