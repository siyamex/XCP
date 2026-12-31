import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ResellerNameserversCard } from "../components/CustomNameservers";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Input, Spinner } from "../components/ui";

type Rec = components["schemas"]["ZoneTemplateRecord"];

const types = ["A", "AAAA", "CNAME", "MX", "TXT", "SRV", "CAA"];
const selectClass = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** The reseller's own zone template for their customers' new domains (RSL-DNS-03, ADR-0081). */
export function ResellerDnsTemplatePage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["reseller-dns-template"], queryFn: () => unwrap(api.GET("/reseller/dns-template")), retry: false });
  const [rows, setRows] = useState<Rec[]>();
  useEffect(() => {
    if (q.data) setRows(q.data.records.map((r) => ({ ...r })));
  }, [q.data]);
  const save = useMutation({
    mutationFn: (records: Rec[]) => unwrap(api.PUT("/reseller/dns-template", { body: { records } })),
    onSuccess: (d) => qc.setQueryData(["reseller-dns-template"], d),
  });
  if (q.isPending || !rows) return q.error ? <ErrorAlert error={q.error} /> : <Spinner />;
  const set = (i: number, patch: Partial<Rec>) => setRows(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("resellerDns.title")}</h1>
      <ResellerNameserversCard />
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("resellerDns.intro")}</p>
      <Alert kind="info">{q.data!.custom ? t("resellerDns.custom") : t("resellerDns.server")}</Alert>
      <Card className="space-y-3">
        <CardTitle>{t("resellerDns.records")}</CardTitle>
        <p className="text-sm text-slate-500">{t("resellerDns.help")}</p>
        <form onSubmit={(e) => { e.preventDefault(); save.mutate(rows.filter((r) => r.name.trim() && r.content.trim())); }} className="space-y-3">
          {rows.map((r, i) => (
            <div key={i} className="grid grid-cols-[1fr_7rem_2fr_auto] gap-2">
              <Input aria-label={t("dns.name")} value={r.name} onChange={(e) => set(i, { name: e.target.value })} />
              <select aria-label={t("dns.type")} className={selectClass} value={r.type} onChange={(e) => set(i, { type: e.target.value })}>
                {(types.includes(r.type) ? types : [...types, r.type]).map((ty) => <option key={ty} value={ty}>{ty}</option>)}
              </select>
              <Input aria-label={t("dns.value")} value={r.content} onChange={(e) => set(i, { content: e.target.value })} />
              <Button type="button" variant="ghost" onClick={() => setRows(rows.filter((_, j) => j !== i))}>{t("common.delete")}</Button>
            </div>
          ))}
          <div className="flex flex-wrap gap-2">
            <Button type="button" variant="secondary" disabled={rows.length >= q.data!.max_records} onClick={() => setRows([...rows, { name: "", type: "A", content: "" }])}>{t("dns.settings.addTemplateRecord")}</Button>
            <Button type="button" variant="secondary" onClick={() => setRows(q.data!.server.map((r) => ({ ...r })))}>{t("resellerDns.startFromServer")}</Button>
          </div>
          <ErrorAlert error={save.error} />
          {save.isSuccess && <Alert kind="success">{t("resellerDns.saved")}</Alert>}
          <div className="flex flex-wrap gap-2">
            <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
            {q.data!.custom && <Button type="button" variant="secondary" disabled={save.isPending} onClick={() => window.confirm(t("resellerDns.confirmClear")) && save.mutate([])}>{t("resellerDns.useServer")}</Button>}
          </div>
        </form>
      </Card>
    </div>
  );
}
