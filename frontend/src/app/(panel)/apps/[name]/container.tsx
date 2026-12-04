"use client";

import { Alert, Button, Checkbox, Label, ListBox, Select, Spinner, Switch } from "@heroui/react";
import { ArrowRight } from "lucide-react";
import Link from "next/link";
import { useState } from "react";
import useSWR from "swr";
import { Field } from "@/components/field";
import { FormError } from "@/components/form-error";
import { Done, Section } from "@/components/section";
import { errorText, getJSON } from "@/lib/api";
import type { AppDetail } from "@/lib/types";
import { saveConfig, serviceAction } from "./config";

// "Configurações" of a Docker app: everything about the container, in plain words, after the app
// was created (the wizard only shows the basics). It posts the same fields as the wizard
// (apps_docker.go: applyDockerForm) with docker_form=1, so an unchecked box means off.

/** Where is everything: a map of the project page, so nobody has to hunt for a setting. */
export function WhereIsEverything({ app }: { app: AppDetail }) {
  const docker = app.runtime === "docker";
  const rows: [string, string, string][] = [
    ["arquivos", docker ? "Pastas que não podem se perder (volumes)" : "Pastas que não podem se perder", "Arquivos"],
    ["variaveis", "Senhas, chaves e endereços que o projeto lê (variáveis)", "Variáveis"],
    ["dominios", "Endereço do site (domínio) e HTTPS", "Domínios"],
    ["publicacoes", docker ? "Versões anteriores, para voltar atrás" : "Histórico das publicações", "Publicações"],
    ["logs", "O que o projeto está escrevendo agora (registros)", "Logs"],
  ];
  return (
    <section className="rounded-[14px] border border-border bg-surface p-4 sm:p-5">
      <h2 className="text-[15px] leading-[22px] font-semibold">Onde fica cada coisa</h2>
      <p className="mt-0.5 text-[13px] text-muted">
        {docker ? "O contêiner (a caixa onde o projeto roda) se configura aqui embaixo. O resto fica nestas abas:" : "Os comandos, a pasta e os limites ficam aqui embaixo. O resto fica nestas abas:"}
      </p>
      <ul className="mt-3 divide-y divide-separator">
        {rows.map(([id, what, tab]) => (
          <li key={id}>
            <a href={`#${id}`} className="flex items-center justify-between gap-3 py-2.5 text-foreground no-underline hover:text-accent">
              <span className="text-[14px]">{what}</span>
              <span className="flex shrink-0 items-center gap-1 text-[13px] font-semibold text-accent">
                {tab}
                <ArrowRight className="size-4" aria-hidden="true" />
              </span>
            </a>
          </li>
        ))}
      </ul>
    </section>
  );
}

const capInfo: [string, string][] = [
  ["NET_RAW", "Usar ping e ferramentas de rede"],
  ["IPC_LOCK", "Travar memória (alguns bancos e o Vault pedem)"],
  ["SYS_NICE", "Mudar a prioridade dos processos"],
  ["AUDIT_WRITE", "Gravar no registro do sistema (servidores SSH pedem)"],
  ["SYS_CHROOT", "Isolar pastas com chroot"],
  ["SETPCAP", "Passar permissões especiais adiante"],
  ["SETFCAP", "Dar permissões especiais a programas"],
  ["FSETID", "Manter permissões especiais ao mudar arquivos"],
  ["MKNOD", "Criar arquivos de dispositivo"],
];

type DockerState = { registries: { name: string; server: string }[] | null };

function Pick({ label, value, onChange, items, hint }: { label: string; value: string; onChange: (v: string) => void; items: [string, string][]; hint?: string }) {
  return (
    <div className="flex flex-col gap-1">
      <Select aria-label={label} value={value} onChange={(v) => onChange(String(v))}>
        <Label>{label}</Label>
        <Select.Trigger>
          <Select.Value />
          <Select.Indicator />
        </Select.Trigger>
        <Select.Popover>
          <ListBox>
            {items.map(([id, text]) => (
              <ListBox.Item key={id} id={id} textValue={text}>
                {text}
                <ListBox.ItemIndicator />
              </ListBox.Item>
            ))}
          </ListBox>
        </Select.Popover>
      </Select>
      {hint && <p className="text-[13px] text-muted">{hint}</p>}
    </div>
  );
}

