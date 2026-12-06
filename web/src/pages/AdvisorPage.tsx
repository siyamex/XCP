import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, Spinner } from "../components/ui";

type Check = components["schemas"]["AdvisorCheck"];

const badge: Record<string, string> = {
  ok: "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-300",
  info: "bg-sky-100 text-sky-800 dark:bg-sky-900/40 dark:text-sky-300",
  warn: "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-300",
  crit: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-300",
  unknown: "bg-slate-200 text-slate-700 dark:bg-slate-700 dark:text-slate-200",
};

/** The security advisor (ADM-SEC-06, ADR-0068). */
export function AdvisorPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["advisor"];
  const q = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/server/advisor")) });
  const fix = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/server/advisor/{id}/fix", { params: { path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: key }),
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const items = q.data.items;
  const count = (s: string) => items.filter((c) => c.status === s).length;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("advisor.title")}</h1>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("advisor.intro")}</p>
      <Alert kind={count("crit") + count("warn") > 0 ? "error" : count("unknown") > 0 ? "info" : "success"}>
        {t("advisor.summary", { crit: count("crit"), warn: count("warn"), unknown: count("unknown"), info: count("info"), ok: count("ok") })}
      </Alert>
      <ErrorAlert error={fix.error} />
      <div className="space-y-3">
        {items.map((c) => <CheckCard key={c.id} c={c} busy={fix.isPending} onFix={() => fix.mutate(c.id)} />)}
      </div>
    </div>
  );
}

function CheckCard({ c, busy, onFix }: { c: Check; busy: boolean; onFix: () => void }) {
  const { t } = useTranslation();
  const base = `advisor.checks.${c.id}`;
  const params = c.params ?? {};
  // The text of a problem may depend on a flag the server sends (no key for root, a version soon at its end).
  const variant = c.status === "ok" ? "ok" : c.status === "unknown" ? "unknown" : params.has_keys === "false" ? "noKeys"
    : params.soon === "true" ? "soon" : params.reason === "postfix" ? "info" : "problem";
  return (
    <Card className="space-y-2">
      <div className="flex flex-wrap items-center gap-3">
        <span className={`rounded px-2 py-0.5 text-xs font-semibold uppercase ${badge[c.status] ?? badge.unknown}`}>{t(`advisor.status.${c.status}`)}</span>
        <h2 className="font-semibold">{t(`${base}.title`)}</h2>
      </div>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t(`${base}.${variant}`, { ...params, defaultValue: t(`${base}.problem`, params) })}</p>
      {c.status === "unknown" && params.error && <p className="font-mono text-xs text-slate-500">{params.error}</p>}
      <div className="flex flex-wrap items-center gap-3">
        {c.can_fix && <Button disabled={busy} onClick={() => window.confirm(t(`${base}.confirm`)) && onFix()}>{t(`${base}.fix`)}</Button>}
        {c.status !== "ok" && c.link && <Link to={c.link.split("#")[0]} hash={c.link.split("#")[1]} className="text-sm text-blue-600 hover:underline dark:text-blue-400">{t("advisor.open")}</Link>}
      </div>
    </Card>
  );
}
