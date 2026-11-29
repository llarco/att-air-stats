import React, { useCallback, useEffect, useState } from "react";
import {
  Activity,
  ExternalLink,
  Gauge,
  RefreshCw,
  Server,
  Wifi,
} from "lucide-react";
import type { GetOverviewResponse } from "./gen/monitoring/v1/monitoring_pb";
import { monitoringClient } from "./api/client";
import { fmtRelativeTime } from "./utils/format";
import { ErrorBanner } from "./components/UI";
import { OverviewView } from "./views/OverviewView";
import { NetworkView } from "./views/NetworkView";
import { DevicesView } from "./views/DevicesView";
import { SystemView } from "./views/SystemView";

type TabId = "overview" | "network" | "devices" | "system";

const TABS: { id: TabId; label: string; icon: React.ComponentType<{ className?: string }> }[] = [
  { id: "overview", label: "Overview", icon: Gauge },
  { id: "network", label: "Network", icon: Activity },
  { id: "devices", label: "Devices", icon: Wifi },
  { id: "system", label: "System", icon: Server },
];

export const App: React.FC = () => {
  const [tab, setTab] = useState<TabId>("overview");
  const [overview, setOverview] = useState<GetOverviewResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [autoRefresh, setAutoRefresh] = useState(true);

  const fetchOverview = useCallback(async (isManual = false) => {
    if (isManual) setRefreshing(true);
    try {
      const resp = await monitoringClient.getOverview({});
      setOverview(resp);
      setError(null);
    } catch (err) {
      setError(
        err instanceof Error
          ? `Failed to reach MonitoringService: ${err.message}`
          : "Failed to reach MonitoringService",
      );
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    fetchOverview(false);
  }, [fetchOverview]);

  useEffect(() => {
    if (!autoRefresh) return;
    const id = window.setInterval(() => {
      if (document.visibilityState === "visible") {
        fetchOverview(false);
      }
    }, 15_000);
    return () => window.clearInterval(id);
  }, [autoRefresh, fetchOverview]);

  const status = overview?.health?.overallStatus ?? "unknown";
  const dotClass =
    status === "healthy"
      ? "bg-emerald-400 shadow-[0_0_8px_#34d399]"
      : status === "degraded"
        ? "bg-amber-400 shadow-[0_0_8px_#fbbf24]"
        : status === "critical"
          ? "bg-rose-500 shadow-[0_0_8px_#f43f5e]"
          : "bg-slate-500";

  const grafanaUrl =
    typeof window !== "undefined"
      ? `${window.location.protocol}//${window.location.hostname}:3000`
      : "http://joshuatree.local:3000";

  return (
    <div className="min-h-dvh bg-[#090d16] text-slate-100">
      {/* Sticky Glass Header */}
      <header className="safe-top sticky top-0 z-30 border-b border-slate-800/80 bg-[#090d16]/85 backdrop-blur-xl">
        <div className="mx-auto flex max-w-5xl items-center justify-between gap-2 px-4 pb-3">
          <div className="flex items-center gap-2.5">
            <span className={`h-2.5 w-2.5 rounded-full ${dotClass}`} />
            <div>
              <h1 className="text-base font-bold tracking-tight text-slate-50">
                Home Monitor
              </h1>
              <p className="text-[11px] text-slate-400">
                {overview
                  ? `Updated ${fmtRelativeTime(overview.timestampUnix)}`
                  : "Connecting…"}
              </p>
            </div>
          </div>

          {/* Desktop Tabs */}
          <nav className="hidden items-center gap-1 rounded-xl border border-slate-800 bg-slate-900/70 p-1 md:flex">
            {TABS.map(({ id, label, icon: Icon }) => (
              <button
                key={id}
                onClick={() => setTab(id)}
                className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-semibold transition ${
                  tab === id
                    ? "bg-sky-500 text-slate-950"
                    : "text-slate-400 hover:text-slate-100"
                }`}
              >
                <Icon className="h-3.5 w-3.5" />
                {label}
              </button>
            ))}
          </nav>

          {/* Header Actions */}
          <div className="flex items-center gap-1.5">
            <button
              onClick={() => setAutoRefresh((v) => !v)}
              className={`rounded-xl border px-2.5 py-1.5 text-[11px] font-semibold transition ${
                autoRefresh
                  ? "border-emerald-500/30 bg-emerald-500/15 text-emerald-300"
                  : "border-slate-700 bg-slate-800/70 text-slate-400"
              }`}
              title="Toggle 15s auto-refresh"
            >
              {autoRefresh ? "LIVE" : "PAUSED"}
            </button>

            <button
              onClick={() => fetchOverview(true)}
              aria-label="Refresh"
              className="flex h-8 w-8 items-center justify-center rounded-xl border border-slate-800 bg-slate-900/80 text-slate-300 active:scale-95"
            >
              <RefreshCw className={`h-4 w-4 ${refreshing ? "animate-spin text-sky-400" : ""}`} />
            </button>

            <a
              href={grafanaUrl}
              target="_blank"
              rel="noreferrer"
              className="hidden items-center gap-1 rounded-xl border border-slate-800 bg-slate-900/80 px-2.5 py-1.5 text-[11px] font-medium text-slate-300 hover:border-slate-700 sm:inline-flex"
            >
              Grafana
              <ExternalLink className="h-3 w-3" />
            </a>
          </div>
        </div>
      </header>

      {/* Main Content */}
      <main className="mx-auto max-w-5xl px-4 pt-4 pb-24 md:pb-10">
        {error && (
          <div className="mb-4">
            <ErrorBanner message={error} onRetry={() => fetchOverview(true)} />
          </div>
        )}

        {loading && !overview ? (
          <div className="space-y-4">
            {[1, 2, 3].map((i) => (
              <div
                key={i}
                className="h-40 animate-pulse rounded-2xl border border-slate-800/70 bg-slate-900/50"
              />
            ))}
          </div>
        ) : (
          <>
            {tab === "overview" && overview && (
              <OverviewView
                data={overview}
                onRefresh={() => fetchOverview(true)}
                onNavigate={setTab}
              />
            )}
            {tab === "network" && <NetworkView overview={overview} />}
            {tab === "devices" && <DevicesView overview={overview} />}
            {tab === "system" && <SystemView overview={overview} />}
          </>
        )}
      </main>

      {/* Mobile Bottom Tab Bar (iPhone safe-area friendly) */}
      <nav className="safe-bottom fixed inset-x-0 bottom-0 z-30 border-t border-slate-800/90 bg-[#0b101d]/90 backdrop-blur-xl md:hidden">
        <div className="mx-auto grid max-w-lg grid-cols-4 px-2 pt-2">
          {TABS.map(({ id, label, icon: Icon }) => {
            const active = tab === id;
            return (
              <button
                key={id}
                onClick={() => setTab(id)}
                className={`flex flex-col items-center gap-1 rounded-xl py-1 text-[11px] font-medium transition ${
                  active ? "text-sky-400" : "text-slate-400"
                }`}
              >
                <Icon className="h-5 w-5" />
                <span>{label}</span>
              </button>
            );
          })}
        </div>
      </nav>
    </div>
  );
};