function Toggle({ on, onChange, children }: { on: boolean; onChange: (v: boolean) => void; children: React.ReactNode }) {
  return (
    <Switch isSelected={on} onChange={onChange}>
      <Switch.Content>
        <Switch.Control>
          <Switch.Thumb />
        </Switch.Control>
        {children}
      </Switch.Content>
    </Switch>
  );
}

/** Group is one numbered question of the container section. */
function Group({ n, title, help, children }: { n: number; title: string; help: string; children: React.ReactNode }) {
  return (
    <fieldset className="flex flex-col gap-4 border-t border-separator pt-5 first:border-t-0 first:pt-0">
      <legend className="contents">
        <span className="flex items-baseline gap-2 text-[15px] font-semibold">
          <span className="num inline-flex size-6 shrink-0 items-center justify-center rounded-full bg-accent-soft text-[13px] text-accent-soft-foreground">{n}</span>
          {title}
        </span>
      </legend>
      <p className="-mt-2 text-[13px] text-muted">{help}</p>
      {children}
    </fieldset>
  );
}

const sourceText: Record<string, string> = {
  image: "uma imagem pronta",
  dockerfile: "o Dockerfile do repositório",
  auto: "um Dockerfile que o painel monta sozinho",
  compose: "um arquivo Docker Compose",
};

