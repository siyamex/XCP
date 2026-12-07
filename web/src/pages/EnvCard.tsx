import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

type Domain = components["schemas"]["Domain"];
type Var = components["schemas"]["EnvVar"];

const selectClass = "rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Environment variables of a domain's scripts and apps (USR-ADV-05, ADR-0076). */
export function EnvCard({ domains, onStarted }: { domains: Domain[]; onStarted: (r: { job_id?: string }) => void }) {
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
      <CardTitle id="env" className="scroll-mt-24">{t("domains.env.title")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("domains.env.hint")}</p>
      <Field id="env-domain" label={t("domains.web.domain")}>
        <select id="env-domain" className={selectClass} value={domain.id} onChange={(e) => setDomainId(e.target.value)}>
          {own.map((d) => <option key={d.id} value={d.id}>{d.display_name || d.name}</option>)}
        </select>
      </Field>
      {q.isPending && <Spinner />}
      {q.isError && <ErrorAlert error={q.error} />}
      {q.data && <EnvForm key={domain.id} domain={domain} initial={q.data.env ?? []} onStarted={onStarted} />}
    </Card>
  );
}

function EnvForm({ domain, initial, onStarted }: { domain: Domain; initial: Var[]; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [rows, setRows] = useState<Var[]>(initial.map((v) => ({ ...v })));
  const [show, setShow] = useState(false);
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/domains/{id}/env", {
      params: { path: { id: domain.id } },
      body: { vars: rows.filter((r) => r.name.trim() !== "").map((r) => ({ name: r.name.trim(), value: r.value })) },
    })),
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: ["web-settings", domain.id] });
      onStarted(r);
    },
  });
  const set = (i: number, patch: Partial<Var>) => setRows(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  return (
    <form className="mt-4 space-y-3" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
      {rows.length === 0 && <p className="text-sm text-slate-500">{t("domains.env.none")}</p>}
      {rows.map((r, i) => (
        <div key={i} className="grid gap-2 sm:grid-cols-[1fr_2fr_auto]">
          <Input aria-label={t("domains.env.name")} placeholder="APP_ENV" className="font-mono" value={r.name} maxLength={64} onChange={(e) => set(i, { name: e.target.value })} />
          <Input aria-label={t("domains.env.value")} type={show ? "text" : "password"} autoComplete="off" className="font-mono" value={r.value} maxLength={1024} onChange={(e) => set(i, { value: e.target.value })} />
          <Button type="button" variant="secondary" onClick={() => setRows(rows.filter((_, j) => j !== i))}>{t("domains.env.remove")}</Button>
        </div>
      ))}
      <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={show} onChange={(e) => setShow(e.target.checked)} />{t("domains.env.show")}</label>
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="secondary" disabled={rows.length >= 50} onClick={() => setRows([...rows, { name: "", value: "" }])}>{t("domains.env.add")}</Button>
        <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
      </div>
      <p className="text-xs text-slate-500">{t("domains.env.reserved")}</p>
      <ErrorAlert error={save.error} />
      {save.isSuccess && <Alert kind="success">{t("domains.env.saved")}</Alert>}
    </form>
  );
}
