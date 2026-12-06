import React, { useEffect, useState } from "react";
import { Cpu, Database, HardDrive, Layers, Server } from "lucide-react";
import {
  type GetOverviewResponse,
  type MetricSeries,
  SeriesCategory,
  TimeRange,
} from "../gen/monitoring/v1/monitoring_pb";
import { monitoringClient } from "../api/client";
import { fmtBps, fmtBytes, fmtUptime } from "../utils/format";
import {
  type MetricTimelineConfig,
  MetricTimelineModal,
} from "../components/MetricTimelineModal";
import { SparklineChart } from "../components/SparklineChart";
import {
  Card,
  GaugeRing,
  MetricTile,
  ProgressBar,
  SectionHeader,
  StatusPill,
} from "../components/UI";

interface SystemViewProps {
  overview: GetOverviewResponse | null;
}

const SYS_RANGES: { label: string; value: TimeRange }[] = [
  { label: "1H", value: TimeRange.LAST_1H },
  { label: "6H", value: TimeRange.LAST_6H },
  { label: "24H", value: TimeRange.LAST_24H },
  { label: "7D", value: TimeRange.LAST_7D },
];

export const SystemView: React.FC<SystemViewProps> = ({ overview }) => {
  const [range, setRange] = useState<TimeRange>(TimeRange.LAST_6H);
  const [hostSeries, setHostSeries] = useState<MetricSeries[]>([]);
  const [qpsSeries, setQpsSeries] = useState<MetricSeries[]>([]);
  const [loadingCharts, setLoadingCharts] = useState(true);
  const [selectedMetric, setSelectedMetric] = useState<MetricTimelineConfig | null>(null);

  useEffect(() => {
    let cancelled = false;
    setLoadingCharts(true);
    Promise.all([
      monitoringClient
        .getTimeSeries({ range, category: SeriesCategory.HOST_RESOURCES })
        .then((r) => r.series)
        .catch(() => [] as MetricSeries[]),
      monitoringClient
        .getTimeSeries({ range, category: SeriesCategory.STORAGE_QPS })
        .then((r) => r.series)
        .catch(() => [] as MetricSeries[]),
    ]).then(([hostS, qpsS]) => {
      if (cancelled) return;
      setHostSeries(hostS);
      setQpsSeries(qpsS);
      setLoadingCharts(false);
    });
    return () => {
      cancelled = true;
    };
  }, [range]);

  const host = overview?.host;
  const storage = overview?.storage;

  const ssdUsedBytes = Math.max(0, (host?.ssdTotalBytes ?? 0) - (host?.ssdAvailBytes ?? 0));
  const ssdUsedPct =
    host && host.ssdTotalBytes > 0 ? (ssdUsedBytes / host.ssdTotalBytes) * 100 : 0;

  const lacieUsedBytes = Math.max(
    0,
    (host?.lacieTotalBytes ?? 0) - (host?.lacieAvailBytes ?? 0),
  );
  const lacieUsedPct =
    host && host.lacieTotalBytes > 0 ? (lacieUsedBytes / host.lacieTotalBytes) * 100 : 0;

  return (
    <div className="space-y-4">
      {/* Host CPU & Memory */}
      <Card>
        <SectionHeader
          icon={<Cpu className="h-4 w-4" />}
          title={`macOS Host · ${host?.hostname || "joshuatree"}`}
          right={
            <StatusPill
              label={`Up ${fmtUptime(host?.uptimeSeconds ?? 0)}`}
              tone="sky"
            />
          }
        />

        <div className="flex items-center justify-around py-2">
          <GaugeRing
            percent={host?.cpuPercent ?? 0}
            label="CPU Usage"
            sublabel={`Load ${(host?.load1m ?? 0).toFixed(1)} / ${(host?.load5m ?? 0).toFixed(1)}`}
          />
          <GaugeRing
            percent={host?.memoryPercent ?? 0}
            label="Memory"
            sublabel={fmtBytes(host?.memoryTotalBytes ?? 0)}
          />
        </div>

        <div className="mt-3 grid grid-cols-2 gap-2 sm:grid-cols-4">
          <MetricTile label="Active" value={fmtBytes(host?.memoryActiveBytes ?? 0)} />
          <MetricTile label="Wired" value={fmtBytes(host?.memoryWiredBytes ?? 0)} />
          <MetricTile
            label="Compressed"
            value={fmtBytes(host?.memoryCompressedBytes ?? 0)}
          />
          <MetricTile
            label="Swap Used"
            value={fmtBytes(host?.memorySwapUsedBytes ?? 0)}
            valueClassName={
              (host?.memorySwapUsedBytes ?? 0) > 2e9 ? "text-amber-300" : "text-slate-100"
            }
          />
        </div>

        <div className="mt-2.5 grid grid-cols-2 gap-2">
          <MetricTile label="Host NIC RX" value={fmtBps(host?.netRxBps ?? 0)} />
          <MetricTile label="Host NIC TX" value={fmtBps(host?.netTxBps ?? 0)} />
        </div>
      </Card>

      {/* Disks */}
      <Card>
        <SectionHeader icon={<HardDrive className="h-4 w-4" />} title="Storage Volumes" />
        <div className="space-y-3.5">
          <ProgressBar
            label={`Internal SSD (${fmtBytes(ssdUsedBytes)} / ${fmtBytes(host?.ssdTotalBytes ?? 0)})`}
            percent={ssdUsedPct}
            rightText={`${fmtBytes(host?.ssdAvailBytes ?? 0)} free`}
          />
          <ProgressBar
            label={`LaCie 4TB APFS (${fmtBytes(lacieUsedBytes)} / ${fmtBytes(host?.lacieTotalBytes ?? 0)})`}
            percent={lacieUsedPct}
            rightText={`${fmtBytes(host?.lacieAvailBytes ?? 0)} free`}
            tone="emerald"
          />
        </div>
      </Card>

      {/* Thanos + MinIO Long-Term Storage */}
      <Card>
        <SectionHeader
          icon={<Database className="h-4 w-4" />}
          title="Thanos & MinIO Storage"
          right={
            <StatusPill
              label={
                storage?.minioHealthy
                  ? `MinIO OK (${storage.minioDrivesOnline} drive)`
                  : "MinIO Alert"
              }
              tone={storage?.minioHealthy ? "emerald" : "rose"}
              dot
            />
          }
        />

        <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
          <MetricTile
            label="Thanos Bucket"
            value={fmtBytes(storage?.bucketBytes ?? 0)}
            sub={`${Number(storage?.bucketObjects ?? 0).toLocaleString()} objects`}
            onClick={() =>
              setSelectedMetric({
                title: "Thanos Bucket Storage",
                subtitle: "MinIO S3 bucket size & object count over time",
                category: SeriesCategory.THANOS_BUCKET,
                currentValue: fmtBytes(storage?.bucketBytes ?? 0),
                currentSub: `${Number(storage?.bucketObjects ?? 0).toLocaleString()} objects`,
                decimals: 1,
                splitCharts: true,
                colors: ["#38bdf8", "#a78bfa"],
                chartSubtitles: ["Total bucket size (MB)", "Stored S3 objects"],
              })
            }
          />
          <MetricTile
            label="Store Blocks"
            value={`${storage?.thanosStoreBlocks ?? 0}`}
            sub={storage?.compactorHalted ? "Compactor HALTED" : "Compactor OK"}
            valueClassName={storage?.compactorHalted ? "text-rose-400" : "text-slate-100"}
            onClick={() =>
              setSelectedMetric({
                title: "Thanos Store Blocks",
                subtitle: "Historical TSDB blocks loaded by Thanos Store & compactor health",
                category: SeriesCategory.THANOS_STORE_BLOCKS,
                currentValue: `${storage?.thanosStoreBlocks ?? 0} blocks`,
                currentSub: storage?.compactorHalted ? "Compactor HALTED" : "Compactor OK",
                decimals: 0,
                splitCharts: true,
                colors: ["#34d399", "#fb7185"],
                chartSubtitles: ["TSDB blocks loaded in Store Gateway", "Compactor halted state (0 = OK, 1 = Halted)"],
              })
            }
          />
          <MetricTile
            label="Prometheus Head"
            value={Math.round(storage?.prometheusHeadSeries ?? 0).toLocaleString()}
            sub={`${(storage?.prometheusSamplesPerSec ?? 0).toFixed(0)} samples/s`}
            onClick={() =>
              setSelectedMetric({
                title: "Prometheus TSDB Head",
                subtitle: "Active time series in memory & sample ingestion rate",
                category: SeriesCategory.PROMETHEUS_HEAD,
                currentValue: Math.round(storage?.prometheusHeadSeries ?? 0).toLocaleString(),
                currentSub: `${(storage?.prometheusSamplesPerSec ?? 0).toFixed(0)} samples/s`,
                decimals: 0,
                splitCharts: true,
                colors: ["#38bdf8", "#fbbf24"],
                chartSubtitles: ["Active TSDB head series", "Samples appended per second"],
              })
            }
          />
          <MetricTile
            label="Thanos Query"
            value={`${(storage?.thanosQueryQps ?? 0).toFixed(2)} qps`}
            sub="gRPC + HTTP"
            onClick={() =>
              setSelectedMetric({
                title: "Thanos Query QPS",
                subtitle: "Combined gRPC (web-monitor) & HTTP (Grafana) query rate",
                category: SeriesCategory.THANOS_QUERY_QPS,
                currentValue: `${(storage?.thanosQueryQps ?? 0).toFixed(2)} qps`,
                currentSub: "gRPC + HTTP",
                decimals: 2,
                splitCharts: false,
                colors: ["#34d399", "#38bdf8", "#fbbf24"],
              })
            }
          />
          <MetricTile
            label="MinIO S3 QPS"
            value={`${(storage?.minioS3Qps ?? 0).toFixed(2)} qps`}
            sub={`Err ${(storage?.minioErrorQps ?? 0).toFixed(2)}/s`}
            onClick={() =>
              setSelectedMetric({
                title: "MinIO S3 Request Rate",
                subtitle: "S3 API request rate & error rate (4xx/5xx)",
                category: SeriesCategory.MINIO_S3_QPS,
                currentValue: `${(storage?.minioS3Qps ?? 0).toFixed(2)} qps`,
                currentSub: `Err ${(storage?.minioErrorQps ?? 0).toFixed(2)}/s`,
                decimals: 2,
                splitCharts: false,
                colors: ["#fbbf24", "#fb7185"],
              })
            }
          />
          <MetricTile
            label="MinIO I/O"
            value={fmtBps(storage?.minioOutBps ?? 0)}
            sub={`In ${fmtBps(storage?.minioInBps ?? 0)}`}
            onClick={() =>
              setSelectedMetric({
                title: "MinIO S3 Throughput",
                subtitle: "Outbound read & inbound write S3 network traffic (KB/s)",
                category: SeriesCategory.MINIO_IO,
                currentValue: fmtBps(storage?.minioOutBps ?? 0),
                currentSub: `In ${fmtBps(storage?.minioInBps ?? 0)}`,
                decimals: 2,
                splitCharts: false,
                colors: ["#38bdf8", "#a78bfa"],
              })
            }
          />
        </div>
      </Card>

      {/* Infra Time-Series */}
      <div className="flex items-center justify-between gap-2 rounded-2xl border border-slate-800/80 bg-slate-900/80 p-1.5">
        {SYS_RANGES.map((r) => (
          <button
            key={r.label}
            onClick={() => setRange(r.value)}
            className={`flex-1 rounded-xl py-1.5 text-xs font-semibold transition ${
              r.value === range
                ? "bg-sky-500 text-slate-950"
                : "text-slate-400 hover:text-slate-200"
            }`}
          >
            {r.label}
          </button>
        ))}
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <SparklineChart
          title="Host CPU & Memory"
          subtitle="joshuatree utilization (%)"
          series={hostSeries}
          colors={["#38bdf8", "#a78bfa"]}
          loading={loadingCharts}
          decimals={0}
        />
        <SparklineChart
          title="Thanos & MinIO QPS"
          subtitle="Query & S3 request rate (req/s)"
          series={qpsSeries}
          colors={["#34d399", "#fbbf24"]}
          loading={loadingCharts}
          decimals={2}
        />
      </div>

      {/* Scraped Services grouped by role */}
      <Card>
        <SectionHeader
          icon={<Server className="h-4 w-4" />}
          title={`Services (${storage?.services.filter((s) => s.up).length ?? 0}/${storage?.services.length ?? 0})`}
        />
        <div className="space-y-4">
          {(() => {
            const list = storage?.services ?? [];
            const groups: { category: string; items: typeof list }[] = [];
            for (const svc of list) {
              const cat = svc.category || "Services";
              let g = groups.find((x) => x.category === cat);
              if (!g) {
                g = { category: cat, items: [] };
                groups.push(g);
              }
              g.items.push(svc);
            }
            return groups.map((group) => (
              <div key={group.category}>
                <div className="mb-2 text-[11px] font-semibold tracking-wider text-slate-400 uppercase">
                  {group.category}
                </div>
                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  {group.items.map((svc) => (
                    <div
                      key={`${svc.job}-${svc.instance}`}
                      className="flex items-center justify-between gap-2 rounded-xl border border-slate-800/70 bg-slate-950/50 px-3 py-2.5"
                    >
                      <div className="min-w-0">
                        <div className="flex items-center gap-2 text-xs font-semibold text-slate-100">
                          <span
                            className={`h-2 w-2 shrink-0 rounded-full ${
                              svc.up ? "bg-emerald-400" : "bg-rose-500"
                            }`}
                          />
                          <span className="truncate">{svc.displayName || svc.job}</span>
                        </div>
                        <div className="mt-0.5 truncate text-[11px] text-slate-400">
                          {svc.description
                            ? `${svc.description} · ${svc.instance}`
                            : svc.instance}
                        </div>
                      </div>
                      <div className="shrink-0 text-right text-[11px] tabular-nums">
                        <div
                          className={`font-medium ${
                            svc.up ? "text-slate-200" : "text-rose-400"
                          }`}
                        >
                          {svc.memoryBytes > 0
                            ? fmtBytes(svc.memoryBytes)
                            : svc.up
                              ? "UP"
                              : "DOWN"}
                        </div>
                        {svc.cpuCores > 0 && (
                          <div className="text-slate-500">
                            {(svc.cpuCores * 100).toFixed(1)}% cpu
                          </div>
                        )}
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            ));
          })()}
        </div>
      </Card>

      {/* Collectors Health */}
      {storage && storage.collectors.length > 0 && (
        <Card>
          <SectionHeader icon={<Layers className="h-4 w-4" />} title="Data Collectors" />
          <div className="flex flex-wrap gap-2">
            {storage.collectors.map((c) => (
              <StatusPill
                key={c.name}
                label={c.name}
                tone={c.ok ? "emerald" : "rose"}
                dot
              />
            ))}
          </div>
        </Card>
      )}

      {selectedMetric && (
        <MetricTimelineModal
          metric={selectedMetric}
          initialRange={range}
          onClose={() => setSelectedMetric(null)}
        />
      )}
    </div>
  );
};
