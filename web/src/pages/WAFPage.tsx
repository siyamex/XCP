import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Alert, Button, Card, CardTitle, Input, Spinner } from "../components/ui";

type Entry = components["schemas"]["WAFEntry"];
type Domain = components["schemas"]["WAFOverview"]["domains"][number];

const selectClass = "rounded-md border border-slate-300 bg-white px-2 py-1 text-sm dark:border-slate-700 dark:bg-slate-900";

/** The web application firewall (ADM-SEC-04, USR-WEB-10, ADR-0064). */
export function WAFPage() {
  const { t } = useTranslation();
  const me = useMe();
  if (me.isPending) return <Spinner />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("waf.title")}</h1>
      {me.data?.role === "admin" ? <><p className="text-sm text-slate-600 dark:text-slate-400">{t("waf.adminIntro")}</p><ServerLog /></>
        : me.data?.account_id ? <WAFPanel accountId={me.data.account_id} /> : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

export function WAFPanel({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["waf", accountId];
  const q = useQuery({ queryKey: key, retry: false, queryFn: () => unwrap(api.GET("/accounts/{id}/waf", { params: { path: { id: accountId } } })) });
  const log = useQuery({ queryKey: ["waf-log", accountId], queryFn: () => unwrap(api.GET("/accounts/{id}/waf/log", { params: { path: { id: accountId }, query: { limit: 100 } } })) });
  const [jobId, setJobId] = useState<string>();
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const o = q.data;
  return (
    <>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("waf.intro", { mode: t(`waf.modes.${o.default}`) })}</p>
      {!o.installed && <Alert kind="info">{t("waf.notInstalled")}</Alert>}
      <JobNotice jobId={jobId} onDone={() => void qc.invalidateQueries({ queryKey: key })} />
      <Card className="overflow-x-auto p-0">
        <div className="px-4 pt-4"><CardTitle id="domains" className="scroll-mt-24">{t("waf.domains")}</CardTitle></div>
        <table className="w-full text-left text-sm">
          <thead className="text-slate-500"><tr>{["waf.domain", "waf.mode", "waf.disabled", ""].map((k) => <th key={k} className="px-4 py-2 font-medium">{k && t(k)}</th>)}</tr></thead>
          <tbody>{o.domains.map((d) => <DomainRow key={d.domain_id} d={d} canChange={o.can_change} onStarted={setJobId} />)}</tbody>
        </table>
      </Card>
      <Card className="space-y-3">
        <CardTitle id="log" className="scroll-mt-24">{t("waf.log")}</CardTitle>
        <ErrorAlert error={log.error} />
        {log.data && <LogTable items={log.data.items} />}
      </Card>
    </>
  );
}

function DomainRow({ d, canChange, onStarted }: { d: Domain; canChange: boolean; onStarted: (id?: string) => void }) {
  const { t } = useTranslation();
  const [mode, setMode] = useState(d.mode);
  const [rules, setRules] = useState(d.disabled.join(" "));
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/domains/{id}/waf", {
      params: { path: { id: d.domain_id } },
      body: { mode, disabled: rules.split(/[\s,]+/).filter(Boolean).map(Number) },
    })),
    onSuccess: (r) => onStarted(r.job_id),
  });
  return (
    <tr className="border-t border-slate-100 align-top dark:border-slate-800">
      <td className="px-4 py-2 font-medium">{d.name}<div className="text-xs font-normal text-slate-500">{t("waf.now", { mode: t(`waf.modes.${d.effective}`) })}</div></td>
      <td className="px-4 py-2">
        <select aria-label={t("waf.mode")} className={selectClass} disabled={!canChange} value={mode} onChange={(e) => setMode(e.target.value as typeof mode)}>
          <option value="">{t("waf.modes.default")}</option>
          <option value="on">{t("waf.modes.on")}</option>
          <option value="detect">{t("waf.modes.detect")}</option>
          <option value="off">{t("waf.modes.off")}</option>
        </select>
      </td>
      <td className="px-4 py-2"><Input aria-label={t("waf.disabled")} disabled={!canChange} placeholder="942100 920350" value={rules} onChange={(e) => setRules(e.target.value)} /></td>
      <td className="px-4 py-2 text-right">
        {canChange && <Button variant="secondary" disabled={save.isPending} onClick={() => save.mutate()}>{t("common.save")}</Button>}
        <ErrorAlert error={save.error} />
      </td>
    </tr>
  );
}

function LogTable({ items }: { items: Entry[] }) {
  const { t } = useTranslation();
  if (items.length === 0) return <p className="text-sm text-slate-500">{t("waf.noLog")}</p>;
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-left text-xs">
        <thead className="text-slate-500"><tr>{["waf.time", "waf.client", "waf.request", "waf.status", "waf.rules"].map((k) => <th key={k} className="px-2 py-1 font-medium">{t(k)}</th>)}</tr></thead>
        <tbody>
          {items.map((e, i) => (
            <tr key={i} className="border-t border-slate-100 align-top dark:border-slate-800">
              <td className="whitespace-nowrap px-2 py-1">{e.time}</td>
              <td className="px-2 py-1 font-mono">{e.client}</td>
              <td className="max-w-md break-all px-2 py-1 font-mono">{e.method} {e.host}{e.uri}</td>
              <td className="px-2 py-1">{e.status || "-"}</td>
              <td className="px-2 py-1">{e.rules.map((r) => <div key={r.id}><span className="font-mono">{r.id}</span> {r.message}</div>)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function ServerLog() {
  const { t } = useTranslation();
  const log = useQuery({ queryKey: ["waf-log-all"], queryFn: () => unwrap(api.GET("/server/waf/log", { params: { query: { limit: 200 } } })) });
  return (
    <Card className="space-y-3">
      <CardTitle id="log" className="scroll-mt-24">{t("waf.log")}</CardTitle>
      <ErrorAlert error={log.error} />
      {log.data && <LogTable items={log.data.items} />}
    </Card>
  );
}
