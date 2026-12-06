import React, { useEffect, useMemo, useState } from "react";
import { Activity, X } from "lucide-react";
import {
  type MetricSeries,
  SeriesCategory,
  TimeRange,
} from "../gen/monitoring/v1/monitoring_pb";
import { monitoringClient } from "../api/client";
import { SparklineChart } from "./SparklineChart";
import { ErrorBanner, MetricTile } from "./UI";

export interface MetricTimelineConfig {
  title: string;
  subtitle: string;
  category: SeriesCategory;
  currentValue: string;
  currentSub?: string;
  decimals?: number;
  splitCharts?: boolean;
  colors?: string[];
  chartSubtitles?: string[];
}

interface MetricTimelineModalProps {
  metric: MetricTimelineConfig;
  initialRange?: TimeRange;
  onClose: () => void;
}

const RANGES: { label: string; value: TimeRange }[] = [
  { label: "1H", value: TimeRange.LAST_1H },
  { label: "6H", value: TimeRange.LAST_6H },
  { label: "24H", value: TimeRange.LAST_24H },
  { label: "7D", value: TimeRange.LAST_7D },
  { label: "30D", value: TimeRange.LAST_30D },
];

function fmtStat(val: number, unit: string, decimals: number): string {
  if (!Number.isFinite(val)) return "—";
  const num = Math.abs(val) >= 1000 ? Math.round(val).toLocaleString() : val.toFixed(decimals);
  return unit ? `${num} ${unit}` : num;
}

export const MetricTimelineModal: React.FC<MetricTimelineModalProps> = ({
  metric,
  initialRange = TimeRange.LAST_6H,
  onClose,
}) => {
  const [range, setRange] = useState<TimeRange>(initialRange);
  const [series, setSeries] = useState<MetricSeries[]>([]);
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
      .getTimeSeries({ range, category: metric.category })
      .then((resp) => {
        if (!cancelled) {
          setSeries(resp.series);
          setLoading(false);
        }
      })
      .catch((err) => {
        if (!cancelled) {
          setError(err instanceof Error ? err.message : "Failed to load metric timeline");
          setLoading(false);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [metric.category, range]);

  const primaryStats = useMemo(() => {
    const primary = series[0];
    if (!primary || primary.points.length === 0) {
      return null;
    }
    const vals = primary.points.map((p) => p.value).filter((v) => Number.isFinite(v));
    if (vals.length === 0) return null;
    let min = Infinity;
    let max = -Infinity;
    let sum = 0;
    for (const v of vals) {
      if (v < min) min = v;
      if (v > max) max = v;
      sum += v;
    }
    return {
      unit: primary.unit || "",
      avg: sum / vals.length,
      min,
      max,
    };
  }, [series]);

  const decimals = metric.decimals ?? 2;
  const rangeLabel = RANGES.find((r) => r.value === range)?.label ?? "6H";
  const colors = metric.colors ?? ["#38bdf8", "#34d399", "#fbbf24", "#a78bfa"];

  return (
    <div
      className="fixed inset-0 z-50 flex items-end justify-center bg-black/75 backdrop-blur-sm sm:items-center sm:p-4"
      onClick={onClose}
    >
      <div
        className="flex max-h-[92dvh] w-full max-w-3xl flex-col overflow-hidden rounded-t-3xl border border-slate-800 bg-[#0b101d] shadow-2xl sm:rounded-3xl"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Header */}
        <div className="flex items-start justify-between gap-3 border-b border-slate-800/80 bg-[#0b101d]/95 px-5 py-4 backdrop-blur-md">
          <div className="min-w-0">
            <div className="flex items-center gap-2">
              <Activity className="h-4 w-4 shrink-0 text-sky-400" />
              <h2 className="truncate text-base font-bold text-slate-50">{metric.title}</h2>
            </div>
            <p className="mt-0.5 text-xs text-slate-400">{metric.subtitle}</p>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close metric timeline"
            className="flex h-8 w-8 shrink-0 items-center justify-center rounded-xl border border-slate-800 bg-slate-900 text-slate-300 active:scale-95"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        {/* Body */}
        <div className="safe-bottom space-y-4 overflow-y-auto px-5 py-4">
          {/* Range Selector */}
          <div className="flex items-center gap-1.5 rounded-2xl border border-slate-800/80 bg-slate-900/80 p-1.5">
            {RANGES.map((r) => (
              <button
                key={r.label}
                type="button"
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

          {/* Summary stats */}
          <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
            <MetricTile
              label="Current"
              value={metric.currentValue}
              sub={metric.currentSub}
              valueClassName="text-sky-300"
            />
            <MetricTile
              label={`Average (${rangeLabel})`}
              value={
                loading && !primaryStats
                  ? "…"
                  : primaryStats
                    ? fmtStat(primaryStats.avg, primaryStats.unit, decimals)
                    : "—"
              }
            />
            <MetricTile
              label={`Peak (${rangeLabel})`}
              value={
                loading && !primaryStats
                  ? "…"
                  : primaryStats
                    ? fmtStat(primaryStats.max, primaryStats.unit, decimals)
                    : "—"
              }
              valueClassName="text-emerald-300"
            />
            <MetricTile
              label={`Min (${rangeLabel})`}
              value={
                loading && !primaryStats
                  ? "…"
                  : primaryStats
                    ? fmtStat(primaryStats.min, primaryStats.unit, decimals)
                    : "—"
              }
            />
          </div>

          {/* Timeline Chart(s) */}
          {metric.splitCharts ? (
            <div className="space-y-4">
              {series.length > 0 ? (
                series.map((s, idx) => (
                  <SparklineChart
                    key={s.id || idx}
                    title={s.label || metric.title}
                    subtitle={
                      metric.chartSubtitles?.[idx] ??
                      (s.unit ? `Timeline over ${rangeLabel} (${s.unit})` : `Timeline over ${rangeLabel}`)
                    }
                    series={[s]}
                    colors={[colors[idx % colors.length]]}
                    height={190}
                    loading={loading}
                    decimals={s.unit === "objs" || s.unit === "blocks" || s.unit === "series" || s.unit === "" ? 0 : decimals}
                  />
                ))
              ) : (
                <SparklineChart
                  title={metric.title}
                  subtitle={`Timeline over ${rangeLabel}`}
                  series={[]}
                  colors={colors}
                  height={210}
                  loading={loading}
                  decimals={decimals}
                />
              )}
            </div>
          ) : (
            <SparklineChart
              title={metric.title}
              subtitle={`Timeline over ${rangeLabel} · drag or hover to inspect`}
              series={series}
              colors={colors}
              height={220}
              loading={loading}
              decimals={decimals}
            />
          )}
        </div>
      </div>
    </div>
  );
};
