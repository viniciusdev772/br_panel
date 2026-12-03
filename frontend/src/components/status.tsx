import { CircleCheck, CircleDashed, CirclePause, CircleX, LoaderCircle, WifiOff, type LucideIcon } from "lucide-react";

// State is always icon + text + color (DESIGN.md): the green of "No ar" is close to the brand green.

type Tone = "success" | "danger" | "warning" | "muted";

export type StatusView = { label: string; tone: Tone; icon: LucideIcon; spin?: boolean };

const toneClass: Record<Tone, string> = {
  success: "text-success",
  danger: "text-danger",
  warning: "text-warning",
  muted: "text-muted",
};

/** appStatus reads the deploy status and the service state of a project; node is the server it runs on ("" = this one), where "unknown" means no contact, not stopped. */
export function appStatus(status: string, state: string, node = ""): StatusView {
  if (status === "deploying") return { label: "Publicando…", tone: "warning", icon: LoaderCircle, spin: true };
  if (status === "failed") return { label: "Falhou", tone: "danger", icon: CircleX };
  if (state === "active" || state === "running") return { label: "No ar", tone: "success", icon: CircleCheck };
  if (state === "activating" || state === "reloading" || state === "restarting")
    return { label: "Iniciando…", tone: "warning", icon: LoaderCircle, spin: true };
  if (state === "failed") return { label: "Parou com erro", tone: "danger", icon: CircleX };
  if (status === "idle" || status === "") return { label: "Ainda não publicado", tone: "muted", icon: CircleDashed };
  if (node && state === "unknown") return { label: "Sem contato com o servidor", tone: "warning", icon: WifiOff };
  if (state === "" || state === "unknown") return { label: "Estado desconhecido", tone: "muted", icon: CircleDashed };
  return { label: "Parado", tone: "muted", icon: CirclePause };
}

/** dbStatus reads the provisioning status and the service state of a database. */
export function dbStatus(status: string, state: string): StatusView {
  if (status === "provisioning") return { label: "Preparando…", tone: "warning", icon: LoaderCircle, spin: true };
  if (status === "failed") return { label: "Falhou", tone: "danger", icon: CircleX };
  if (state === "active" || state === "running") return { label: "Funcionando", tone: "success", icon: CircleCheck };
  if (state === "failed") return { label: "Parou com erro", tone: "danger", icon: CircleX };
  return { label: "Parado", tone: "muted", icon: CirclePause };
}

export function Status({ view, className = "" }: { view: StatusView; className?: string }) {
  const Icon = view.icon;
  return (
    <span className={`inline-flex items-center gap-1.5 text-[13px] font-medium ${toneClass[view.tone]} ${className}`}>
      <Icon className={`size-4 shrink-0 ${view.spin ? "animate-spin motion-reduce:animate-none" : ""}`} aria-hidden="true" strokeWidth={2} />
      {view.label}
    </span>
  );
}
