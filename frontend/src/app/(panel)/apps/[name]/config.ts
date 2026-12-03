import { act, getJSON, type FormValue } from "@/lib/api";
import type { AppDetail, AppSecrets } from "@/lib/types";

export const appPath = (name: string) => `/apps/${encodeURIComponent(name)}`;

/**
 * saveConfig posts the app's whole configuration to the edit route with some fields changed. That
 * route (the classic form's) reads every field, so what is not being changed is sent back as it is.
 * The variables are not part of the page: they are read here, from /secrets, only to send them back.
 */
export async function saveConfig(app: AppDetail, patch: Record<string, FormValue>) {
  const { env } = await getJSON<AppSecrets>(`/api/v1${appPath(app.name)}/secrets`);
  const as = app.autoscale;
  const res = await act(`${appPath(app.name)}/edit`, {
    repo: app.repo,
    branch: app.branch,
    build_cmd: app.build_cmd,
    start_cmd: app.start_cmd,
    port: app.port,
    domain: app.domain,
    auto_deploy: app.auto_deploy,
    env,
    root_dir: app.root_dir,
    watch_paths: app.watch_paths,
    replicas: app.replicas,
    memory_mb: app.memory_mb,
    cpu_percent: app.cpu_percent,
    rate_limit: app.rate_limit,
    autoscale: as.enabled,
    scale_min: as.min,
    scale_max: as.max,
    scale_cpu: as.cpu,
    scale_mem: as.mem,
    scale_out_cd: as.out_cd,
    scale_in_cd: as.in_cd,
    ...patch,
  });
  return { ...res, message: "Configurações salvas. Publique de novo para valerem." };
}

/** serviceAction asks for start, stop or restart of the service (or the containers). */
export const serviceAction = (name: string, action: "start" | "stop" | "restart" | "deploy" | "deploy-clean") => act(`${appPath(name)}/${action}`);
