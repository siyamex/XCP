import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Spinner } from "../components/ui";
import { fmtDateTime } from "../lib/format";

type Process = components["schemas"]["MySQLProcess"];

const cell = "px-3 py-2 align-top";

/** MariaDB's connections with a kill button, and the slow query log (ADM-DB-03, ADR-0077). */
export function MySQLProcessesCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const procs = useQuery({
    queryKey: ["mysql-processes"],
    queryFn: () => unwrap(api.GET("/server/mysql/processes")),
    refetchInterval: 10_000,
    retry: false,
  });
  const slow = useQuery({ queryKey: ["mysql-slow-log"], queryFn: () => unwrap(api.GET("/server/mysql/slow-log")), retry: false });
  const kill = useMutation({
    mutationFn: ({ id, queryOnly }: { id: number; queryOnly: boolean }) =>
      unwrap(api.POST("/server/mysql/processes/{id}/kill", { params: { path: { id } }, body: { query_only: queryOnly } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["mysql-processes"] }),
  });
  const ask = (p: Process, queryOnly: boolean) => {
    if (window.confirm(t(queryOnly ? "mysqlProcesses.confirmQuery" : "mysqlProcesses.confirmKill", { id: p.id, user: p.user }))) kill.mutate({ id: p.id, queryOnly });
  };
  return (
    <Card className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <CardTitle id="processes" className="scroll-mt-24">{t("mysqlProcesses.title")}</CardTitle>
        <Button variant="secondary" onClick={() => { void procs.refetch(); void slow.refetch(); }}>{t("mysqlProcesses.refresh")}</Button>
      </div>
      <p className="text-sm text-slate-500">{t("mysqlProcesses.hint")}</p>
      <ErrorAlert error={kill.error} />
      {procs.isPending ? <Spinner /> : !procs.data ? <ErrorAlert error={procs.error} /> : procs.data.items.length === 0 ? (
        <p className="text-sm text-slate-500">{t("mysqlProcesses.none")}</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="text-xs uppercase text-slate-500">
              <tr>{["id", "user", "account", "db", "command", "time", "statement", ""].map((k) => <th key={k} className={cell}>{k && t(`mysqlProcesses.cols.${k}`)}</th>)}</tr>
            </thead>
            <tbody>
              {procs.data.items.map((p) => (
                <tr key={p.id} className="border-t border-slate-200 dark:border-slate-700">
                  <td className={cell}>{p.id}</td>
                  <td className={`${cell} font-mono`}>{p.user}</td>
                  <td className={cell}>{p.account ?? ""}</td>
                  <td className={cell}>{p.db}</td>
                  <td className={cell}>{p.command}</td>
                  <td className={`${cell} ${p.time_sec >= 60 && p.command === "Query" ? "font-semibold text-red-600 dark:text-red-400" : ""}`}>{p.time_sec} s</td>
                  <td className={`${cell} max-w-md break-words font-mono text-xs`}>{p.info}</td>
                  <td className={`${cell} whitespace-nowrap`}>
                    {p.protected ? <span className="text-xs text-slate-400">{t("mysqlProcesses.server")}</span> : (
                      <div className="flex gap-1">
                        {p.command === "Query" && <Button variant="secondary" disabled={kill.isPending} onClick={() => ask(p, true)}>{t("mysqlProcesses.killQuery")}</Button>}
                        <Button variant="secondary" disabled={kill.isPending} onClick={() => ask(p, false)}>{t("mysqlProcesses.kill")}</Button>
                      </div>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <h3 className="pt-2 font-semibold">{t("mysqlProcesses.slowTitle")}</h3>
      {slow.isPending ? <Spinner /> : !slow.data ? <ErrorAlert error={slow.error} /> : (
        <>
          {!slow.data.enabled && <Alert kind="info">{t("mysqlProcesses.slowOff")}</Alert>}
          {slow.data.enabled && <p className="text-sm text-slate-500">{t("mysqlProcesses.slowOn", { seconds: slow.data.long_query_time, file: slow.data.file })}</p>}
          {slow.data.missing && <Alert kind="info">{t("mysqlProcesses.slowMissing")}</Alert>}
          {slow.data.entries.length > 0 && (
            <div className="overflow-x-auto">
              <table className="w-full text-left text-sm">
                <thead className="text-xs uppercase text-slate-500">
                  <tr>{["when", "user", "db", "seconds", "rows", "statement"].map((k) => <th key={k} className={cell}>{t(`mysqlProcesses.slowCols.${k}`)}</th>)}</tr>
                </thead>
                <tbody>
                  {slow.data.entries.map((e, i) => (
                    <tr key={i} className="border-t border-slate-200 dark:border-slate-700">
                      <td className={`${cell} whitespace-nowrap`}>{e.at ? fmtDateTime(new Date(e.at * 1000).toISOString()) : ""}</td>
                      <td className={`${cell} font-mono`}>{e.user}{e.account && <span className="text-slate-500"> ({e.account})</span>}</td>
                      <td className={cell}>{e.db}</td>
                      <td className={cell}>{e.query_time.toFixed(1)}</td>
                      <td className={cell}>{e.rows_examined.toLocaleString()}</td>
                      <td className={`${cell} max-w-md break-words font-mono text-xs`}>{e.sql}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </Card>
  );
}
