// Reading a deploy log (internal/deploy) the way a person follows a publication: which step it is
// on and, when it fails, what went wrong in plain words. The log is the panel's own text, so this
// only looks for the lines the deployer writes; anything unknown keeps the panel's message.

export const phases = ["Baixando o código", "Instalando", "Construindo", "No ar"] as const;

// After the checkout: the detection, the build command or the Node.js install start.
const installing = /^(\$ \/bin\/sh -c |detectado: |Node\.js ausente|monorepo: a aplicação|dependências iguais)/m;
// Signs that the dependencies are in and the project is being built or started.
const building =
  /(^> .*\bbuild\b|\brun build\b|\bnext build\b|\bvite(\.js)? build\b|\bnuxt build\b|\bastro build\b|\bgo build\b|\bcargo build\b|^\s*Compiling |Creating an optimized|^dependências iguais|^\$ systemctl |^== domínios)/m;

/** phaseOf says which of the four phases the log has reached (3 = no ar). */
export function phaseOf(log: string, status: string): number {
  if (status === "deployed") return 3;
  const start = log.search(installing);
  if (start < 0) return 0;
  return building.test(log.slice(start)) ? 2 : 1;
}

/** lastLine is what the deploy is doing right now, for the line under the current phase. */
export function lastLine(log: string): string {
  const lines = log.split("\n");
  for (let i = lines.length - 1; i >= 0; i--) {
    const l = lines[i].trim();
    if (l && !l.startsWith("==")) return l.length > 140 ? l.slice(0, 140) + "…" : l;
  }
  return "";
}

export type Failure = { title: string; detail: string; tail: string[] };

/** failureOf explains a failed deploy: a sentence, the panel's own reason and the last log lines. */
export function failureOf(log: string): Failure {
  const m = log.match(/== FALHOU: ([\s\S]*?) ==\s*$/m);
  const reason = m ? m[1].trim() : "";
  const before = m ? log.slice(0, m.index) : log;
  const tail = before
    .split("\n")
    .map((l) => l.trimEnd())
    .filter((l) => l.trim() !== "")
    .slice(-8);
  return { title: explain(reason, before), detail: reason, tail };
}

function explain(reason: string, log: string): string {
  const r = reason.toLowerCase();
  if (r.startsWith("git:")) {
    if (/remote branch .* not found|couldn't find remote ref/i.test(log)) return "A branch escolhida não existe no repositório. Confira o nome dela e tente de novo.";
    if (/repository not found|could not read username|authentication failed|permission denied/i.test(log))
      return "Não conseguimos baixar o código. Confira o endereço do repositório; se ele for privado, conecte o GitHub em Configurações.";
    if (/could not resolve host|timed out|connection refused/i.test(log)) return "O servidor não conseguiu acessar o repositório pela internet. Tente de novo em instantes.";
    return "Não conseguimos baixar o código do repositório.";
  }
  if (r.startsWith("faltam programas no servidor")) return `Falta instalar no servidor: ${reason.split(":").slice(1).join(":").trim()}.`;
  if (r.includes("não consegui detectar") || r.includes("sem comando de início"))
    return "Não descobrimos como iniciar este serviço. Informe o comando para iniciar e publique de novo.";
  if (r.startsWith("/bin/sh")) return "A instalação ou a construção do serviço falhou. As últimas linhas abaixo costumam mostrar o motivo.";
  if (r.startsWith("systemctl") || r.includes("não respondeu na porta"))
    return "O serviço foi construído, mas não conseguiu iniciar. Veja as últimas linhas abaixo.";
  if (r.includes("porta")) return "Há um conflito de portas com outro serviço ou banco.";
  if (r.includes("cancelado") || r.includes("context canceled")) return "A publicação foi interrompida.";
  if (!reason) return "A publicação não terminou.";
  return reason.charAt(0).toUpperCase() + reason.slice(1) + (/[.!?]$/.test(reason) ? "" : ".");
}

/** siteURL is the address of an app: the automatic sslip.io address only answers over HTTP. */
export function siteURL(domain: string): string {
  if (!domain) return "";
  return (domain.endsWith(".sslip.io") ? "http://" : "https://") + domain;
}
