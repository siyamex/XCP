import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice, useJob } from "../components/JobNotice";
import { Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { fmtDateTime } from "../lib/format";
import { generatePassword } from "../lib/password";
import { ImportUploadCard } from "./ImportUpload";

type Manifest = components["schemas"]["ImportManifest"];

const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

function size(n: number) {
  return n > 1 << 30 ? `${(n / (1 << 30)).toFixed(1)} GB` : `${Math.max(1, Math.round(n / (1 << 20)))} MB`;
}

/** Importing cPanel backups (ADM-MIG-01, 05; ADR-0062). */
export function ImportPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const files = useQuery({ queryKey: ["import-files"], queryFn: () => unwrap(api.GET("/imports/files")) });
  const imports = useQuery({
    queryKey: ["imports"], queryFn: () => unwrap(api.GET("/imports")),
    refetchInterval: (q) => (q.state.data?.items.some((i) => i.status === "running") ? 3000 : false),
  });
  const [file, setFile] = useState<string>();
  const [inspectJob, setInspectJob] = useState<string>();
  const inspect = useMutation({
    mutationFn: (f: string) => unwrap(api.POST("/imports/inspect", { body: { file: f } })),
    onSuccess: (r) => setInspectJob(r.job_id),
  });
  const job = useJob(inspectJob, () => undefined);
  const remove = useMutation({
    mutationFn: (name: string) => unwrap(api.DELETE("/imports/files/{name}", { params: { path: { name } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["import-files"] }),
  });
  const manifest = job?.status === "succeeded" ? (job.result as Manifest) : undefined;
  const [started, setStarted] = useState<string>();
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("imports.title")}</h1>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("imports.intro")}</p>
      <ImportUploadCard />
      <Card className="overflow-x-auto p-0">
        <div className="px-4 pt-4"><CardTitle id="files" className="scroll-mt-24">{t("imports.files")}</CardTitle></div>
        {files.isPending ? <Spinner /> : <ErrorAlert error={files.error} />}
        <table className="w-full text-left text-sm">
          <tbody>
            {files.data?.items.map((f) => (
              <tr key={f.name} className={cn("border-t border-slate-100 dark:border-slate-800", file === f.name && "bg-blue-50 dark:bg-blue-950/30")}>
                <td className="px-4 py-3 font-mono">{f.name}</td>
                <td className="px-4 py-3">{size(f.size)}</td>
                <td className="px-4 py-3">{fmtDateTime(f.modified)}</td>
                <td className="whitespace-nowrap px-4 py-3 text-right">
                  <Button variant="secondary" disabled={inspect.isPending} onClick={() => { setFile(f.name); inspect.mutate(f.name); }}>{t("imports.inspect")}</Button>
                  <Button variant="ghost" disabled={remove.isPending} onClick={() => window.confirm(t("imports.confirmDelete", { name: f.name })) && remove.mutate(f.name)}>{t("common.delete")}</Button>
                </td>
              </tr>
            ))}
            {files.data?.items.length === 0 && <tr><td className="px-4 py-6 text-center text-slate-500">{t("imports.noFiles")}</td></tr>}
          </tbody>
        </table>
      </Card>
      <ErrorAlert error={inspect.error ?? remove.error} />
      {job && job.status !== "succeeded" && job.status !== "failed" && <p className="text-sm text-slate-500">{t("imports.reading")}</p>}
      {job?.status === "failed" && <p className="text-sm text-red-700 dark:text-red-400">{job.error}</p>}
      {manifest && file && (
        <ManifestCard file={file} m={manifest} onStarted={(id) => { setStarted(id); void qc.invalidateQueries({ queryKey: ["imports"] }); }} />
      )}
      <JobNotice jobId={started} onDone={() => void qc.invalidateQueries({ queryKey: ["imports"] })} />
      <Card className="space-y-3">
        <CardTitle id="imports" className="scroll-mt-24">{t("imports.done")}</CardTitle>
        {imports.data?.items.length === 0 && <p className="text-sm text-slate-500">{t("imports.none")}</p>}
        {imports.data?.items.map((i) => (
          <details key={i.id} className="rounded-xl border border-slate-200 p-3 dark:border-slate-800">
            <summary className="cursor-pointer text-sm">
              <span className="font-medium">{i.old_user} → {i.username}</span> · {i.file} · {fmtDateTime(i.created_at)} ·{" "}
              <span className={i.status === "failed" ? "text-red-700 dark:text-red-400" : i.status === "ok" ? "text-emerald-700 dark:text-emerald-400" : ""}>{t(`imports.statuses.${i.status}`)}</span>
              {i.warnings.length > 0 && <> · {t("imports.warningCount", { count: i.warnings.length })}</>}
            </summary>
            <div className="mt-2 grid gap-3 md:grid-cols-2">
              <pre className="max-h-72 overflow-auto rounded-xl bg-slate-950 p-3 font-mono text-xs text-slate-100">{i.log.join("\n")}</pre>
              <ul className="max-h-72 list-disc overflow-auto pl-5 text-xs text-amber-800 dark:text-amber-300">{i.warnings.map((w, n) => <li key={n}>{w}</li>)}</ul>
            </div>
          </details>
        ))}
      </Card>
    </div>
  );
}

