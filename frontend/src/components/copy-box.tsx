"use client";

import { Button } from "@heroui/react";
import { Check, Copy } from "lucide-react";
import { useState } from "react";

/** CopyBox shows a literal (command, address) in mono with a one-click copy (DESIGN.md: A Regra do Literal). */
export function CopyBox({ value, label = "Copiar" }: { value: string; label?: string }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      // no clipboard (plain HTTP): the text stays selectable
    }
  };
  return (
    <div className="flex flex-col items-start gap-2 rounded-[10px] border border-border bg-surface-secondary p-3 sm:flex-row">
      <code className="min-w-0 flex-1 break-all whitespace-pre-wrap select-all">{value}</code>
      <Button size="sm" variant="secondary" onPress={copy} aria-label={copied ? "Copiado" : label}>
        {copied ? <Check className="size-4" /> : <Copy className="size-4" />}
        {copied ? "Copiado" : label}
      </Button>
    </div>
  );
}
