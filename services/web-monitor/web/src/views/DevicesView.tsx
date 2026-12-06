import React, { useEffect, useMemo, useState } from "react";
import {
  ArrowDown,
  ArrowUp,
  ChevronRight,
  Laptop,
  Router,
  Search,
  Signal,
  Smartphone,
  Wifi,
} from "lucide-react";
import type {
  ConnectedClient,
  GetOverviewResponse,
} from "../gen/monitoring/v1/monitoring_pb";
import { monitoringClient } from "../api/client";
import { fmtBytes, fmtKbps } from "../utils/format";
import { ClientDetailModal } from "../components/ClientDetailModal";
import { Card, ProgressBar, SectionHeader, StatusPill, type Tone } from "../components/UI";

interface DevicesViewProps {
  overview: GetOverviewResponse | null;
}

function prettyBand(raw: string): string {
  const b = raw.toLowerCase();
  if (b === "band6" || b === "6g") return "6 GHz";
  if (b === "band5" || b === "5g") return "5 GHz";
  if (b === "band2_4" || b === "2.4g" || b === "band2") return "2.4 GHz";
  if (b === "wired") return "Wired";
  return raw || "Unknown";
}

function bandTone(raw: string): Tone {
  const b = raw.toLowerCase();
  if (b.includes("6")) return "emerald";
  if (b.includes("5")) return "sky";
  if (b.includes("wired")) return "slate";
  return "amber";
}

type SortMode = "data24h" | "live" | "name";

