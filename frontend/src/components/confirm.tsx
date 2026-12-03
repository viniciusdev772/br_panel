"use client";

import { AlertDialog, Button, Description, Input, Label, Spinner, TextField } from "@heroui/react";
import { useState } from "react";
import { errorText } from "@/lib/api";
import { FormError } from "./form-error";

/** Confirm asks before something that cannot be undone. With `typeName` the user types it first. */
export function Confirm({
  open,
  onClose,
  title,
  children,
  confirmLabel,
  danger = true,
  typeName,
  onConfirm,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  children: React.ReactNode;
  confirmLabel: string;
  danger?: boolean;
  typeName?: string;
  onConfirm: () => Promise<unknown>;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [typed, setTyped] = useState("");
  const blocked = typeName !== undefined && typed.trim() !== typeName;

  const close = () => {
    onClose();
    setError("");
    setTyped("");
  };
  const run = async () => {
    setBusy(true);
    setError("");
    try {
      await onConfirm();
      close();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <AlertDialog.Backdrop isOpen={open} onOpenChange={(o) => !o && close()}>
      <AlertDialog.Container>
        <AlertDialog.Dialog className="sm:max-w-[440px]">
          <AlertDialog.Header>
            <AlertDialog.Icon status={danger ? "danger" : "warning"} />
            <AlertDialog.Heading>{title}</AlertDialog.Heading>
          </AlertDialog.Header>
          <AlertDialog.Body className="flex flex-col gap-3">
            {children}
            {typeName !== undefined && (
              <TextField value={typed} onChange={setTyped} name="confirmar" autoComplete="off">
                <Label>
                  Para confirmar, digite <strong>{typeName}</strong>
                </Label>
                <Input />
                <Description>Isso não pode ser desfeito.</Description>
              </TextField>
            )}
            <FormError message={error} />
          </AlertDialog.Body>
          <AlertDialog.Footer>
            <Button variant="ghost" onPress={close}>
              Cancelar
            </Button>
            <Button variant={danger ? "danger" : "primary"} onPress={run} isDisabled={blocked} isPending={busy}>
              {({ isPending }) => (
                <>
                  {isPending && <Spinner color="current" size="sm" />}
                  {confirmLabel}
                </>
              )}
            </Button>
          </AlertDialog.Footer>
        </AlertDialog.Dialog>
      </AlertDialog.Container>
    </AlertDialog.Backdrop>
  );
}
