// JSON documents of the panel (Go: internal/cli/wire.go). Only the fields the screens use.

export type AppInfo = {
  name: string;
  repo: string;
  branch: string;
  domain: string;
  url?: string;
  port: number;
  kind: string;
  status: "idle" | "deploying" | "deployed" | "failed" | string;
  state: string;
  deploying: boolean;
  last_deploy?: string;
  runtime?: string;
  image?: string;
  replicas: number;
  missing_env?: string[];
};

export type DBInfo = {
  name: string;
  kind: string;
  port: number;
  status: "provisioning" | "ready" | "failed" | string;
  state: string;
  runtime: string;
  public: boolean;
  used_by: string[] | null;
  refs: string[] | null;
};
