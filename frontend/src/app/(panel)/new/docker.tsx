"use client";

import { Alert, Button, Checkbox, Description, Disclosure, FieldError, Input, Label, ListBox, Select, Switch, TextArea, TextField } from "@heroui/react";
import Link from "next/link";
import useSWR from "swr";
import { getJSON } from "@/lib/api";

// The Docker side of "Novo projeto": a ready image, or a repository that brings its own Dockerfile
// or Compose file. It posts the same fields as the classic form (apps_docker.go: applyDockerForm).

export type DockerSource = "image" | "dockerfile" | "compose";

export type ContainerOpts = {
  image: string;
  port: string; // port the app listens on INSIDE the container
  registry: string;
  hardening: string; // standard | strict | permissive
  caps: string[];
  readOnly: boolean;
  healthPath: string;
  publish: string; // extra TCP/UDP ports, one HOST:CONTAINER[/udp] per line (0.0.0.0: = open to the internet)
  publishPublic: boolean;
  // Dockerfile or Compose file and build context, relative to the REPOSITORY: a Docker app has no
  // project folder, so a monorepo app's Dockerfile is "apps/api/Dockerfile". Filled by the detection.
  file: string;
  context: string;
};

export const emptyContainer: ContainerOpts = { image: "", port: "", registry: "", hardening: "standard", caps: [], readOnly: false, healthPath: "", publish: "", publishPublic: false, file: "", context: "" };

const imageRe = /^[A-Za-z0-9][A-Za-z0-9._\-/:@]{0,254}$/;
const capList = ["NET_RAW", "SYS_NICE", "SYS_CHROOT", "SETPCAP", "SETFCAP", "FSETID", "MKNOD", "AUDIT_WRITE", "IPC_LOCK"];

/** Ports of well-known images: the panel cannot read the image before pulling it, so this is a hint. */
const knownPorts: Record<string, number> = {
  nginx: 80,
  httpd: 80,
  caddy: 80,
  wordpress: 80,
  "traefik/whoami": 80,
  "vaultwarden/server": 80,
  grafana: 3000,
  "grafana/grafana": 3000,
  "gitea/gitea": 3000,
  "metabase/metabase": 3000,
  "louislam/uptime-kuma": 3001,
  "n8nio/n8n": 5678,
  ghost: 2368,
  "nodered/node-red": 1880,
  adminer: 8080,
  "portainer/portainer-ce": 9000,
  "jellyfin/jellyfin": 8096,
};

