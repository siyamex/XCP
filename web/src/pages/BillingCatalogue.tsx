import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Input, Spinner } from "../components/ui";
import { fmtDateTime } from "../lib/format";
import { money } from "./BillingPage";
import { RECURRING } from "./BillingAdmin";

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
  const [mv, setMv] = useState({ package_id: "", cycle: "", price: "" }); // ADR-0236: a new hosting order
  const isNew = o.kind === "new";
  const prices = useQuery({ queryKey: ["billing-prices"], enabled: isNew, queryFn: () => unwrap(api.GET("/billing/prices")), retry: false });
  const editable = o.kind === "manual" || o.kind === "renewal";
  const save = useMutation({
    mutationFn: () => {
      const body: { lines?: Line[]; due_at?: string; package_id?: string; cycle?: string; price_minor?: number } = {};
      if (mv.package_id) body.package_id = mv.package_id;
      if (mv.cycle) body.cycle = mv.cycle;
      if (mv.price) body.price_minor = Math.round(parseFloat(mv.price) * 100);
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
      {isNew && (
        <div className="flex flex-wrap items-end gap-2">
          <label className="text-sm">{t("orderEdit.package")}
            <select className="mt-1 block rounded-xl border border-slate-200 bg-white px-2 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={mv.package_id} onChange={(e) => setMv({ ...mv, package_id: e.target.value })}>
              <option value="">{t("orderEdit.keep", { now: inv.data.package })}</option>
              {prices.data?.items.filter((p) => p.currency.toLowerCase() === o.currency.toLowerCase()).map((p) => <option key={p.package_id} value={p.package_id}>{p.name}</option>)}
            </select>
          </label>
          <label className="text-sm">{t("orderEdit.cycle")}
            <select className="mt-1 block rounded-xl border border-slate-200 bg-white px-2 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={mv.cycle} onChange={(e) => setMv({ ...mv, cycle: e.target.value })}>
              <option value="">{t("orderEdit.keep", { now: inv.data.cycle ? t(`billing.cycles.${inv.data.cycle}`) : "-" })}</option>
              {RECURRING.map((c) => <option key={c} value={c}>{t(`billing.cycles.${c}`)}</option>)}
            </select>
          </label>
          <label className="text-sm">{t("orderEdit.price", { cur: o.currency.toUpperCase() })}
            <Input className="mt-1 w-28" inputMode="decimal" placeholder={t("orderEdit.fromStore")} value={mv.price} onChange={(e) => setMv({ ...mv, price: e.target.value })} />
          </label>
          <p className="w-full text-xs text-slate-500">{t("orderEdit.help")}</p>
        </div>
      )}
      <label className="block text-sm">{t("invoiceEdit.dueAt")}
        <Input className="mt-1 w-44" type="date" value={due ?? inv.data.due_at?.slice(0, 10) ?? ""} onChange={(e) => setDue(e.target.value)} />
      </label>
      <ErrorAlert error={save.error} />
      <Button type="submit" disabled={save.isPending || (!lines && !due && !mv.package_id && !mv.cycle && !mv.price)}>{t("billing.save")}</Button>
    </form>
  );
}

/** Saves data as a JSON file in the browser's downloads. */
function downloadJSON(name: string, data: unknown) {
  const a = document.createElement("a");
  a.href = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: "application/json" }));
  a.download = name;
  a.click();
  URL.revokeObjectURL(a.href);
}

/** The card the customer's invoices are charged to, which they can remove (ADR-0222). */
export function MyCardCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["my-card"], queryFn: () => unwrap(api.GET("/me/billing/card")) });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/me/billing/card")), onSuccess: () => qc.invalidateQueries({ queryKey: ["my-card"] }) });
  const card = q.data?.card;
  if (!card) return null;
  return (
    <Card className="space-y-2">
      <CardTitle>{t("cards.title")}</CardTitle>
      <p className="text-sm">{t("cards.card", { brand: card.brand.toUpperCase(), last4: card.last4, exp: card.exp })}</p>
      <p className="text-sm text-slate-500">{t("cards.help")}</p>
      <ErrorAlert error={remove.error} />
      <Button variant="ghost" disabled={remove.isPending} onClick={() => window.confirm(t("cards.confirm")) && remove.mutate()}>{t("cards.remove")}</Button>
    </Card>
  );
}

