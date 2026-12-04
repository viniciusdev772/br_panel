"use client";

import { Disclosure } from "@heroui/react";
import { ChevronLeft, ChevronDown, WifiOff } from "lucide-react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import useSWR from "swr";
import { Compare, Monitor, useMonitor } from "@/components/chart/monitor";
import { compareLines, labelLines } from "@/components/chart/lines";
import { PeriodPicker } from "@/components/chart/period";
import { MetricChart, type ChartLine } from "@/components/chart/time-chart";
import { getJSON } from "@/lib/api";
import { bytes } from "@/lib/format";
import { eta, fillForecast, fmt, type MetricsResponse, type TargetsResponse } from "@/lib/metrics";
import { Big, ActiveAlerts } from "../../monitoring/parts";

const names = [
  "cpu.user", "cpu.system", "cpu.nice", "cpu.iowait", "cpu.irq", "cpu.softirq", "cpu.steal", "cpu.used", "cpu.cores",
  "load.1", "load.5", "load.15",
  "mem.used", "mem.cache", "mem.available", "mem.total", "swap.used", "swap.total",
  "psi.cpu", "psi.mem", "psi.io",
  "net.rx", "net.tx", "disk.read", "disk.write", "disk.busy",
];

function uptime(s: number): string {
  if (!s) return "—";
  if (s < 3600) return `${Math.max(1, Math.round(s / 60))} min`;
  if (s < 86400) return `${Math.round(s / 3600)} h`;
  const d = Math.floor(s / 86400);
  return d === 1 ? "1 dia" : `${d} dias`;
}

export function ServerMonitor() {
  const path = usePathname();
  const name = decodeURIComponent(path.replace(/\/+$/, "").split("/").pop() ?? "local");
  return (
    <Monitor target={`host:${name}`} names={names}>
      <Page name={name} />
    </Monitor>
  );
}

