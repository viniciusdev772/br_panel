"use client";

import { AlertDialog, Button } from "@heroui/react";
import { useState, type ReactNode } from "react";
import { FormError } from "@/components/form-error";
import { errorText } from "@/lib/api";

/** ConfirmButton is a button that asks before a destructive action and shows the panel's refusal inside the dialog. */
export function ConfirmButton({
  label,
  title,
  children,
  confirmLabel,
  onConfirm,
  danger = true,
  isDisabled,
}: {
  label: ReactNode;
  title: string;
  children: ReactNode;
  confirmLabel: string;
  onConfirm: () => Promise<unknown>;
  danger?: boolean;
  isDisabled?: boolean;
}) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  return (
    <AlertDialog>
      <Button size="sm" variant={danger ? "ghost" : "secondary"} className={danger ? "text-danger" : undefined} isDisabled={isDisabled} onPress={() => setError("")}>
        {label}
      </Button>
      <AlertDialog.Backdrop>
        <AlertDialog.Container>
          <AlertDialog.Dialog className="sm:max-w-[440px]">
            {({ close }) => (
              <>
                <AlertDialog.Header>
                  <AlertDialog.Icon status={danger ? "danger" : "warning"} />
                  <AlertDialog.Heading>{title}</AlertDialog.Heading>
                </AlertDialog.Header>
                <AlertDialog.Body className="flex flex-col gap-3">
                  {children}
                  <FormError message={error} />
                </AlertDialog.Body>
                <AlertDialog.Footer>
                  <Button variant="ghost" slot="close">
                    Cancelar
                  </Button>
                  <Button
                    variant={danger ? "danger" : "primary"}
                    isPending={busy}
                    onPress={async () => {
                      setBusy(true);
                      try {
                        await onConfirm();
                        close();
                      } catch (e) {
                        setError(errorText(e));
                      } finally {
                        setBusy(false);
                      }
                    }}
                  >
                    {confirmLabel}
                  </Button>
                </AlertDialog.Footer>
              </>
            )}
          </AlertDialog.Dialog>
        </AlertDialog.Container>
      </AlertDialog.Backdrop>
    </AlertDialog>
  );
}
