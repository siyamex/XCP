import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Spinner } from "../components/ui";
import { formatBytes } from "./StatsPage";
import { UsageHistoryCard } from "./UsageHistoryCard";

type Series = components["schemas"]["ResourceSeries"];
type Point = components["schemas"]["ResourcePoint"];
type Overview = components["schemas"]["ResourceOverview"];

const selectClass = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Resource use per account (ADM-SVC-06, USR-DASH-09, ADR-0073). */
export function ResourcesPage() {
  const { t } = useTranslation();
  const me = useMe();
  if (me.isPending) return <Spinner />;
  const admin = me.data?.role === "admin";
  const id = me.data?.account_id;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("resources.title")}</h1>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t(admin ? "resources.introAdmin" : "resources.intro")}</p>
      {admin ? <ServerResources /> : id ? <><AccountResources accountId={id} /><UsageHistoryCard accountId={id} /></> : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

const W = 640;
const H = 140;

/** A line chart of one value over time, with the package's limit as a dashed line. */
function Chart({ points, value, limit, format, color, title }: {
  points: Point[]; value: (p: Point) => number; limit?: number | null; format: (v: number) => string; color: string; title: string;
}) {
  const vals = points.map(value).filter((v) => v >= 0);
  if (vals.length === 0) return null;
  const max = Math.max(...vals, limit ?? 0, 1e-9) * 1.1;
  const t0 = points[0]!.at;
  const span = Math.max(points[points.length - 1]!.at - t0, 1);
  const x = (at: number) => ((at - t0) / span) * W;
  const y = (v: number) => H - (Math.min(v, max) / max) * H;
  // A gap (no value) breaks the line instead of drawing to zero.
  let d = "";
  let pen = false;
  for (const p of points) {
    const v = value(p);
    if (v < 0) { pen = false; continue; }
    d += `${pen ? "L" : "M"}${x(p.at).toFixed(1)},${y(v).toFixed(1)} `;
    pen = true;
  }
  const last = [...points].reverse().map(value).find((v) => v >= 0) ?? 0;
  const hits = points.filter((p) => p.hits > 0);
  return (
    <div>
      <div className="mb-1 flex items-baseline justify-between text-sm">
        <span className="font-medium">{title}</span>
        <span className="text-slate-500">{format(last)}{limit != null && ` / ${format(limit)}`}</span>
      </div>
      <svg viewBox={`0 0 ${W} ${H}`} className="h-36 w-full rounded-xl border border-slate-200 bg-slate-50 dark:border-slate-700 dark:bg-slate-900" role="img" aria-label={title} preserveAspectRatio="none">
        {limit != null && <line x1="0" x2={W} y1={y(limit)} y2={y(limit)} stroke="currentColor" strokeDasharray="6 4" className="text-red-400" />}
        <path d={d} fill="none" stroke={color} strokeWidth="2" vectorEffect="non-scaling-stroke" />
        {hits.map((p) => <line key={p.at} x1={x(p.at)} x2={x(p.at)} y1="0" y2={H} stroke="currentColor" className="text-red-500/50" />)}
      </svg>
    </div>
  );
}

function AccountResources({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const [range, setRange] = useState<"hour" | "day" | "week">("day");
  const q = useQuery({
    queryKey: ["resources", accountId, range],
    queryFn: () => unwrap(api.GET("/accounts/{id}/resources", { params: { path: { id: accountId }, query: { range } } })),
    refetchInterval: 60_000,
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const s: Series = q.data;
  const pct = (v: number) => `${v.toFixed(v < 10 ? 1 : 0)} %`;
  const rate = (v: number) => `${formatBytes(v)}/s`;
  return (
    <Card className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <CardTitle>{t("resources.use")}</CardTitle>
        <select id="resources-range" className={selectClass} value={range} onChange={(e) => setRange(e.target.value as typeof range)} aria-label={t("resources.range")}>
          {(["hour", "day", "week"] as const).map((r) => <option key={r} value={r}>{t(`resources.ranges.${r}`)}</option>)}
        </select>
      </div>
      {s.points.length === 0 ? <Alert kind="info">{t("resources.none")}</Alert> : (
        <>
          {!s.measured.cpu && !s.measured.memory && <Alert kind="info">{t("resources.notMeasured")}</Alert>}
          {s.measured.cpu && <Chart title={t("resources.cpu")} points={s.points} value={(p) => p.cpu_percent} limit={s.limits.cpu_percent} format={pct} color="#2563eb" />}
          {s.measured.memory && <Chart title={t("resources.memory")} points={s.points} value={(p) => p.mem_bytes} limit={s.limits.memory_mb != null ? s.limits.memory_mb * 1048576 : null} format={formatBytes} color="#7c3aed" />}
          {s.measured.pids && <Chart title={t("resources.processes")} points={s.points} value={(p) => p.pids} limit={s.limits.processes} format={(v) => String(Math.round(v))} color="#0d9488" />}
          {s.measured.io && <Chart title={t("resources.diskRead")} points={s.points} value={(p) => p.read_bps} format={rate} color="#d97706" />}
          {s.measured.io && <Chart title={t("resources.diskWrite")} points={s.points} value={(p) => p.write_bps} limit={s.limits.io_mbps != null ? s.limits.io_mbps * 1048576 : null} format={rate} color="#db2777" />}
          {s.measured.throttle && s.points.some((p) => p.throttled_percent > 0) && <Chart title={t("resources.throttled")} points={s.points} value={(p) => p.throttled_percent} format={pct} color="#dc2626" />}
          <dl className="grid grid-cols-2 gap-3 text-sm sm:grid-cols-4">
            <div><dt className="text-slate-500">{t("resources.cpuTime")}</dt><dd className="font-semibold">{Math.round(s.totals.cpu_seconds)} s</dd></div>
            <div><dt className="text-slate-500">{t("resources.memoryPeak")}</dt><dd className="font-semibold">{s.totals.mem_peak_bytes >= 0 ? formatBytes(s.totals.mem_peak_bytes) : "–"}</dd></div>
            <div><dt className="text-slate-500">{t("resources.processesPeak")}</dt><dd className="font-semibold">{s.totals.pids_peak >= 0 ? s.totals.pids_peak : "–"}</dd></div>
            <div><dt className="text-slate-500">{t("resources.limitHits")}</dt><dd className={`font-semibold ${s.totals.hits > 0 ? "text-red-600 dark:text-red-400" : ""}`}>{s.totals.hits}</dd></div>
          </dl>
          {s.totals.hits > 0 && <Alert kind="error">{t("resources.hitsHint")}</Alert>}
          <p className="text-xs text-slate-500">{t("resources.footnote")}</p>
        </>
      )}
    </Card>
  );
}

function ServerResources() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [minutes, setMinutes] = useState(60);
  const key = ["server-resources", minutes];
  const q = useQuery({
    queryKey: key,
    queryFn: () => unwrap(api.GET("/server/resources", { params: { query: { minutes } } })),
    refetchInterval: 60_000,
  });
  const sample = useMutation({
    mutationFn: () => unwrap(api.POST("/server/resources/sample")),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["server-resources"] }),
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const o: Overview = q.data;
  return (
    <Card className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <CardTitle>{t("resources.busiest")}</CardTitle>
        <div className="flex items-center gap-2">
          <select id="resources-minutes" className={selectClass} value={minutes} onChange={(e) => setMinutes(Number(e.target.value))} aria-label={t("resources.range")}>
            {[[60, "hour"], [360, "sixHours"], [1440, "day"], [10080, "week"]].map(([m, k]) => <option key={m} value={m}>{t(`resources.periods.${k}`)}</option>)}
          </select>
          <Button disabled={sample.isPending} onClick={() => sample.mutate()}>{t("resources.sampleNow")}</Button>
        </div>
      </div>
      <ErrorAlert error={sample.error} />
      {!o.available ? <Alert kind="info">{t("resources.noSamplesAdmin")}</Alert> : (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="text-xs uppercase text-slate-500">
              <tr>
                <th className="py-2 pr-3">{t("resources.account")}</th>
                <th className="pr-3">{t("resources.cpu")}</th>
                <th className="pr-3">{t("resources.memoryPeak")}</th>
                <th className="pr-3">{t("resources.processesPeak")}</th>
                <th className="pr-3">{t("resources.diskRead")}</th>
                <th className="pr-3">{t("resources.diskWrite")}</th>
                <th>{t("resources.limitHits")}</th>
              </tr>
            </thead>
            <tbody>
              {o.rows.map((r) => (
                <tr key={r.account_id} className="border-t border-slate-200 dark:border-slate-700">
                  <td className="py-2 pr-3 font-medium">{r.username}</td>
                  <td className="pr-3">{r.cpu_percent >= 0 ? `${r.cpu_percent.toFixed(1)} %` : "–"}{r.cpu_percent_limit != null && <span className="text-slate-500"> / {r.cpu_percent_limit} %</span>}</td>
                  <td className="pr-3">{r.mem_peak_bytes >= 0 ? formatBytes(r.mem_peak_bytes) : "–"}{r.memory_mb_limit != null && <span className="text-slate-500"> / {r.memory_mb_limit} MB</span>}</td>
                  <td className="pr-3">{r.pids_peak >= 0 ? r.pids_peak : "–"}</td>
                  <td className="pr-3">{formatBytes(r.read_bytes)}</td>
                  <td className="pr-3">{formatBytes(r.write_bytes)}</td>
                  <td className={r.hits > 0 ? "font-semibold text-red-600 dark:text-red-400" : ""}>{r.hits}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  );
}
