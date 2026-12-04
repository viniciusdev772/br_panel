"use client";

import { Button, Input, Spinner, Switch } from "@heroui/react";
import { Eye, EyeOff, Plus, Trash2, TriangleAlert } from "lucide-react";
import { useState } from "react";
import { FormError } from "@/components/form-error";
import { Done, Section } from "@/components/section";
import { act, errorText, getJSON } from "@/lib/api";
import type { AppDetail, AppSecrets } from "@/lib/types";
import { appPath } from "./config";

// The variables editor. The page only knows the names; the values are read from /secrets when the
// user asks to edit, and stay hidden (password fields) until each one is shown.

type Row = { id: number; key: string; value: string } | { id: number; raw: string };

let nextId = 1;

/** parse keeps comments and blank lines as raw rows so saving never loses them. */
function parse(text: string): Row[] {
  const rows: Row[] = [];
  for (const line of text.replace(/\r\n/g, "\n").split("\n")) {
    const t = line.trim();
    if (t === "" || t.startsWith("#")) {
      if (t !== "") rows.push({ id: nextId++, raw: line });
      continue;
    }
    const i = t.indexOf("=");
    rows.push(i < 0 ? { id: nextId++, key: t, value: "" } : { id: nextId++, key: t.slice(0, i).trim(), value: t.slice(i + 1) });
  }
  return rows;
}

function serialize(rows: Row[]): string {
  return rows
    .filter((r) => "raw" in r || r.key.trim() !== "")
    .map((r) => ("raw" in r ? r.raw : `${r.key.trim()}=${r.value.replace(/[\r\n]+/g, " ")}`))
    .join("\n");
}

