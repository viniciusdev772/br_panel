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
  source?: string; // Docker: image | dockerfile | auto | compose
  container_port?: number;
  image?: string;
  replicas: number;
  missing_env?: string[];
  node?: string; // server it runs on: "" = this one
  edge?: string; // where Nginx and SSL live: "" / "panel" (panel server) or "node" (app's server)
  cloned_from?: string; // source app when created as a ready-image clone; "" otherwise
  project?: string; // project it belongs to; absent = none
  screen?: boolean; // an emulator or remote desktop (aba Tela)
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
  node?: string; // server it runs on: "" = this one
  edge?: string; // where Nginx and SSL live: "" / "panel" (panel server) or "node" (app's server)
  cloned_from?: string; // source app when created as a ready-image clone; "" otherwise
  project?: string; // project it belongs to; absent = none
};

// Novo serviço (GET /api/v1/new-project, POST /apps/detect, GET /api/github/repos, GET /api/templates).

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
  docker?: { runtime: string; source: string; file?: string; context?: string; message: string };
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
  update_available?: boolean; // the agent runs another version than the panel
  last_seen?: string;
  wg_ip?: string;
  host?: import("./live").HostStats;
  kvm_note?: string; // whether emulators run there and, if not, what to do (plain words)
};

export type ServersResponse = { servers: ServerView[]; pending: string[]; port: number };
// Project page (GET /api/v1/apps/{name}, internal/server/api_apps.go). Without the variable values:
// those only come from /secrets, when the user asks.

export type AccessLink = { label: string; url?: string; local?: string; note?: string };
export type Login = { label: string; value?: string; secret: boolean };
export type ReleaseRow = {
  seq: number;
  created: string;
  reason: string;
  commit?: string;
  commit_msg?: string;
  status: string;
  image?: string;
  active: boolean;
  error?: string;
  can_rollback: boolean;
};
export type TaskRun = { started: string; ended?: string; running: boolean; exit: number; output?: string };
export type Task = {
  id: number;
  name: string;
  schedule: string;
  command: string;
  service?: string;
  enabled: boolean;
  timeout: number;
  running: boolean;
  last_ok: boolean;
  last_run?: string;
  next?: string;
  runs: TaskRun[];
};
export type SiteDomain = { name: string; to?: string; permanent?: boolean; container_port?: number; label?: string; ssl: boolean };

/** DockerConfig is the container part of an app the Settings tab edits (internal/server/api_apps.go dockerView). */
export type DockerConfig = {
  registry?: string;
  cmd?: string;
  user?: string;
  health_path?: string;
  health_host?: string;
  health_any?: boolean;
  hardening: string; // standard | strict | permissive
  cap_add: string[];
  read_only?: boolean;
  target?: string;
  build_args?: string;
  pull?: boolean;
  dockerfile_inline?: boolean;
};

export type AppDetail = AppInfo & {
  node?: string; // server the app runs on: "" = this one
  root_dir: string;
  watch_paths: string;
  build_cmd: string;
  start_cmd: string;
  auto_deploy: boolean;
  memory_mb: number;
  cpu_percent: number;
  rate_limit: number;
  monorepo: boolean;
  monorepo_apps?: string[];
  optional_env?: string[];
  port_note?: string;
  auth_users: string[];
  maintenance: boolean;
  maint_title?: string;
  maint_text?: string;
  upload_mb: number;
  read_timeout: number;
  autoscale: { enabled: boolean; min: number; max: number; cpu: number; mem: number; out_cd: number; in_cd: number };
  source?: string;
  container_port?: number;
  dockerfile?: string; // source=dockerfile: path from the repository root ("" = Dockerfile)
  docker_context?: string; // source=dockerfile: build context from the repository root ("" = the root)
  build_secrets?: string[]; // names only
  compose_file?: string;
  compose_inline?: boolean;
  compose_service?: string;
  compose_port?: number;
  publish?: string[]; // extra TCP/UDP ports: [0.0.0.0:]HOST:CONTAINER[/udp]
  docker?: DockerConfig; // Docker apps only
  screen?: boolean; // the app shows its screen inside the panel (aba Tela)
  strategy?: string;
  active_release?: number;
  badge: string;
  ssl: boolean;
  address?: string;
  auto_address: boolean;
  service: { state: string; restarts: number; uptime: number };
  env_keys: string[];
  access: AccessLink[];
  guide?: string;
  logins: Login[];
  db_vars: { db: string; kind: string; badge: string; refs: string[] }[];
  // host: where the files really are on this server (empty for an app on another server); env: $VOLUME_<NAME>
  mounts: { id: number; name: string; kind: "volume" | "bind" | "file" | string; source?: string; target: string; host?: string; env?: string }[];
  volume_backups: { file: string; size: number; time: string }[];
  volume_schedule: "off" | "daily" | "weekly" | string;
  volume_busy?: string;
  backup_target: string;
  targets: { name: string; bucket: string }[];
  site_domains: SiteDomain[];
  releases: ReleaseRow[];
  template?: string; // id of the one-click template (stalwart = mail server)
  hook_on: boolean;
  hook_base: string;
  tasks: Task[];
};

