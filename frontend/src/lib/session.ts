"use client";

import useSWR from "swr";
import { getJSON, setCSRF } from "./api";

export type Session = {
  configured: boolean;
  authenticated: boolean;
  user?: string;
  csrf?: string;
  aiReady: boolean;
};

/**
 * forgetLocal drops what the tab keeps between page loads (the assistant's conversation, with the
 * output of the commands it ran, and the notes left for the next screen). Called when the session
 * ends, so the next person on the same browser tab does not find it.
 */
export function forgetLocal() {
  try {
    sessionStorage.clear();
  } catch {
    // storage blocked: nothing was kept
  }
}

async function load(): Promise<Session> {
  const s = await getJSON<Session>("/api/v1/session");
  setCSRF(s.csrf ?? "");
  if (!s.authenticated) forgetLocal();
  return s;
}

/** useSession is the first thing every screen reads: configured? signed in? */
export function useSession() {
  return useSWR("/api/v1/session", load, { revalidateOnFocus: true, shouldRetryOnError: false });
}