export const DevicesView: React.FC<DevicesViewProps> = ({ overview }) => {
  const [bandFilter, setBandFilter] = useState<string>("all");
  const [search, setSearch] = useState<string>("");
  const [sortMode, setSortMode] = useState<SortMode>("data24h");
  const [selectedClient, setSelectedClient] = useState<ConnectedClient | null>(null);
  const [clients, setClients] = useState<ConnectedClient[]>([]);
  const [loading, setLoading] = useState<boolean>(true);
  const [showOffline, setShowOffline] = useState<boolean>(false);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    const timer = window.setTimeout(() => {
      monitoringClient
        .getClients({
          bandFilter: bandFilter === "all" ? "" : bandFilter,
          search: search.trim(),
        })
        .then((resp) => {
          if (!cancelled) {
            setClients(resp.clients);
            setLoading(false);
          }
        })
        .catch(() => {
          if (!cancelled) setLoading(false);
        });
    }, search ? 150 : 0);

    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [bandFilter, search]);

  const nodes = overview?.deco?.nodes ?? [];
  const bands = useMemo(() => {
    const list = overview?.deco?.clientsByBand ?? [];
    return [{ band: "all", count: overview?.deco?.clientsOnline ?? 0 }, ...list];
  }, [overview]);

  const visibleClients = useMemo(() => {
    const filtered = showOffline ? [...clients] : clients.filter((c) => c.online);
    filtered.sort((a, b) => {
      if (sortMode === "data24h") {
        const aTot = a.downBytes24h + a.upBytes24h;
        const bTot = b.downBytes24h + b.upBytes24h;
        return bTot - aTot || (b.downKbps + b.upKbps) - (a.downKbps + a.upKbps);
      }
      if (sortMode === "name") {
        return (a.name || a.mac).localeCompare(b.name || b.mac);
      }
      // "live"
      return (
        Number(b.online) - Number(a.online) ||
        (b.downKbps + b.upKbps) - (a.downKbps + a.upKbps)
      );
    });
    return filtered;
  }, [clients, showOffline, sortMode]);

  return (
    <div className="space-y-4">
      {/* Deco Mesh Nodes */}
      <Card>
        <SectionHeader
          icon={<Router className="h-4 w-4" />}
          title={`Deco Mesh Nodes (${nodes.length})`}
          right={
            <StatusPill
              label={overview?.deco?.wanOnline ? "WAN Up" : "WAN Down"}
              tone={overview?.deco?.wanOnline ? "emerald" : "rose"}
              dot
            />
          }
        />

        <div className="space-y-3">
          {nodes.map((node) => (
            <div
              key={node.mac || node.name}
              className="rounded-xl border border-slate-800/80 bg-slate-950/55 p-3.5"
            >
              <div className="flex items-start justify-between gap-2">
                <div>
                  <div className="flex items-center gap-2">
                    <span
                      className={`h-2 w-2 rounded-full ${
                        node.online ? "bg-emerald-400" : "bg-rose-500"
                      }`}
                    />
                    <span className="text-sm font-semibold text-slate-100">{node.name}</span>
                    <StatusPill
                      label={node.role === "master" ? "Main" : "Satellite"}
                      tone={node.role === "master" ? "sky" : "slate"}
                    />
                  </div>
                  <div className="mt-1 text-xs text-slate-400">
                    {node.model || "Deco BE63"} · {node.ip}
                    {node.clientsOnline > 0 ? ` · ${node.clientsOnline} clients` : ""}
                    {node.firmware ? ` · fw ${node.firmware}` : ""}
                  </div>
                </div>
                <div className="shrink-0 text-right text-[11px] tabular-nums">
                  <div className="font-semibold text-slate-200">
                    ↓{node.trafficDownMbps.toFixed(1)} / ↑{node.trafficUpMbps.toFixed(1)} Mbps
                  </div>
                  {node.connection && (
                    <div className="text-slate-400">{node.connection}</div>
                  )}
                </div>
              </div>

              {/* Wireless Backhaul Links & Utilization for Satellites */}
              {node.backhaul.length > 0 && (
                <div className="mt-3 space-y-2.5">
                  <ProgressBar
                    label="Backhaul Utilization"
                    percent={node.backhaulUtilPercent}
                    rightText={`${(node.trafficDownMbps + node.trafficUpMbps).toFixed(1)} Mbps (${node.backhaulUtilPercent.toFixed(2)}%)`}
                    tone={node.backhaulUtilPercent >= 40 ? "amber" : "emerald"}
                  />
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    {node.backhaul.map((bh) => (
                      <div
                        key={bh.band}
                        className="flex items-center justify-between rounded-lg border border-slate-800/70 bg-slate-900/60 px-3 py-2 text-xs"
                      >
                        <div className="flex items-center gap-1.5">
                          <Signal className="h-3.5 w-3.5 text-sky-400" />
                          <span className="font-medium text-slate-200">
                            {prettyBand(bh.band)} Backhaul
                          </span>
                        </div>
                        <div className="text-right tabular-nums">
                          <div className="font-semibold text-slate-100">
                            ↓{bh.rxMbps.toFixed(0)} / ↑{bh.txMbps.toFixed(0)} Mbps
                          </div>
                          <div className="text-[11px] text-slate-400">
                            {bh.signalDbm ? `${bh.signalDbm.toFixed(0)} dBm` : "MLO active"}
                          </div>
                        </div>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </div>
          ))}
          {nodes.length === 0 && (
            <div className="py-4 text-center text-xs text-slate-500">
              No Deco mesh nodes reported yet.
            </div>
          )}
        </div>
      </Card>

      {/* Connected Clients */}
      <Card>
        <SectionHeader
          icon={<Wifi className="h-4 w-4" />}
          title={`Clients (${visibleClients.length})`}
          right={
            <button
              onClick={() => setShowOffline((v) => !v)}
              className={`rounded-lg border px-2.5 py-1 text-[11px] font-medium transition ${
                showOffline
                  ? "border-sky-500/40 bg-sky-500/15 text-sky-300"
                  : "border-slate-700/70 bg-slate-800/60 text-slate-400"
              }`}
            >
              {showOffline ? "Showing Offline" : "Online Only"}
            </button>
          }
        />

        {/* Search Input */}
        <div className="relative mb-3">
          <Search className="pointer-events-none absolute top-1/2 left-3 h-4 w-4 -translate-y-1/2 text-slate-500" />
          <input
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search name, IP, or MAC…"
            className="w-full rounded-xl border border-slate-800 bg-slate-950/70 py-2.5 pr-3 pl-9 text-sm text-slate-100 placeholder-slate-500 outline-none focus:border-sky-500/60"
          />
        </div>

        {/* Band Filter Chips + Sort Control */}
        <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
          <div className="no-scrollbar flex gap-1.5 overflow-x-auto pb-0.5">
            {bands.map((b) => {
              const active = bandFilter === b.band;
              return (
                <button
                  key={b.band}
                  onClick={() => setBandFilter(b.band)}
                  className={`shrink-0 rounded-full border px-3 py-1 text-xs font-medium transition ${
                    active
                      ? "border-sky-400 bg-sky-500 text-slate-950"
                      : "border-slate-800 bg-slate-950/60 text-slate-300"
                  }`}
                >
                  {b.band === "all" ? "All" : prettyBand(b.band)} ({b.count})
                </button>
              );
            })}
          </div>

          <div className="flex items-center gap-1 rounded-xl border border-slate-800 bg-slate-950/70 p-0.5 text-[11px]">
            {(
              [
                ["data24h", "24h Data"],
                ["live", "Live"],
                ["name", "Name"],
              ] as const
            ).map(([id, label]) => (
              <button
                key={id}
                onClick={() => setSortMode(id)}
                className={`rounded-lg px-2 py-1 font-medium transition ${
                  sortMode === id
                    ? "bg-slate-800 text-sky-300"
                    : "text-slate-400 hover:text-slate-200"
                }`}
              >
                {label}
              </button>
            ))}
          </div>
        </div>

        {/* Client Rows (Tap any device for detailed bandwidth & data charts) */}
        {loading && visibleClients.length === 0 ? (
          <div className="py-8 text-center text-xs text-slate-500">Loading clients…</div>
        ) : visibleClients.length === 0 ? (
          <div className="py-8 text-center text-xs text-slate-500">
            No matching clients found.
          </div>
        ) : (
          <div className="divide-y divide-slate-800/70">
            {visibleClients.map((c) => {
              const isPhone =
                c.clientType.toLowerCase().includes("phone") ||
                c.name.toLowerCase().includes("iphone");
              const total24h = c.downBytes24h + c.upBytes24h;
              return (
                <button
                  key={c.mac}
                  type="button"
                  onClick={() => setSelectedClient(c)}
                  className="-mx-2 flex w-[calc(100%+1rem)] items-center justify-between gap-2 rounded-xl px-2 py-2.5 text-left transition first:pt-1.5 last:pb-1.5 hover:bg-slate-800/40 active:bg-slate-800/60"
                >
                  <div className="flex min-w-0 items-center gap-2.5">
                    <div
                      className={`flex h-8 w-8 shrink-0 items-center justify-center rounded-xl border ${
                        c.online
                          ? "border-slate-700/80 bg-slate-800/70 text-sky-300"
                          : "border-slate-800 bg-slate-900/50 text-slate-600"
                      }`}
                    >
                      {isPhone ? (
                        <Smartphone className="h-4 w-4" />
                      ) : (
                        <Laptop className="h-4 w-4" />
                      )}
                    </div>
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5">
                        <span className="truncate text-sm font-medium text-slate-100">
                          {c.name || c.mac}
                        </span>
                        {!c.online && <StatusPill label="Offline" tone="slate" />}
                      </div>
                      <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px] text-slate-400">
                        <span className="tabular-nums">{c.ip || c.mac}</span>
                        {c.connection && (
                          <StatusPill
                            label={prettyBand(c.connection)}
                            tone={bandTone(c.connection)}
                          />
                        )}
                        {total24h > 0 && (
                          <span className="font-medium text-violet-300 tabular-nums">
                            {fmtBytes(total24h)} / 24h
                          </span>
                        )}
                        {c.disconnects1h > 0 && (
                          <StatusPill
                            label={`${c.disconnects1h.toFixed(0)} disc`}
                            tone="amber"
                          />
                        )}
                        {c.bandSwitches1h > 0 && (
                          <StatusPill
                            label={`${c.bandSwitches1h.toFixed(0)} roam`}
                            tone="sky"
                          />
                        )}
                      </div>
                    </div>
                  </div>

                  {/* Live Down / Up + Drill-in Chevron */}
                  <div className="flex shrink-0 items-center gap-1.5">
                    <div className="text-right text-[11px] tabular-nums">
                      <div className="flex items-center justify-end gap-0.5 font-semibold text-slate-200">
                        <ArrowDown className="h-3 w-3 text-sky-400" />
                        {fmtKbps(c.downKbps)}
                      </div>
                      <div className="flex items-center justify-end gap-0.5 text-slate-400">
                        <ArrowUp className="h-3 w-3 text-emerald-400" />
                        {fmtKbps(c.upKbps)}
                      </div>
                    </div>
                    <ChevronRight className="h-4 w-4 text-slate-600" />
                  </div>
                </button>
              );
            })}
          </div>
        )}
      </Card>

      {selectedClient && (
        <ClientDetailModal
          client={selectedClient}
          prettyBand={prettyBand}
          bandTone={bandTone}
          onClose={() => setSelectedClient(null)}
        />
      )}
    </div>
  );
};
