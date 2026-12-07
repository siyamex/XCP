import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Alert, Button, Card, CardTitle, Field, Spinner } from "../components/ui";

type Domain = components["schemas"]["Domain"];

const selectClass = "rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** A temporary name to look at a site before its DNS points here (USR-DOM-08, ADR-0088). */
export function PreviewCard({ domains }: { domains: Domain[] }) {
  const { t } = useTranslation();
  const own = domains.filter((d) => d.kind !== "alias" && !d.name.startsWith("*."));
  const [domainId, setDomainId] = useState("");
  const domain = own.find((d) => d.id === domainId) ?? own[0];
  const q = useQuery({
    queryKey: ["web-settings", domain?.id],
    queryFn: () => unwrap(api.GET("/domains/{id}/web", { params: { path: { id: domain!.id } } })),
    enabled: !!domain,
    retry: false,
  });
  if (!domain || (q.data && !q.data.preview_available)) return null;
  return (
    <Card className="space-y-3">
      <CardTitle id="preview" className="scroll-mt-24">{t("preview.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("preview.hint")}</p>
      <Field id="pv-domain" label={t("domains.web.domain")}>
        <select id="pv-domain" className={selectClass} value={domain.id} onChange={(e) => setDomainId(e.target.value)}>
          {own.map((d) => <option key={d.id} value={d.id}>{d.display_name || d.name}</option>)}
        </select>
      </Field>
      {q.isPending && <Spinner />}
      {q.isError && <ErrorAlert error={q.error} />}
      {q.data && <PreviewForm key={domain.id} domainId={domain.id} on={!!q.data.preview} host={q.data.preview_host ?? ""} />}
    </Card>
  );
}

function PreviewForm({ domainId, on, host }: { domainId: string; on: boolean; host: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [jobId, setJobId] = useState<string>();
  const set = useMutation({
    mutationFn: (enabled: boolean) => unwrap(api.PUT("/domains/{id}/preview", { params: { path: { id: domainId } }, body: { enabled } })),
    onSuccess: (r) => {
      setJobId(r.job_id);
      void qc.invalidateQueries({ queryKey: ["web-settings", domainId] });
    },
  });
  return (
    <div className="space-y-3">
      {on && host && (
        <Alert kind="info">
          {t("preview.on")} <a className="font-mono underline" href={`http://${host}/`} target="_blank" rel="noopener noreferrer">http://{host}/</a>
        </Alert>
      )}
      <ErrorAlert error={set.error} />
      <JobNotice jobId={jobId} onDone={() => setJobId(undefined)} />
      <Button type="button" disabled={set.isPending} onClick={() => set.mutate(!on)}>{on ? t("preview.turnOff") : t("preview.turnOn")}</Button>
      <p className="text-xs text-slate-500">{t("preview.note")}</p>
    </div>
  );
}
