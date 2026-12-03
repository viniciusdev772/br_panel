"use client";

import { Radio, RadioGroup } from "@heroui/react";
import type { LucideIcon } from "lucide-react";
import type { ReactNode } from "react";

export type ChoiceOption = {
  value: string;
  title: string;
  text?: ReactNode;
  icon?: LucideIcon;
  recommended?: boolean;
  disabled?: boolean;
};

/**
 * Choice is the "escolha com recomendação" of DESIGN.md: big radio cards with a title, one line of
 * explanation and the "Recomendado" mark on the suggested one. The question itself is the page
 * heading, referenced by labelledBy.
 */
export function Choice({
  options,
  value,
  onChange,
  labelledBy,
  name,
}: {
  options: ChoiceOption[];
  value: string;
  onChange: (v: string) => void;
  labelledBy: string;
  name: string;
}) {
  return (
    <RadioGroup name={name} value={value} onChange={onChange} aria-labelledby={labelledBy} variant="secondary" className="gap-3">
      {options.map((o) => {
        const Icon = o.icon;
        return (
          <Radio key={o.value} value={o.value} isDisabled={o.disabled} className="mt-0">
            <Radio.Content className="relative flex w-full items-start gap-4 rounded-[14px] border border-border bg-surface p-4 transition-colors duration-150 hover:border-accent data-[selected=true]:border-accent data-[selected=true]:ring-1 data-[selected=true]:ring-accent data-[focus-visible=true]:border-accent sm:p-5">
              {Icon && <Icon className="mt-0.5 size-5 shrink-0 text-accent" aria-hidden="true" strokeWidth={1.75} />}
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="flex flex-wrap items-center gap-2 font-semibold">
                  {o.title}
                  {o.recommended && (
                    <span className="rounded-full bg-accent-soft px-2 py-0.5 text-[12px] font-semibold text-accent-soft-foreground">Recomendado</span>
                  )}
                </span>
                {o.text && <span className="font-normal text-muted">{o.text}</span>}
              </span>
              <Radio.Control className="mt-0.5 shrink-0">
                <Radio.Indicator />
              </Radio.Control>
            </Radio.Content>
          </Radio>
        );
      })}
    </RadioGroup>
  );
}
