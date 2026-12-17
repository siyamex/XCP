import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { formatBytes } from "./StatsPage";
import { fmtDateTime } from "../lib/format";

/** The server's own backups: the panel's database and configuration (ADM-BAK-05). */
export function SystemBackupsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["system-backups"],
    queryFn: () => unwrap(api.GET("/server/backups/system")),
    refetchInterval: (query) => (query.state.data?.items.some((b) => b.status === "running") ? 3000 : false),
  });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["system-backups"] });
  const create = useMutation({ mutationFn: () => unwrap(api.POST("/server/backups/system")), onSuccess: refresh });
  const remove = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/server/backups/system/{id}", { params: { path: { id } } })), onSuccess: refresh });
  const [pw, setPw] = useState("");
  const [ready, setReady] = useState(false);
  const confirm = useMutation({ mutationFn: () => unwrap(api.POST("/me/reauth", { body: { password: pw } })), onSuccess: () => { setReady(true); setPw(""); } });
  const items = q.data?.items ?? [];
  return (
    <Card className="space-y-3">
      <CardTitle id="system" className="scroll-mt-24">{t("systemBackups.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("systemBackups.help")}</p>
      <div className="flex flex-wrap items-center gap-2">
        <Button disabled={create.isPending || items.some((b) => b.status === "running")} onClick={() => create.mutate()}>{t("systemBackups.create")}</Button>
        {!ready && (
          <form onSubmit={(e) => { e.preventDefault(); confirm.mutate(); }} className="flex flex-wrap items-center gap-2">
            <div className="w-56"><Input type="password" autoComplete="current-password" aria-label={t("systemBackups.password")} placeholder={t("systemBackups.password")} value={pw} onChange={(e) => setPw(e.target.value)} /></div>
            <Button type="submit" variant="secondary" disabled={!pw || confirm.isPending}>{t("systemBackups.unlock")}</Button>
          </form>
        )}
      </div>
      <ErrorAlert error={q.error ?? create.error ?? remove.error ?? confirm.error} />
      {q.isPending ? <Spinner /> : (
        <table className="w-full text-left text-sm">
          <thead className="text-slate-500">
            <tr>{["systemBackups.when", "systemBackups.kind", "systemBackups.size", "systemBackups.status", ""].map((k) => <th key={k} className="py-2 font-medium">{k && t(k)}</th>)}</tr>
          </thead>
          <tbody>
            {items.map((b) => (
              <tr key={b.id} className="border-t border-slate-100 align-top dark:border-slate-800">
                <td className="py-2">{fmtDateTime(b.created_at)}</td>
                <td className="py-2">{t(`backups.${b.kind}`)}</td>
                <td className="py-2">{b.status === "ok" ? `${formatBytes(b.size)} · ${t("systemBackups.files", { count: b.files })}` : "-"}</td>
                <td className="py-2">
                  <span className={cn(b.status === "failed" ? "text-red-700 dark:text-red-400" : b.status === "ok" ? "text-green-700 dark:text-green-400" : "text-slate-500")}>{t(`backups.${b.status}`)}</span>
                  {b.remote_status && <div className={cn("text-xs", b.remote_status === "failed" ? "text-red-700 dark:text-red-400" : "text-slate-500")}>{t(`systemBackups.remote.${b.remote_status}`, { detail: b.remote_detail })}</div>}
                  {b.detail && <div className="max-w-md break-words text-xs text-slate-500">{b.detail}</div>}
                </td>
                <td className="whitespace-nowrap py-2 text-right">
                  {b.status === "ok" && ready && <a className="mr-3 text-blue-700 hover:underline dark:text-blue-400" href={`/api/v1/server/backups/system/${b.id}/download`}>{t("backups.download")}</a>}
                  <Button variant="ghost" disabled={remove.isPending || b.status === "running"} onClick={() => window.confirm(t("backups.confirmDelete")) && remove.mutate(b.id)}>{t("common.delete")}</Button>
                </td>
              </tr>
            ))}
            {items.length === 0 && <tr><td colSpan={5} className="py-4 text-center text-slate-500">{t("systemBackups.none")}</td></tr>}
          </tbody>
        </table>
      )}
    </Card>
  );
}

/** How every account's backups stand, problems first (ADM-BAK-06). */
export function BackupReportCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["backup-report"], queryFn: () => unwrap(api.GET("/server/backups/report")) });
  const r = q.data;
  const when = (s?: string | null) => (s ? fmtDateTime(s) : t("backupReport.never"));
  return (
    <Card className="space-y-3">
      <CardTitle id="report" className="scroll-mt-24">{t("backupReport.title")}</CardTitle>
      <ErrorAlert error={q.error} />
      {q.isPending && <Spinner />}
      {r && (
        <>
          <div className="flex flex-wrap gap-4 text-sm">
            <span className="text-green-700 dark:text-green-400">{t("backupReport.ok", { count: r.ok })}</span>
            {r.never > 0 && <span className="text-amber-700 dark:text-amber-400">{t("backupReport.never_count", { count: r.never })}</span>}
            <span className={r.problems ? "font-medium text-red-700 dark:text-red-400" : "text-slate-500"}>{t("backupReport.problems", { count: r.problems })}</span>
            <span className="text-slate-500">{t("backupReport.total", { size: formatBytes(r.total_size) })}</span>
            <span className="text-slate-500">{r.schedule.enabled ? t("backupReport.staleAfter", { age: r.stale_after }) : t("backupReport.noSchedule")}</span>
          </div>
          {r.system?.status === "failed" && <Alert>{t("backupReport.systemFailed")}</Alert>}
          <div className="overflow-x-auto">
            <table className="w-full text-left text-sm">
              <thead className="text-slate-500">
                <tr>{["backupReport.account", "backupReport.lastOK", "backupReport.lastFailed", "backupReport.copy"].map((k) => <th key={k} className="py-2 font-medium">{t(k)}</th>)}</tr>
              </thead>
              <tbody>
                {r.accounts.map((a) => (
                  <tr key={a.account_id} className="border-t border-slate-100 align-top dark:border-slate-800">
                    <td className="py-2 font-medium">{a.username}{a.stale && <span className="ml-2 rounded-full bg-amber-100 px-1.5 text-xs text-amber-800 dark:bg-amber-950 dark:text-amber-200">{t("backupReport.stale")}</span>}</td>
                    <td className="py-2">{when(a.last_ok)}{a.last_ok && <span className="text-xs text-slate-500"> · {formatBytes(a.last_ok_size)}</span>}</td>
                    <td className="py-2">
                      {a.last_failed ? <span className="text-red-700 dark:text-red-400">{when(a.last_failed)}</span> : "-"}
                      {a.failures_7d > 0 && <div className="text-xs text-slate-500">{t("backupReport.failures", { count: a.failures_7d })}{a.failed_detail && `: ${a.failed_detail}`}</div>}
                    </td>
                    <td className={cn("py-2", a.remote_status === "failed" && "text-red-700 dark:text-red-400")}>{a.remote_status ? t(`backups.${a.remote_status}`) : "-"}</td>
                  </tr>
                ))}
                {r.accounts.length === 0 && <tr><td colSpan={4} className="py-4 text-center text-slate-500">{t("backupReport.noAccounts")}</td></tr>}
              </tbody>
            </table>
          </div>
        </>
      )}
    </Card>
  );
}
