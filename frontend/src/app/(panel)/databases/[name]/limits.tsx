"use client";

import { Button, Description, Form, Input, Label, TextField } from "@heroui/react";
import { useState } from "react";
import { FormError } from "@/components/form-error";
import { act } from "@/lib/api";
import { Done, Section, useRun, type DBDetail } from "../shared";

/** LimitsSection caps the memory and CPU of the database. The database restarts to apply them. */
export function LimitsSection({ db, refresh }: { db: DBDetail; refresh: () => unknown }) {
  const { busy, error, done, run } = useRun(refresh);
  const [mem, setMem] = useState(String(db.memory_mb ?? 0));
  const [cpu, setCpu] = useState(String(db.cpu_percent ?? 0));
  const same = Number(mem || 0) === (db.memory_mb ?? 0) && Number(cpu || 0) === (db.cpu_percent ?? 0);

  return (
    <Section title="Limites" help="Impede que este banco use toda a memória ou o processador do servidor. 0 significa sem limite.">
      <Form
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault();
          void run("limits", () => act(`/databases/${encodeURIComponent(db.name)}/limits`, { memory_mb: mem.trim() || "0", cpu_percent: cpu.trim() || "0" }));
        }}
      >
        <div className="flex flex-wrap gap-4">
          <TextField name="memory_mb" value={mem} onChange={setMem} inputMode="numeric" autoComplete="off" className="w-[200px]">
            <Label>Memória (MB)</Label>
            <Input />
            <Description>Ex.: 512. Passou disso, o banco é reiniciado.</Description>
          </TextField>
          <TextField name="cpu_percent" value={cpu} onChange={setCpu} inputMode="numeric" autoComplete="off" className="w-[200px]">
            <Label>Processador (%)</Label>
            <Input />
            <Description>100 = um núcleo inteiro.</Description>
          </TextField>
        </div>
        <p className="max-w-[560px] text-[13px] text-muted">Salvar reinicia o banco: as conexões abertas caem por alguns segundos.</p>
        <FormError message={error} />
        <Done message={done} />
        <div>
          <Button type="submit" variant="secondary" isDisabled={same} isPending={busy === "limits"}>
            Salvar limites
          </Button>
        </div>
      </Form>
    </Section>
  );
}