// Servidor de e-mail (modelo "stalwart"): GET /api/v1/apps/{name}/mail e /mail/check.
export type MailRecord = { type: string; name: string; value: string; priority?: number; chunks?: string[]; purpose: string };
export type MailView = {
  app: string;
  hostname: string;
  domain: string;
  status: "ok" | "not_provisioned" | "unreachable";
  message?: string;
  cert_ready: boolean;
  records: MailRecord[];
  ptr?: { ip: string; name: string };
  dkim?: { selector: string; algorithm: string; bits?: number }[];
  mailboxes: { name: string; email: string; protected: boolean }[];
  relay?: { host: string; port: number; user?: string };
  ports: number[];
  webmail?: string;
  extras?: { name: string; purpose: string; added: boolean }[];
  cloudflare: boolean;
};
export type MailItem = { id: string; state: "ok" | "warn" | "error" | "skip"; title: string; detail: string; fix?: string; optional?: boolean; link?: string };
export type MailCheck = {
  domain: string;
  host: string;
  items: MailItem[];
  provider?: { id: string; name: string; ptr_how: string; ptr_link?: string; port25: string; port25_how: string; port25_link?: string; ticket_ready: boolean; ticket?: string };
  summary: { ok: number; warn: number; error: number; skip: number; ready: boolean };
  at: string;
  cached: boolean;
  ip: string;
};
export type MailStep = { name: string; state: string; detail?: string };
export type MailDNSItem = { type: string; name: string; state: "created" | "updated" | "ok" | "refused"; detail?: string };

export type AppSecrets = { env: string; logins: Login[] };

export type MetricPoint = { ts: number; cpu: number; mem: number };
export type Metrics = { info: { state: string; restarts: number; uptime: number }; points: MetricPoint[] | null; range: string; from: number; to: number };

// Ready-image clone probe (POST /apps/{name}/test, internal/deploy/clone.go).
export type CloneTestResult = {
  ok: boolean;
  status: number;
  duration_ms: number;
  path: string;
  snippet?: string;
  error?: string;
};

// DNS load balancing across servers (GET /api/lb and GET /api/lb/{domain}, internal/deploy/lb.go).
export type LBMemberStatus = {
  app: string;
  node: string;
  public_ip?: string;
  leader: boolean;
  position: number;
  healthy: boolean;
  in_dns: boolean;
  consecutive_failures: number;
  last_error?: string;
  last_check?: string;
};

export type LBGroupStatus = {
  domain: string;
  leader: string;
  created_at: string;
  members: LBMemberStatus[];
  dns_configured: boolean;
  dns_records?: string[];
  dns_error?: string;
};

// Subset of GET /api/v1/settings needed to display the panel's public IP and DNS integration state.
export type PanelNetworkInfo = {
  panel_domain?: string;
  public_ip: string;
  detected_ip: string;
  cloudflare?: { has_token: boolean };
};
