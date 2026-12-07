import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

type Domain = components["schemas"]["Domain"];
type Maintenance = components["schemas"]["Maintenance"];

const selectClass = "rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const areaClass = "w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** The maintenance page of a domain (USR-WEB-12, ADR-0071). */
export function MaintenanceCard({ domains, onStarted }: { domains: Domain[]; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const own = domains.filter((d) => d.kind !== "alias");
  const [domainId, setDomainId] = useState("");
  const domain = own.find((d) => d.id === domainId) ?? own[0];
  const q = useQuery({
    queryKey: ["web-settings", domain?.id],
    queryFn: () => unwrap(api.GET("/domains/{id}/web", { params: { path: { id: domain!.id } } })),
    enabled: !!domain,
    retry: false,
  });
  if (!domain) return null;
  return (
    <Card>
      <CardTitle id="maintenance" className="scroll-mt-24">{t("domains.maintenance.title")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("domains.maintenance.hint")}</p>
      <Field id="mt-domain" label={t("domains.web.domain")}>
        <select id="mt-domain" className={selectClass} value={domain.id} onChange={(e) => setDomainId(e.target.value)}>
          {own.map((d) => <option key={d.id} value={d.id}>{d.display_name || d.name}</option>)}
        </select>
      </Field>
      {q.isPending && <Spinner />}
      {q.isError && <ErrorAlert error={q.error} />}
      {q.data && <MaintenanceForm key={domain.id} domain={domain} initial={q.data.maintenance ?? { enabled: false, title: "", message: "", retry_minutes: 60, allow: [] }} onStarted={onStarted} />}
    </Card>
  );
}

function MaintenanceForm({ domain, initial, onStarted }: { domain: Domain; initial: Maintenance; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [on, setOn] = useState(initial.enabled);
  const [title, setTitle] = useState(initial.title);
  const [message, setMessage] = useState(initial.message);
  const [retry, setRetry] = useState(String(initial.retry_minutes || 60));
  const [allow, setAllow] = useState(initial.allow.join("\n"));
  const save = useMutation({
    mutationFn: (enabled: boolean) => unwrap(api.PUT("/domains/{id}/maintenance", {
      params: { path: { id: domain.id } },
      body: { enabled, title: title.trim(), message: message.trim(), retry_minutes: Number(retry) || 60, allow: allow.split(/[\s,]+/).filter(Boolean) },
    })),
    onSuccess: (r, enabled) => {
      setOn(enabled);
      void qc.invalidateQueries({ queryKey: ["web-settings", domain.id] });
      onStarted(r);
    },
  });
  return (
    <form className="mt-4 space-y-4" onSubmit={(e) => { e.preventDefault(); save.mutate(on); }}>
      {on && <Alert kind="info">{t("domains.maintenance.isOn", { domain: domain.display_name || domain.name })}</Alert>}
      <Field id="mt-title" label={t("domains.maintenance.pageTitle")}>
        <Input id="mt-title" value={title} maxLength={80} placeholder={t("domains.maintenance.titleDefault")} onChange={(e) => setTitle(e.target.value)} />
      </Field>
      <Field id="mt-message" label={t("domains.maintenance.message")}>
        <textarea id="mt-message" className={areaClass} rows={3} maxLength={500} value={message} placeholder={t("domains.maintenance.messageDefault")} onChange={(e) => setMessage(e.target.value)} />
      </Field>
      <div className="grid gap-4 sm:grid-cols-2">
        <Field id="mt-retry" label={t("domains.maintenance.retry")}>
          <Input id="mt-retry" type="number" min={1} max={1440} value={retry} onChange={(e) => setRetry(e.target.value)} />
        </Field>
        <Field id="mt-allow" label={t("domains.maintenance.allow")}>
          <textarea id="mt-allow" className={`${areaClass} font-mono`} rows={2} value={allow} placeholder="203.0.113.9" onChange={(e) => setAllow(e.target.value)} />
        </Field>
      </div>
      <p className="text-xs text-slate-500">{t("domains.maintenance.allowHint")}</p>
      <div className="flex flex-wrap gap-2">
        {!on && <Button type="button" disabled={save.isPending} onClick={() => window.confirm(t("domains.maintenance.confirmOn", { domain: domain.display_name || domain.name })) && save.mutate(true)}>{t("domains.maintenance.turnOn")}</Button>}
        {on && <Button type="button" disabled={save.isPending} onClick={() => save.mutate(false)}>{t("domains.maintenance.turnOff")}</Button>}
        {on && <Button type="submit" variant="secondary" disabled={save.isPending}>{t("domains.maintenance.saveText")}</Button>}
        {!on && <Button type="submit" variant="secondary" disabled={save.isPending}>{t("domains.maintenance.saveText")}</Button>}
      </div>
      <ErrorAlert error={save.error} />
    </form>
  );
}
