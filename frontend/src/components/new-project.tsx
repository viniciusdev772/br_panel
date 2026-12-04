"use client";

import { Button, Description, FieldError, Input, Label, Modal, Spinner, TextArea, TextField } from "@heroui/react";
import { FolderPlus } from "lucide-react";
import { useState } from "react";
import { FormError } from "@/components/form-error";
import { act, errorText } from "@/lib/api";
import { maxDescription, maxTitle, projectHref, projectNameError, slugify } from "@/lib/projects";

/**
 * NewProjectDialog creates a project (POST /projects) and opens its page. The name is suggested from
 * the title until the person types one.
 */
export function NewProjectDialog({ open, onClose, taken = [] }: { open: boolean; onClose: () => void; taken?: string[] }) {
  const [title, setTitle] = useState("");
  const [name, setName] = useState("");
  const [nameTyped, setNameTyped] = useState(false);
  const [description, setDescription] = useState("");
  const [tried, setTried] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const nameErr = projectNameError(name, taken);
  const titleErr = title.trim().length > maxTitle ? `No máximo ${maxTitle} letras.` : "";
  const descErr = description.trim().length > maxDescription ? `No máximo ${maxDescription} letras.` : "";

  const close = () => {
    onClose();
    setTitle("");
    setName("");
    setNameTyped(false);
    setDescription("");
    setTried(false);
    setError("");
  };

  const submit = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    setTried(true);
    if (nameErr || titleErr || descErr) return;
    setBusy(true);
    setError("");
    try {
      await act("/projects", { name, title: title.trim(), description: description.trim() });
      window.location.assign(projectHref(name));
    } catch (err) {
      setError(errorText(err));
      setBusy(false);
    }
  };

  return (
    <Modal.Backdrop isOpen={open} onOpenChange={(o) => !o && close()}>
      <Modal.Container scroll="outside">
        <Modal.Dialog className="sm:max-w-[480px]">
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Icon className="bg-accent-soft text-accent-soft-foreground">
              <FolderPlus className="size-5" />
            </Modal.Icon>
            <Modal.Heading>Novo projeto</Modal.Heading>
            <p className="text-[13px] text-muted">Um projeto junta os serviços de um mesmo trabalho: o site, a API, o banco…</p>
          </Modal.Header>
          <Modal.Body className="p-1">
            <form id="novo-projeto" className="flex flex-col gap-4" onSubmit={submit}>
              <FormError message={error} />
              <TextField
                name="title"
                value={title}
                onChange={(v) => {
                  setTitle(v);
                  if (!nameTyped) setName(slugify(v));
                }}
                isInvalid={!!titleErr}
                autoComplete="off"
                autoFocus
              >
                <Label>Título (opcional)</Label>
                <Input placeholder="Loja virtual" />
                {titleErr ? <FieldError>{titleErr}</FieldError> : <Description>Como o projeto aparece no painel.</Description>}
              </TextField>
              <TextField
                isRequired
                name="name"
                value={name}
                onChange={(v) => {
                  setName(v.trim().toLowerCase());
                  setNameTyped(true);
                }}
                isInvalid={tried && !!nameErr}
                autoComplete="off"
              >
                <Label>Nome</Label>
                <Input className="font-mono text-[13px]" placeholder="loja-virtual" spellCheck={false} />
                {tried && nameErr ? <FieldError>{nameErr}</FieldError> : <Description>Vai no endereço da página. Letras minúsculas, números e -.</Description>}
              </TextField>
              <TextField name="description" value={description} onChange={setDescription} isInvalid={!!descErr}>
                <Label>Descrição (opcional)</Label>
                <TextArea rows={3} />
                {descErr ? <FieldError>{descErr}</FieldError> : <Description>Uma frase para lembrar do que se trata.</Description>}
              </TextField>
            </form>
          </Modal.Body>
          <Modal.Footer className="flex-wrap">
            <Button variant="ghost" onPress={close}>
              Cancelar
            </Button>
            <Button type="submit" form="novo-projeto" isPending={busy}>
              {({ isPending }) => (
                <>
                  {isPending && <Spinner size="sm" color="current" />}
                  Criar projeto
                </>
              )}
            </Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}
