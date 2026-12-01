import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Card, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { fmtDateTime } from "../lib/format";

export function bytes(n: number): string {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  let v = n;
  while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
  return `${i === 0 ? v : v.toFixed(1)} ${units[i]}`;
}

function Meter({ used, limitMB, pct }: { used: number | null; limitMB: number | null; pct: number | null }) {
  const { t } = useTranslation();
  if (used === null) return <span className="text-slate-500">{t("usage.unknown")}</span>;
  const tone = pct === null ? "bg-slate-400" : pct >= 100 ? "bg-red-500" : pct >= 80 ? "bg-amber-500" : "bg-emerald-500";
  return (
    <div className="min-w-[10rem]">
      <div className="flex justify-between gap-2 text-xs">
        <span>{bytes(used)} {limitMB !== null && <span className="text-slate-500">/ {bytes(limitMB * 1024 * 1024)}</span>}</span>
        <span className={cn("font-medium", pct !== null && pct >= 100 && "text-red-600 dark:text-red-400")}>{pct === null ? t("usage.noLimit") : `${pct}%`}</span>
      </div>
      {pct !== null && <div className="mt-1 h-1.5 rounded bg-slate-200 dark:bg-slate-800"><div className={cn("h-1.5 rounded", tone)} style={{ width: `${Math.min(pct, 100)}%` }} /></div>}
    </div>
  );
}

/** Accounts by disk and this month's traffic, fullest first (RSL-ACC-08). */
export function UsagePage() {
  const { t } = useTranslation();
  const [min, setMin] = useState(100);
  const q = useQuery({ queryKey: ["accounts", "usage", min], queryFn: () => unwrap(api.GET("/accounts/usage", { params: { query: { min } } })) });
  const items = q.data?.items ?? [];
  const measured = items.find((r) => r.disk_measured_at)?.disk_measured_at;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("usage.title")}</h1>
      <div className="flex flex-wrap gap-2" role="radiogroup" aria-label={t("usage.show")}>
        {[[100, "usage.over"], [80, "usage.near"], [0, "usage.all"]].map(([v, k]) => (
          <button key={v} type="button" role="radio" aria-checked={min === v} onClick={() => setMin(v as number)}
            className={cn("rounded-full border px-3 py-1 text-sm", min === v ? "border-sky-600 bg-sky-600 text-white" : "border-slate-300 dark:border-slate-700")}>{t(k as string)}</button>
        ))}
      </div>
      <p className="text-sm text-slate-500">
        {t("usage.help")}{measured && ` ${t("usage.measured", { at: fmtDateTime(measured) })}`}
      </p>
      <ErrorAlert error={q.error} />
      {q.isPending ? <Spinner /> : (
        <Card className="overflow-x-auto p-0">
          <table className="w-full text-left text-sm">
            <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
              <tr>{["usage.account", "usage.disk", "usage.traffic"].map((k) => <th key={k} className="px-3 py-2 font-medium">{t(k)}</th>)}</tr>
            </thead>
            <tbody>
              {items.map((r) => (
                <tr key={r.id} className="border-t border-slate-100 dark:border-slate-800">
                  <td className="px-3 py-2">
                    <Link to="/accounts/$accountId" params={{ accountId: r.id }} className="font-medium text-sky-700 hover:underline dark:text-sky-400">{r.username}</Link>
                    <div className="text-xs text-slate-500">{r.domain}{r.status !== "active" && ` · ${r.status}`}</div>
                  </td>
                  <td className="px-3 py-2"><Meter used={r.disk_bytes} limitMB={r.disk_mb} pct={r.disk_share} /></td>
                  <td className="px-3 py-2"><Meter used={r.bandwidth_bytes} limitMB={r.bandwidth_mb} pct={r.bandwidth_share} /></td>
                </tr>
              ))}
              {items.length === 0 && <tr><td colSpan={3} className="px-3 py-6 text-center text-slate-500">{t(min >= 100 ? "usage.noneOver" : "usage.none")}</td></tr>}
            </tbody>
          </table>
        </Card>
      )}
    </div>
  );
}
