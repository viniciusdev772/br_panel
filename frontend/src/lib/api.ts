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

/** act posts a form to an action route; a refused action throws ApiError with the panel's message. */
export async function act(path: string, data: Record<string, FormValue> = {}): Promise<Result> {
  const body = new URLSearchParams();
  for (const [k, v] of Object.entries(data)) {
    if (v === undefined || v === null || v === false) continue;
    if (Array.isArray(v)) v.forEach((x) => body.append(k, x));
    else body.append(k, v === true ? "on" : String(v));
  }
  const r = await send(path, {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded", "X-CSRF-Token": csrfToken },
    body,
  });
  if (!r.ok) throw await failure(r);
  return (await r.json()) as Result;
}

/**
 * postText posts a form to a route that answers plain text (the console of a Docker app) and hands
 * the text to onChunk as it arrives; it returns the whole text.
 */
export async function postText(path: string, data: Record<string, FormValue>, onChunk?: (text: string) => void, signal?: AbortSignal): Promise<string> {
  const body = new URLSearchParams();
  for (const [k, v] of Object.entries(data)) {
    if (v === undefined || v === null || v === false || Array.isArray(v)) continue;
    body.append(k, v === true ? "on" : String(v));
  }
  const r = await send(path, {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded", "X-CSRF-Token": csrfToken, Accept: "text/plain, application/json" },
    body,
    signal,
  });
  if (!r.ok) throw await failure(r);
  if (!r.body) return r.text();
  const reader = r.body.getReader();
  const decoder = new TextDecoder();
  let all = "";
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    all += decoder.decode(value, { stream: true });
    onChunk?.(all);
  }
  return all;
}

/** errorText turns anything thrown into a sentence for the screen. */
export function errorText(e: unknown): string {
  if (e instanceof ApiError) return e.message;
  return "Algo deu errado. Tente de novo.";
}
