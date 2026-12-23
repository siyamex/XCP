import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Alert, Button, Card, CardTitle, Field, Spinner } from "../components/ui";
import { useFeature } from "../auth";

type Include = { content: string; job_id?: string };

const selectCls = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const MAX = 16384;

/** A text editor for custom Apache directives; saves only what Apache accepts. */
export function IncludeEditor({ queryKey, load, save, placeholder, max = MAX }: {
  queryKey: unknown[]; load: () => Promise<Include>; save: (content: string) => Promise<Include>; placeholder: string; max?: number;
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
      <textarea aria-label={t("includes.editor")} spellCheck={false} rows={8} maxLength={max} value={value} placeholder={placeholder}
        onChange={(e) => { m.reset(); setDraft(e.target.value); }}
        className="w-full rounded-xl border border-slate-200 bg-slate-950 px-3 py-2 font-mono text-xs leading-5 text-slate-100 placeholder:text-slate-500 dark:border-slate-700" />
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-slate-500">
        <span>{t("includes.size", { used: new Blob([value]).size, max })}</span>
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

type Domain = { id: string; name: string; display_name?: string; kind: string };

/** The customer's own Apache directives of a domain, from a short list (USR-DOM-10, ADR-0087).
 *  The card is not shown when the package does not have the feature. */
/** Only when the package has the feature, so a customer without it is not refused in the page. */
export function UserDirectivesCard(props: { domains: Domain[] }) {
  return useFeature("web_directives") ? <UserDirectivesCardInner {...props} /> : null;
}

function UserDirectivesCardInner({ domains }: { domains: Domain[] }) {
  const { t } = useTranslation();
  const own = domains.filter((d) => d.kind !== "alias");
  const [domainId, setDomainId] = useState("");
  const domain = own.find((d) => d.id === domainId) ?? own[0];
  const probe = useQuery({
    queryKey: ["user-directives", domain?.id],
    queryFn: () => unwrap(api.GET("/domains/{id}/custom-directives", { params: { path: { id: domain!.id } } })),
    enabled: !!domain,
    retry: false,
  });
  if (!domain || (probe.error instanceof ApiError && probe.error.status === 403)) return null;
  return (
    <Card className="space-y-3">
      <CardTitle id="custom-directives" className="scroll-mt-24">{t("userDirectives.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("userDirectives.help")}</p>
      <Field id="ud-domain" label={t("domains.web.domain")}>
        <select id="ud-domain" className={selectCls} value={domain.id} onChange={(e) => setDomainId(e.target.value)}>
          {own.map((d) => <option key={d.id} value={d.id}>{d.display_name || d.name}</option>)}
        </select>
      </Field>
      <IncludeEditor key={domain.id} queryKey={["user-directives", domain.id]} placeholder={'Header set X-Frame-Options "SAMEORIGIN"' + String.fromCharCode(10) + 'ExpiresActive On'}
        load={() => unwrap(api.GET("/domains/{id}/custom-directives", { params: { path: { id: domain.id } } }))}
        save={(content) => unwrap(api.PUT("/domains/{id}/custom-directives", { params: { path: { id: domain.id } }, body: { content } }))} />
    </Card>
  );
}

/** Files of services the admin may write beside what XCP manages, each checked by the service itself (ADM-SRV-11, ADR-0090). */
export function OverridesCard() {
  const { t } = useTranslation();
  const list = useQuery({ queryKey: ["overrides"], queryFn: () => unwrap(api.GET("/server/overrides")), retry: false });
  const [id, setId] = useState("");
  const items = (list.data?.items ?? []).filter((o) => o.installed);
  const current = items.find((o) => o.id === id) ?? items[0];
  return (
    <Card className="space-y-3">
      <CardTitle id="overrides" className="scroll-mt-24">{t("overrides.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("overrides.help")}</p>
      {list.isPending && <Spinner />}
      <ErrorAlert error={list.error} />
      {list.data && !current && <p className="text-sm text-slate-500">{t("overrides.none")}</p>}
      {current && (
        <>
          <Field id="ov-target" label={t("overrides.target")}>
            <select id="ov-target" className={selectCls} value={current.id} onChange={(e) => setId(e.target.value)}>
              {items.map((o) => <option key={o.id} value={o.id}>{t(o.id.startsWith("php-") ? "overrides.php" : `overrides.names.${o.id}`, { version: o.id.slice(4) })} — {o.path}</option>)}
            </select>
          </Field>
          <IncludeEditor key={current.id} queryKey={["override", current.id]} max={32768} placeholder={current.id === "sshd" ? "ClientAliveInterval 120" : current.id === "dovecot" ? "mail_max_userip_connections = 20" : "memory_limit = 512M"}
            load={() => unwrap(api.GET("/server/overrides/{id}", { params: { path: { id: current.id } } }))}
            save={(content) => unwrap(api.PUT("/server/overrides/{id}", { params: { path: { id: current.id } }, body: { content } }))} />
        </>
      )}
    </Card>
  );
}
