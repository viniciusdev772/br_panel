"use client";

import { Description, Input, Label, TextArea, TextField } from "@heroui/react";

/** Field is a labelled text input (the label is always visible: DESIGN.md). */
export function Field({
  label,
  hint,
  value,
  onChange,
  type = "text",
  placeholder,
  mono,
  multiline,
  rows = 3,
  autoComplete = "off",
  className = "",
  required,
}: {
  label: string;
  hint?: React.ReactNode;
  value: string;
  onChange: (v: string) => void;
  type?: "text" | "number" | "password";
  placeholder?: string;
  mono?: boolean;
  multiline?: boolean;
  rows?: number;
  autoComplete?: string;
  className?: string;
  required?: boolean;
}) {
  return (
    <TextField value={value} onChange={onChange} type={type} autoComplete={autoComplete} isRequired={required} fullWidth className={className}>
      <Label>{label}</Label>
      {multiline ? (
        <TextArea rows={rows} placeholder={placeholder} spellCheck={false} className={mono ? "font-mono text-[13px]" : ""} />
      ) : (
        <Input placeholder={placeholder} spellCheck={false} className={mono ? "font-mono text-[13px]" : ""} />
      )}
      {hint && <Description>{hint}</Description>}
    </TextField>
  );
}
