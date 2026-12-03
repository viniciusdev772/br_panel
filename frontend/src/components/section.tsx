"use client";

import { useState } from "react";
import { errorText } from "@/lib/api";

/** Section is one block of a tab: a title, a line of help and the controls. */
export function Section({ title, help, action, children }: { title: string; help?: React.ReactNode; action?: React.ReactNode; children?: React.ReactNode }) {
  return (
    <section className="rounded-[14px] border border-border bg-surface p-4 sm:p-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 max-w-[620px]">
          <h2 className="text-[15px] leading-[22px] font-semibold">{title}</h2>
          {help && <p className="mt-0.5 text-[13px] text-muted">{help}</p>}
        </div>
        {action}
      </div>
      {children && <div className="mt-4">{children}</div>}
    </section>
  );
}

/** Done is the green line after an action that worked. */
export function Done({ message }: { message: string }) {
  if (!message) return null;
  return (
    <p role="status" className="text-[13px] font-medium text-success">
      {message}
    </p>
  );
}

/** useRun runs an action and keeps its outcome for the screen: what happened or why it did not. */
export function useRun(refresh: () => unknown) {
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [done, setDone] = useState("");
  const run = async (id: string, fn: () => Promise<{ message?: string } | void>, fallback = "") => {
    setBusy(id);
    setError("");
    setDone("");
    try {
      const res = await fn();
      setDone((res && res.message) || fallback);
      await refresh();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy("");
    }
  };
  return { busy, error, done, run };
}

export type Run = ReturnType<typeof useRun>["run"];
