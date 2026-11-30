import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Card, CardTitle, Spinner } from "../components/ui";
import { formatBytes } from "./StatsPage";

const stateColors: Record<string, string> = {
  reading: "bg-sky-500", writing: "bg-emerald-500", keepalive: "bg-amber-400", closing: "bg-rose-400",
  waiting: "bg-slate-300 dark:bg-slate-600", starting: "bg-violet-400", logging: "bg-cyan-500", graceful: "bg-orange-400", other: "bg-slate-500",
};

/** The web server's status and the sites with the most traffic (ADM-WEB-07). */
export function WebStatusCard() {
  const { t } = useTranslation();
  const [days, setDays] = useState(1);
  const q = useQuery({
    queryKey: ["web-status", days], queryFn: () => unwrap(api.GET("/server/web/status", { params: { query: { days } } })),
    retry: false, refetchInterval: 10_000,
  });
  const a = q.data?.apache;
  const total = a ? Object.values(a.states).reduce((x, y) => x + y, 0) : 0;
  const top = q.data?.top_sites ?? [];
  const most = top[0]?.bytes ?? 1;
  return (
    <Card className="space-y-4">
      <CardTitle id="webstatus" className="scroll-mt-24">{t("webStatus.title")}</CardTitle>
      <ErrorAlert error={q.error} />
      {q.isPending && <Spinner />}
      {a && !a.available && <Alert kind="info">{t("webStatus.unavailable")}</Alert>}
      {a?.available && (
        <>
          <dl className="grid grid-cols-2 gap-4 text-sm sm:grid-cols-3 lg:grid-cols-6">
            {([
              ["reqPerSec", a.req_per_sec.toFixed(2)],
              ["bytesPerSec", `${formatBytes(Math.round(a.bytes_per_sec))}/s`],
              ["busy", `${a.busy_workers} / ${a.busy_workers + a.idle_workers}`],
              ["connections", String(a.connections)],
              ["requests", a.total_accesses.toLocaleString()],
              ["served", formatBytes(a.total_bytes)],
            ] as const).map(([k, v]) => (
              <div key={k} className="rounded-lg bg-slate-50 p-3 dark:bg-slate-800/60">
                <dt className="text-xs text-slate-500">{t(`webStatus.${k}`)}</dt>
                <dd className="mt-1 text-lg font-semibold tabular-nums">{v}</dd>
              </div>
            ))}
          </dl>
          {total > 0 && (
            <div className="space-y-2">
              <div className="flex h-3 overflow-hidden rounded-full" role="img" aria-label={t("webStatus.workers")}>
                {Object.entries(a.states).filter(([, n]) => n > 0).map(([s, n]) => (
                  <div key={s} className={stateColors[s] ?? stateColors.other} style={{ width: `${(n / total) * 100}%` }} title={`${t(`webStatus.state.${s}`, s)}: ${n}`} />
                ))}
              </div>
              <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-slate-600 dark:text-slate-400">
                {Object.entries(a.states).filter(([, n]) => n > 0).map(([s, n]) => (
                  <li key={s} className="flex items-center gap-1.5">
                    <span className={`inline-block h-2.5 w-2.5 rounded-sm ${stateColors[s] ?? stateColors.other}`} />
                    {t(`webStatus.state.${s}`, s)} {n}
                  </li>
                ))}
              </ul>
            </div>
          )}
          <p className="text-xs text-slate-500">{t("webStatus.since", { mpm: a.mpm, hours: Math.floor(a.uptime_seconds / 3600) })}</p>
        </>
      )}
      {q.data && (
        <div className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 className="text-sm font-semibold">{t("webStatus.topSites")}</h3>
            <div className="flex gap-1" role="group">
              {[1, 7, 30].map((d) => (
                <button key={d} type="button" onClick={() => setDays(d)} aria-pressed={days === d}
                  className={`rounded-md px-2.5 py-1 text-xs ${days === d ? "bg-blue-600 text-white" : "bg-slate-100 text-slate-700 hover:bg-slate-200 dark:bg-slate-800 dark:text-slate-300"}`}>
                  {t("webStatus.days", { count: d })}
                </button>
              ))}
            </div>
          </div>
          {top.length === 0 ? <p className="text-sm text-slate-500">{t("webStatus.noTraffic")}</p> : (
            <ol className="space-y-1.5 text-sm">
              {top.map((s) => (
                <li key={s.domain} className="grid grid-cols-[1fr_auto] items-center gap-x-3">
                  <span className="truncate"><span className="font-medium">{s.domain}</span> <span className="text-slate-500">({s.username})</span></span>
                  <span className="tabular-nums text-slate-600 dark:text-slate-400">{formatBytes(s.bytes)}</span>
                  <span className="col-span-2 h-1.5 rounded-full bg-slate-100 dark:bg-slate-800">
                    <span className="block h-1.5 rounded-full bg-blue-500" style={{ width: `${Math.max(2, (s.bytes / most) * 100)}%` }} />
                  </span>
                </li>
              ))}
            </ol>
          )}
        </div>
      )}
    </Card>
  );
}
