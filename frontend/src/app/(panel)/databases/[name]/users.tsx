"use client";

import { Button, Description, Input, Label, ListBox, Select, Skeleton, Spinner, TextField } from "@heroui/react";
import { KeyRound, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import useSWR from "swr";
import { CopyBox } from "@/components/copy-box";
import { FormError } from "@/components/form-error";
import { act, errorText, getJSON } from "@/lib/api";
import { Confirm, Section, type DBDetail } from "../shared";

type DBUser = { name: string; access: string; access_label: string; database: string; created: string; refs: string[] };
type UsersResponse = { supported: boolean; users: DBUser[] };

const accessText = (a: string) => (a === "write" ? "Leitura e escrita" : "Só leitura");

/** UsersSection manages the extra accounts of PostgreSQL and MariaDB/MySQL (one per app, for example). */
export function UsersSection({ db }: { db: DBDetail }) {
  const base = `/databases/${encodeURIComponent(db.name)}`;
  const ready = db.status === "ready";
  const { data, error, mutate } = useSWR(`/api/v1/databases/${encodeURIComponent(db.name)}/users`, getJSON<UsersResponse>, { shouldRetryOnError: false });
  const [user, setUser] = useState("");
  const [access, setAccess] = useState("leitura");
  const [database, setDatabase] = useState("");
  const [busy, setBusy] = useState("");
  const [fail, setFail] = useState("");
  const [fresh, setFresh] = useState<{ user: string; password: string; note: string } | null>(null);
  const [reset, setReset] = useState<DBUser | null>(null);
  const [remove, setRemove] = useState<DBUser | null>(null);

  if (error) return <Section title="Outros usuários" help="Não foi possível carregar a lista agora."><FormError message={errorText(error)} /></Section>;
  if (!data) return <Skeleton className="h-32 rounded-[14px]" />;
  if (!data.supported) {
    return (
      <Section title="Outros usuários" help="Este tipo de banco tem um usuário só. Para dar acesso a mais de um projeto, use o mesmo usuário e a mesma senha, ou crie outro banco." />
    );
  }

  const create = async () => {
    setBusy("add");
    setFail("");
    setFresh(null);
    try {
      const res = await act(`${base}/users`, { user: user.trim(), access, database: database.trim() });
      setFresh({ user: user.trim(), password: res.token ?? "", note: "Usuário criado." });
      setUser("");
      setDatabase("");
      await mutate();
    } catch (e) {
      setFail(errorText(e));
    } finally {
      setBusy("");
    }
  };

  return (
    <Section
      title="Outros usuários"
      help="Cada projeto pode ter o seu próprio usuário e senha, só leitura ou com escrita. Assim você troca ou apaga o acesso de um sem mexer nos outros."
    >
      <div className="flex flex-col gap-5">
        {data.users.length === 0 ? (
          <p className="text-[13px] text-muted">Nenhum usuário extra ainda. Só o usuário principal ({db.username}) acessa este banco.</p>
        ) : (
          <div className="overflow-x-auto rounded-[10px] border border-border">
            <table className="w-full border-collapse text-left text-[13px]">
              <thead className="bg-surface-secondary">
                <tr>
                  <th className="px-3 py-2 font-semibold">Usuário</th>
                  <th className="px-3 py-2 font-semibold">Acesso</th>
                  <th className="px-3 py-2 font-semibold">Banco</th>
                  <th className="px-3 py-2">
                    <span className="sr-only">Ações</span>
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-separator">
                {data.users.map((u) => (
                  <tr key={u.name}>
                    <td className="px-3 py-2 font-mono">{u.name}</td>
                    <td className="px-3 py-2">{accessText(u.access)}</td>
                    <td className="px-3 py-2 font-mono">{u.database || "—"}</td>
                    <td className="px-3 py-2">
                      <div className="flex justify-end gap-1">
                        <Button size="sm" variant="ghost" aria-label={`Trocar senha de ${u.name}`} onPress={() => setReset(u)} isDisabled={!ready}>
                          <KeyRound className="size-4" />
                          <span className="hidden sm:inline">Trocar senha</span>
                        </Button>
                        <Button size="sm" variant="ghost" className="text-danger" aria-label={`Apagar ${u.name}`} onPress={() => setRemove(u)} isDisabled={!ready}>
                          <Trash2 className="size-4" />
                          <span className="hidden sm:inline">Apagar</span>
                        </Button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}

        {fresh && <NewPassword user={fresh.user} password={fresh.password} dbName={db.name} note={fresh.note} onClose={() => setFresh(null)} />}

        <form
          className="flex flex-col gap-4 border-t border-separator pt-5"
          onSubmit={(e) => {
            e.preventDefault();
            void create();
          }}
        >
          <h3 className="text-[13px] font-semibold">Criar usuário</h3>
          <div className="grid gap-4 sm:grid-cols-3">
            <TextField value={user} onChange={setUser} isRequired autoComplete="off" name="user">
              <Label>Nome do usuário</Label>
              <Input placeholder="meu-projeto" />
            </TextField>
            <Select value={access} onChange={(v) => setAccess(String(v))}>
              <Label>O que pode fazer</Label>
              <Select.Trigger>
                <Select.Value />
                <Select.Indicator />
              </Select.Trigger>
              <Select.Popover>
                <ListBox>
                  <ListBox.Item id="leitura" textValue="Só leitura">
                    Só leitura
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                  <ListBox.Item id="escrita" textValue="Leitura e escrita">
                    Leitura e escrita
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                </ListBox>
              </Select.Popover>
            </Select>
            <TextField value={database} onChange={setDatabase} autoComplete="off" name="database">
              <Label>Banco (opcional)</Label>
              <Input placeholder={db.database ?? ""} />
              <Description>Vazio usa o banco principal.</Description>
            </TextField>
          </div>
          <FormError message={fail} />
          <div>
            <Button type="submit" variant="secondary" isDisabled={!ready || !user.trim()} isPending={busy === "add"}>
              {({ isPending }) => (
                <>
                  {isPending ? <Spinner color="current" size="sm" /> : <Plus className="size-4" />}
                  Criar usuário
                </>
              )}
            </Button>
          </div>
        </form>
      </div>

      <Confirm
        open={!!reset}
        onClose={() => setReset(null)}
        title={`Trocar a senha de ${reset?.name ?? ""}?`}
        confirmLabel="Trocar senha"
        onConfirm={async () => {
          const res = await act(`${base}/users/${encodeURIComponent(reset?.name ?? "")}/password`);
          setFresh({ user: reset?.name ?? "", password: res.token ?? "", note: res.message ?? "Nova senha gerada." });
          await mutate();
        }}
      >
        <p>A senha atual deixa de funcionar na hora. Projetos que usam {reset ? <code>{`\${{${db.name}.users.${reset.name}.URL}}`}</code> : "este usuário"} pegam a nova senha na próxima publicação.</p>
      </Confirm>
      <Confirm
        open={!!remove}
        onClose={() => setRemove(null)}
        title={`Apagar o usuário ${remove?.name ?? ""}?`}
        confirmLabel="Apagar usuário"
        onConfirm={async () => {
          await act(`${base}/users/${encodeURIComponent(remove?.name ?? "")}/delete`);
          setFresh(null);
          await mutate();
        }}
      >
        <p>Quem usa este usuário perde o acesso ao banco. Os dados dele continuam no banco.</p>
      </Confirm>
    </Section>
  );
}

/** NewPassword shows a freshly generated password once, with the reference to put in a project's variables. */
function NewPassword({ user, password, dbName, note, onClose }: { user: string; password: string; dbName: string; note: string; onClose: () => void }) {
  return (
    <div role="status" className="flex flex-col gap-3 rounded-[10px] border border-border bg-surface-secondary p-4">
      <p className="text-[13px] font-semibold">
        {note} Senha do usuário <span className="font-mono">{user}</span>
      </p>
      {password ? <CopyBox value={password} label="Copiar senha" /> : <p className="text-[13px] text-muted">A senha não veio na resposta. Troque a senha para gerar outra.</p>}
      <p className="text-[13px] font-medium text-warning">Guarde agora: ela não aparece de novo.</p>
      <div className="flex flex-col gap-1.5">
        <p className="text-[13px] text-muted">Nas variáveis de um projeto, use esta linha (o painel troca pelo endereço e pela senha na hora de publicar):</p>
        <CopyBox value={`\${{${dbName}.users.${user}.URL}}`} />
      </div>
      <div>
        <Button size="sm" variant="ghost" onPress={onClose}>
          Já guardei
        </Button>
      </div>
    </div>
  );
}
