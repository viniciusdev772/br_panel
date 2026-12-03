"use client";

import { Button, Input, Label, ListBox, Select, Spinner } from "@heroui/react";
import { useState } from "react";

const DAYS: [string, string][] = [
  ["mon", "segunda"],
  ["tue", "terça"],
  ["wed", "quarta"],
  ["thu", "quinta"],
  ["fri", "sexta"],
  ["sat", "sábado"],
  ["sun", "domingo"],
];

type Mode = "off" | "daily" | "weekly";

// parse reads the stored value: off | daily | weekly | daily@HH:MM | weekly@DAY@HH:MM.
// The old "daily"/"weekly" (no time) show as 03:00, the hour the panel suggests.
function parse(value: string): { mode: Mode; day: string; time: string } {
  const [m, a, b] = value.split("@");
  if (m === "daily") return { mode: "daily", day: "mon", time: a ?? "03:00" };
  if (m === "weekly") return { mode: "weekly", day: b ? a : "mon", time: b ?? "03:00" };
  return { mode: "off", day: "mon", time: "03:00" };
}

const compose = (mode: Mode, day: string, time: string) =>
  mode === "off" ? "off" : mode === "daily" ? `daily@${time}` : `weekly@${day}@${time}`;

/** ScheduleField is "Desligado / Todo dia às … / Toda semana, <dia> às …" with an explicit save. */
export function ScheduleField({ value, onSave, pending, label }: { value: string; onSave: (v: string) => void; pending: boolean; label: string }) {
  const init = parse(value);
  const [mode, setMode] = useState<Mode>(init.mode);
  const [day, setDay] = useState(init.day);
  const [time, setTime] = useState(init.time);
  const next = compose(mode, day, time);
  const valid = /^([01]\d|2[0-3]):[0-5]\d$/.test(time);
  // a legacy "daily" is shown as daily@03:00, so offer to save it as such
  const dirty = next !== value;

  return (
    <div className="flex flex-wrap items-end gap-3">
      <Select className="w-[200px]" aria-label={label} value={mode} onChange={(v) => setMode(String(v) as Mode)}>
        <Label>Frequência</Label>
        <Select.Trigger>
          <Select.Value />
          <Select.Indicator />
        </Select.Trigger>
        <Select.Popover>
          <ListBox>
            {[
              ["off", "Desligado"],
              ["daily", "Todo dia"],
              ["weekly", "Toda semana"],
            ].map(([id, text]) => (
              <ListBox.Item key={id} id={id} textValue={text}>
                {text}
                <ListBox.ItemIndicator />
              </ListBox.Item>
            ))}
          </ListBox>
        </Select.Popover>
      </Select>

      {mode === "weekly" && (
        <Select className="w-[160px]" aria-label="Dia da semana" value={day} onChange={(v) => setDay(String(v))}>
          <Label>Dia</Label>
          <Select.Trigger>
            <Select.Value />
            <Select.Indicator />
          </Select.Trigger>
          <Select.Popover>
            <ListBox>
              {DAYS.map(([id, text]) => (
                <ListBox.Item key={id} id={id} textValue={text}>
                  {text}
                  <ListBox.ItemIndicator />
                </ListBox.Item>
              ))}
            </ListBox>
          </Select.Popover>
        </Select>
      )}

      {mode !== "off" && (
        <label className="flex flex-col gap-1.5 text-[13px] font-medium">
          Às
          <Input type="time" value={time} onChange={(e) => setTime(e.target.value)} aria-label="Hora do backup" className="w-[120px]" />
        </label>
      )}

      <Button variant="secondary" onPress={() => onSave(next)} isDisabled={!dirty || !valid || pending}>
        {pending && <Spinner color="current" size="sm" />}
        Salvar
      </Button>
      {mode !== "off" && <p className="basis-full text-[13px] text-muted">Na hora do servidor.</p>}
    </div>
  );
}
