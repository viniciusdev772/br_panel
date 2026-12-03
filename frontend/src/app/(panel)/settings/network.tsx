"use client";

import { Button, Description, Disclosure, Label, Radio, RadioGroup, Switch } from "@heroui/react";
import { TriangleAlert } from "lucide-react";
import { useState } from "react";
import useSWR from "swr";
import { getJSON } from "@/lib/api";
import type { ServersResponse } from "@/lib/types";
import { saveSettings, type SettingsView } from "./data";
import { Field, Outcome, useAction } from "./parts";

/** PrivateNetwork is "Rede entre servidores": it only exists once another server is connected. */
export function PrivateNetwork({ v }: { v: SettingsView }) {
  const { data } = useSWR("/api/v1/servers", getJSON<ServersResponse>);
  if (!data || data.servers.length < 2) return null;
  return <NetworkForm v={v} />;
}

function NetworkForm({ v }: { v: SettingsView }) {
  const [mode, setMode] = useState<string>(v.wg_mode);
  const [port, setPort] = useState(v.wg_port);
  const [fw, setFw] = useState(v.wg_firewall !== "off");
  const a = useAction();
  const portErr = port.trim() !== "" && !(/^\d{1,5}$/.test(port.trim()) && Number(port) >= 1 && Number(port) <= 65535);
  return (
    <section id="rede" className="border-t border-separator pt-8">
      <Disclosure>
        <Disclosure.Heading>
          <Button slot="trigger" variant="ghost" className="-ml-3">
            <span className="text-[17px] font-semibold">Rede entre servidores (avançado)</span>
            <Disclosure.Indicator />
          </Button>
        </Disclosure.Heading>
        <Disclosure.Content>
          <Disclosure.Body className="pt-4">
            <form
              className="flex max-w-[560px] flex-col gap-5"
              onSubmit={(e) => {
                e.preventDefault();
                if (portErr) return;
                a.run(() => saveSettings(v, { wg_mode: mode, wg_port: port.trim(), wg_firewall: fw ? "on" : "off" }), "Salvo. A rede dos servidores está sendo ajustada.");
              }}
            >
              <p className="text-muted">Os servidores se falam por uma rede privada, sem passar pela internet aberta. É assim que um projeto usa um banco que está em outro servidor.</p>
              <RadioGroup value={mode} onChange={setMode} name="wg_mode">
                <Label>Como os servidores se ligam</Label>
                <Radio value="star">
                  <Radio.Content>
                    <Radio.Control>
                      <Radio.Indicator />
                    </Radio.Control>
                    Estrela (recomendado)
                  </Radio.Content>
                  <Description>Todos falam com este servidor, e ele repassa. Simples e funciona atrás de qualquer firewall.</Description>
                </Radio>
                <Radio value="mesh">
                  <Radio.Content>
                    <Radio.Control>
                      <Radio.Indicator />
                    </Radio.Control>
                    Malha
                  </Radio.Content>
                  <Description>Os servidores falam direto entre si, mais rápido. Os que não conseguem passam por este servidor.</Description>
                </Radio>
              </RadioGroup>
              <Field
                label="Porta UDP da rede"
                value={port}
                onChange={setPort}
                placeholder={String(v.wg_port_default)}
                hint={portErr ? "Use um número de 1 a 65535." : `Em branco, usa ${v.wg_port_default}. Precisa estar aberta para entrada (UDP) no firewall da hospedagem.`}
              />
              <div className="flex flex-col gap-2">
                <Switch isSelected={fw} onChange={setFw}>
                  <Switch.Content>
                    <Switch.Control>
                      <Switch.Thumb />
                    </Switch.Control>
                    Firewall automático
                  </Switch.Content>
                </Switch>
                <p className="text-[13px] text-muted">O painel libera, em cada servidor, só as portas dos seus projetos e bancos na rede privada. A porta de acesso por SSH nunca é fechada.</p>
                {!fw && (
                  <p className="flex items-start gap-2 rounded-[10px] bg-surface-secondary p-3 text-[13px]" role="note">
                    <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warning" aria-hidden="true" />
                    <span>Sem o firewall automático, as portas de projetos e bancos dos outros servidores ficam como estão hoje. Confira você mesmo quem consegue chegar nelas.</span>
                  </p>
                )}
              </div>
              <div className="flex flex-wrap items-center gap-3">
                <Button type="submit" isPending={a.busy} isDisabled={portErr}>
                  Salvar
                </Button>
              </div>
              <Outcome error={a.error} done={a.done} />
            </form>
          </Disclosure.Body>
        </Disclosure.Content>
      </Disclosure>
    </section>
  );
}
