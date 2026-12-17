import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Card, CardTitle, Spinner } from "../components/ui";

/** The admin's hook programs: what runs before and after an account action (ADR-0094). Read only: they are put on the server. */
export function HooksCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["server-hooks"], queryFn: () => unwrap(api.GET("/server/hooks")), retry: false });
  return (
    <Card className="space-y-3">
      <CardTitle id="hooks" className="scroll-mt-24">{t("hooks.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("hooks.help", { dir: q.data?.dir ?? "/etc/xcp/hooks" })}</p>
      {q.isPending && <Spinner />}
      <ErrorAlert error={q.error} />
      {q.data && (
        <>
          <p className="text-sm">{t("hooks.events")}: {q.data.events.map((e) => <code key={e} className="mr-2 rounded-full bg-slate-100 px-1 dark:bg-slate-800">{e}</code>)}</p>
          {q.data.items.length === 0 && <p className="text-sm text-slate-500">{t("hooks.none")}</p>}
          {q.data.items.length > 0 && (
            <table className="w-full text-left text-sm">
              <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
                <tr>{["event", "phase", "program", "state"].map((k) => <th key={k} className="py-2 pr-4 font-medium">{t(`hooks.col.${k}`)}</th>)}</tr>
              </thead>
              <tbody>
                {q.data.items.map((h) => (
                  <tr key={`${h.event}.${h.phase}/${h.name}`} className="border-b border-slate-100 dark:border-slate-900">
                    <td className="py-2 pr-4 font-mono">{h.event}</td>
                    <td className="py-2 pr-4">{t(`hooks.${h.phase}`)}</td>
                    <td className="py-2 pr-4 font-mono">{h.name === "." ? t("hooks.folder") : h.name}</td>
                    <td className={`py-2 ${h.problem ? "text-red-700 dark:text-red-400" : "text-green-700 dark:text-green-400"}`}>{h.problem ? t("hooks.wontRun", { why: h.problem }) : t("hooks.runs")}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </>
      )}
    </Card>
  );
}
