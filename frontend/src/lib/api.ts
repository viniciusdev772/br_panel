// The only way the interface talks to the panel: the same routes the classic pages and the CLI use,
// asked for in JSON (docs/adr/0009). Actions are form posts with the CSRF token in a header.

export type Result = {
  ok: boolean;
  message?: string;
  error?: string;
  location?: string;
  token?: string;
};

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly location?: string,
  ) {
    super(message);
  }
}

let csrfToken = "";

/** setCSRF is called with the token /api/v1/session returns. */
export function setCSRF(token: string) {
  csrfToken = token;
}

const offline = "Sem conexão com o painel. Confira sua internet e tente de novo.";

async function send(path: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(path, {
      credentials: "same-origin",
      ...init,
      headers: { Accept: "application/json", ...init.headers },
    });
  } catch {
    throw new ApiError(offline, 0);
  }
}

async function failure(r: Response): Promise<ApiError> {
  let res: Result | undefined;
  try {
    res = (await r.json()) as Result;
  } catch {
    // not JSON: a proxy or a crash in between
  }
  const msg = res?.error || (r.status >= 500 ? "O painel teve um erro interno. Tente de novo em instantes." : `O painel respondeu ${r.status}.`);
  return new ApiError(msg, r.status, res?.location);
}

/** getJSON reads one of the panel's JSON documents. */
export async function getJSON<T>(path: string): Promise<T> {
  const r = await send(path, { method: "GET" });
  if (!r.ok) throw await failure(r);
  return (await r.json()) as T;
}

/** getText reads plain text (logs). */
export async function getText(path: string): Promise<string> {
  const r = await send(path, { method: "GET", headers: { Accept: "text/plain, application/json" } });
  if (!r.ok) throw await failure(r);
  return r.text();
}

export type FormValue = string | number | boolean | undefined | null | string[];

function encodeForm(data: Record<string, FormValue>): URLSearchParams {
  const body = new URLSearchParams();
  for (const [k, v] of Object.entries(data)) {
    if (v === undefined || v === null || v === false) continue;
    if (Array.isArray(v)) v.forEach((x) => body.append(k, x));
    else body.append(k, v === true ? "on" : String(v));
  }
  return body;
}

/** postJSON posts a form with CSRF and parses a typed JSON document back (e.g. POST /apps/{name}/test). */
export async function postJSON<T>(path: string, data: Record<string, FormValue> = {}): Promise<T> {
  const r = await send(path, {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded", "X-CSRF-Token": csrfToken },
    body: encodeForm(data),
  });
  if (!r.ok) throw await failure(r);
  return (await r.json()) as T;
}

/** act posts a form to an action route; a refused action throws ApiError with the panel's message. */
export async function act(path: string, data: Record<string, FormValue> = {}): Promise<Result> {
  return postJSON<Result>(path, data);
}

/**
 * actStream posts a form to a route that answers with a plain-text stream (the SSH install) and
 * calls onText with everything received so far on every chunk. A refusal before the stream starts
 * is JSON and throws ApiError, like act. It resolves with the whole text.
 */
export async function actStream(path: string, data: Record<string, FormValue>, onText: (all: string) => void, signal?: AbortSignal): Promise<string> {
  const r = await send(path, {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded", "X-CSRF-Token": csrfToken },
    body: encodeForm(data),
    signal,
  });
  if (!r.ok) throw await failure(r);
  if (!r.body) {
    const t = await r.text();
    onText(t);
    return t;
  }
  const reader = r.body.getReader();
  const dec = new TextDecoder();
  let all = "";
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      all += dec.decode(value, { stream: true });
      onText(all);
    }
  } catch {
    throw new ApiError("A conexão com o painel caiu no meio da resposta. Recarregue a página para ver o estado atual.", 0);
  }
  all += dec.decode();
  onText(all);
  return all;
}

/** errorText turns anything thrown into a sentence for the screen. */
export function errorText(e: unknown): string {
  if (e instanceof ApiError) return e.message;
  return "Algo deu errado. Tente de novo.";
}

/** postText posts a form to a route that answers plain text (the console of a Docker app) and hands
 * the text to onChunk as it arrives; it returns the whole text. */
export async function postText(path: string, data: Record<string, FormValue>, onChunk?: (text: string) => void, signal?: AbortSignal): Promise<string> {
  return actStream(path, data, (all) => onChunk?.(all), signal);
}
