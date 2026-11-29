import React, { useState } from "react";
import {
  Activity,
  AlertTriangle,
  ArrowDown,
  ArrowUp,
  CheckCircle2,
  Gauge,
  HardDrive,
  Play,
  Radio,
  Router,
  ShieldAlert,
  Wifi,
} from "lucide-react";
import type {
  GetOverviewResponse,
  SpeedtestSnapshot,
} from "../gen/monitoring/v1/monitoring_pb";
import { monitoringClient } from "../api/client";
import {
  fmtBps,
  fmtBytes,
  fmtRelativeTime,
  fmtUptime,
  rsrpQuality,
  sinrQuality,
} from "../utils/format";
import { Card, MetricTile, ProgressBar, SectionHeader, StatusPill, type Tone } from "../components/UI";

interface OverviewViewProps {
  data: GetOverviewResponse;
  onRefresh: () => Promise<void>;
  onNavigate: (tab: "overview" | "network" | "devices" | "system") => void;
}

const PROBE_LABELS: Record<string, string> = {
  att_gateway: "AT&T Gateway",
  cloudflare_dns: "Cloudflare 1.1.1.1",
  google_dns: "Google 8.8.8.8",
};

export const OverviewView: React.FC<OverviewViewProps> = ({
  data,
  onRefresh,
  onNavigate,
}) => {
  const [runningTest, setRunningTest] = useState(false);
  const [testNotice, setTestNotice] = useState<string | null>(null);
  const [liveSpeedtest, setLiveSpeedtest] = useState<SpeedtestSnapshot | null>(null);

  const health = data.health;
  const speedtest = liveSpeedtest ?? data.speedtest;
  const cellular = data.cellular;
  const deco = data.deco;
  const netHealth = data.networkHealth;
  const host = data.host;
  const storage = data.storage;

  const overallTone: Tone =
    health?.overallStatus === "healthy"
      ? "emerald"
      : health?.overallStatus === "degraded"
        ? "amber"
        : "rose";

  const handleRunSpeedtest = async () => {
    if (runningTest) return;
    setRunningTest(true);
    setTestNotice("Running native Ookla speedtest on joshuatree (15–30s)…");
    try {
      const resp = await monitoringClient.triggerSpeedtest({});
      if (resp.result) {
        setLiveSpeedtest(resp.result);
      }
      setTestNotice(
        resp.alreadyRunning
          ? "A speedtest was already running — showing latest result."
          : "Speedtest complete!",
      );
      await onRefresh();
    } catch (err) {
      setTestNotice(
        `Speedtest failed: ${err instanceof Error ? err.message : String(err)}`,
      );
    } finally {
      setRunningTest(false);
      window.setTimeout(() => setTestNotice(null), 6000);
    }
  };

  const rsrpInfo = rsrpQuality(cellular?.rsrpDbm ?? -140);
  const sinrInfo = sinrQuality(cellular?.sinrDb ?? -10);

  const ssdUsedPct =
    host && host.ssdTotalBytes > 0
      ? ((host.ssdTotalBytes - host.ssdAvailBytes) / host.ssdTotalBytes) * 100
      : 0;
  const lacieUsedPct =
    host && host.lacieTotalBytes > 0
      ? ((host.lacieTotalBytes - host.lacieAvailBytes) / host.lacieTotalBytes) * 100
      : 0;

  const servicesUp = storage?.services.filter((s) => s.up).length ?? 0;
  const servicesTotal = storage?.services.length ?? 0;

  return (
    <div className="space-y-4">
      {/* Overall Health Banner */}
      <div
        className={`rounded-2xl border p-4 backdrop-blur-md ${
          overallTone === "emerald"
            ? "border-emerald-500/30 bg-emerald-500/10"
            : overallTone === "amber"
              ? "border-amber-500/30 bg-amber-500/10"
              : "border-rose-500/35 bg-rose-500/15"
        }`}
      >
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2.5">
            {overallTone === "emerald" ? (
              <CheckCircle2 className="h-5 w-5 text-emerald-400" />
            ) : overallTone === "amber" ? (
              <AlertTriangle className="h-5 w-5 text-amber-400" />
            ) : (
              <ShieldAlert className="h-5 w-5 text-rose-400" />
            )}
            <div>
              <div className="text-sm font-semibold text-slate-100">
                {overallTone === "emerald"
                  ? "All Systems Operational"
                  : overallTone === "amber"
                    ? "Degraded Performance"
                    : "Attention Required"}
              </div>
              <div className="text-xs text-slate-400">
                Home 5G, Deco BE63 Mesh &amp; joshuatree
              </div>
            </div>
          </div>
          <StatusPill
            label={(health?.overallStatus ?? "unknown").toUpperCase()}
            tone={overallTone}
            dot
          />
        </div>

        {/* Subsystem quick badges */}
        <div className="mt-3 flex flex-wrap gap-1.5">
          <StatusPill label="Internet" tone={health?.internetOk ? "emerald" : "rose"} dot />
          <StatusPill label="5G Air" tone={health?.cellularOk ? "emerald" : "rose"} dot />
          <StatusPill label="Mesh" tone={health?.meshOk ? "emerald" : "amber"} dot />
          <StatusPill label="Host" tone={health?.hostOk ? "emerald" : "amber"} dot />
          <StatusPill label="Storage" tone={health?.storageOk ? "emerald" : "rose"} dot />
        </div>

        {health && health.alerts.length > 0 && (
          <ul className="mt-3 space-y-1 border-t border-slate-700/50 pt-2.5 text-xs text-amber-200">
            {health.alerts.map((a, idx) => (
              <li key={idx} className="flex items-start gap-1.5">
                <span className="mt-1 h-1.5 w-1.5 shrink-0 rounded-full bg-amber-400" />
                <span>{a}</span>
              </li>
            ))}
          </ul>
        )}
      </div>

      {/* Speedtest Hero Card with On-Demand Trigger */}
      <Card>
        <SectionHeader
          icon={<Gauge className="h-4 w-4" />}
          title="Internet Speedtest"
          right={
            <button
              onClick={handleRunSpeedtest}
              disabled={runningTest}
              className="inline-flex items-center gap-1.5 rounded-xl bg-sky-500 px-3 py-1.5 text-xs font-semibold text-slate-950 shadow-sm shadow-sky-500/30 transition active:scale-95 disabled:opacity-60"
            >
              <Play className={`h-3.5 w-3.5 ${runningTest ? "animate-pulse" : ""}`} />
              {runningTest ? "Running…" : "Run Speedtest"}
            </button>
          }
        />

        {testNotice && (
          <div className="mb-3 rounded-xl border border-sky-500/30 bg-sky-500/10 px-3 py-2 text-xs text-sky-200">
            {testNotice}
          </div>
        )}

        <div className="grid grid-cols-2 gap-3">
          <div className="rounded-xl border border-slate-800/70 bg-gradient-to-br from-sky-500/10 to-slate-950/60 p-3.5">
            <div className="flex items-center gap-1 text-xs font-medium text-sky-300">
              <ArrowDown className="h-3.5 w-3.5" /> Download
            </div>
            <div className="mt-1 flex items-baseline gap-1">
              <span className="text-3xl font-bold tracking-tight text-slate-50 tabular-nums">
                {(speedtest?.downloadMbps ?? 0).toFixed(0)}
              </span>
              <span className="text-xs font-medium text-slate-400">Mbps</span>
            </div>
          </div>

          <div className="rounded-xl border border-slate-800/70 bg-gradient-to-br from-emerald-500/10 to-slate-950/60 p-3.5">
            <div className="flex items-center gap-1 text-xs font-medium text-emerald-300">
              <ArrowUp className="h-3.5 w-3.5" /> Upload
            </div>
            <div className="mt-1 flex items-baseline gap-1">
              <span className="text-3xl font-bold tracking-tight text-slate-50 tabular-nums">
                {(speedtest?.uploadMbps ?? 0).toFixed(1)}
              </span>
              <span className="text-xs font-medium text-slate-400">Mbps</span>
            </div>
          </div>
        </div>

        <div className="mt-3 grid grid-cols-2 gap-2 sm:grid-cols-4">
          <MetricTile
            label="Idle Ping"
            value={`${(speedtest?.pingMs ?? 0).toFixed(0)} ms`}
            sub={`Jitter ${(speedtest?.pingJitterMs ?? 0).toFixed(1)} ms`}
          />
          <MetricTile
            label="DL Latency"
            value={`${(speedtest?.downloadLatencyMs ?? 0).toFixed(0)} ms`}
            sub="Bufferbloat"
          />
          <MetricTile
            label="UL Latency"
            value={`${(speedtest?.uploadLatencyMs ?? 0).toFixed(0)} ms`}
            sub="Bufferbloat"
          />
          <MetricTile
            label="Last Run"
            value={fmtRelativeTime(speedtest?.lastRunUnix ?? 0)}
            sub={speedtest?.ok ? "Ookla OK" : "Check collector"}
            valueClassName={speedtest?.ok ? "text-slate-100" : "text-amber-300"}
          />
        </div>
      </Card>

      {/* AT&T 5G Cellular & Broadband */}
      <Card>
        <SectionHeader
          icon={<Radio className="h-4 w-4" />}
          title="AT&T Internet Air (5G)"
          right={
            <StatusPill
              label={cellular?.ranModeLabel || "Unknown"}
              tone={cellular?.broadbandUp ? "sky" : "rose"}
              dot
            />
          }
        />

        <div className="grid grid-cols-3 gap-2">
          <MetricTile
            label="RSRP"
            value={`${(cellular?.rsrpDbm ?? 0).toFixed(0)} dBm`}
            sub={rsrpInfo.label}
            valueClassName={rsrpInfo.color}
          />
          <MetricTile
            label="SINR"
            value={`${(cellular?.sinrDb ?? 0).toFixed(1)} dB`}
            sub={sinrInfo.label}
            valueClassName={sinrInfo.color}
          />
          <MetricTile
            label="RSRQ"
            value={`${(cellular?.rsrqDb ?? 0).toFixed(0)} dB`}
            sub={cellular?.rrcConnected ? "RRC Connected" : "RRC Idle"}
          />
        </div>

        <div className="mt-2.5 grid grid-cols-2 gap-2">
          <MetricTile
            label="Live RX / TX"
            value={fmtBps(cellular?.rxBps ?? 0)}
            sub={`Up ${fmtBps(cellular?.txBps ?? 0)}`}
          />
          <MetricTile
            label="Drops / Errors"
            value={`${((cellular?.txDropsPerSec ?? 0) + (cellular?.rxDropsPerSec ?? 0)).toFixed(2)}/s`}
            sub={`Errors ${(cellular?.errorsPerSec ?? 0).toFixed(2)}/s`}
            valueClassName={
              (cellular?.txDropsPerSec ?? 0) + (cellular?.rxDropsPerSec ?? 0) > 1
                ? "text-amber-300"
                : "text-emerald-300"
            }
          />
        </div>
      </Card>

      {/* Active Probes */}
      <Card>
        <SectionHeader
          icon={<Activity className="h-4 w-4" />}
          title="Active Latency Probes"
          right={
            <button
              onClick={() => onNavigate("network")}
              className="text-xs font-medium text-sky-400"
            >
              Charts →
            </button>
          }
        />
        <div className="space-y-2">
          {(netHealth?.probes ?? []).map((p) => (
            <div
              key={p.target}
              className="flex items-center justify-between rounded-xl border border-slate-800/70 bg-slate-950/45 px-3 py-2.5"
            >
              <div>
                <div className="flex items-center gap-2 text-xs font-semibold text-slate-100">
                  <span
                    className={`h-2 w-2 rounded-full ${p.up ? "bg-emerald-400" : "bg-rose-500"}`}
                  />
                  {PROBE_LABELS[p.target] ?? p.target}
                </div>
                <div className="text-[11px] text-slate-500">{p.address}</div>
              </div>
              <div className="text-right">
                <div className="text-sm font-semibold text-slate-100 tabular-nums">
                  {p.up ? `${p.rttMs.toFixed(1)} ms` : "DOWN"}
                </div>
                <div className="text-[11px] text-slate-400 tabular-nums">
                  ±{p.jitterMs.toFixed(1)} ms · {p.lossPercent.toFixed(0)}% loss
                </div>
              </div>
            </div>
          ))}
        </div>
      </Card>

      {/* Deco BE63 Mesh Summary */}
      <Card>
        <SectionHeader
          icon={<Wifi className="h-4 w-4" />}
          title="Deco BE63 Mesh"
          right={
            <button
              onClick={() => onNavigate("devices")}
              className="text-xs font-medium text-sky-400"
            >
              Nodes &amp; Clients →
            </button>
          }
        />

        <div className="grid grid-cols-3 gap-2">
          <MetricTile
            label="Nodes"
            value={`${deco?.nodesOnline ?? 0}/${deco?.nodesTotal ?? 0}`}
            sub={deco?.wanOnline ? "WAN Online" : "WAN Offline"}
            valueClassName={
              deco && deco.nodesOnline >= deco.nodesTotal && deco.nodesTotal > 0
                ? "text-emerald-300"
                : "text-amber-300"
            }
          />
          <MetricTile
            label="Clients"
            value={`${deco?.clientsOnline ?? 0}`}
            sub={`of ${deco?.clientsTotal ?? 0} known`}
          />
          <MetricTile
            label="Uptime"
            value={fmtUptime(deco?.uptimeSeconds ?? 0)}
            sub={`1h disc: ${(netHealth?.wifiDisconnects1h ?? 0).toFixed(0)}`}
          />
        </div>

        <div className="mt-3 space-y-2.5">
          <ProgressBar
            label="Router CPU"
            percent={deco?.cpuPercent ?? 0}
            rightText={`${(deco?.cpuPercent ?? 0).toFixed(0)}%`}
          />
          <ProgressBar
            label="Router Memory"
            percent={deco?.memoryPercent ?? 0}
            rightText={`${(deco?.memoryPercent ?? 0).toFixed(0)}%`}
          />
        </div>

        {deco && deco.clientsByBand.length > 0 && (
          <div className="mt-3 flex flex-wrap gap-1.5">
            {deco.clientsByBand.map((b) => (
              <StatusPill key={b.band} label={`${b.band}: ${b.count}`} tone="slate" />
            ))}
          </div>
        )}
      </Card>

      {/* joshuatree Host & Storage Quick View */}
      <Card>
        <SectionHeader
          icon={<HardDrive className="h-4 w-4" />}
          title={`Host · ${host?.hostname || "joshuatree"}`}
          right={
            <button
              onClick={() => onNavigate("system")}
              className="text-xs font-medium text-sky-400"
            >
              Infra →
            </button>
          }
        />

        <div className="grid grid-cols-3 gap-2">
          <MetricTile
            label="CPU"
            value={`${(host?.cpuPercent ?? 0).toFixed(0)}%`}
            sub={`Load ${(host?.load1m ?? 0).toFixed(1)}`}
          />
          <MetricTile
            label="RAM"
            value={`${(host?.memoryPercent ?? 0).toFixed(0)}%`}
            sub={fmtBytes(host?.memoryTotalBytes ?? 0)}
          />
          <MetricTile
            label="Services"
            value={`${servicesUp}/${servicesTotal}`}
            sub={storage?.minioHealthy ? "MinIO OK" : "MinIO Alert"}
            valueClassName={
              servicesUp === servicesTotal && servicesTotal > 0
                ? "text-emerald-300"
                : "text-amber-300"
            }
          />
        </div>

        <div className="mt-3 space-y-2.5">
          <ProgressBar
            label="Internal SSD"
            percent={ssdUsedPct}
            rightText={`${fmtBytes(host?.ssdAvailBytes ?? 0)} free`}
          />
          <ProgressBar
            label="LaCie 4TB (Thanos/MinIO)"
            percent={lacieUsedPct}
            rightText={`${fmtBytes(host?.lacieAvailBytes ?? 0)} free`}
            tone="emerald"
          />
        </div>

        <div className="mt-3 flex items-center justify-between text-xs text-slate-400">
          <span className="inline-flex items-center gap-1">
            <Router className="h-3.5 w-3.5 text-slate-500" />
            Thanos bucket: {fmtBytes(storage?.bucketBytes ?? 0)} ({Number(storage?.bucketObjects ?? 0).toLocaleString()} objs)
          </span>
          <span>Uptime {fmtUptime(host?.uptimeSeconds ?? 0)}</span>
        </div>
      </Card>
    </div>
  );
};
