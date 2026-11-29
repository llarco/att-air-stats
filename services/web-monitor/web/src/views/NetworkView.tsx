import React, { useEffect, useState } from "react";
import { Activity, AlertCircle } from "lucide-react";
import {
  type GetOverviewResponse,
  type MetricSeries,
  SeriesCategory,
  TimeRange,
} from "../gen/monitoring/v1/monitoring_pb";
import { monitoringClient } from "../api/client";
import { SparklineChart } from "../components/SparklineChart";
import { Card, MetricTile, SectionHeader } from "../components/UI";

interface NetworkViewProps {
  overview: GetOverviewResponse | null;
}

const RANGES: { label: string; value: TimeRange }[] = [
  { label: "1H", value: TimeRange.LAST_1H },
  { label: "6H", value: TimeRange.LAST_6H },
  { label: "24H", value: TimeRange.LAST_24H },
  { label: "7D", value: TimeRange.LAST_7D },
  { label: "30D", value: TimeRange.LAST_30D },
];

type SeriesMap = Partial<Record<SeriesCategory, MetricSeries[]>>;

export const NetworkView: React.FC<NetworkViewProps> = ({ overview }) => {
  const [range, setRange] = useState<TimeRange>(TimeRange.LAST_6H);
  const [charts, setCharts] = useState<SeriesMap>({});
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    const categories: SeriesCategory[] = [
      SeriesCategory.SPEEDTEST,
      SeriesCategory.CELLULAR,
      SeriesCategory.THROUGHPUT,
      SeriesCategory.LATENCY,
      SeriesCategory.BACKHAUL_TRAFFIC,
      SeriesCategory.BACKHAUL_TOTAL_CAPACITY,
      SeriesCategory.BACKHAUL_LINK,
      SeriesCategory.DROPS,
      SeriesCategory.WIFI_CHURN,
      SeriesCategory.DECO_RESOURCES,
    ];

    Promise.all(
      categories.map(async (category) => {
        try {
          const resp = await monitoringClient.getTimeSeries({ range, category });
          return [category, resp.series] as const;
        } catch {
          return [category, [] as MetricSeries[]] as const;
        }
      }),
    ).then((entries) => {
      if (cancelled) return;
      const next: SeriesMap = {};
      for (const [cat, ser] of entries) {
        next[cat] = ser;
      }
      setCharts(next);
      setLoading(false);
    });

    return () => {
      cancelled = true;
    };
  }, [range]);

  const nh = overview?.networkHealth;

  return (
    <div className="space-y-4">
      {/* Range Picker */}
      <div className="flex items-center justify-between gap-2 rounded-2xl border border-slate-800/80 bg-slate-900/80 p-1.5 backdrop-blur-md">
        {RANGES.map((r) => {
          const active = r.value === range;
          return (
            <button
              key={r.label}
              onClick={() => setRange(r.value)}
              className={`flex-1 rounded-xl py-2 text-xs font-semibold transition ${
                active
                  ? "bg-sky-500 text-slate-950 shadow-sm shadow-sky-500/30"
                  : "text-slate-400 hover:text-slate-200"
              }`}
            >
              {r.label}
            </button>
          );
        })}
      </div>

      {/* Charts Grid */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <SparklineChart
          title="Speedtest Throughput"
          subtitle="Native Ookla measurements (Mbps)"
          series={charts[SeriesCategory.SPEEDTEST] ?? []}
          colors={["#38bdf8", "#34d399"]}
          loading={loading}
          decimals={0}
        />

        <SparklineChart
          title="LAN vs WAN Latency"
          subtitle="Active TCP probes (ms)"
          series={charts[SeriesCategory.LATENCY] ?? []}
          colors={["#34d399", "#38bdf8", "#fbbf24"]}
          loading={loading}
          decimals={1}
        />

        <SparklineChart
          title="Node-to-Node Backhaul Traffic"
          subtitle="Live satellite traffic traversing wireless backhaul (Mbps)"
          series={charts[SeriesCategory.BACKHAUL_TRAFFIC] ?? []}
          colors={["#a78bfa", "#38bdf8", "#34d399"]}
          loading={loading}
          decimals={1}
        />

        <SparklineChart
          title="Total Backhaul Capacity"
          subtitle="Aggregate RX + TX PHY capacity across 5 GHz & 6 GHz (Mbps)"
          series={charts[SeriesCategory.BACKHAUL_TOTAL_CAPACITY] ?? []}
          colors={["#a78bfa", "#34d399", "#38bdf8"]}
          loading={loading}
          decimals={0}
        />

        <SparklineChart
          title="Mesh Backhaul Link Capacity"
          subtitle="Deco 6 GHz & 5 GHz MLO PHY link rates (Mbps)"
          series={charts[SeriesCategory.BACKHAUL_LINK] ?? []}
          colors={["#34d399", "#38bdf8", "#a78bfa", "#fbbf24"]}
          loading={loading}
          decimals={0}
        />

        <SparklineChart
          title="AT&T 5G Cellular Signal"
          subtitle="RSRP (dBm), SINR (dB), RSRQ (dB)"
          series={charts[SeriesCategory.CELLULAR] ?? []}
          colors={["#a78bfa", "#34d399", "#38bdf8"]}
          loading={loading}
          decimals={1}
        />

        <SparklineChart
          title="AT&T Broadband Throughput"
          subtitle="Gateway RX / TX rate (Mbps)"
          series={charts[SeriesCategory.THROUGHPUT] ?? []}
          colors={["#38bdf8", "#34d399"]}
          loading={loading}
          decimals={1}
        />

        <SparklineChart
          title="Wi-Fi & DHCP Syslog Churn"
          subtitle="Deco syslog events per minute"
          series={charts[SeriesCategory.WIFI_CHURN] ?? []}
          colors={["#fb7185", "#38bdf8", "#fbbf24", "#a78bfa"]}
          loading={loading}
          decimals={2}
        />

        <SparklineChart
          title="AT&T Packet Drops & Errors"
          subtitle="Gateway TX/RX drops & errors (/s)"
          series={charts[SeriesCategory.DROPS] ?? []}
          colors={["#fb7185", "#fbbf24", "#a78bfa"]}
          loading={loading}
          decimals={2}
        />

        <SparklineChart
          title="Deco Router CPU & Memory"
          subtitle="Primary Deco BE63 utilization (%)"
          series={charts[SeriesCategory.DECO_RESOURCES] ?? []}
          colors={["#38bdf8", "#a78bfa"]}
          loading={loading}
          decimals={0}
        />
      </div>

      {/* 1-Hour Stability Breakdown */}
      {nh && (
        <Card>
          <SectionHeader
            icon={<Activity className="h-4 w-4" />}
            title="1-Hour Wi-Fi & DHCP Stability"
          />
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
            <MetricTile
              label="Wi-Fi Disc (1h)"
              value={nh.wifiDisconnects1h.toFixed(0)}
              valueClassName={nh.wifiDisconnects1h > 20 ? "text-amber-300" : "text-slate-100"}
            />
            <MetricTile label="Assoc / min" value={nh.wifiAssocPerMin.toFixed(2)} />
            <MetricTile label="DHCP ACKs / min" value={nh.dhcpAcksPerMin.toFixed(2)} />
            <MetricTile
              label="WAN Warn / min"
              value={nh.wanWarningsPerMin.toFixed(2)}
              valueClassName={nh.wanWarningsPerMin > 0.1 ? "text-amber-300" : "text-emerald-300"}
            />
          </div>

          {(nh.topDisconnects1h.length > 0 || nh.topBandSwitches1h.length > 0) && (
            <div className="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-2">
              {nh.topDisconnects1h.length > 0 && (
                <div className="rounded-xl border border-slate-800/70 bg-slate-950/50 p-3">
                  <div className="mb-2 flex items-center gap-1.5 text-xs font-semibold text-amber-300">
                    <AlertCircle className="h-3.5 w-3.5" /> Top Disconnects (1h)
                  </div>
                  <div className="space-y-1.5">
                    {nh.topDisconnects1h.map((c) => (
                      <div key={c.mac} className="flex items-center justify-between text-xs">
                        <span className="truncate pr-2 text-slate-200">{c.name || c.mac}</span>
                        <span className="shrink-0 font-semibold text-amber-300 tabular-nums">
                          {c.count1h.toFixed(0)}×
                        </span>
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {nh.topBandSwitches1h.length > 0 && (
                <div className="rounded-xl border border-slate-800/70 bg-slate-950/50 p-3">
                  <div className="mb-2 flex items-center gap-1.5 text-xs font-semibold text-sky-300">
                    <AlertCircle className="h-3.5 w-3.5" /> Top Band Switches (1h)
                  </div>
                  <div className="space-y-1.5">
                    {nh.topBandSwitches1h.map((c) => (
                      <div key={c.mac} className="flex items-center justify-between text-xs">
                        <span className="truncate pr-2 text-slate-200">{c.name || c.mac}</span>
                        <span className="shrink-0 font-semibold text-sky-300 tabular-nums">
                          {c.count1h.toFixed(0)}×
                        </span>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </div>
          )}
        </Card>
      )}
    </div>
  );
};
