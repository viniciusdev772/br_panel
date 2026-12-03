"use client";

import { Button, Checkbox, Description, Form, Label, Switch, TextArea, TextField } from "@heroui/react";
import { TriangleAlert } from "lucide-react";
import { useState } from "react";
import useSWR from "swr";
import { FormError } from "@/components/form-error";
import { act, getJSON } from "@/lib/api";
import { Done, Section, useRun, type AccessInfo, type DBDetail } from "../shared";

/** AccessSection controls who can reach the database from outside the server: a list of addresses, never "everyone" by accident. */
export function AccessSection({ db, refresh }: { db: DBDetail; refresh: () => unknown }) {
  const url = `/api/v1/databases/${encodeURIComponent(db.name)}/access`;
  const { data, mutate } = useSWR(url, getJSON<AccessInfo>);
  if (!data) return <Section title="Acesso de fora do servidor" help="Carregando…" />;
  // The form starts from what the server says; the key reloads it after a save.
  return <AccessForm key={`${data.public}|${data.allowed_ips.join(",")}|${data.any_ip}|${data.tls}|${data.tls_required}`} db={db} info={data} refresh={() => Promise.all([refresh(), mutate()])} />;
}

function AccessForm({ db, info, refresh }: { db: DBDetail; info: AccessInfo; refresh: () => unknown }) {
  const { busy, error, done, run } = useRun(refresh);
  const [pub, setPub] = useState(info.public);
  const [ips, setIps] = useState(info.allowed_ips.join("\n"));
  const [anyIP, setAnyIP] = useState(info.any_ip || info.legacy);
  const [tls, setTls] = useState(info.tls_supported ? (info.public ? info.tls : true) : false);
  const [tlsReq, setTlsReq] = useState(info.tls_required);
  const container = db.runtime === "docker";
  const empty = ips.trim() === "";
  const cantSave = pub && !anyIP && empty;

  const save = () =>
    run(
      "public",
      () =>
        act(`/databases/${encodeURIComponent(db.name)}/public`, {
          public: pub,
          allowed_ips: pub && !anyIP ? ips : undefined,
          any_ip: pub && anyIP,
          tls: info.tls_supported ? (tls ? "on" : "off") : undefined,
          tls_required: pub && info.tls_supported && tls && tlsReq,
        }),
      pub ? "Acesso externo atualizado." : "Acesso externo desligado.",
    );

  return (
    <Section title="Acesso de fora do servidor" help={`Por padrão o banco só aceita conexões feitas dentro do servidor, que é o mais seguro. Ligar abre a porta ${db.port} só para os endereços que você listar.`}>
      <Form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        <Switch isSelected={pub} onChange={setPub}>
          <Switch.Content>
            <Switch.Control>
              <Switch.Thumb />
            </Switch.Control>
            Permitir conexões de fora
          </Switch.Content>
        </Switch>

        {pub && (
          <>
            {info.legacy && (
              <p className="flex max-w-[620px] items-start gap-2 rounded-[10px] bg-surface-secondary p-3 text-[13px]">
                <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
                <span>Este banco foi aberto antes de existir a lista de endereços e hoje aceita qualquer IP. Informe os endereços que precisam conectar para fechar o resto.</span>
              </p>
            )}
            {!anyIP && (
              <TextField name="allowed_ips" value={ips} onChange={setIps} autoComplete="off" className="max-w-[420px]">
                <Label>Endereços (IP) que podem conectar</Label>
                <TextArea rows={4} className="mono" placeholder={"203.0.113.7\n198.51.100.0/24"} spellCheck={false} />
                <Description>Um por linha. Pode ser um IP (203.0.113.7) ou uma faixa (198.51.100.0/24).</Description>
              </TextField>
            )}
            <Checkbox isSelected={anyIP} onChange={setAnyIP}>
              <Checkbox.Content>
                <Checkbox.Control>
                  <Checkbox.Indicator />
                </Checkbox.Control>
                Permitir de qualquer IP (não recomendado)
              </Checkbox.Content>
            </Checkbox>
            {anyIP && (
              <p className="flex max-w-[620px] items-start gap-2 rounded-[10px] bg-surface-secondary p-3 text-[13px]">
                <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
                <span>Qualquer pessoa na internet poderá tentar a senha. Prefira listar só quem precisa e mantenha a senha forte.</span>
              </p>
            )}
            {info.tls_supported ? (
              <div className="flex flex-col gap-2">
                <Switch isSelected={tls} onChange={setTls}>
                  <Switch.Content>
                    <Switch.Control>
                      <Switch.Thumb />
                    </Switch.Control>
                    Conexão criptografada (TLS)
                  </Switch.Content>
                </Switch>
                {tls && db.kind === "mysql" && (
                  <Checkbox isSelected={tlsReq} onChange={setTlsReq}>
                    <Checkbox.Content>
                      <Checkbox.Control>
                        <Checkbox.Indicator />
                      </Checkbox.Control>
                      Exigir TLS também para quem conecta de dentro do servidor
                    </Checkbox.Content>
                  </Checkbox>
                )}
              </div>
            ) : (
              <p className="max-w-[620px] text-[13px] text-muted">
                {container ? "Em contêiner a conexão não é criptografada pelo painel: a proteção é a lista de endereços (firewall). " : "Este tipo de banco não oferece conexão criptografada pelo painel. "}
                Para dados sensíveis, prefira um túnel (VPN ou SSH).
              </p>
            )}
          </>
        )}

        {info.public && (
          <p className={`text-[13px] font-medium ${info.firewall || info.any_ip ? "text-success" : "text-warning"}`}>
            {info.any_ip || info.legacy ? "Aberto para qualquer IP." : info.firewall ? "Firewall ativo: só os endereços da lista conseguem conectar." : "O firewall deste banco ainda não está ativo. Salve de novo para aplicar."}
          </p>
        )}
        {pub && container && !anyIP && (
          <p className="max-w-[620px] text-[13px] text-muted">Em contêiner o Docker ignora o firewall comum (UFW) para portas publicadas; o painel cria regras próprias para a lista de endereços.</p>
        )}

        <FormError message={error} />
        <Done message={done} />
        <div>
          <Button type="submit" variant="secondary" isDisabled={cantSave} isPending={busy === "public"}>
            Salvar
          </Button>
        </div>
      </Form>
    </Section>
  );
}