function ManifestCard({ file, m, onStarted }: { file: string; m: Manifest; onStarted: (jobId?: string) => void }) {
  const { t } = useTranslation();
  const packages = useQuery({ queryKey: ["packages"], queryFn: () => unwrap(api.GET("/packages")) });
  const [form, setForm] = useState({ username: m.user, package_id: "", password: generatePassword(), email: m.email });
  const start = useMutation({
    mutationFn: () => unwrap(api.POST("/imports", { body: { file, ...form, package_id: form.package_id || packages.data?.items[0]?.id || "" } })),
    onSuccess: (r) => onStarted(r.job_id),
  });
  const list = (label: string, items: string[]) => items.length > 0 && (
    <div><p className="font-medium">{label} ({items.length})</p><ul className="list-disc pl-5 text-slate-600 dark:text-slate-400">{items.slice(0, 50).map((x) => <li key={x}>{x}</li>)}</ul></div>
  );
  return (
    <Card className="space-y-4">
      <CardTitle>{t("imports.contents", { user: m.user, domain: m.main_domain, source: ({ directadmin: "DirectAdmin", hestia: "HestiaCP", cyberpanel: "CyberPanel" } as Record<string, string>)[m.source] ?? "cPanel" })}</CardTitle>
      <div className="grid gap-4 text-sm md:grid-cols-3">
        {list(t("imports.domains"), m.domains.map((d) => `${d.name} (${d.kind}${d.docroot ? `, ~/${d.docroot}` : ""})`))}
        {list(t("imports.databases"), m.databases)}
        {list(t("imports.dbUsers"), m.db_users)}
        {list(t("imports.mailboxes"), m.mailboxes)}
        {list(t("imports.forwarders"), m.forwarders)}
        {list(t("imports.cron"), m.cron)}
      </div>
      <p className="text-sm text-slate-500">{t("imports.home", { size: size(m.home_bytes) })}</p>
      {m.warnings.length > 0 && (
        <div className="rounded-xl bg-amber-50 p-3 text-sm text-amber-900 dark:bg-amber-950/40 dark:text-amber-200">
          <p className="font-medium">{t("imports.warnings")}</p>
          <ul className="list-disc pl-5">{m.warnings.map((w, n) => <li key={n}>{w}</li>)}</ul>
        </div>
      )}
      <form className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4" onSubmit={(e) => { e.preventDefault(); start.mutate(); }}>
        <Field id="im-user" label={t("imports.username")}><Input id="im-user" required value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} /></Field>
        <Field id="im-pkg" label={t("imports.package")}>
          <select id="im-pkg" className={selectClass} value={form.package_id || packages.data?.items[0]?.id} onChange={(e) => setForm({ ...form, package_id: e.target.value })}>
            {packages.data?.items.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
        </Field>
        <Field id="im-pw" label={t("imports.password")}><Input id="im-pw" required value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} /></Field>
        <Field id="im-email" label={t("imports.email")}><Input id="im-email" value={form.email} onChange={(e) => setForm({ ...form, email: e.target.value })} /></Field>
        <div className="sm:col-span-2 lg:col-span-4"><ErrorAlert error={start.error} /></div>
        <div><Button type="submit" disabled={start.isPending}>{t("imports.start")}</Button></div>
      </form>
    </Card>
  );
}