/** The customer takes a copy of everything the store holds about them (ADR-0217). */
export function MyDataCard() {
  const { t } = useTranslation();
  const get = useMutation({ mutationFn: () => unwrap(api.GET("/me/billing/export")), onSuccess: (d) => downloadJSON("my-data.json", d) });
  return (
    <Card className="space-y-2">
      <CardTitle>{t("crm.myData")}</CardTitle>
      <p className="text-sm text-slate-500">{t("crm.myDataHelp")}</p>
      <ErrorAlert error={get.error} />
      <Button variant="secondary" disabled={get.isPending} onClick={() => get.mutate()}>{t("crm.download")}</Button>
    </Card>
  );
}

/** An account's history across billing, emails, tickets and the audit log, with its data export (ADR-0217). */
export function TimelineCard({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const q = useQuery({ queryKey: ["billing-timeline", accountId], enabled: open, queryFn: () => unwrap(api.GET("/billing/accounts/{id}/timeline", { params: { path: { id: accountId } } })) });
  const get = useMutation({ mutationFn: () => unwrap(api.GET("/billing/accounts/{id}/export", { params: { path: { id: accountId } } })), onSuccess: (d) => downloadJSON(`customer-${accountId}.json`, d) });
  return (
    <Card className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <CardTitle>{t("crm.timeline")}</CardTitle>
        <div className="flex gap-2">
          <Button variant="ghost" aria-expanded={open} onClick={() => setOpen(!open)}>{t(open ? "crm.hide" : "crm.show")}</Button>
          <Button variant="secondary" disabled={get.isPending} onClick={() => get.mutate()}>{t("crm.export")}</Button>
        </div>
      </div>
      <ErrorAlert error={get.error ?? q.error} />
      {open && (q.isPending ? <Spinner /> : q.data && (
        <ol className="max-h-96 space-y-1 overflow-y-auto text-sm">
          {q.data.items.map((h, i) => (
            <li key={i} className="flex gap-3">
              <span className="w-36 shrink-0 text-xs text-slate-500">{fmtDateTime(h.at)}</span>
              <span className="w-16 shrink-0 text-xs font-medium uppercase text-slate-500">{t(`crm.kinds.${h.kind}`, { defaultValue: h.kind })}</span>
              <span className="min-w-0 break-words">{h.text}</span>
            </li>
          ))}
          {q.data.items.length === 0 && <li className="text-slate-500">{t("crm.empty")}</li>}
        </ol>
      ))}
    </Card>
  );
}

/** How long gone customers stay on invoices, and forgetting one now (ADR-0217). */
export function PrivacyCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-settings"], queryFn: () => unwrap(api.GET("/billing/settings")) });
  const [years, setYears] = useState<string>();
  const [email, setEmail] = useState("");
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/billing/settings", { body: { site_url: q.data?.site_url ?? "", privacy: { retention_years: parseInt(years || "0", 10) || 0 } } })),
    onSuccess: (s) => { qc.setQueryData(["billing-settings"], s); setYears(undefined); },
  });
  const erase = useMutation({ mutationFn: () => unwrap(api.POST("/billing/privacy/erase", { body: { email } })) });
  if (!q.data) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  return (
    <Card className="space-y-3">
      <CardTitle>{t("crm.privacyTitle")}</CardTitle>
      <p className="text-sm text-slate-500">{t("crm.privacyHelp")}</p>
      <div className="flex flex-wrap items-end gap-2">
        <label className="text-sm">{t("crm.retention")}<Input className="mt-1 w-24" inputMode="numeric" placeholder="0" value={years ?? String(q.data.privacy.retention_years || "")} onChange={(e) => setYears(e.target.value)} /></label>
        <Button variant="secondary" disabled={save.isPending || years === undefined} onClick={() => save.mutate()}>{t("billing.save")}</Button>
      </div>
      <ErrorAlert error={save.error} />
      <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); if (window.confirm(t("crm.confirmErase", { email }))) erase.mutate(); }}>
        <label className="text-sm">{t("crm.eraseEmail")}<Input className="mt-1 w-72" type="email" required value={email} onChange={(e) => setEmail(e.target.value)} /></label>
        <Button type="submit" variant="ghost" disabled={erase.isPending}>{t("crm.erase")}</Button>
      </form>
      <ErrorAlert error={erase.error} />
      {erase.data && <Alert kind="success">{t("crm.erased", erase.data)}</Alert>}
    </Card>
  );
}