/** guessPort looks the image up without registry and tag: ghcr.io/x/app:1 → x/app, nginx:1.27 → nginx. */
export function guessPort(image: string): string {
  const noTag = image.trim().replace(/@.*$/, "").replace(/:[^/:]*$/, "");
  const parts = noTag.split("/");
  if (parts.length > 1 && /[.:]/.test(parts[0])) parts.shift(); // registry host
  const key = parts.join("/").replace(/^library\//, "");
  const n = knownPorts[key] ?? knownPorts[parts[parts.length - 1]];
  return n ? String(n) : "";
}

export function imageError(image: string): string {
  const i = image.trim();
  if (!i) return "Informe a imagem, como nginx:1.27.";
  if (!imageRe.test(i) || /\s/.test(i)) return "Use só o nome da imagem, como nginx:1.27 ou ghcr.io/voce/app:v1.";
  return "";
}

/** nameFromImage turns ghcr.io/dono/meu-app:v1 into meu-app. */
export function nameFromImage(image: string): string {
  const base = image.trim().replace(/@.*$/, "").replace(/:[^/:]*$/, "").split("/").pop() ?? "";
  return base;
}

/** wantsPublic is true when a line of the extra ports asks for 0.0.0.0 (open to the whole internet). */
export function wantsPublic(publish: string): boolean {
  return publish.split(/[\s,]+/).some((l) => l.startsWith("0.0.0.0:"));
}

/** Same sentence the panel answers for a Compose app on another server (deploy.ErrRemoteDockerSource). */
export const composeRemoteText = "Em outro servidor, apps Docker aceitam as origens \"imagem\", \"Dockerfile\" e \"automática\"; a origem \"compose\" ainda só funciona em \"Este servidor\".";

/** dockerFields are the form fields of the container choice, added to the POST /apps of the wizard. */
export function dockerFields(source: DockerSource, o: ContainerOpts, hasDomain: boolean): Record<string, string | boolean | string[]> {
  const f: Record<string, string | boolean | string[]> = {
    runtime: "docker",
    docker_source: source,
    docker_form: "1",
    hardening: o.hardening,
    cap_add: o.caps,
    read_only: o.readOnly,
  };
  if (o.port.trim()) f.container_port = o.port.trim();
  // The zero-downtime switch goes through Nginx; with no address the panel needs the in-place strategy.
  if (!hasDomain && source !== "compose") f.strategy = "recreate";
  if (o.healthPath.trim()) f.health_path = o.healthPath.trim();
  if (o.publish.trim()) {
    f.publish = o.publish.trim();
    if (o.publishPublic) f.publish_public = true;
  }
  if (source === "image") {
    f.image = o.image.trim();
    if (o.registry) f.registry = o.registry;
  }
  if (source === "dockerfile") {
    if (o.file.trim()) f.dockerfile = o.file.trim();
    if (o.context.trim()) f.docker_context = o.context.trim();
  }
  if (source === "compose" && o.file.trim()) f.compose_file = o.file.trim();
  return f;
}

type DockerState = { installed: boolean; running: boolean; registries: { name: string; server: string }[] | null };

/** DockerStatus warns when the Engine is not ready, before the person fills everything in. */
export function DockerStatus() {
  const { data } = useSWR("/api/docker", getJSON<DockerState>);
  if (!data || data.running) return null;
  return (
    <Alert status="warning">
      <Alert.Indicator />
      <Alert.Content>
        <Alert.Title>{data.installed ? "O Docker não está respondendo" : "O Docker ainda não está instalado"}</Alert.Title>
        <Alert.Description>
          Dá para preencher tudo, mas a publicação só funciona com o Docker no ar.{" "}
          <Link href="/settings/docker/" className="font-semibold underline">
            Abrir Configurações do Docker
          </Link>
          .
        </Alert.Description>
      </Alert.Content>
    </Alert>
  );
}

/** ContainerAdvanced holds everything technical: health path, hardening, capabilities, read-only. */
export function ContainerAdvanced({ o, set, remote = false }: { o: ContainerOpts; set: (p: Partial<ContainerOpts>) => void; remote?: boolean }) {
  return (
    <Disclosure>
      <Disclosure.Heading>
        <Button slot="trigger" variant="ghost" className="-ml-3">
          Avançado
          <Disclosure.Indicator />
        </Button>
      </Disclosure.Heading>
      <Disclosure.Content>
        <Disclosure.Body className="flex flex-col gap-4 pt-2">
          <TextField name="health_path" value={o.healthPath} onChange={(v) => set({ healthPath: v.trim() })}>
            <Label>Endereço para testar se está funcionando (opcional)</Label>
            <Input className="mono" placeholder="/health" autoComplete="off" spellCheck={false} />
            <Description>Antes de colocar uma versão nova no ar, o painel abre esse endereço e só troca se ele responder. Em branco, basta a porta estar aberta.</Description>
          </TextField>
          <TextField name="publish" value={o.publish} onChange={(v) => set({ publish: v })}>
            <Label>Portas extras (opcional)</Label>
            <TextArea className="mono" rows={3} placeholder={"5432:5432\n0.0.0.0:25565:25565/udp"} spellCheck={false} />
            <Description>
              Uma por linha, no formato porta-do-servidor:porta-do-contêiner (acrescente /udp se for o caso).{" "}
              {remote ? "Em outro servidor, sem prefixo a porta fica só na rede privada entre os servidores; com 0.0.0.0: ela abre para a internet." : "Sem prefixo, a porta fica só neste servidor; com 0.0.0.0: ela abre para a internet."}
            </Description>
          </TextField>
          {wantsPublic(o.publish) && (
            <Alert status="warning">
              <Alert.Indicator />
              <Alert.Content>
                <Alert.Title>Porta aberta para a internet</Alert.Title>
                <Alert.Description>O Docker passa por cima do firewall do servidor: uma porta aberta com 0.0.0.0 fica exposta mesmo que o firewall a bloqueie. Abra só se o serviço tiver senha.</Alert.Description>
                <Checkbox className="mt-2" isSelected={o.publishPublic} onChange={(on) => set({ publishPublic: on })}>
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
          <Select value={o.hardening} onChange={(k) => set({ hardening: String(k) })}>
            <Label>Nível de proteção</Label>
            <Select.Trigger>
              <Select.Value />
              <Select.Indicator />
            </Select.Trigger>
            <Select.Popover>
              <ListBox>
                {[
                  ["standard", "Normal (recomendado): funciona com as imagens oficiais"],
                  ["strict", "Máxima: tira todas as permissões especiais (algumas imagens param de ligar)"],
                  ["permissive", "Mínima: as permissões padrão do Docker"],
                ].map(([id, name]) => (
                  <ListBox.Item key={id} id={id} textValue={name}>
                    {name}
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                ))}
              </ListBox>
            </Select.Popover>
          </Select>
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1 text-[14px] font-medium">Permissões especiais (capabilities): marque só o que a documentação pedir</legend>
            <div className="grid gap-2 sm:grid-cols-2">
              {capList.map((c) => (
                <Checkbox key={c} isSelected={o.caps.includes(c)} onChange={(on) => set({ caps: on ? [...o.caps, c] : o.caps.filter((x) => x !== c) })}>
                  <Checkbox.Content>
                    <Checkbox.Control>
                      <Checkbox.Indicator />
                    </Checkbox.Control>
                    <span className="mono text-[13px]">{c}</span>
                  </Checkbox.Content>
                </Checkbox>
              ))}
            </div>
          </fieldset>
          <Switch isSelected={o.readOnly} onChange={(v) => set({ readOnly: v })}>
            <Switch.Content>
              <Switch.Control>
                <Switch.Thumb />
              </Switch.Control>
              Trancar os arquivos do programa (só grava nas pastas guardadas e em /tmp)
            </Switch.Content>
          </Switch>
        </Disclosure.Body>
      </Disclosure.Content>
    </Disclosure>
  );
}

/** ImageFields are the questions of the ready-image path. */
export function ImageFields({ o, set, tried }: { o: ContainerOpts; set: (p: Partial<ContainerOpts>) => void; tried: boolean }) {
  const { data } = useSWR("/api/docker", getJSON<DockerState>);
  const err = imageError(o.image);
  const regs = data?.registries ?? [];
  const portErr = o.port && !/^\d{1,5}$/.test(o.port.trim()) ? "Use só números, de 1 a 65535." : "";
  return (
    <>
      <TextField isRequired name="image" value={o.image} onChange={(v) => set({ image: v.trim(), port: o.port || guessPort(v) })} isInvalid={tried && !!err} autoFocus>
        <Label>Imagem</Label>
        <Input className="mono" placeholder="nginx:1.27" autoComplete="off" spellCheck={false} />
        {tried && err ? <FieldError>{err}</FieldError> : <Description>Como em docker pull. Prefira uma versão fixa a latest.</Description>}
      </TextField>
      <TextField name="container_port" type="number" value={o.port} onChange={(v) => set({ port: v })} isInvalid={!!portErr}>
        <Label>Porta do projeto no contêiner</Label>
        <Input inputMode="numeric" />
        {portErr ? <FieldError>{portErr}</FieldError> : <Description>{guessPort(o.image) === o.port.trim() && o.port ? "Porta comum desta imagem. " : ""}Em branco, o painel usa a que a imagem declara.</Description>}
      </TextField>
      {regs.length > 0 ? (
        <Select value={o.registry || "_"} onChange={(k) => set({ registry: String(k) === "_" ? "" : String(k) })}>
          <Label>Imagem privada? Escolha o login</Label>
          <Select.Trigger>
            <Select.Value />
            <Select.Indicator />
          </Select.Trigger>
          <Select.Popover>
            <ListBox>
              <ListBox.Item id="_" textValue="Imagem pública">
                Imagem pública
                <ListBox.ItemIndicator />
              </ListBox.Item>
              {regs.map((r) => (
                <ListBox.Item key={r.name} id={r.name} textValue={r.name}>
                  {r.name} · {r.server}
                  <ListBox.ItemIndicator />
                </ListBox.Item>
              ))}
            </ListBox>
          </Select.Popover>
        </Select>
      ) : (
        <p className="text-[13px] text-muted">
          Imagem privada?{" "}
          <Link href="/settings/docker/" className="font-semibold text-accent no-underline hover:underline">
            Cadastre o login do registro
          </Link>{" "}
          e volte aqui.
        </p>
      )}
    </>
  );
}
