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

// Novo projeto (GET /api/v1/new-project, POST /apps/detect, GET /api/github/repos, GET /api/templates).

export type NewProjectInfo = { github: boolean; auto_base?: string; taken: string[] };

export type GitHubRepo = { full_name: string; clone_url: string; default_branch: string; private: boolean };

export type EnvVarHint = { name: string; required: boolean; source: string };

export type MonorepoApp = { path: string; name: string; kind: string; deployable: boolean };

export type Detection = {
  kind?: string;
  framework?: string;
  build?: string;
  start?: string;
  port?: number;
  requires?: string[] | null;
  notes?: string[] | null;
  name: string;
  root?: string;
  apps?: MonorepoApp[] | null;
  missing?: string[] | null;
  monorepo?: boolean;
  env_vars?: EnvVarHint[] | null;
  error?: string;
  ai?: boolean;
  docker?: { runtime: string; source: string; file?: string; message: string };
};

export type TemplateInfo = { id: string; name: string; category: string; summary: string };

export type ServerView = {
  name: string;
  local: boolean;
  online: boolean;
  public_ip?: string;
  hostname?: string;
  os?: string;
  arch?: string;
  version?: string;
  last_seen?: string;
  wg_ip?: string;
  host?: import("./live").HostStats;
};

export type ServersResponse = { servers: ServerView[]; pending: string[]; port: number };