function Page({ name }: { name: string }) {
  const m = useMonitor();
  const targets = useSWR("/api/v1/metrics/targets", getJSON<TargetsResponse>, { refreshInterval: 15000 });
  const t = targets.data?.targets?.find((x) => x.id === `host:${name}`);
  const now = t?.now ?? {};
  const title = name === "local" ? "Este servidor" : name;
  const memPct = now["mem.total"] ? (now["mem.used"] / now["mem.total"]) * 100 : null;
  const fsPct = now["fs.total"] ? (now["fs.used"] / now["fs.total"]) * 100 : null;
  const loadCore = now["load.percore"];
  const hasContainers = now["containers.total"] != null;

  return (
    <div className="flex flex-col gap-8">
      <header>
        <Link href="/monitoring/" className="inline-flex items-center gap-1 text-[13.5px] text-muted no-underline hover:text-foreground">
          <ChevronLeft className="size-4" aria-hidden="true" />
          Monitoramento
        </Link>
        <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1">
          <h1 className="text-[28px] leading-[34px] font-[650] tracking-[-0.01em]">{title}</h1>
          {t && !t.online && (
            <span className="inline-flex items-center gap-1.5 text-[14px] font-medium text-warning">
              <WifiOff className="size-4" aria-hidden="true" />
              Sem contato: os números abaixo são os últimos recebidos.
            </span>
          )}
        </div>
      </header>

      <ActiveAlerts alerts={m.active} loading={!targets.data} />

      <section aria-label="Agora" className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-5">
        <Big label="Processador usado" value={fmt(now["cpu.used"], "%")} tone={now["cpu.used"] >= 90 ? "bad" : now["cpu.used"] >= 75 ? "warn" : undefined} note={now["cpu.steal"] > 5 ? `Roubo de CPU: ${fmt(now["cpu.steal"], "%")}` : undefined} />
        <Big label="Memória usada" value={fmt(memPct, "%")} tone={memPct != null && memPct >= 90 ? "bad" : memPct != null && memPct >= 80 ? "warn" : undefined} note={now["mem.total"] ? `${bytes(now["mem.used"])} de ${bytes(now["mem.total"])}` : undefined} />
        <Big label="Disco (/)" value={fmt(fsPct, "%")} tone={fsPct != null && fsPct >= 95 ? "bad" : fsPct != null && fsPct >= 85 ? "warn" : undefined} note={now["fs.total"] ? `${bytes(now["fs.used"])} de ${bytes(now["fs.total"])}` : undefined} />
        <Big label="Carga por núcleo" value={loadCore == null ? "—" : loadCore.toLocaleString("pt-BR", { maximumFractionDigits: 2 })} tone={loadCore >= 1 ? "bad" : loadCore >= 0.7 ? "warn" : undefined} note="Acima de 1 há fila esperando." />
        <Big label="Ligado há" value={uptime(now.uptime)} />
      </section>

      <PeriodPicker />

      <Group title="Processador e carga">
        <Cpu />
        <Load />
      </Group>

      <Group title="Memória e disco">
        <Memory />
        <Mounts target={`host:${name}`} />
        <Swap />
        <Pressure />
      </Group>

      <Group title="Rede e disco">
        <Net />
        <DiskIO />
        <MetricChart title="Disco ocupado" help="Por quanto do tempo o disco mais ocupado ficou trabalhando. Perto de 100% o servidor espera o disco." unit="%" yFloor={10} yCap={100} alertMetric="disk.busy" lines={[{ name: "disk.busy", title: "Ocupado", color: "--chart-5" }]} />
      </Group>

      {hasContainers && (
        <section aria-labelledby="conteineres" className="flex flex-col gap-3">
          <h2 id="conteineres" className="text-[17px] leading-6 font-semibold">
            Contêineres
          </h2>
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <Big label="Contêineres" value={String(now["containers.total"])} />
            <Big label="Sem saúde" value={String(now["containers.unhealthy"] ?? 0)} tone={now["containers.unhealthy"] > 0 ? "bad" : "good"} note="Falharam no teste de saúde." />
            <Big label="Sem teste de saúde" value={String(now["containers.nohealth"] ?? 0)} tone={now["containers.nohealth"] > 0 ? "warn" : undefined} note="O painel não sabe se respondem." />
            <Big label="Reiniciados em 1 h" value={String(now["containers.restarted1h"] ?? 0)} tone={now["containers.restarted1h"] > 0 ? "warn" : "good"} />
          </div>
          <div className="grid gap-3 lg:grid-cols-2">
            <Compare kind="app" server={t?.server ?? name} name="cpu">
              <PerContainer title="Processador por contêiner" unit="%" help="100% é um núcleo inteiro." />
            </Compare>
            <Compare kind="app" server={t?.server ?? name} name="mem.used">
              <PerContainer title="Memória por contêiner" unit="bytes" />
            </Compare>
          </div>
        </section>
      )}

      <Disclosure>
        <Disclosure.Heading>
          <Disclosure.Trigger className="inline-flex cursor-pointer items-center gap-1.5 text-[14px] font-medium">
            Avançado
            <Disclosure.Indicator>
              <ChevronDown className="size-4" />
            </Disclosure.Indicator>
          </Disclosure.Trigger>
        </Disclosure.Heading>
        <Disclosure.Content>
          <Disclosure.Body className="max-w-[720px] pt-3 text-[13.5px] leading-[21px] text-muted">
            <p>
              <strong className="text-foreground">Pressão (PSI)</strong> vem de <code>/proc/pressure</code>: a fatia do tempo em que alguma tarefa esperou por processador, memória ou disco. “Parcial” é quando alguma esperou; “total” é quando todas pararam.
            </p>
            <p className="mt-2">
              <strong className="text-foreground">irq e softirq</strong> são o tempo gasto atendendo a placa de rede e o disco, antes de entregar o trabalho aos programas.
            </p>
            <p className="mt-2">
              <strong className="text-foreground">Usar no Grafana</strong> (opcional): o painel entrega estes mesmos números em <code>/metrics</code>, no formato do Prometheus, para quem apresenta com Grafana. É preciso um token de acesso remoto (<code>Authorization: Bearer brp_…</code>).
            </p>
          </Disclosure.Body>
        </Disclosure.Content>
      </Disclosure>
    </div>
  );
}

