import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Card, CardTitle, Spinner } from "../components/ui";

const selectClass = "rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const cell = "px-3 py-2";

/** Mail sent, received and refused, per domain, account and sender (ADM-MAIL-08, ADR-0084). */
export function MailStatsCard() {
  const { t } = useTranslation();
  const [days, setDays] = useState(7);
  const q = useQuery({ queryKey: ["mail-stats", days], queryFn: () => unwrap(api.GET("/server/mail/stats", { params: { query: { days } } })), retry: false });
  const cols = ["sent", "received", "rejected", "bounced", "deferred"] as const;
  return (
    <Card className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <CardTitle id="mail-stats" className="scroll-mt-24">{t("mailStats.title")}</CardTitle>
        <select className={selectClass} value={days} onChange={(e) => setDays(Number(e.target.value))} aria-label={t("mailStats.period")}>
          {[1, 7, 14].map((d) => <option key={d} value={d}>{t("mailStats.days", { count: d })}</option>)}
        </select>
      </div>
      <p className="text-sm text-slate-500">{t("mailStats.help")}</p>
      {q.isPending && <Spinner />}
      <ErrorAlert error={q.error} />
      {q.data && (
        <>
          <dl className="grid grid-cols-2 gap-3 text-sm sm:grid-cols-5">
            {cols.map((c) => <div key={c}><dt className="text-slate-500">{t(`mailStats.cols.${c}`)}</dt><dd className="text-lg font-semibold">{q.data!.totals[c].toLocaleString()}</dd></div>)}
          </dl>
          {q.data.domains.length === 0 ? <p className="text-sm text-slate-500">{t("mailStats.none")}</p> : (
            <div className="overflow-x-auto">
              <table className="w-full text-left text-sm">
                <thead className="text-xs uppercase text-slate-500">
                  <tr><th className={cell}>{t("mailStats.domain")}</th><th className={cell}>{t("mailStats.account")}</th>{cols.map((c) => <th key={c} className={cell}>{t(`mailStats.cols.${c}`)}</th>)}</tr>
                </thead>
                <tbody>
                  {q.data.domains.map((d) => (
                    <tr key={d.domain} className="border-t border-slate-200 dark:border-slate-700">
                      <td className={`${cell} font-medium`}>{d.domain}</td><td className={cell}>{d.account}</td>
                      {cols.map((c) => <td key={c} className={`${cell} ${(c === "bounced" || c === "rejected") && d[c] > 0 ? "text-red-600 dark:text-red-400" : ""}`}>{d[c].toLocaleString()}</td>)}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {q.data.top_senders.length > 0 && (
            <>
              <h3 className="pt-2 font-semibold">{t("mailStats.topSenders")}</h3>
              <div className="overflow-x-auto">
                <table className="w-full text-left text-sm">
                  <thead className="text-xs uppercase text-slate-500">
                    <tr><th className={cell}>{t("mailStats.address")}</th><th className={cell}>{t("mailStats.account")}</th>{(["sent", "bounced", "deferred", "rejected"] as const).map((c) => <th key={c} className={cell}>{t(`mailStats.cols.${c}`)}</th>)}</tr>
                  </thead>
                  <tbody>
                    {q.data.top_senders.map((s) => (
                      <tr key={s.address} className="border-t border-slate-200 dark:border-slate-700">
                        <td className={`${cell} font-mono`}>{s.address}</td><td className={cell}>{s.account}</td>
                        <td className={cell}>{s.sent.toLocaleString()}</td><td className={cell}>{s.bounced.toLocaleString()}</td>
                        <td className={cell}>{s.deferred.toLocaleString()}</td><td className={cell}>{s.rejected.toLocaleString()}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </>
          )}
        </>
      )}
    </Card>
  );
}