/** One action on the unpaid invoices ticked in the list (ADR-0218). */
export function BulkBar({ ids, onDone }: { ids: string[]; onDone: () => void }) {
  const { t } = useTranslation();
  const [method, setMethod] = useState("bank");
  const run = useMutation({
    mutationFn: (action: "cancel" | "remind" | "mark_paid") => unwrap(api.POST("/billing/orders/bulk", { body: { ids, action, method } })),
  });
  const failed = run.data?.items.filter((r) => !r.ok) ?? [];
  return (
    <div className="mx-4 my-2 space-y-2 rounded-xl bg-slate-50 p-3 text-sm dark:bg-slate-900/40">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{t("bulk.picked", { n: ids.length })}</span>
        <Button variant="secondary" disabled={run.isPending} onClick={() => run.mutate("remind")}>{t("bulk.remind")}</Button>
        <select aria-label={t("billing2.paidHow")} className="rounded-xl border border-slate-200 bg-white px-2 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={method} onChange={(e) => setMethod(e.target.value)}>
          {["bank", "cash", "cheque", "card", "stripe", "paypal", "other"].map((m) => <option key={m} value={m}>{t(`invoice.methods.${m}`)}</option>)}
        </select>
        <Button variant="secondary" disabled={run.isPending} onClick={() => window.confirm(t("bulk.confirmPaid", { n: ids.length })) && run.mutate("mark_paid")}>{t("bulk.markPaid")}</Button>
        <Button variant="ghost" disabled={run.isPending} onClick={() => window.confirm(t("bulk.confirmCancel", { n: ids.length })) && run.mutate("cancel")}>{t("bulk.cancel")}</Button>
        {run.data && <Button variant="ghost" onClick={onDone}>{t("bulk.done")}</Button>}
      </div>
      <ErrorAlert error={run.error} />
      {run.data && <p>{t("bulk.result", { ok: run.data.items.length - failed.length, failed: failed.length })}</p>}
      {failed.length > 0 && <ul className="text-xs text-red-700 dark:text-red-400">{failed.map((r) => <li key={r.id}>{r.id}: {r.error}</li>)}</ul>}
    </div>
  );
}

