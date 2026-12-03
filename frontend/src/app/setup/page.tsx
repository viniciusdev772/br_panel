"use client";

import { Button, Description, Form, Input, Label, Spinner, TextField } from "@heroui/react";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";
import { AuthFrame } from "@/components/auth-frame";
import { FormError } from "@/components/form-error";
import { Gate } from "@/components/gate";
import { act, errorText } from "@/lib/api";
import { useSession } from "@/lib/session";

export default function SetupPage() {
  return <Gate need="setup">{() => <Setup />}</Gate>;
}

const minPassword = 12;

function Setup() {
  const router = useRouter();
  const { mutate } = useSession();
  const [code, setCode] = useState("");
  const [fromLink, setFromLink] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  // The install link carries the code (?code=…); take it and drop it from the address bar.
  useEffect(() => {
    const c = new URLSearchParams(window.location.search).get("code");
    if (c) {
      setCode(c);
      setFromLink(true);
      window.history.replaceState(null, "", window.location.pathname);
    }
  }, []);

  const submit = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const f = new FormData(e.currentTarget);
    const password = String(f.get("password") ?? "");
    if (password !== String(f.get("password2") ?? "")) {
      setError("As duas senhas não são iguais.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      await act("/setup", {
        token: fromLink ? code : String(f.get("token") ?? ""),
        username: String(f.get("username") ?? ""),
        password,
        password2: password,
      });
      await mutate();
      router.replace("/");
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
    }
  };

  return (
    <AuthFrame title="Vamos preparar seu painel" lead="Crie o acesso de administrador. O resto o painel configura sozinho e você ajusta depois.">
      <Form className="flex flex-col gap-5" onSubmit={submit}>
        <FormError message={error} />
        {!fromLink && (
          <TextField isRequired name="token" autoComplete="off">
            <Label>Código de instalação</Label>
            <Input className="mono" />
            <Description>Aparece no terminal onde você instalou o painel, no fim da instalação.</Description>
          </TextField>
        )}
        <TextField isRequired name="username" defaultValue="admin" autoComplete="username">
          <Label>Usuário</Label>
          <Input />
          <Description>Letras minúsculas, números, - e _. Começa com letra.</Description>
        </TextField>
        <TextField isRequired name="password" type="password" minLength={minPassword} autoComplete="new-password">
          <Label>Senha</Label>
          <Input />
          <Description>Pelo menos {minPassword} caracteres. Uma frase funciona bem.</Description>
        </TextField>
        <TextField isRequired name="password2" type="password" minLength={minPassword} autoComplete="new-password">
          <Label>Repita a senha</Label>
          <Input />
        </TextField>
        <Button type="submit" size="lg" fullWidth isPending={busy}>
          {({ isPending }) => (
            <>
              {isPending && <Spinner color="current" size="sm" />}
              Criar acesso e entrar
            </>
          )}
        </Button>
      </Form>
    </AuthFrame>
  );
}
