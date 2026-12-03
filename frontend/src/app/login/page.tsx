"use client";

import { Button, Form, Input, Label, Spinner, TextField } from "@heroui/react";
import { useRouter } from "next/navigation";
import { useState } from "react";
import { AuthFrame } from "@/components/auth-frame";
import { FormError } from "@/components/form-error";
import { Gate } from "@/components/gate";
import { act, errorText } from "@/lib/api";
import { useSession } from "@/lib/session";

export default function LoginPage() {
  return <Gate need="signed-out">{() => <Login />}</Gate>;
}

function Login() {
  const router = useRouter();
  const { mutate } = useSession();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    setBusy(true);
    setError("");
    try {
      await act("/login", { username: String(f.get("username") ?? ""), password: String(f.get("password") ?? "") });
      await mutate();
      router.replace("/");
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
    }
  };

  return (
    <AuthFrame title="Entrar no painel">
      <Form className="flex flex-col gap-5" onSubmit={submit}>
        <FormError message={error} />
        <TextField isRequired name="username" autoComplete="username" autoFocus>
          <Label>Usuário</Label>
          <Input />
        </TextField>
        <TextField isRequired name="password" type="password" autoComplete="current-password">
          <Label>Senha</Label>
          <Input />
        </TextField>
        <Button type="submit" size="lg" fullWidth isPending={busy}>
          {({ isPending }) => (
            <>
              {isPending && <Spinner color="current" size="sm" />}
              Entrar
            </>
          )}
        </Button>
      </Form>
    </AuthFrame>
  );
}
