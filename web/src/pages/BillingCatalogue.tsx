import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Input, Spinner } from "../components/ui";

type Fraud = components["schemas"]["StoreFraud"];

const areaClass = "mt-1 block w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Checks on new orders: hold some for review, refuse others (ADR-0215). */
export function FraudCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-settings"], queryFn: () => unwrap(api.GET("/billing/settings")) });
  const [edit, setEdit] = useState<Fraud>();
  const save = useMutation({
    mutationFn: (fraud: Fraud) => unwrap(api.PUT("/billing/settings", { body: { site_url: q.data?.site_url ?? "", fraud } })),
    onSuccess: (s) => { qc.setQueryData(["billing-settings"], s); setEdit(undefined); },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const f = edit ?? q.data.fraud;
  const set = (v: Partial<Fraud>) => setEdit({ ...f, ...v });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("catalogue.fraudTitle")}</CardTitle>
      <p className="text-sm text-slate-500">{t("catalogue.fraudHelp")}</p>
      <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={f.review_all} onChange={(e) => set({ review_all: e.target.checked })} />{t("catalogue.reviewAll")}</label>
      <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={f.review_disposable} onChange={(e) => set({ review_disposable: e.target.checked })} />{t("catalogue.reviewDisposable")}</label>
      <label className="block text-sm">{t("catalogue.maxPerIp")}
        <Input className="mt-1 w-28" inputMode="numeric" placeholder="0" value={f.max_per_ip_day || ""} onChange={(e) => set({ max_per_ip_day: parseInt(e.target.value || "0", 10) || 0 })} />
      </label>
      <label className="block text-sm">{t("catalogue.reviewCountries")}
        <Input className="mt-1" placeholder="NG, RU" value={f.review_countries.join(", ")} onChange={(e) => set({ review_countries: e.target.value.split(/[\s,]+/).filter(Boolean) })} />
      </label>
      <label className="block text-sm">{t("catalogue.block")}
        <textarea className={areaClass} rows={4} placeholder={"spam@example.com\n@example.net\n203.0.113.0/24"} value={f.block.join("\n")} onChange={(e) => set({ block: e.target.value.split("\n") })} />
      </label>
      <ErrorAlert error={save.error} />
      <Button disabled={save.isPending} onClick={() => save.mutate({ ...f, block: f.block.map((b) => b.trim()).filter(Boolean) })}>{t("billing.save")}</Button>
      {save.isSuccess && <Alert kind="success">{t("catalogue.saved")}</Alert>}
    </Card>
  );
}

type Order = components["schemas"]["StoreOrder"];
type Line = { description: string; amount_minor: number };

/** Changes an unpaid invoice: its lines (manual and renewal invoices) and its due date (ADR-0216). */
export function EditInvoiceForm({ order: o, onDone }: { order: Order; onDone: () => void }) {
  const { t } = useTranslation();
  const inv = useQuery({ queryKey: ["store-invoice", o.id], queryFn: () => unwrap(api.GET("/store/orders/{id}/invoice", { params: { path: { id: o.id } } })) });
  const [lines, setLines] = useState<{ description: string; amount: string }[]>();
  const [due, setDue] = useState<string>();
  const editable = o.kind === "manual" || o.kind === "renewal";
  const save = useMutation({
    mutationFn: () => {
      const body: { lines?: Line[]; due_at?: string } = {};
      if (lines) body.lines = lines.filter((l) => l.description.trim()).map((l) => ({ description: l.description, amount_minor: Math.round(parseFloat(l.amount || "0") * 100) }));
      if (due) body.due_at = new Date(due + "T12:00:00Z").toISOString();
      return unwrap(api.POST("/billing/orders/{id}/edit", { params: { path: { id: o.id } }, body }));
    },
    onSuccess: onDone,
  });
  if (inv.isPending) return <Spinner />;
  if (!inv.data) return <ErrorAlert error={inv.error} />;
  const shown = lines ?? inv.data.lines.map((l) => ({ description: l.description, amount: (l.amount_minor / 100).toFixed(2) }));
  const set = (i: number, v: Partial<(typeof shown)[number]>) => setLines(shown.map((l, j) => (j === i ? { ...l, ...v } : l)));
  return (
    <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
      <p className="text-sm text-slate-500">{t(editable ? "invoiceEdit.help" : "invoiceEdit.helpDueOnly")}</p>
      {editable && shown.map((l, i) => (
        <div key={i} className="flex gap-2">
          <Input aria-label={t("invoiceEdit.description")} className="flex-1" maxLength={200} value={l.description} onChange={(e) => set(i, { description: e.target.value })} />
          <Input aria-label={t("invoiceEdit.lineAmount")} className="w-28" inputMode="decimal" value={l.amount} onChange={(e) => set(i, { amount: e.target.value })} />
        </div>
      ))}
      {editable && shown.length < 50 && <Button type="button" variant="ghost" onClick={() => setLines([...shown, { description: "", amount: "" }])}>{t("invoiceEdit.addLine")}</Button>}
      <label className="block text-sm">{t("invoiceEdit.dueAt")}
        <Input className="mt-1 w-44" type="date" value={due ?? inv.data.due_at?.slice(0, 10) ?? ""} onChange={(e) => setDue(e.target.value)} />
      </label>
      <ErrorAlert error={save.error} />
      <Button type="submit" disabled={save.isPending || (!lines && !due)}>{t("billing.save")}</Button>
    </form>
  );
}
