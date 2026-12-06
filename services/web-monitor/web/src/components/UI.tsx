import React from "react";
import { TrendingUp } from "lucide-react";

export const Card: React.FC<{
  children: React.ReactNode;
  className?: string;
}> = ({ children, className = "" }) => (
  <section
    className={`rounded-2xl border border-slate-800/80 bg-slate-900/65 p-4 shadow-lg shadow-black/20 backdrop-blur-md ${className}`}
  >
    {children}
  </section>
);

export const SectionHeader: React.FC<{
  icon?: React.ReactNode;
  title: string;
  right?: React.ReactNode;
}> = ({ icon, title, right }) => (
  <div className="mb-3 flex items-center justify-between gap-2">
    <div className="flex items-center gap-2">
      {icon && <span className="text-sky-400">{icon}</span>}
      <h2 className="text-sm font-semibold tracking-tight text-slate-100">{title}</h2>
    </div>
    {right}
  </div>
);

export type Tone = "emerald" | "sky" | "amber" | "rose" | "slate";

const TONE_CLASSES: Record<Tone, string> = {
  emerald: "bg-emerald-500/15 text-emerald-300 border-emerald-500/30",
  sky: "bg-sky-500/15 text-sky-300 border-sky-500/30",
  amber: "bg-amber-500/15 text-amber-300 border-amber-500/30",
  rose: "bg-rose-500/15 text-rose-300 border-rose-500/30",
  slate: "bg-slate-800/80 text-slate-300 border-slate-700/70",
};

const DOT_CLASSES: Record<Tone, string> = {
  emerald: "bg-emerald-400",
  sky: "bg-sky-400",
  amber: "bg-amber-400",
  rose: "bg-rose-400",
  slate: "bg-slate-400",
};

export const StatusPill: React.FC<{
  label: string;
  tone?: Tone;
  dot?: boolean;
}> = ({ label, tone = "slate", dot = false }) => (
  <span
    className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-medium ${TONE_CLASSES[tone]}`}
  >
    {dot && <span className={`h-1.5 w-1.5 rounded-full ${DOT_CLASSES[tone]}`} />}
    {label}
  </span>
);

export const MetricTile: React.FC<{
  label: string;
  value: string;
  sub?: string;
  valueClassName?: string;
  onClick?: () => void;
}> = ({ label, value, sub, valueClassName = "text-slate-100", onClick }) => {
  const content = (
    <>
      <div className="flex items-center justify-between gap-1">
        <span className="text-[11px] font-medium text-slate-400">{label}</span>
        {onClick && (
          <TrendingUp className="h-3.5 w-3.5 shrink-0 text-slate-600 transition group-hover:text-sky-400" />
        )}
      </div>
      <div className={`mt-0.5 text-base font-semibold tabular-nums ${valueClassName}`}>
        {value}
      </div>
      {sub && <div className="mt-0.5 text-[11px] text-slate-500">{sub}</div>}
    </>
  );

  if (onClick) {
    return (
      <button
        type="button"
        onClick={onClick}
        className="group w-full cursor-pointer rounded-xl border border-slate-800/70 bg-slate-950/50 px-3 py-2.5 text-left transition hover:border-sky-500/50 hover:bg-slate-900/80 active:scale-[0.98]"
      >
        {content}
      </button>
    );
  }

  return (
    <div className="rounded-xl border border-slate-800/70 bg-slate-950/50 px-3 py-2.5">
      {content}
    </div>
  );
};

export const ProgressBar: React.FC<{
  percent: number;
  label?: string;
  rightText?: string;
  tone?: "auto" | Tone;
}> = ({ percent, label, rightText, tone = "auto" }) => {
  const clamped = Math.max(0, Math.min(100, Number.isFinite(percent) ? percent : 0));
  const resolved: Tone =
    tone !== "auto"
      ? tone
      : clamped >= 85
        ? "rose"
        : clamped >= 70
          ? "amber"
          : "sky";

  const barColors: Record<Tone, string> = {
    emerald: "bg-emerald-400",
    sky: "bg-sky-400",
    amber: "bg-amber-400",
    rose: "bg-rose-400",
    slate: "bg-slate-400",
  };

  return (
    <div>
      {(label || rightText) && (
        <div className="mb-1 flex items-center justify-between text-xs">
          <span className="text-slate-300">{label}</span>
          <span className="font-medium text-slate-200 tabular-nums">{rightText}</span>
        </div>
      )}
      <div className="h-2 w-full overflow-hidden rounded-full bg-slate-800">
        <div
          className={`h-full rounded-full transition-all duration-500 ${barColors[resolved]}`}
          style={{ width: `${clamped}%` }}
        />
      </div>
    </div>
  );
};

export const GaugeRing: React.FC<{
  percent: number;
  label: string;
  sublabel?: string;
  size?: number;
}> = ({ percent, label, sublabel, size = 92 }) => {
  const clamped = Math.max(0, Math.min(100, Number.isFinite(percent) ? percent : 0));
  const stroke = 8;
  const radius = (size - stroke) / 2;
  const circ = 2 * Math.PI * radius;
  const dashOffset = circ * (1 - clamped / 100);
  const strokeColor =
    clamped >= 85 ? "#fb7185" : clamped >= 70 ? "#fbbf24" : "#38bdf8";

  return (
    <div className="flex flex-col items-center">
      <div className="relative flex items-center justify-center" style={{ width: size, height: size }}>
        <svg width={size} height={size} className="-rotate-90">
          <circle
            cx={size / 2}
            cy={size / 2}
            r={radius}
            fill="none"
            stroke="#1e293b"
            strokeWidth={stroke}
          />
          <circle
            cx={size / 2}
            cy={size / 2}
            r={radius}
            fill="none"
            stroke={strokeColor}
            strokeWidth={stroke}
            strokeLinecap="round"
            strokeDasharray={circ}
            strokeDashoffset={dashOffset}
            className="transition-all duration-500"
          />
        </svg>
        <div className="absolute flex flex-col items-center">
          <span className="text-lg font-bold text-slate-100 tabular-nums">
            {clamped.toFixed(0)}%
          </span>
        </div>
      </div>
      <span className="mt-1.5 text-xs font-semibold text-slate-200">{label}</span>
      {sublabel && <span className="text-[11px] text-slate-400">{sublabel}</span>}
    </div>
  );
};

export const ErrorBanner: React.FC<{ message: string; onRetry?: () => void }> = ({
  message,
  onRetry,
}) => (
  <div className="flex items-center justify-between gap-3 rounded-2xl border border-rose-500/30 bg-rose-500/10 px-4 py-3 text-xs text-rose-200">
    <span>{message}</span>
    {onRetry && (
      <button
        onClick={onRetry}
        className="shrink-0 rounded-lg bg-rose-500/20 px-2.5 py-1 font-medium text-rose-100 active:scale-95"
      >
        Retry
      </button>
    )}
  </div>
);