/** Stripe's paid checkouts and the invoices' payment records, checked against each other (ADR-0218). */
export function ReconcileCard() {
  const { t } = useTranslation();
  const year = new Date().getUTCFullYear();
  const [from, setFrom] = useState(`${year}-${String(new Date().getUTCMonth() + 1).padStart(2, "0")}-01`);
  const [to, setTo] = useState(new Date().toISOString().slice(0, 10));
  const run = useMutation({ mutationFn: () => unwrap(api.GET("/billing/reconcile", { params: { query: { from, to } } })) });
  const r = run.data;
  return (
    <Card className="space-y-3">
      <CardTitle>{t("reconcile.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("reconcile.help")}</p>
      <div className="flex flex-wrap items-end gap-2">
        <label className="text-sm">{t("reconcile.from")}<Input className="mt-1" type="date" value={from} onChange={(e) => setFrom(e.target.value)} /></label>
        <label className="text-sm">{t("reconcile.to")}<Input className="mt-1" type="date" value={to} onChange={(e) => setTo(e.target.value)} /></label>
        <Button disabled={run.isPending} onClick={() => run.mutate()}>{t("reconcile.run")}</Button>
      </div>
      <ErrorAlert error={run.error} />
      {r && <>
        <p className="text-sm">{r.stripe ? t("reconcile.checked", { n: r.checked }) : t("reconcile.noStripe")}{r.unrecorded > 0 && ` ${t("reconcile.unrecorded", { n: r.unrecorded })}`}</p>
        {r.error && <Alert kind="error">{r.error}</Alert>}
        {r.truncated && <Alert kind="info">{t("reconcile.truncated")}</Alert>}
        {r.issues.length === 0 ? <Alert kind="success">{t("reconcile.allGood")}</Alert> : (
          <ul className="space-y-1 text-sm">
            {r.issues.map((m, i) => <li key={i}><a className="font-mono text-xs hover:underline" href={`/store?invoice=${m.order_id}`} target="_blank" rel="noreferrer">{m.order_id}</a> {m.reference && <span className="text-xs text-slate-500">{m.reference}</span>} · {m.detail}</li>)}
          </ul>
        )}
      </>}
    </Card>
  );
}

/** The figures the monthly report leaves out: by day and week, by customer and way of paying, retention, domains, tickets (ADR-0220). */
export function InsightsCard({ from, to }: { from: string; to: string }) {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["billing-insights", from, to], retry: false, queryFn: () => unwrap(api.GET("/billing/insights", { params: { query: { from, to } } })) });
  const r = q.data;
  const th = "px-3 py-2 font-medium";
  const td = "px-3 py-2";
  const table = (head: string[], rows: (string | number)[][]) => (
    <table className="w-full text-left text-sm">
      <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800"><tr>{head.map((h) => <th key={h} className={th}>{t(h)}</th>)}</tr></thead>
      <tbody>{rows.map((row, i) => <tr key={i} className="border-t border-slate-100 dark:border-slate-800">{row.map((c, j) => <td key={j} className={td}>{c}</td>)}</tr>)}</tbody>
    </table>
  );
  return (
    <Card className="space-y-4 overflow-x-auto">
      <CardTitle>{t("insights.title")}</CardTitle>
      {q.isPending ? <Spinner /> : !r ? <ErrorAlert error={q.error} /> : <>
        <div className="grid gap-3 text-sm sm:grid-cols-2">
          <p>{t("insights.domains", { active: r.domains.active, expiring: r.domains.expiring_30_days, registered: r.domains.registered, transfers: r.domains.transfers, renewed: r.domains.renewed })}</p>
          <p>{t("insights.tickets", { opened: r.tickets.opened, closed: r.tickets.closed, open: r.tickets.open_now })}</p>
        </div>
        {r.days.length > 0 && <><h3 className="font-medium">{t("insights.byDay")}</h3>{table(["insights.period", "insights.invoices", "insights.total"], r.days.map((d) => [d.period, d.invoices, money(d.total_minor, d.currency)]))}</>}
        <h3 className="font-medium">{t("insights.byWeek")}</h3>
        {table(["insights.period", "insights.invoices", "insights.total"], r.weeks.map((d) => [d.period, d.invoices, money(d.total_minor, d.currency)]))}
        <h3 className="font-medium">{t("insights.byMethod")}</h3>
        {table(["insights.method", "insights.payments", "insights.in", "insights.out"], r.methods.map((m) => [m.method, m.payments, money(m.amount_minor, m.currency), money(m.refunded_minor, m.currency)]))}
        <h3 className="font-medium">{t("insights.byCustomer")}</h3>
        {table(["insights.customer", "insights.invoices", "insights.total"], r.customers.map((c) => [c.customer, c.invoices, money(c.total_minor, c.currency)]))}
        <h3 className="font-medium">{t("insights.cohorts")}</h3>
        <p className="text-xs text-slate-500">{t("insights.cohortsHelp")}</p>
        {table(["insights.month", "insights.new", "insights.still"], r.cohorts.map((c) => [c.month, c.new, `${c.active} (${c.new ? Math.round((100 * c.active) / c.new) : 0}%)`]))}
      </>}
    </Card>
  );
}
