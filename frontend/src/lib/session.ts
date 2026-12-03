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

async function load(): Promise<Session> {
  const s = await getJSON<Session>("/api/v1/session");
  setCSRF(s.csrf ?? "");
  return s;
}

/** useSession is the first thing every screen reads: configured? signed in? */
export function useSession() {
  return useSWR("/api/v1/session", load, { revalidateOnFocus: true, shouldRetryOnError: false });
}