function Group({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section aria-label={title} className="flex flex-col gap-3">
      <h2 className="text-[17px] leading-6 font-semibold">{title}</h2>
      <div className="grid gap-3 lg:grid-cols-2">{children}</div>
    </section>
  );
}

function Cpu() {
  const lines: ChartLine[] = [
    { name: "cpu.user", title: "Programas", color: "--chart-2", stacked: true },
    { name: "cpu.system", title: "Sistema", color: "--chart-4", stacked: true },
    { name: "cpu.iowait", title: "Espera de disco", color: "--chart-3", stacked: true },
    { name: "cpu.steal", title: "Roubo", color: "--danger", stacked: true },
    { name: "cpu.irq", title: "irq", color: "--chart-6", stacked: true },
    { name: "cpu.softirq", title: "softirq", color: "--chart-7", stacked: true },
    { name: "cpu.nice", title: "nice", color: "--chart-8", stacked: true },
  ];
  return (
    <div className="lg:col-span-2">
      <MetricChart
        title="Processador por tipo de uso"
        help={
          <>
            <strong className="text-foreground">Roubo</strong> é o tempo em que seu servidor quis usar o processador e o provedor da VPS deu a vez a outra máquina. Acima de 5% por muito tempo, tudo fica lento sem culpa do seu código.
          </>
        }
        unit="%"
        yFloor={10}
        yCap={100}
        alertMetric="cpu.steal"
        lines={lines}
        height={230}
      />
    </div>
  );
}

function Load() {
  return (
    <div className="lg:col-span-2">
      <MetricChart
        title="Carga"
        help="Quantas tarefas, em média, estão rodando ou esperando a vez. Acima da linha dos núcleos, há fila."
        unit="count"
        limit={{ metric: "cpu.cores", title: "Núcleos" }}
        lines={[
          { name: "load.1", title: "1 min", color: "--chart-2" },
          { name: "load.5", title: "5 min", color: "--chart-5" },
          { name: "load.15", title: "15 min", color: "--chart-1" },
        ]}
      />
    </div>
  );
}

function Memory() {
  return (
    <MetricChart
      title="Memória"
      help="O cache é memória que o sistema usa para acelerar o disco e devolve quando algum programa precisa. O espaço vazio até o topo está livre."
      unit="bytes"
      yMax={{ metric: "mem.total" }}
      alertMetric="mem.available"
      lines={[
        { name: "mem.used", title: "Usada", color: "--chart-2", stacked: true },
        { name: "mem.cache", title: "Cache", color: "--chart-6", stacked: true },
        { name: "mem.available", title: "Disponível", color: "--chart-1", dashed: true },
      ]}
    />
  );
}

function Swap() {
  const m = useMonitor();
  const total = m.get("swap.total")?.points.at(-1)?.[1] ?? 0;
  return (
    <MetricChart
      title="Memória de apoio no disco (swap)"
      help="Usada quando a memória acaba: é bem mais lenta. Se cresce sempre, falta memória."
      unit="bytes"
      yMax={total > 0 ? { metric: "swap.total" } : undefined}
      yFloor={1 << 20}
      empty={total === 0 ? "Este servidor não usa swap." : undefined}
      alertMetric="swap.used"
      lines={[{ name: "swap.used", title: "Em uso", color: "--chart-5" }]}
    />
  );
}

function Pressure() {
  return (
    <MetricChart
      title="Pressão"
      help="Por quanto do tempo algo ficou parado esperando processador, memória ou disco. Perto de 0% é saudável."
      unit="%"
      yFloor={5}
      yCap={100}
      alertMetric="psi.mem.full"
      empty="Este servidor não informa pressão (o sistema não tem esse recurso)."
      lines={[
        { name: "psi.cpu", title: "Processador", color: "--chart-2" },
        { name: "psi.mem", title: "Memória", color: "--chart-4" },
        { name: "psi.io", title: "Disco", color: "--chart-3" },
      ]}
    />
  );
}

