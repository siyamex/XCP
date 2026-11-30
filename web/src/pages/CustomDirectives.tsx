import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Alert, Button, Card, CardTitle, Field, Spinner } from "../components/ui";

type Include = { content: string; job_id?: string };

const selectCls = "w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const MAX = 16384;

/** A text editor for custom Apache directives; saves only what Apache accepts. */
function IncludeEditor({ queryKey, load, save, placeholder }: {
  queryKey: unknown[]; load: () => Promise<Include>; save: (content: string) => Promise<Include>; placeholder: string;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey, queryFn: load, retry: false });
  const [draft, setDraft] = useState<string>();
  const [jobId, setJobId] = useState<string>();
  const m = useMutation({
    mutationFn: (content: string) => save(content),
    onSuccess: (d) => { qc.setQueryData(queryKey, d); setDraft(undefined); setJobId(d.job_id); },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const value = draft ?? q.data.content;
  const dirty = draft !== undefined && draft !== q.data.content;
  return (
    <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); m.mutate(value); }}>
      <textarea aria-label={t("includes.editor")} spellCheck={false} rows={8} maxLength={MAX} value={value} placeholder={placeholder}
        onChange={(e) => { m.reset(); setDraft(e.target.value); }}
        className="w-full rounded-md border border-slate-300 bg-slate-950 px-3 py-2 font-mono text-xs leading-5 text-slate-100 placeholder:text-slate-500 dark:border-slate-700" />
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-slate-500">
        <span>{t("includes.size", { used: new Blob([value]).size, max: MAX })}</span>
      </div>
      {m.isSuccess && !jobId && <Alert kind="success">{t("includes.saved")}</Alert>}
      <JobNotice jobId={jobId} onDone={() => setJobId(undefined)} />
      <ErrorAlert error={m.error} />
      <div className="flex gap-2">
        <Button type="submit" disabled={m.isPending || !dirty}>{m.isPending ? t("includes.checking") : t("includes.check")}</Button>
        <Button type="button" variant="ghost" disabled={!dirty} onClick={() => setDraft(undefined)}>{t("common.cancel")}</Button>
      </div>
    </form>
  );
}

/** The custom directives of every website (Settings). */
export function GlobalIncludeCard() {
  const { t } = useTranslation();
  return (
    <Card className="space-y-3">
      <CardTitle id="includes" className="scroll-mt-24">{t("includes.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("includes.globalHelp")}</p>
      <IncludeEditor queryKey={["web-include", "global"]} placeholder={'Header set X-Powered-By "XCP"'}
        load={() => unwrap(api.GET("/server/web/include"))}
        save={(content) => unwrap(api.PUT("/server/web/include", { body: { content } }))} />
    </Card>
  );
}

/** The custom directives of an account or one of its domains (the admin's account page). */
export function AccountIncludeCard({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const domains = useQuery({
    queryKey: ["domains", accountId], queryFn: () => unwrap(api.GET("/accounts/{id}/domains", { params: { path: { id: accountId } } })), retry: false,
  });
  const [target, setTarget] = useState("");
  const own = (domains.data?.items ?? []).filter((d) => d.kind !== "alias");
  return (
    <Card className="space-y-3">
      <CardTitle id="includes" className="scroll-mt-24">{t("includes.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("includes.accountHelp")}</p>
      <Field id="inc-target" label={t("includes.target")}>
        <select id="inc-target" className={selectCls} value={target} onChange={(e) => setTarget(e.target.value)}>
          <option value="">{t("includes.allSites")}</option>
          {own.map((d) => <option key={d.id} value={d.id}>{d.display_name || d.name}</option>)}
        </select>
      </Field>
      {target === "" ? (
        <IncludeEditor key="account" queryKey={["web-include", "account", accountId]} placeholder={"<Location /status>\n    Require ip 192.0.2.0/24\n</Location>"}
          load={() => unwrap(api.GET("/accounts/{id}/web-include", { params: { path: { id: accountId } } }))}
          save={(content) => unwrap(api.PUT("/accounts/{id}/web-include", { params: { path: { id: accountId } }, body: { content } }))} />
      ) : (
        <IncludeEditor key={target} queryKey={["web-include", "domain", target]} placeholder={"Header set X-Robots-Tag \"noindex\""}
          load={() => unwrap(api.GET("/domains/{id}/web-include", { params: { path: { id: target } } }))}
          save={(content) => unwrap(api.PUT("/domains/{id}/web-include", { params: { path: { id: target } }, body: { content } }))} />
      )}
    </Card>
  );
}
