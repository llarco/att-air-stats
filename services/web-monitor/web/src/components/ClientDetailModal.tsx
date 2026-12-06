import React, { useEffect, useState } from "react";
import { ArrowDown, ArrowUp, X } from "lucide-react";
import {
  type ConnectedClient,
  type GetClientHistoryResponse,
  TimeRange,
} from "../gen/monitoring/v1/monitoring_pb";
import { monitoringClient } from "../api/client";
import { fmtBytes, fmtKbps } from "../utils/format";
import { SparklineChart } from "./SparklineChart";
import { ErrorBanner, MetricTile, StatusPill, type Tone } from "./UI";

interface ClientDetailModalProps {
  client: ConnectedClient;
  prettyBand: (raw: string) => string;
  bandTone: (raw: string) => Tone;
  onClose: () => void;
}

const RANGES: { label: string; value: TimeRange }[] = [
  { label: "1H", value: TimeRange.LAST_1H },
  { label: "6H", value: TimeRange.LAST_6H },
  { label: "24H", value: TimeRange.LAST_24H },
  { label: "7D", value: TimeRange.LAST_7D },
  { label: "30D", value: TimeRange.LAST_30D },
];

export const ClientDetailModal: React.FC<ClientDetailModalProps> = ({
  client,
  prettyBand,
  bandTone,
  onClose,
}) => {
  const [range, setRange] = useState<TimeRange>(TimeRange.LAST_24H);
  const [history, setHistory] = useState<GetClientHistoryResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    document.body.style.overflow = "hidden";
    return () => {
      window.removeEventListener("keydown", onKey);
      document.body.style.overflow = "";
    };
  }, [onClose]);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError(null);
    monitoringClient
      .getClientHistory({ mac: client.mac, range })
      .then((resp) => {
        if (!cancelled) {
          setHistory(resp);
          setLoading(false);
        }
      })
      .catch((err) => {
        if (!cancelled) {
          setError(err instanceof Error ? err.message : "Failed to load device history");
          setLoading(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [client.mac, range]);

  const activeClient = history?.client ?? client;
  const totalBytes =
    (history?.totalDownloadBytes ?? 0) + (history?.totalUploadBytes ?? 0);
  const rangeLabel = RANGES.find((r) => r.value === range)?.label ?? "24H";

  return (
    <div
      className="fixed inset-0 z-50 flex items-end justify-center bg-black/75 backdrop-blur-sm sm:items-center sm:p-4"
      onClick={onClose}
    >
      <div
        className="flex max-h-[92dvh] w-full max-w-3xl flex-col overflow-hidden rounded-t-3xl border border-slate-800 bg-[#0b101d] shadow-2xl sm:rounded-3xl"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Sticky Modal Header */}
        <div className="flex items-start justify-between gap-3 border-b border-slate-800/80 bg-[#0b101d]/95 px-5 py-4 backdrop-blur-md">
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <span
                className={`h-2.5 w-2.5 shrink-0 rounded-full ${
                  activeClient.online ? "bg-emerald-400" : "bg-slate-500"
                }`}
              />
              <h2 className="truncate text-base font-bold text-slate-50">
                {activeClient.name || activeClient.mac}
              </h2>
            </div>
            <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-slate-400">
              {activeClient.ip && <span className="tabular-nums">{activeClient.ip}</span>}
              <span>·</span>
              <span className="font-mono text-[11px]">{activeClient.mac}</span>
              {activeClient.connection && (
                <StatusPill
                  label={prettyBand(activeClient.connection)}
                  tone={bandTone(activeClient.connection)}
                />
              )}
              {activeClient.clientType && (
                <StatusPill label={activeClient.clientType} tone="slate" />
              )}
            </div>
          </div>

          <button
            onClick={onClose}
            aria-label="Close device details"
            className="flex h-8 w-8 shrink-0 items-center justify-center rounded-xl border border-slate-800 bg-slate-900 text-slate-300 active:scale-95"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Scrollable Body */}
        <div className="safe-bottom space-y-4 overflow-y-auto px-5 py-4">
          {/* Range Selector */}
          <div className="flex items-center gap-1.5 rounded-2xl border border-slate-800/80 bg-slate-900/80 p-1.5">
            {RANGES.map((r) => (
              <button
                key={r.label}
                onClick={() => setRange(r.value)}
                className={`flex-1 rounded-xl py-1.5 text-xs font-semibold transition ${
                  r.value === range
                    ? "bg-sky-500 text-slate-950 shadow-sm shadow-sky-500/30"
                    : "text-slate-400 hover:text-slate-200"
                }`}
              >
                {r.label}
              </button>
            ))}
          </div>

          {error && <ErrorBanner message={error} />}

          {/* Data Consumption Summary */}
          <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
            <div className="rounded-xl border border-violet-500/25 bg-violet-500/10 px-3 py-2.5">
              <div className="text-[11px] font-medium text-violet-300">
                Total Data ({rangeLabel})
              </div>
              <div className="mt-0.5 text-lg font-bold text-slate-50 tabular-nums">
                {loading && !history ? "…" : fmtBytes(totalBytes)}
              </div>
              <div className="mt-0.5 text-[11px] text-slate-400">
                Est. from Deco rates
              </div>
            </div>

            <div className="rounded-xl border border-sky-500/25 bg-sky-500/10 px-3 py-2.5">
              <div className="flex items-center gap-1 text-[11px] font-medium text-sky-300">
                <ArrowDown className="h-3 w-3" /> Downloaded
              </div>
              <div className="mt-0.5 text-lg font-bold text-slate-50 tabular-nums">
                {loading && !history ? "…" : fmtBytes(history?.totalDownloadBytes ?? 0)}
              </div>
              <div className="mt-0.5 text-[11px] text-slate-400 tabular-nums">
                Avg {fmtKbps(history?.avgDownKbps ?? 0)}
              </div>
            </div>

            <div className="rounded-xl border border-emerald-500/25 bg-emerald-500/10 px-3 py-2.5">
              <div className="flex items-center gap-1 text-[11px] font-medium text-emerald-300">
                <ArrowUp className="h-3 w-3" /> Uploaded
              </div>
              <div className="mt-0.5 text-lg font-bold text-slate-50 tabular-nums">
                {loading && !history ? "…" : fmtBytes(history?.totalUploadBytes ?? 0)}
              </div>
              <div className="mt-0.5 text-[11px] text-slate-400 tabular-nums">
                Avg {fmtKbps(history?.avgUpKbps ?? 0)}
              </div>
            </div>

            <MetricTile
              label={`Online (${rangeLabel})`}
              value={
                loading && !history
                  ? "…"
                  : `${(history?.uptimePercent ?? 0).toFixed(0)}%`
              }
              sub={`Live ${fmtKbps(activeClient.downKbps)} ↓`}
              valueClassName={
                (history?.uptimePercent ?? 0) >= 95
                  ? "text-emerald-300"
                  : "text-slate-100"
              }
            />
          </div>

          {/* Peak Speed & Stability */}
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
            <MetricTile
              label="Peak Download"
              value={fmtKbps(history?.peakDownKbps ?? 0)}
              valueClassName="text-sky-300"
            />
            <MetricTile
              label="Peak Upload"
              value={fmtKbps(history?.peakUpKbps ?? 0)}
              valueClassName="text-emerald-300"
            />
            <MetricTile
              label={`Disconnects (${rangeLabel})`}
              value={`${(history?.disconnectsInRange ?? 0).toFixed(0)}`}
              valueClassName={
                (history?.disconnectsInRange ?? 0) > 5
                  ? "text-amber-300"
                  : "text-slate-100"
              }
            />
            <MetricTile
              label={`Band Switches (${rangeLabel})`}
              value={`${(history?.bandSwitchesInRange ?? 0).toFixed(0)}`}
            />
          </div>

          {/* Bandwidth Over Time Chart */}
          <SparklineChart
            title="Bandwidth Over Time"
            subtitle={`Download & Upload throughput over ${rangeLabel} (Mbps)`}
            series={history?.bandwidthSeries ?? []}
            colors={["#38bdf8", "#34d399"]}
            loading={loading}
            decimals={2}
          />

          {/* Cumulative Data Consumed Chart */}
          <SparklineChart
            title="Cumulative Data Consumption"
            subtitle={`Running data transferred across ${rangeLabel}`}
            series={history?.dataUsageSeries ?? []}
            colors={["#a78bfa", "#38bdf8", "#34d399"]}
            loading={loading}
            decimals={2}
          />
        </div>
      </div>
    </div>
  );
};
