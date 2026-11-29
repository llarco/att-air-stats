import React, { useMemo, useRef, useState } from "react";
import type { MetricSeries } from "../gen/monitoring/v1/monitoring_pb";

const DEFAULT_COLORS = [
  "#38bdf8", // sky-400
  "#34d399", // emerald-400
  "#a78bfa", // violet-400
  "#fbbf24", // amber-400
  "#fb7185", // rose-400
];

interface SparklineChartProps {
  title: string;
  subtitle?: string;
  series: MetricSeries[];
  colors?: string[];
  height?: number;
  loading?: boolean;
  unitOverride?: string;
  decimals?: number;
}

function fmtTimestamp(unixSec: number, spanSec: number): string {
  const d = new Date(unixSec * 1000);
  if (spanSec > 36 * 3600) {
    return d.toLocaleDateString([], { month: "short", day: "numeric" });
  }
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

function fmtVal(val: number, decimals: number): string {
  if (!Number.isFinite(val)) return "—";
  if (Math.abs(val) >= 1000) return val.toFixed(0);
  return val.toFixed(decimals);
}

export const SparklineChart: React.FC<SparklineChartProps> = ({
  title,
  subtitle,
  series,
  colors = DEFAULT_COLORS,
  height = 170,
  loading = false,
  unitOverride,
  decimals = 1,
}) => {
  const svgRef = useRef<SVGSVGElement | null>(null);
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const normalized = useMemo(() => {
    return series
      .map((s, idx) => ({
        id: s.id || String(idx),
        label: s.label || s.id,
        unit: unitOverride ?? s.unit ?? "",
        color: colors[idx % colors.length],
        points: s.points
          .map((p) => ({
            t: Number(p.timestampUnix),
            v: p.value,
          }))
          .filter((p) => Number.isFinite(p.t) && Number.isFinite(p.v)),
      }))
      .filter((s) => s.points.length > 0);
  }, [series, colors, unitOverride]);

  const bounds = useMemo(() => {
    let minT = Infinity;
    let maxT = -Infinity;
    let minV = Infinity;
    let maxV = -Infinity;
    for (const s of normalized) {
      for (const p of s.points) {
        if (p.t < minT) minT = p.t;
        if (p.t > maxT) maxT = p.t;
        if (p.v < minV) minV = p.v;
        if (p.v > maxV) maxV = p.v;
      }
    }
    if (!Number.isFinite(minT) || !Number.isFinite(minV)) {
      return null;
    }
    if (minV === maxV) {
      const pad = Math.abs(minV) * 0.1 || 1;
      minV -= pad;
      maxV += pad;
    } else {
      const pad = (maxV - minV) * 0.08;
      minV = minV >= 0 ? Math.max(0, minV - pad) : minV - pad;
      maxV += pad;
    }
    if (minT === maxT) {
      maxT = minT + 60;
    }
    return { minT, maxT, minV, maxV };
  }, [normalized]);

  const width = 400;
  const padL = 42;
  const padR = 10;
  const padT = 12;
  const padB = 22;
  const innerW = width - padL - padR;
  const innerH = height - padT - padB;

  const primaryPoints = normalized[0]?.points ?? [];

  const handlePointer = (clientX: number) => {
    if (!svgRef.current || !bounds || primaryPoints.length === 0) return;
    const rect = svgRef.current.getBoundingClientRect();
    const relX = ((clientX - rect.left) / rect.width) * width;
    const clampedX = Math.max(padL, Math.min(width - padR, relX));
    const ratio = (clampedX - padL) / innerW;
    const targetT = bounds.minT + ratio * (bounds.maxT - bounds.minT);

    let best = 0;
    let bestDiff = Infinity;
    for (let i = 0; i < primaryPoints.length; i++) {
      const diff = Math.abs(primaryPoints[i].t - targetT);
      if (diff < bestDiff) {
        bestDiff = diff;
        best = i;
      }
    }
    setHoverIdx(best);
  };

  const hoveredTime =
    hoverIdx !== null && primaryPoints[hoverIdx] ? primaryPoints[hoverIdx].t : null;

  const getValueAtTime = (pts: { t: number; v: number }[], targetT: number) => {
    let best = pts[0];
    let bestDiff = Math.abs(pts[0].t - targetT);
    for (let i = 1; i < pts.length; i++) {
      const diff = Math.abs(pts[i].t - targetT);
      if (diff < bestDiff) {
        bestDiff = diff;
        best = pts[i];
      }
    }
    return best;
  };

  const xOf = (t: number) =>
    bounds ? padL + ((t - bounds.minT) / (bounds.maxT - bounds.minT)) * innerW : padL;
  const yOf = (v: number) =>
    bounds ? padT + innerH - ((v - bounds.minV) / (bounds.maxV - bounds.minV)) * innerH : padT;

  return (
    <div className="rounded-2xl border border-slate-800/80 bg-slate-900/65 p-4 backdrop-blur-md">
      <div className="mb-2 flex items-start justify-between gap-2">
        <div>
          <h3 className="text-sm font-semibold text-slate-100">{title}</h3>
          {subtitle && <p className="text-xs text-slate-400">{subtitle}</p>}
        </div>
        {hoveredTime !== null && bounds && (
          <span className="rounded-md bg-slate-800 px-2 py-0.5 text-[11px] font-medium text-sky-300 tabular-nums">
            {fmtTimestamp(hoveredTime, bounds.maxT - bounds.minT)}
          </span>
        )}
      </div>

      {/* Legend */}
      {normalized.length > 0 && (
        <div className="mb-2.5 flex flex-wrap gap-x-4 gap-y-1">
          {normalized.map((s) => {
            const latest = s.points[s.points.length - 1];
            const active = hoveredTime !== null ? getValueAtTime(s.points, hoveredTime) : latest;
            return (
              <div key={s.id} className="flex items-center gap-1.5 text-xs">
                <span
                  className="inline-block h-2 w-2 rounded-full"
                  style={{ backgroundColor: s.color }}
                />
                <span className="text-slate-400">{s.label}</span>
                <span className="font-semibold text-slate-100 tabular-nums">
                  {fmtVal(active.v, decimals)}
                  {s.unit ? ` ${s.unit}` : ""}
                </span>
              </div>
            );
          })}
        </div>
      )}

      {loading && normalized.length === 0 ? (
        <div
          className="flex animate-pulse items-center justify-center rounded-xl bg-slate-800/40 text-xs text-slate-500"
          style={{ height }}
        >
          Loading chart…
        </div>
      ) : !bounds ? (
        <div
          className="flex items-center justify-center rounded-xl bg-slate-800/30 text-xs text-slate-500"
          style={{ height }}
        >
          No data in selected range
        </div>
      ) : (
        <svg
          ref={svgRef}
          viewBox={`0 0 ${width} ${height}`}
          className="w-full touch-pan-y select-none overflow-visible"
          style={{ height }}
          onPointerMove={(e) => handlePointer(e.clientX)}
          onPointerDown={(e) => handlePointer(e.clientX)}
          onPointerLeave={() => setHoverIdx(null)}
        >
          <defs>
            {normalized.map((s) => (
              <linearGradient
                key={`grad-${s.id}`}
                id={`grad-${title.replace(/\W+/g, "")}-${s.id}`}
                x1="0"
                y1="0"
                x2="0"
                y2="1"
              >
                <stop offset="0%" stopColor={s.color} stopOpacity="0.26" />
                <stop offset="100%" stopColor={s.color} stopOpacity="0.0" />
              </linearGradient>
            ))}
          </defs>

          {/* Horizontal grid lines */}
          {[0, 0.5, 1].map((frac) => {
            const y = padT + frac * innerH;
            const val = bounds.maxV - frac * (bounds.maxV - bounds.minV);
            return (
              <g key={frac}>
                <line
                  x1={padL}
                  x2={width - padR}
                  y1={y}
                  y2={y}
                  stroke="#1e293b"
                  strokeDasharray={frac === 1 ? undefined : "3 3"}
                  strokeWidth="1"
                />
                <text
                  x={padL - 6}
                  y={y + 3.5}
                  textAnchor="end"
                  className="fill-slate-500 text-[9.5px] tabular-nums"
                >
                  {fmtVal(val, decimals)}
                </text>
              </g>
            );
          })}

          {/* X-axis start, mid, end labels */}
          {[0, 0.5, 1].map((frac) => {
            const t = bounds.minT + frac * (bounds.maxT - bounds.minT);
            const x = padL + frac * innerW;
            const anchor = frac === 0 ? "start" : frac === 1 ? "end" : "middle";
            return (
              <text
                key={`x-${frac}`}
                x={x}
                y={height - 4}
                textAnchor={anchor}
                className="fill-slate-500 text-[9.5px] tabular-nums"
              >
                {fmtTimestamp(t, bounds.maxT - bounds.minT)}
              </text>
            );
          })}

          {/* Area fills (first 2 series only to avoid muddiness) */}
          {normalized.slice(0, 2).map((s) => {
            if (s.points.length < 2) return null;
            const dLine = s.points
              .map((p, i) => `${i === 0 ? "M" : "L"}${xOf(p.t).toFixed(1)},${yOf(p.v).toFixed(1)}`)
              .join(" ");
            const firstX = xOf(s.points[0].t).toFixed(1);
            const lastX = xOf(s.points[s.points.length - 1].t).toFixed(1);
            const baseY = (padT + innerH).toFixed(1);
            const dArea = `${dLine} L${lastX},${baseY} L${firstX},${baseY} Z`;
            return (
              <path
                key={`area-${s.id}`}
                d={dArea}
                fill={`url(#grad-${title.replace(/\W+/g, "")}-${s.id})`}
              />
            );
          })}

          {/* Series strokes */}
          {normalized.map((s) => {
            if (s.points.length < 2) return null;
            const dLine = s.points
              .map((p, i) => `${i === 0 ? "M" : "L"}${xOf(p.t).toFixed(1)},${yOf(p.v).toFixed(1)}`)
              .join(" ");
            return (
              <path
                key={`line-${s.id}`}
                d={dLine}
                fill="none"
                stroke={s.color}
                strokeWidth="2"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            );
          })}

          {/* Hover crosshair & dots */}
          {hoveredTime !== null && (
            <g>
              <line
                x1={xOf(hoveredTime)}
                x2={xOf(hoveredTime)}
                y1={padT}
                y2={padT + innerH}
                stroke="#64748b"
                strokeDasharray="2 2"
                strokeWidth="1"
              />
              {normalized.map((s) => {
                const pt = getValueAtTime(s.points, hoveredTime);
                return (
                  <circle
                    key={`dot-${s.id}`}
                    cx={xOf(pt.t)}
                    cy={yOf(pt.v)}
                    r="3.5"
                    fill={s.color}
                    stroke="#090d16"
                    strokeWidth="1.5"
                  />
                );
              })}
            </g>
          )}
        </svg>
      )}
    </div>
  );
};
