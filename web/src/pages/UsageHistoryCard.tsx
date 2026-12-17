import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Card, CardTitle, Spinner } from "../components/ui";
import { formatBytes } from "./StatsPage";

const W = 640;
const H = 140;
const selectClass = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Disk use and traffic by day of an account (RSL-USE-02, ADR-0079). */
export function UsageHistoryCard({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const [days, setDays] = useState(30);
  const q = useQuery({
    queryKey: ["usage-history", accountId, days],
    queryFn: () => unwrap(api.GET("/accounts/{id}/usage-history", { params: { path: { id: accountId }, query: { days } } })),
    retry: false,
  });
  const h = q.data;
  const disk = h?.items.filter((i) => i.disk_bytes != null) ?? [];
  const traffic = h?.items.map((i) => i.web_bytes + i.mail_bytes + i.ftp_bytes) ?? [];
  const total = traffic.reduce((a, b) => a + b, 0);
  const n = Math.max((h?.items.length ?? 1) - 1, 1);
  const x = (i: number) => (i / n) * W;
  const diskMax = Math.max(...disk.map((d) => d.disk_bytes ?? 0), (h?.disk_mb ?? 0) * 1048576, 1) * 1.1;
  const trafficMax = Math.max(...traffic, 1) * 1.1;
  const diskPath = h?.items.map((it, i) => (it.disk_bytes == null ? null : [i, it.disk_bytes] as const)).filter((v) => v != null)
    .map((v, k) => `${k === 0 ? "M" : "L"}${x(v![0]).toFixed(1)},${(H - (v![1] / diskMax) * H).toFixed(1)}`).join(" ") ?? "";
  return (
    <Card id="usage-history" className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <CardTitle>{t("usageHistory.title")}</CardTitle>
        <select className={selectClass} value={days} onChange={(e) => setDays(Number(e.target.value))} aria-label={t("usageHistory.range")}>
          {[30, 90, 365].map((d) => <option key={d} value={d}>{t("usageHistory.days", { count: d })}</option>)}
        </select>
      </div>
      <ErrorAlert error={q.error} />
      {q.isPending && <Spinner />}
      {h && (
        <>
          {disk.length === 0 && <Alert kind="info">{t("usageHistory.noDisk")}</Alert>}
          {disk.length > 0 && (
            <div>
              <div className="mb-1 flex items-baseline justify-between text-sm">
                <span className="font-medium">{t("usageHistory.disk")}</span>
                <span className="text-slate-500">{formatBytes(disk[disk.length - 1]!.disk_bytes ?? 0)}{h.disk_mb != null && ` / ${formatBytes(h.disk_mb * 1048576)}`}</span>
              </div>
              <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" role="img" aria-label={t("usageHistory.disk")}
                className="h-36 w-full rounded-xl border border-slate-200 bg-slate-50 dark:border-slate-700 dark:bg-slate-900">
                {h.disk_mb != null && <line x1="0" x2={W} y1={H - ((h.disk_mb * 1048576) / diskMax) * H} y2={H - ((h.disk_mb * 1048576) / diskMax) * H} stroke="currentColor" strokeDasharray="6 4" className="text-red-400" />}
                <path d={diskPath} fill="none" stroke="#2563eb" strokeWidth="2" vectorEffect="non-scaling-stroke" />
              </svg>
            </div>
          )}
          <div>
            <div className="mb-1 flex items-baseline justify-between text-sm">
              <span className="font-medium">{t("usageHistory.traffic")}</span>
              <span className="text-slate-500">{t("usageHistory.trafficTotal", { total: formatBytes(total) })}{h.bandwidth_mb != null && ` · ${t("usageHistory.perMonth", { limit: formatBytes(h.bandwidth_mb * 1048576) })}`}</span>
            </div>
            <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" role="img" aria-label={t("usageHistory.traffic")}
              className="h-36 w-full rounded-xl border border-slate-200 bg-slate-50 dark:border-slate-700 dark:bg-slate-900">
              {h.items.map((it, i) => {
                const hh = ((it.web_bytes + it.mail_bytes + it.ftp_bytes) / trafficMax) * H;
                return <rect key={it.day} x={x(i) - W / n / 3} y={H - hh} width={Math.max(W / (n + 1) / 1.5, 1)} height={hh} fill="#7c3aed"><title>{`${it.day}: ${formatBytes(it.web_bytes + it.mail_bytes + it.ftp_bytes)}`}</title></rect>;
              })}
            </svg>
          </div>
        </>
      )}
    </Card>
  );
}