function Net() {
  const m = useMonitor();
  const rx = labelLines(m, "net.rx", "entrada", 0);
  const per = [...rx, ...labelLines(m, "net.tx", "saída", rx.length, true)];
  const lines: ChartLine[] = per.length ? per : [
    { name: "net.rx", title: "Entrada", color: "--chart-1" },
    { name: "net.tx", title: "Saída", color: "--chart-2" },
  ];
  return <MetricChart title={per.length ? "Rede por interface" : "Rede"} help="Tracejado é saída; contínuo é entrada." unit="bytes/s" yFloor={1024} lines={lines} />;
}

function DiskIO() {
  const m = useMonitor();
  const rd = labelLines(m, "disk.read", "leitura", 0);
  const per = [...rd, ...labelLines(m, "disk.write", "escrita", rd.length, true)];
  const lines: ChartLine[] = per.length ? per : [
    { name: "disk.read", title: "Leitura", color: "--chart-2" },
    { name: "disk.write", title: "Escrita", color: "--chart-5" },
  ];
  return <MetricChart title={per.length ? "Disco por dispositivo" : "Leitura e escrita do disco"} help="Tracejado é escrita; contínuo é leitura." unit="bytes/s" yFloor={1024} lines={lines} />;
}

function PerContainer({ title, unit, help }: { title: string; unit: "%" | "bytes"; help?: string }) {
  const m = useMonitor();
  return <MetricChart title={title} help={help} unit={unit} lines={compareLines(m)} height={220} />;
}

/** Mounts shows each mounted disk as a bar, with a guess of when it fills up when it keeps growing. */
function Mounts({ target }: { target: string }) {
  const { data } = useSWR(`/api/v1/metrics?target=${encodeURIComponent(target)}&names=fs.used,fs.total&range=24h`, getJSON<MetricsResponse>, { refreshInterval: 60000, shouldRetryOnError: false });
  const used = (data?.series ?? []).filter((s) => s.name === "fs.used");
  const total = new Map((data?.series ?? []).filter((s) => s.name === "fs.total").map((s) => [s.label, s.points.at(-1)?.[1] ?? 0]));
  return (
    <section className="min-w-0 rounded-[14px] border border-border bg-surface p-4" aria-label="Discos">
      <h3 className="text-[15px] leading-[22px] font-semibold">Discos</h3>
      <p className="mt-0.5 text-[13px] text-muted">Espaço usado em cada pasta montada. A previsão usa o crescimento das últimas 24 horas.</p>
      {used.length === 0 ? (
        <p className="mt-3 text-[13px] text-muted">Sem dados de disco agora.</p>
      ) : (
        <ul className="mt-4 flex flex-col gap-4">
          {used.map((s) => {
            const tot = total.get(s.label) ?? 0;
            const cur = s.points.at(-1)?.[1] ?? 0;
            const pct = tot ? (cur / tot) * 100 : 0;
            const left = fillForecast(s.points, tot);
            const tone = pct >= 95 ? "bg-danger" : pct >= 85 ? "bg-warning" : "bg-accent";
            return (
              <li key={s.label}>
                <div className="flex items-baseline justify-between gap-3 text-[13.5px]">
                  <code className="truncate font-medium">{s.label || "/"}</code>
                  <span className="num shrink-0 text-muted">
                    {bytes(cur)} de {bytes(tot)} · <span className="font-semibold text-foreground">{fmt(pct, "%")}</span>
                  </span>
                </div>
                <div className="mt-1.5 h-2.5 overflow-hidden rounded-full bg-default" role="meter" aria-label={`Disco ${s.label}`} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(pct)}>
                  <div className={`h-full rounded-full ${tone}`} style={{ width: `${Math.min(100, pct)}%` }} />
                </div>
                {left != null && left < 365 * 86400 && (
                  <p className={`mt-1 text-[12.5px] ${left < 7 * 86400 ? "font-medium text-warning" : "text-muted"}`}>Se continuar assim, enche {eta(left)}.</p>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
