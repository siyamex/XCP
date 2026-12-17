import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

const selectCls = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

type ToolResult = { tool: string; action: string; folder: string; exit_code: number; output: string };

/** Composer and WP-CLI as one-click actions (USR-APP-07). */
export function DevToolsPage() {
  const { t } = useTranslation();
  const me = useMe();
  if (me.isPending) return <Spinner />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("devtools.title")}</h1>
      {me.data?.account_id ? <DevToolsCard accountId={me.data.account_id} /> : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

export function DevToolsCard({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const actions = useQuery({ queryKey: ["tool-actions"], queryFn: () => unwrap(api.GET("/tools/actions")) });
  const [tool, setTool] = useState<"composer" | "wp">("wp");
  const [action, setAction] = useState("core-version");
  const [folder, setFolder] = useState("public_html");
  const [jobId, setJobId] = useState<string>();
  const run = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/tools/run", { params: { path: { id: accountId } }, body: { tool, action, folder } })),
    onSuccess: (r) => setJobId(r.job_id),
  });
  const job = useQuery({
    queryKey: ["job", jobId], enabled: !!jobId,
    queryFn: () => unwrap(api.GET("/jobs/{id}", { params: { path: { id: jobId! } } })),
    refetchInterval: (q) => (q.state.data && ["succeeded", "failed"].includes(q.state.data.status) ? false : 1500),
  });
  const done = job.data && ["succeeded", "failed"].includes(job.data.status);
  const result = (job.data?.result ?? null) as ToolResult | null;
  const list = actions.data?.[tool] ?? [];
  return (
    <Card className="space-y-4">
      <CardTitle id="devtools" className="scroll-mt-24">{t("devtools.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("devtools.help")}</p>
      <form className="grid gap-3 sm:grid-cols-4" onSubmit={(e) => { e.preventDefault(); run.mutate(); }}>
        <Field id="dt-tool" label={t("devtools.tool")}>
          <select id="dt-tool" className={selectCls} value={tool} onChange={(e) => { const v = e.target.value as "composer" | "wp"; setTool(v); setAction(actions.data?.[v]?.[0] ?? ""); }}>
            <option value="wp">WP-CLI</option>
            <option value="composer">Composer</option>
          </select>
        </Field>
        <Field id="dt-action" label={t("devtools.action")}>
          <select id="dt-action" className={selectCls} value={action} onChange={(e) => setAction(e.target.value)}>
            {list.map((a) => <option key={a} value={a}>{t(`devtools.actions.${tool}.${a}`, a)}</option>)}
          </select>
        </Field>
        <Field id="dt-folder" label={t("devtools.folder")}>
          <Input id="dt-folder" value={folder} onChange={(e) => setFolder(e.target.value)} placeholder="public_html" />
        </Field>
        <div className="flex items-end">
          <Button type="submit" disabled={run.isPending || (!!jobId && !done)}>{t("devtools.run")}</Button>
        </div>
      </form>
      <ErrorAlert error={run.error} />
      {jobId && !done && <p className="flex items-center gap-2 text-sm text-slate-500"><Spinner /> {t("devtools.running")}</p>}
      {done && job.data?.status === "failed" && <Alert kind="error">{job.data.error}</Alert>}
      {done && result && (
        <div className="space-y-1">
          <p className="text-sm">{result.exit_code === 0 ? t("devtools.ok") : t("devtools.failed", { code: result.exit_code })}</p>
          <pre className="max-h-96 overflow-auto rounded-xl bg-slate-950 p-3 font-mono text-xs text-slate-100">{result.output || t("devtools.noOutput")}</pre>
        </div>
      )}
    </Card>
  );
}