/** ContainerSettings edits the container of a Docker app. */
export function ContainerSettings({ app, refresh }: { app: AppDetail; refresh: () => unknown }) {
  const d = app.docker ?? { hardening: "standard", cap_add: [] };
  const source = app.source ?? "image";
  const compose = source === "compose";
  const inline = !!d.dockerfile_inline;
  const { data: dockerState } = useSWR("/api/docker", getJSON<DockerState>);
  const registries = dockerState?.registries ?? [];
  const [f, setF] = useState({
    image: app.image ?? "",
    registry: d.registry ?? "",
    dockerfile: app.dockerfile ?? "",
    context: app.docker_context ?? "",
    target: d.target ?? "",
    buildArgs: d.build_args ?? "",
    buildSecrets: (app.build_secrets ?? []).join(", "),
    pull: !!d.pull,
    composeFile: app.compose_file ?? "",
    composeService: app.compose_service ?? "",
    composePort: app.compose_port ? String(app.compose_port) : "",
    port: app.container_port ? String(app.container_port) : "",
    cmd: d.cmd ?? "",
    user: d.user ?? "",
    healthPath: d.health_path ?? "",
    healthHost: d.health_host ?? "",
    healthAny: !!d.health_any,
    strategy: app.strategy || "bluegreen",
    publish: (app.publish ?? []).join("\n"),
    publishPublic: false,
    hardening: d.hardening || "standard",
    caps: d.cap_add ?? [],
    readOnly: !!d.read_only,
  });
  const set = <K extends keyof typeof f>(k: K, v: (typeof f)[K]) => setF((c) => ({ ...c, [k]: v }));
  const [again, setAgain] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");
  const opensToInternet = f.publish.split(/[\s,]+/).some((l) => l.startsWith("0.0.0.0:")) && !(app.publish ?? []).some((l) => l.startsWith("0.0.0.0:"));
  const on = (b: boolean) => (b ? "on" : undefined);

  const save = async () => {
    setSaving(true);
    setError("");
    setDone("");
    try {
      const fields: Record<string, string | string[] | undefined> = {
        docker_form: "1",
        registry: f.registry,
        publish: f.publish.trim(),
        publish_public: on(f.publishPublic),
        read_only: on(f.readOnly),
        hardening: f.hardening,
        cap_add: f.caps,
      };
      if (source === "image") fields.image = f.image.trim();
      if (source === "dockerfile" && !inline) {
        fields.dockerfile = f.dockerfile.trim();
        fields.docker_context = f.context.trim();
      }
      if (source === "dockerfile") {
        fields.docker_target = f.target.trim();
        fields.build_args = f.buildArgs;
        fields.build_secrets = f.buildSecrets.trim();
      }
      if (source === "dockerfile" || source === "auto") fields.docker_pull = on(f.pull);
      if (compose) {
        if (!app.compose_inline) fields.compose_file = f.composeFile.trim();
        fields.compose_service = f.composeService.trim();
        fields.compose_port = f.composePort.trim();
      } else {
        Object.assign(fields, {
          container_port: f.port.trim(),
          docker_cmd: f.cmd.trim(),
          docker_user: f.user.trim(),
          health_path: f.healthPath.trim(),
          health_host: f.healthHost.trim(),
          health_any: on(f.healthAny),
          strategy: f.strategy,
        });
      }
      await saveConfig(app, fields);
      if (again) {
        await serviceAction(app.name, "deploy");
        setDone("Contêiner salvo. Publicando de novo…");
      } else {
        setDone("Contêiner salvo. Vale na próxima publicação.");
      }
      setF((c) => ({ ...c, publishPublic: false }));
      await refresh();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Section
      title="Contêiner (Docker)"
      help={`Este projeto roda dentro de um contêiner: uma caixa fechada, criada a partir de ${sourceText[source] ?? source}. A cada publicação a caixa é jogada fora e criada de novo. As mudanças daqui valem na próxima publicação.`}
    >
      <div className="flex max-w-[620px] flex-col gap-6">
        <Group n={1} title="O que roda na caixa" help={source === "image" ? "A imagem é o programa já pronto, baixado de um registro como o Docker Hub." : source === "auto" ? "O painel olha o projeto (Node, Python, Go…) e monta a imagem sozinho. Os comandos ficam em Como publicar, logo abaixo." : compose ? "O arquivo Compose descreve vários serviços juntos (por exemplo, o site e o banco). O painel liga todos." : "O painel constrói a imagem com o Dockerfile, a receita que está no seu repositório."}>
          {source === "image" && <Field label="Imagem" value={f.image} onChange={(v) => set("image", v)} mono placeholder="nginx:1.27" hint="Como no docker pull. Prefira uma versão fixa (nginx:1.27) a latest: assim nada muda sem você saber." />}
          {source === "dockerfile" &&
            (inline ? (
              <p className="rounded-[10px] bg-surface-secondary p-3 text-[13px]">O Dockerfile foi colado no painel quando o projeto foi criado: ele não vem do repositório.</p>
            ) : (
              <div className="grid gap-4 sm:grid-cols-2">
                <Field label="Dockerfile" value={f.dockerfile} onChange={(v) => set("dockerfile", v)} mono placeholder="Dockerfile" hint="Caminho a partir da raiz do repositório, como apps/api/Dockerfile." />
                <Field label="Pasta do build" value={f.context} onChange={(v) => set("context", v)} mono placeholder="." hint='O que o Dockerfile pode copiar. Vazio ou "." é o repositório todo.' />
              </div>
            ))}
          {compose &&
            (app.compose_inline ? (
              <p className="rounded-[10px] bg-surface-secondary p-3 text-[13px]">O arquivo Compose foi colado no painel, não vem do repositório.</p>
            ) : (
              <Field label="Arquivo Compose" value={f.composeFile} onChange={(v) => set("composeFile", v)} mono placeholder="compose.yaml" hint="Caminho a partir da raiz do repositório. Vazio: o painel procura compose.yaml ou docker-compose.yml na raiz." />
            ))}
          {compose && (
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="Serviço que recebe as visitas" value={f.composeService} onChange={(v) => set("composeService", v)} mono placeholder="web" hint="O nome do serviço no arquivo que o domínio vai mostrar." />
              <Field label="Porta desse serviço" type="number" value={f.composePort} onChange={(v) => set("composePort", v)} placeholder="80" hint="A porta que ele abre dentro da caixa." />
            </div>
          )}
          {registries.length > 0 && source !== "auto" && (
            <Pick
              label="Login do registro (só para imagens privadas)"
              value={f.registry || "_"}
              onChange={(v) => set("registry", v === "_" ? "" : v)}
              items={[["_", "Nenhum: a imagem é pública"], ...registries.map((r): [string, string] => [r.name, `${r.name} · ${r.server}`])]}
            />
          )}
          {registries.length === 0 && source !== "auto" && (
            <p className="text-[13px] text-muted">
              A imagem é privada?{" "}
              <Link href="/settings/docker/" className="font-semibold text-accent no-underline hover:underline">
                Cadastre o login do registro
              </Link>{" "}
              e volte aqui.
            </p>
          )}
          {(source === "dockerfile" || source === "auto") && (
            <Toggle on={f.pull} onChange={(v) => set("pull", v)}>
              Sempre baixar a versão mais nova da imagem base ao construir
            </Toggle>
          )}
          {source === "dockerfile" && (
            <details className="rounded-[10px] border border-border p-3">
              <summary className="cursor-pointer text-[13px] font-semibold select-none">Mais opções da construção</summary>
              <div className="mt-4 flex flex-col gap-4">
                <Field label="Valores para a construção (opcional)" value={f.buildArgs} onChange={(v) => set("buildArgs", v)} multiline rows={3} mono placeholder={"NODE_ENV=production"} hint="Um por linha, NOME=valor. Não coloque senhas aqui: elas ficam gravadas dentro da imagem." />
                <Field label="Senhas usadas só na construção (opcional)" value={f.buildSecrets} onChange={(v) => set("buildSecrets", v)} mono placeholder="NPM_TOKEN" hint="Nomes de variáveis da aba Variáveis, separados por vírgula. O Dockerfile lê com RUN --mount=type=secret,id=NOME e o valor não fica na imagem." />
                <Field label="Etapa final do Dockerfile (opcional)" value={f.target} onChange={(v) => set("target", v)} mono placeholder="producao" hint="Só se o Dockerfile tiver várias etapas (FROM … AS nome) e você quiser parar numa delas." />
              </div>
            </details>
          )}
        </Group>

        {!compose && (
          <Group n={2} title="Como o programa liga" help="Quase sempre dá para deixar em branco: a imagem já sabe ligar sozinha.">
            <Field label="Porta do programa dentro da caixa" type="number" value={f.port} onChange={(v) => set("port", v)} placeholder="3000" hint="A porta que o programa abre lá dentro. O seu domínio é ligado nela. Vazio: a que a imagem informa (EXPOSE)." />
            <Field label="Comando para ligar (opcional)" value={f.cmd} onChange={(v) => set("cmd", v)} mono placeholder="node server.js" hint="Troca o comando que a imagem usa para ligar o programa. Vazio: o da imagem." />
            <Field label="Rodar como o usuário (opcional)" value={f.user} onChange={(v) => set("user", v)} mono placeholder="1000:1000" hint="Número do usuário dentro da caixa, como 1000 ou 1000:1000. Vazio: o que a imagem escolheu." />
          </Group>
        )}

        {!compose && (
          <Group n={3} title="Teste de saúde" help="Antes de colocar uma versão nova no ar, o painel confere se ela está funcionando. Se não estiver, a versão antiga continua no ar.">
            <Field label="Endereço para testar (opcional)" value={f.healthPath} onChange={(v) => set("healthPath", v)} mono placeholder="/health" hint="Uma página do seu projeto que responde quando está tudo bem, como /health. Vazio: basta a porta estar aberta." />
            {f.healthPath.trim() && (
              <>
                <Toggle on={f.healthAny} onChange={(v) => set("healthAny", v)}>
                  Aceitar qualquer resposta que não seja erro (até redirecionamento e login)
                </Toggle>
                <Field label="Domínio usado no teste (opcional)" value={f.healthHost} onChange={(v) => set("healthHost", v)} mono placeholder={app.domain || "app.example.com"} hint="Só se o programa recusa visitas que não venham do domínio certo." />
              </>
            )}
          </Group>
        )}

        {!compose && (
          <Group n={4} title="Troca de versão" help="O que acontece quando você publica uma versão nova.">
            <Pick
              label="Ao publicar"
              value={f.strategy}
              onChange={(v) => set("strategy", v)}
              items={[
                ["bluegreen", "Sem sair do ar: liga a nova, testa e só então desliga a antiga"],
                ["recreate", "Desliga e liga de novo: fica fora do ar por alguns segundos"],
              ]}
              hint={app.domain ? "Sem sair do ar é o recomendado. Use desliga e liga se o programa não aceita duas cópias ao mesmo tempo (por exemplo, um banco de dados)." : "Sem domínio, só dá para usar desliga e liga: a troca sem sair do ar passa pelo domínio."}
            />
          </Group>
        )}

        <Group n={compose ? 2 : 5} title="Portas extras (opcional)" help="Para quem precisa de uma porta além do site, como um jogo, um banco acessado de fora ou um servidor de e-mail. Sites não precisam disso: o domínio já basta.">
          <Field
            label="Portas"
            value={f.publish}
            onChange={(v) => set("publish", v)}
            multiline
            rows={3}
            mono
            placeholder={"5432:5432\n0.0.0.0:25565:25565/udp"}
            hint={`Uma por linha: porta-no-servidor:porta-na-caixa (acrescente /udp se for o caso). Sem nada antes, a porta fica só ${app.node ? "na rede privada entre os servidores" : "dentro deste servidor"}; com 0.0.0.0: na frente, ela abre para a internet.`}
          />
          {opensToInternet && (
            <Alert status="warning">
              <Alert.Indicator />
              <Alert.Content>
                <Alert.Title>Porta aberta para a internet</Alert.Title>
                <Alert.Description>O Docker passa por cima do firewall: uma porta com 0.0.0.0 fica aberta para qualquer pessoa, mesmo que o firewall a bloqueie. Abra só se o serviço tiver senha.</Alert.Description>
                <Checkbox className="mt-2" isSelected={f.publishPublic} onChange={(v) => set("publishPublic", v)}>
                  <Checkbox.Content>
                    <Checkbox.Control>
                      <Checkbox.Indicator />
                    </Checkbox.Control>
                    <span>Entendi, pode abrir para a internet</span>
                  </Checkbox.Content>
                </Checkbox>
              </Alert.Content>
            </Alert>
          )}
        </Group>

        <Group n={compose ? 3 : 6} title="Segurança" help="O padrão serve para quase tudo. Mude só se a documentação do programa pedir.">
          <Pick
            label="Nível de proteção"
            value={f.hardening}
            onChange={(v) => set("hardening", v)}
            items={[
              ["standard", "Normal (recomendado): funciona com as imagens oficiais"],
              ["strict", "Máxima: tira todas as permissões especiais"],
              ["permissive", "Mínima: as permissões padrão do Docker"],
            ]}
            hint={f.hardening === "strict" ? "Algumas imagens param de ligar na proteção máxima (as que trocam de usuário ao iniciar, como bancos de dados)." : undefined}
          />
          <Toggle on={f.readOnly} onChange={(v) => set("readOnly", v)}>
            Trancar os arquivos do programa
          </Toggle>
          <p className="-mt-2 text-[13px] text-muted">
            Com a tranca, o programa só consegue gravar nas{" "}
            <a href="#arquivos" className="font-semibold text-accent no-underline hover:underline">
              pastas guardadas
            </a>{" "}
            e em /tmp (que some ao reiniciar). Mais seguro, mas alguns programas reclamam.
          </p>
          <details className="rounded-[10px] border border-border p-3">
            <summary className="cursor-pointer text-[13px] font-semibold select-none">Permissões especiais ({f.caps.length || "nenhuma"})</summary>
            <p className="mt-3 text-[13px] text-muted">Marque só o que a documentação do programa pedir. Entre parênteses, o nome técnico (capability).</p>
            <div className="mt-3 grid gap-2">
              {capInfo.map(([c, text]) => (
                <Checkbox key={c} isSelected={f.caps.includes(c)} onChange={(v) => set("caps", v ? [...f.caps, c] : f.caps.filter((x) => x !== c))}>
                  <Checkbox.Content>
                    <Checkbox.Control>
                      <Checkbox.Indicator />
                    </Checkbox.Control>
                    <span className="text-[14px]">
                      {text} <span className="mono text-[12px] text-muted">({c})</span>
                    </span>
                  </Checkbox.Content>
                </Checkbox>
              ))}
            </div>
          </details>
        </Group>

        <div className="flex flex-col gap-4 border-t border-separator pt-5">
          <FormError message={error} />
          <Toggle on={again} onChange={setAgain}>
            Publicar de novo logo depois de salvar
          </Toggle>
          <div className="flex flex-wrap items-center gap-3">
            <Button onPress={save} isPending={saving} isDisabled={opensToInternet && !f.publishPublic}>
              {({ isPending }) => (
                <>
                  {isPending && <Spinner size="sm" color="current" />}
                  {again ? "Salvar e publicar" : "Salvar contêiner"}
                </>
              )}
            </Button>
            <Done message={done} />
          </div>
        </div>
      </div>
    </Section>
  );
}
