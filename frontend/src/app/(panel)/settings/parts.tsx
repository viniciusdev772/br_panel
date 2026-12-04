"use client";

import { Button, Description, Input, Label, TextField } from "@heroui/react";
import { CircleCheck } from "lucide-react";
import { useState, type ReactNode } from "react";
import { FormError } from "@/components/form-error";
import { errorText, type Result } from "@/lib/api";

/** useAction runs one save/click and keeps its outcome for the section that asked. */
export function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [done, setDone] = useState("");
  const run = async (fn: () => Promise<unknown>, ok = "Salvo.") => {
    setBusy(true);
    setError("");
    setDone("");
    try {
      const res = (await fn()) as Result | void;
      setDone((res && typeof res === "object" && "message" in res && res.message) || ok);
      return true;
    } catch (e) {
      setError(errorText(e));
      return false;
    } finally {
      setBusy(false);
    }
  };
  return { busy, error, done, run, clear: () => (setError(""), setDone("")) };
}

/** Outcome shows what happened after an action, in the section where it started. */
export function Outcome({ error, done }: { error: string; done: string }) {
  return (
    <>
      <FormError message={error} />
      {done && (
        <p role="status" className="inline-flex items-center gap-1.5 text-[13.5px] font-medium text-success">
          <CircleCheck className="size-4" aria-hidden="true" />
          {done}
        </p>
      )}
    </>
  );
}

/** Section is one short block of the settings: a title, one line of explanation and its own save. */
export function Section({
  id,
  title,
  intro,
  children,
  action,
  onSubmit,
  busy,
  saveLabel = "Salvar",
}: {
  id: string;
  title: string;
  intro?: ReactNode;
  children: ReactNode;
  action?: ReactNode;
  onSubmit?: (e: React.FormEvent<HTMLFormElement>) => void;
  busy?: boolean;
  saveLabel?: string;
}) {
  return (
    <section id={id} aria-labelledby={`${id}-t`} className="scroll-mt-6 border-t border-separator pt-8">
      <div className="grid gap-6 lg:grid-cols-[minmax(0,280px)_1fr] lg:gap-10">
        <div>
          <h2 id={`${id}-t`} className="text-[17px] leading-6 font-semibold">
            {title}
          </h2>
          {intro && <div className="mt-1 text-[14px] leading-[22px] text-muted">{intro}</div>}
        </div>
        <form
          className="flex max-w-[560px] flex-col gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            onSubmit?.(e);
          }}
        >
          {children}
          {(onSubmit || action) && (
            <div className="flex flex-wrap items-center gap-3">
              {onSubmit && (
                <Button type="submit" isPending={busy}>
                  {saveLabel}
                </Button>
              )}
              {action}
            </div>
          )}
        </form>
      </div>
    </section>
  );
}

/** Field is a text input with its label always visible. */
export function Field({
  label,
  hint,
  value,
  onChange,
  type = "text",
  autoComplete,
  placeholder,
  name,
  required,
}: {
  label: string;
  hint?: ReactNode;
  value: string;
  onChange: (v: string) => void;
  type?: string;
  autoComplete?: string;
  placeholder?: string;
  name?: string;
  required?: boolean;
}) {
  // A secret of another service (API key, token, S3 key) must never get the panel's own saved
  // password: browsers ignore "off" on password inputs, so those default to "new-password".
  const ac = autoComplete ?? (type === "password" ? "new-password" : "off");
  return (
    <TextField name={name} value={value} onChange={onChange} type={type} isRequired={required}>
      <Label>{label}</Label>
      <Input autoComplete={ac} placeholder={placeholder} />
      {hint && <Description>{hint}</Description>}
    </TextField>
  );
}

/** SavedBadge is what a secret field shows instead of its value. */
export function savedHint(has: boolean, saved: string, empty: ReactNode): ReactNode {
  return has ? saved : empty;
}