export function EnvTab({ app, refresh }: { app: AppDetail; refresh: () => unknown }) {
  const [rows, setRows] = useState<Row[] | null>(null);
  const [saved, setSaved] = useState("");
  const [shown, setShown] = useState<Record<number, boolean>>({});
  const [publish, setPublish] = useState(false);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");

  const unlock = async () => {
    setLoading(true);
    setError("");
    try {
      const s = await getJSON<AppSecrets>(`/api/v1${appPath(app.name)}/secrets`);
      setRows(parse(s.env));
      setSaved(serialize(parse(s.env)));
    } catch (e) {
      setError(errorText(e));
    } finally {
      setLoading(false);
    }
  };

  const save = async () => {
    if (!rows) return;
    setSaving(true);
    setError("");
    setDone("");
    try {
      const res = await act(`${appPath(app.name)}/env`, { env: serialize(rows), deploy: publish ? "1" : undefined });
      setDone(res.message || "Variáveis salvas.");
      setSaved(serialize(rows));
      await refresh();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setSaving(false);
    }
  };

  const set = (id: number, patch: { key?: string; value?: string }) => setRows((cur) => cur && cur.map((r) => (r.id === id && !("raw" in r) ? { ...r, ...patch } : r)));
  const add = (key = "", value = "") => setRows((cur) => [...(cur ?? []), { id: nextId++, key, value }]);
  const dirty = rows !== null && serialize(rows) !== saved;
  const missing = app.missing_env ?? [];
  const have = new Set(rows ? rows.flatMap((r) => ("raw" in r ? [] : [r.key])) : app.env_keys);

  return (
    <div className="flex flex-col gap-6">
      {missing.length > 0 && (
        <p className="flex items-start gap-2 rounded-[10px] bg-surface-secondary p-3 text-[13px]">
          <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
          <span>
            Ainda faltam: {missing.map((v, i) => <span key={v}>{i > 0 && ", "}<code>{v}</code></span>)}. Sem elas o serviço pode não iniciar.{" "}
            {rows && (
              <span className="flex flex-wrap gap-2 pt-2">
                {missing.filter((m) => !have.has(m)).map((m) => (
                  <Button key={m} size="sm" variant="secondary" onPress={() => add(m)}>
                    <Plus className="size-4" />
                    {m}
                  </Button>
                ))}
              </span>
            )}
          </span>
        </p>
      )}
      {app.optional_env && app.optional_env.length > 0 && (
        <p className="text-[13px] text-muted">O código também lê, com valor padrão (podem ficar de fora): {app.optional_env.map((v, i) => <span key={v}>{i > 0 && ", "}<code>{v}</code></span>)}.</p>
      )}

      <Section
        title="Variáveis do serviço"
        help="Configurações e senhas que o código lê, como DATABASE_URL. Os valores ficam escondidos até você pedir para editar."
        action={
          rows === null ? (
            <Button variant="secondary" onPress={unlock} isPending={loading}>
              {({ isPending }) => (
                <>
                  {isPending ? <Spinner size="sm" color="current" /> : <Eye className="size-4" />}
                  Mostrar e editar
                </>
              )}
            </Button>
          ) : undefined
        }
      >
        <div className="flex flex-col gap-4">
          <FormError message={error} />
          {rows === null ? (
            app.env_keys.length === 0 ? (
              <p className="text-muted">Nenhuma variável definida ainda.</p>
            ) : (
              <ul className="flex flex-col gap-1.5" aria-label="Nomes das variáveis">
                {app.env_keys.map((k) => (
                  <li key={k} className="flex items-center gap-3 text-[13px]">
                    <code className="font-medium">{k}</code>
                    <span aria-hidden="true" className="text-muted">
                      ••••••••
                    </span>
                  </li>
                ))}
              </ul>
            )
          ) : (
            <>
              <ul className="flex flex-col gap-3">
                {rows.map((r) =>
                  "raw" in r ? null : (
                    <li key={r.id} className="grid grid-cols-[1fr_auto] items-start gap-x-2 gap-y-2 sm:grid-cols-[minmax(0,2fr)_minmax(0,3fr)_auto]">
                      <Input aria-label="Nome da variável" placeholder="NOME" value={r.key} onChange={(e) => set(r.id, { key: e.target.value })} className="col-span-2 w-full min-w-0 font-mono text-[13px] sm:col-span-1" autoComplete="off" spellCheck={false} />
                      <Input
                        aria-label={`Valor de ${r.key || "variável nova"}`}
                        placeholder="valor"
                        type={shown[r.id] ? "text" : "password"}
                        value={r.value}
                        onChange={(e) => set(r.id, { value: e.target.value })}
                        className="w-full min-w-0 font-mono text-[13px]"
                        autoComplete="new-password"
                        spellCheck={false}
                      />
                      <div className="flex items-center">
                        <Button isIconOnly size="sm" variant="ghost" aria-label={shown[r.id] ? "Esconder o valor" : "Mostrar o valor"} onPress={() => setShown((s) => ({ ...s, [r.id]: !s[r.id] }))}>
                          {shown[r.id] ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
                        </Button>
                        <Button isIconOnly size="sm" variant="ghost" className="text-danger" aria-label={`Remover ${r.key || "variável"}`} onPress={() => setRows((cur) => cur && cur.filter((x) => x.id !== r.id))}>
                          <Trash2 className="size-4" />
                        </Button>
                      </div>
                    </li>
                  ),
                )}
              </ul>
              <div>
                <Button variant="secondary" size="sm" onPress={() => add()}>
                  <Plus className="size-4" />
                  Adicionar variável
                </Button>
              </div>
              <div className="flex flex-col gap-4 border-t border-separator pt-4">
                <Switch isSelected={publish} onChange={setPublish}>
                  <Switch.Content>
                    <Switch.Control>
                      <Switch.Thumb />
                    </Switch.Control>
                    Publicar de novo logo depois de salvar
                  </Switch.Content>
                </Switch>
                <div className="flex flex-wrap items-center gap-3">
                  <Button onPress={save} isDisabled={!dirty} isPending={saving}>
                    {({ isPending }) => (
                      <>
                        {isPending && <Spinner size="sm" color="current" />}
                        {publish ? "Salvar e publicar" : "Salvar"}
                      </>
                    )}
                  </Button>
                  {!dirty && !done && <span className="text-[13px] text-muted">Nada mudou.</span>}
                </div>
                <Done message={done} />
              </div>
            </>
          )}
        </div>
      </Section>

      <Section title="Variáveis dos bancos de dados" help="Em vez de copiar endereço e senha, use uma referência: o painel troca pelo valor de verdade na hora de publicar, então trocar a senha do banco não exige editar aqui.">
        {app.db_vars.length === 0 ? (
          <p className="text-[13px] text-muted">
            Nenhum banco criado ainda.{" "}
            <a href="/databases/new/" className="font-semibold text-accent no-underline hover:underline">
              Criar um banco de dados
            </a>
          </p>
        ) : (
          <div className="flex flex-col gap-4">
            {app.db_vars.map((g) => (
              <div key={g.db}>
                <p className="mb-1.5 text-[13px] font-medium">{g.db}</p>
                <div className="flex flex-wrap gap-2">
                  {g.refs.map((ref) => {
                    const name = ref.replace(/^\$\{\{[^.]+\./, "").replace(/\}\}$/, "");
                    return (
                      <Button
                        key={ref}
                        size="sm"
                        variant="secondary"
                        isDisabled={rows === null}
                        onPress={() => add(name, ref)}
                        aria-label={`Usar ${ref}`}
                      >
                        <Plus className="size-4" />
                        <span className="mono">{name}</span>
                      </Button>
                    );
                  })}
                </div>
              </div>
            ))}
            {rows === null && <p className="text-[13px] text-muted">Clique em “Mostrar e editar” para poder inserir.</p>}
          </div>
        )}
      </Section>
    </div>
  );
}
