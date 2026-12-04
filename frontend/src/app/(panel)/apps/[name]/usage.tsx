"use client";

import { Monitor, useMonitor } from "@/components/chart/monitor";
import { PeriodPicker } from "@/components/chart/period";
import { MetricChart } from "@/components/chart/time-chart";
import { ActiveAlerts } from "../../monitoring/parts";

const names = ["cpu", "cpu.throttled", "mem.used", "mem.limit", "io.read", "io.write", "net.rx", "net.tx", "pids"];

/**
 * UsageCharts is the monitoring of one project: processor (with the throttling by its limit), memory
 * against the limit, network, disk and processes. `compact` keeps only processor and memory (the overview).
 */
export function UsageCharts({ name, compact = false }: { name: string; compact?: boolean }) {
  return (
    <Monitor target={`app:${name}`} names={names}>
      <div className="flex flex-col gap-4">
        <PeriodPicker />
        <Panels compact={compact} />
      </div>
    </Monitor>
  );
}

function has(m: ReturnType<typeof useMonitor>, name: string, positive = false): boolean {
  return m.list.some((s) => s.name === name && s.points.some((p) => (positive ? p[1] > 0 : true)));
}

function Panels({ compact }: { compact: boolean }) {
  const m = useMonitor();
  return (
    <>
      {!compact && <ActiveAlerts alerts={m.active} loading={!m.ready} />}
      <div className="grid gap-3 lg:grid-cols-2">
        <MetricChart
          title="Processador"
          help="100% é um núcleo inteiro; 200% são dois."
          unit="%"
          yFloor={10}
          alertMetric="cpu"
          lines={[{ name: "cpu", title: "Uso", color: "--chart-2" }]}
        />
        <MetricChart
          title="Memória"
          help="Quanto o projeto usa e, se existir, o limite dele."
          unit="bytes"
          yFloor={64 << 20}
          limit={{ metric: "mem.limit", title: "Limite" }}
          alertMetric="mem.used"
          lines={[{ name: "mem.used", title: "Em uso", color: "--chart-4" }]}
        />
        {!compact && has(m, "cpu.throttled", true) && (
          <MetricChart
            title="Estrangulado pelo limite de processador"
            help="Por quanto do tempo o projeto quis mais processador e o limite configurado não deixou. Se sobe, aumente o limite em Configurações."
            unit="%"
            yFloor={10}
            yCap={100}
            alertMetric="cpu.throttled"
            lines={[{ name: "cpu.throttled", title: "Estrangulado", color: "--chart-5" }]}
          />
        )}
        {!compact && has(m, "net.rx") && (
          <MetricChart
            title="Rede"
            unit="bytes/s"
            yFloor={1024}
            lines={[
              { name: "net.rx", title: "Entrada", color: "--chart-1" },
              { name: "net.tx", title: "Saída", color: "--chart-2" },
            ]}
          />
        )}
        {!compact && has(m, "io.read") && (
          <MetricChart
            title="Disco"
            unit="bytes/s"
            yFloor={1024}
            lines={[
              { name: "io.read", title: "Leitura", color: "--chart-2" },
              { name: "io.write", title: "Escrita", color: "--chart-5" },
            ]}
          />
        )}
        {!compact && has(m, "pids") && <MetricChart title="Processos" unit="count" yFloor={5} lines={[{ name: "pids", title: "Rodando", color: "--chart-6" }]} />}
      </div>
    </>
  );
}
