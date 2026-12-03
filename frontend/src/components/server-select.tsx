"use client";

import { Label, ListBox, Select } from "@heroui/react";
import type { ServerView } from "@/lib/types";

export type ServerChoice = { id: string; label: string; hint?: string; disabled?: boolean };

/** serverChoices lists the servers a project or database can go to: this one ("local") and the linked ones. */
export function serverChoices(servers: ServerView[] | undefined, opts: { exclude?: string; onlyPrivate?: boolean } = {}): ServerChoice[] {
  const out: ServerChoice[] = [];
  for (const s of servers ?? []) {
    const id = s.local ? "local" : s.name;
    if (id === opts.exclude) continue;
    if (!s.local && opts.onlyPrivate && !s.wg_ip) {
      // Shown, not hidden: the person sees the server exists and why it cannot take this yet.
      out.push({ id, label: s.name, hint: "rede privada ainda não ficou pronta (veja Servidores)", disabled: true });
      continue;
    }
    out.push({ id, label: s.local ? "Este servidor" : s.name, hint: s.local || s.online ? undefined : "sem contato" });
  }
  return out;
}

/** ServerSelect is the "which server" picker, with a visible label. */
export function ServerSelect({
  label,
  value,
  onChange,
  choices,
  className = "w-full max-w-[320px]",
}: {
  label: string;
  value: string;
  onChange: (id: string) => void;
  choices: ServerChoice[];
  className?: string;
}) {
  return (
    <Select className={className} value={value} onChange={(v) => onChange(String(v))}>
      <Label>{label}</Label>
      <Select.Trigger>
        <Select.Value />
        <Select.Indicator />
      </Select.Trigger>
      <Select.Popover>
        <ListBox>
          {choices.map((c) => (
            <ListBox.Item key={c.id} id={c.id} textValue={c.label} isDisabled={c.disabled}>
              {c.label}
              {c.hint ? <span className="ml-2 text-[12px] text-muted">{c.hint}</span> : null}
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </Select.Popover>
    </Select>
  );
}
