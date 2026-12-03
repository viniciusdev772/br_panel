// JSON of /api/docker*, /api/v1/docker/* (Go: internal/cli/wire.go, wire_dockerobjects.go, server/api_docker.go).
// Nothing secret in any of them: registry passwords never leave the panel.

export type DockerRegistry = { id: number; name: string; server: string; username: string; used: number };

export type DockerInfo = {
  installed: boolean;
  running: boolean;
  socket: string;
  version: string;
  api_version: string;
  storage_driver: string;
  cgroup_version: string;
  live_restore: boolean;
  containers: number;
  containers_running: number;
  images: number;
  buildx: string;
  compose: string;
  block_metadata: boolean;
  install: { running: boolean; error: string; log?: string };
  registries: DockerRegistry[] | null;
  warnings: string[] | null;
};

export type DockerPort = { host_ip: string; host_port: number; container_port: number; proto: string; public: boolean };
export type DockerContainer = { id: string; name: string; image: string; state: string; status: string; created: number; managed: boolean; kind: string; owner: string; ports: DockerPort[] | null };
export type DockerImage = { id: string; tags: string[]; size: number; created: number; containers: number; dangling: boolean; protected: boolean };
export type DockerVolume = { name: string; driver: string; size: number; created: string; owner: string; in_use: boolean };
export type DockerNetwork = { id: string; name: string; driver: string; subnet: string; internal: boolean; containers: number; managed: boolean };
export type DockerDF = {
  images_bytes: number;
  images: number;
  volumes_bytes: number;
  volumes: number;
  build_cache_bytes: number;
  build_cache_entries: number;
  layers_bytes: number;
  disk_free_bytes: number;
  disk_total_bytes: number;
  prune_mode: string;
  prune_hours: number;
  last_prune: number;
  last_prune_message: string;
};
export type DockerExposure = { ports: { container: string; source: string; owner: string; port: DockerPort }[] | null; ufw: string; warning: string };

export type DockerSettings = {
  socket: string;
  keep_releases: string;
  health_timeout: string;
  drain_seconds: string;
  pids_limit: string;
  max_builds: string;
  prune: string;
  prune_hours: string;
  image_prefix: string;
  host_subnet: string;
  block_metadata: boolean;
  effective: { socket: string; keep_releases: number; health_timeout: number; drain_seconds: number; pids_limit: number; max_builds: number; prune: string; prune_hours: number };
};

export type DaemonPreview = { changes: string[]; reload: string[]; restart: string[]; text: string; pool_base?: string; uptodate: boolean };
