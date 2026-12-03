"use client";

import { Button, Switch } from "@heroui/react";
import { KeyRound, Link2, Trash2, TriangleAlert } from "lucide-react";
import { useState } from "react";
import { FormError } from "@/components/form-error";
import { act } from "@/lib/api";
import { Confirm, Done, Section, useRun, type DBDetail } from "../shared";

export function AdvancedTab({ db, refresh }: { db: DBDetail; refresh: () => unknown }) {
  const base = `/databases/${encodeURIComponent(db.name)}`;
  const { busy, error, done, run } = useRun(refresh);
  const [pub, setPub] = useState(db.public);
  const [regen, setRegen] = useState(false);
  const [del, setDel] = useState(false);

  return (
    <div className="flex flex-col gap-6">
      <FormError message={error} />
      <Done message={done} />

      <Section title="Acesso de fora do servidor" help={`Por padrão o banco só aceita conexões feitas dentro deste servidor (127.0.0.1), que é o mais seguro. Ligar abre a porta ${db.port} para a internet.`}>
        <div className="flex flex-col gap-4">
          <Switch isSelected={pub} onChange={setPub}>
            <Switch.Content>
              <Switch.Control>
                <Switch.Thumb />
              </Switch.Control>
              Permitir conexões de fora
            </Switch.Content>
          </Switch>
          {pub && (
            <p className="flex max-w-[620px] items-start gap-2 rounded-[10px] bg-surface-secondary p-3 text-[13px]">
              <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
              <span>
                Qualquer pessoa que descobrir o endereço poderá tentar a senha. Libere a porta {db.port} no firewall só para quem precisa e mantenha a senha forte.
                {db.runtime === "docker" && " Em contêiner o Docker ignora o firewall comum (UFW) para portas publicadas: restrinja por IP com uma regra na cadeia DOCKER-USER."}
              </span>
            </p>
          )}
          <div>
            <Button variant="secondary" isDisabled={pub === db.public} isPending={busy === "public"} onPress={() => run("public", () => act(`${base}/public`, { public: pub }), "Acesso atualizado.")}>
              Salvar
            </Button>
          </div>
        </div>
      </Section>

      {db.forward.possible && (
        <Section
          title={`Atender também na porta padrão (${db.forward.port})`}
          help={`Para projetos que têm localhost:${db.forward.port} escrito no código: o painel passa a ouvir nessa porta, só dentro do servidor, e leva para a porta ${db.port} deste banco, sem mexer no código. Crie neste banco o mesmo banco, usuário e senha que o código usa.`}
          action={
            <Button
              variant="secondary"
              isPending={busy === "forward"}
              onPress={() => run("forward", () => act(`${base}/${db.forward.active ? "forward-off" : "forward-on"}`), db.forward.active ? "Desativado." : "Ativado.")}
            >
              <Link2 className="size-4" />
              {db.forward.active ? "Desativar" : "Ativar"}
            </Button>
          }
        >
          {db.forward.active && (
            <p className="text-[13px] font-medium text-success">
              Ativo: 127.0.0.1:{db.forward.port} → {db.port}
            </p>
          )}
        </Section>
      )}

      <Section
        title="Trocar a senha"
        help="Gera uma senha nova. Quem usa a antiga deixa de conseguir entrar até ser atualizado. Projetos do painel pegam a nova no próximo publicar."
        action={
          <Button variant="secondary" onPress={() => setRegen(true)}>
            <KeyRound className="size-4" />
            Trocar senha
          </Button>
        }
      />

      <Section title="Detalhes">
        <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-[13px]">
          <dt className="text-muted">Tipo</dt>
          <dd>
            {db.label}
            {db.version ? ` ${db.version}` : ""}
            {db.runtime === "docker" ? " (contêiner)" : ""}
          </dd>
          <dt className="text-muted">Porta</dt>
          <dd>{db.port}</dd>
          {db.runtime === "docker" && (
            <>
              <dt className="text-muted">Imagem</dt>
              <dd>
                <code>{db.image}</code>
              </dd>
            </>
          )}
          <dt className="text-muted">Criado em</dt>
          <dd>{new Date(db.created).toLocaleString("pt-BR", { dateStyle: "long", timeStyle: "short" })}</dd>
        </dl>
      </Section>

      <section className="flex flex-wrap items-start justify-between gap-3 rounded-[14px] border border-danger/40 bg-surface p-4 sm:p-5">
        <div className="max-w-[620px]">
          <h2 className="text-[15px] font-semibold">Excluir banco</h2>
          <p className="mt-0.5 text-[13px] text-muted">Apaga o banco, tudo o que há nele e os backups guardados neste servidor. Não tem volta.</p>
        </div>
        <Button variant="danger-soft" onPress={() => setDel(true)}>
          <Trash2 className="size-4" />
          Excluir
        </Button>
      </section>

      <Confirm
        open={regen}
        onClose={() => setRegen(false)}
        title="Trocar a senha de acesso?"
        confirmLabel="Trocar senha"
        danger={false}
        onConfirm={() => run("regenerate", () => act(`${base}/regenerate`))}
      >
        <p>A senha antiga para de funcionar na hora. Projetos que usam este banco precisam ser publicados de novo para pegar a nova.</p>
      </Confirm>
      <Confirm
        open={del}
        onClose={() => setDel(false)}
        title={`Excluir ${db.name}?`}
        confirmLabel="Excluir para sempre"
        typeName={db.name}
        onConfirm={async () => {
          await act(`${base}/delete`);
          window.location.assign("/app/databases/");
        }}
      >
        <p>
          {db.used_by.length > 0 ? `${db.used_by.join(", ")} usa${db.used_by.length > 1 ? "m" : ""} este banco e vai perder o acesso. ` : ""}Todos os dados e backups deste servidor serão apagados.
        </p>
      </Confirm>
    </div>
  );
}
