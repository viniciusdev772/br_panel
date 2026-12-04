"use client";

import { Button, Modal, Spinner } from "@heroui/react";
import { useState } from "react";
import { FormError } from "@/components/form-error";
import { ProjectSelect } from "@/components/project-select";
import { errorText } from "@/lib/api";
import { addToProject, projectLabel, useProjects, type ServiceKind } from "@/lib/projects";

/** MoveToProjectDialog asks which project a service with no project goes to (POST /projects/{p}/add). */
export function MoveToProjectDialog({ service, kind, onClose, onDone }: { service: string; kind: ServiceKind; onClose: () => void; onDone: (message: string) => unknown }) {
  const { data } = useProjects();
  const projects = data?.projects ?? [];
  const [picked, setPicked] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const target = picked || projects[0]?.name || "";

  const move = async () => {
    if (!target) return;
    setBusy(true);
    setError("");
    try {
      const res = await addToProject(target, service, kind);
      const p = projects.find((x) => x.name === target);
      await onDone(res.message || `${service} entrou no projeto ${p ? projectLabel(p) : target}.`);
      onClose();
    } catch (e) {
      setError(errorText(e));
      setBusy(false);
    }
  };

  return (
    <Modal.Backdrop isOpen onOpenChange={(o) => !o && onClose()}>
      <Modal.Container>
        <Modal.Dialog className="sm:max-w-[440px]">
          <Modal.CloseTrigger />
          <Modal.Header>
            <Modal.Heading>Mover {service} para um projeto</Modal.Heading>
          </Modal.Header>
          <Modal.Body className="flex flex-col gap-4 p-1">
            <ProjectSelect
              label="Projeto"
              value={target}
              onChange={(v) => setPicked(v)}
              projects={projects}
              allowNone={false}
              className="w-full"
              hint="Nada muda no serviço: ele só passa a aparecer dentro do projeto."
            />
            <FormError message={error} />
          </Modal.Body>
          <Modal.Footer className="flex-wrap">
            <Button variant="ghost" onPress={onClose}>
              Cancelar
            </Button>
            <Button onPress={move} isPending={busy} isDisabled={!target}>
              {({ isPending }) => (
                <>
                  {isPending && <Spinner size="sm" color="current" />}
                  Mover
                </>
              )}
            </Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </Modal.Backdrop>
  );
}
