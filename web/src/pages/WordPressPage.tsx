import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { useJob } from "../components/JobNotice";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { generatePassword } from "../lib/password";

const selectClass = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** The WordPress manager (USR-APP-02, ADR-0061). */
export function WordPressPage() {
  const { t } = useTranslation();
  const me = useMe();
  if (me.isPending) return <Spinner />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("wordpress.title")}</h1>
      {me.data?.account_id ? <WordPressPanel accountId={me.data.account_id} /> : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

export function WordPressPanel({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const sites = useQuery({
    queryKey: ["wordpress", accountId], retry: false,
    queryFn: () => unwrap(api.GET("/accounts/{id}/wordpress", { params: { path: { id: accountId } } })),
  });
  const [open, setOpen] = useState<string>();
  if (sites.isPending) return <Spinner />;
  if (!sites.data) return <ErrorAlert error={sites.error} />;
  return (
    <>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("wordpress.intro")}</p>
      {sites.data.items.length === 0 && (
        <Card className="space-y-4 py-10 text-center">
          <p className="font-medium">{t("wordpress.none")}</p>
          <p className="text-sm text-slate-500">{t("wordpress.noneHelp")}</p>
          <Link to="/installer" hash="wordpress"><Button>{t("wordpress.installNow")}</Button></Link>
        </Card>
      )}
      {sites.data.items.map((s) => (
        <Card key={s.folder} className="space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <CardTitle>{s.domain || `~/${s.folder}`}</CardTitle>
              <p className="text-sm text-slate-500">WordPress {s.version} · ~/{s.folder}{s.installed ? ` · ${t("wordpress.installed")}` : ""}</p>
            </div>
            <Button variant="secondary" onClick={() => setOpen(open === s.folder ? undefined : s.folder)}>{open === s.folder ? t("common.cancel") : t("wordpress.manage")}</Button>
          </div>
          {open === s.folder && <SitePanel accountId={accountId} folder={s.folder} />}
        </Card>
      ))}
    </>
  );
}

function SitePanel({ accountId, folder }: { accountId: string; folder: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["wordpress-details", accountId, folder];
  const details = useQuery({
    queryKey: key, retry: false,
    queryFn: () => unwrap(api.GET("/accounts/{id}/wordpress/details", { params: { path: { id: accountId }, query: { folder } } })),
  });
  const [jobId, setJobId] = useState<string>();
  const run = useMutation({
    mutationFn: (body: { action: string; params?: string[]; password?: string }) =>
      unwrap(api.POST("/accounts/{id}/wordpress/actions", { params: { path: { id: accountId } }, body: { folder, ...body } })),
    onSuccess: (r) => setJobId(r.job_id),
  });
  const job = useJob(jobId, () => void qc.invalidateQueries({ queryKey: key }));
  const busy = run.isPending || (!!job && job.status !== "succeeded" && job.status !== "failed");
  const act = (action: string, params?: string[]) => run.mutate({ action, params });
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [user, setUser] = useState("admin");
  const [password, setPassword] = useState("");
  const d = details.data;
  const toggle = (label: string, on: boolean, onAction: string, offAction: string) => (
    <div className="flex items-center justify-between gap-2 rounded-xl border border-slate-200 p-3 dark:border-slate-800">
      <span className="text-sm">{label}: <strong>{on ? t("wordpress.on") : t("wordpress.off")}</strong></span>
      <Button variant="ghost" disabled={busy} onClick={() => act(on ? offAction : onAction)}>{on ? t("wordpress.turnOff") : t("wordpress.turnOn")}</Button>
    </div>
  );
  return (
    <div className="space-y-4">
      {details.isPending && <p className="text-sm text-slate-500">{t("wordpress.reading")}</p>}
      <ErrorAlert error={details.error ?? run.error} />
      {busy && <p className="text-sm text-slate-500">{t("job.running")}</p>}
      {job?.status === "failed" && <pre className="max-h-48 overflow-auto rounded bg-red-950 p-3 font-mono text-xs text-red-100">{job.error}</pre>}
      {job?.status === "succeeded" && (
        <pre className="max-h-48 overflow-auto rounded-xl bg-slate-950 p-3 font-mono text-xs text-slate-100">{String((job.result as { output?: string } | undefined)?.output ?? "")}</pre>
      )}
      {d && (
        <>
          <p className="text-sm">{t("wordpress.address")}: <a className="text-blue-700 hover:underline dark:text-blue-400" href={d.url} target="_blank" rel="noreferrer">{d.url}</a></p>
          <div className="flex flex-wrap gap-2">
            <Button variant="secondary" disabled={busy} onClick={() => act("core-update")}>{t("wordpress.coreUpdate")}</Button>
            <Button variant="secondary" disabled={busy} onClick={() => act("plugins-update")}>{t("wordpress.pluginsUpdate", { n: d.plugin_updates < 0 ? "?" : d.plugin_updates })}</Button>
            <Button variant="secondary" disabled={busy} onClick={() => act("themes-update")}>{t("wordpress.themesUpdate", { n: d.theme_updates < 0 ? "?" : d.theme_updates })}</Button>
            <Button variant="ghost" disabled={busy} onClick={() => act("verify")}>{t("wordpress.verify")}</Button>
            <Button variant="ghost" disabled={busy} onClick={() => act("cache-flush")}>{t("wordpress.cacheFlush")}</Button>
          </div>
          <div className="grid gap-2 md:grid-cols-2">
            {toggle(t("wordpress.maintenance"), d.maintenance, "maintenance-on", "maintenance-off")}
            {toggle(t("wordpress.debug"), d.debug, "debug-on", "debug-off")}
            {toggle(t("wordpress.harden"), d.file_edit_blocked, "harden-on", "harden-off")}
            <div className="flex items-center justify-between gap-2 rounded-xl border border-slate-200 p-3 dark:border-slate-800">
              <label htmlFor={`ac-${folder}`} className="text-sm">{t("wordpress.autoCore")}</label>
              <select id={`ac-${folder}`} className={selectClass} disabled={busy} value={d.auto_core || "minor"} onChange={(e) => act("auto-core", [e.target.value])}>
                <option value="minor">{t("wordpress.autoMinor")}</option>
                <option value="true">{t("wordpress.autoAll")}</option>
                <option value="false">{t("wordpress.autoNone")}</option>
              </select>
            </div>
            <div className="flex items-center justify-between gap-2 rounded-xl border border-slate-200 p-3 dark:border-slate-800">
              <span className="text-sm">{t("wordpress.autoExtensions")}</span>
              <span className="flex gap-1">
                <Button variant="ghost" disabled={busy} onClick={() => { act("auto-plugins", ["on"]); }}>{t("wordpress.autoPluginsOn")}</Button>
                <Button variant="ghost" disabled={busy} onClick={() => { act("auto-themes", ["on"]); }}>{t("wordpress.autoThemesOn")}</Button>
              </span>
            </div>
          </div>
          <form className={cn("flex flex-wrap items-end gap-2")} onSubmit={(e) => { e.preventDefault(); run.mutate({ action: "reset-password", params: [user], password }); setPassword(""); }}>
            <Field id={`ru-${folder}`} label={t("wordpress.user")}><Input id={`ru-${folder}`} value={user} onChange={(e) => setUser(e.target.value)} /></Field>
            <Field id={`rp-${folder}`} label={t("wordpress.newPassword")}><Input id={`rp-${folder}`} required autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} /></Field>
            <Button type="button" variant="ghost" onClick={() => setPassword(generatePassword())}>{t("databases.generate")}</Button>
            <Button type="submit" variant="secondary" disabled={busy}>{t("wordpress.resetPassword")}</Button>
          </form>
          <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => {
            e.preventDefault();
            if (window.confirm(t("wordpress.confirmReplace", { from, to }))) act("search-replace", [from, to]);
          }}>
            <Field id={`sf-${folder}`} label={t("wordpress.from")}><Input id={`sf-${folder}`} required placeholder={d.url} value={from} onChange={(e) => setFrom(e.target.value)} /></Field>
            <Field id={`st-${folder}`} label={t("wordpress.to")}><Input id={`st-${folder}`} required placeholder="https://" value={to} onChange={(e) => setTo(e.target.value)} /></Field>
            <Button type="submit" variant="secondary" disabled={busy}>{t("wordpress.replace")}</Button>
          </form>
        </>
      )}
    </div>
  );
}
