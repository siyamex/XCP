import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Spinner } from "../components/ui";
import { fmtDate } from "../lib/format";
import { money } from "./BillingPage";

type Invoice = components["schemas"]["StoreInvoice"];
type Profile = components["schemas"]["BillingProfile"];

/** One invoice (ADR-0171): what is owed and how to pay it, or the paid receipt. Printable. The id in the address is the secret. */
export function InvoiceView({ id, returned }: { id: string; returned: "paid" | "paypal" | "check" | "canceled" | "" }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["store-invoice", id];
  const q = useQuery({
    queryKey: key, retry: false,
    queryFn: () => unwrap(api.GET("/store/orders/{id}/invoice", { params: { path: { id } } })),
    // After a payment the webhook (Stripe) or the capture (PayPal) moves it on; a new account takes a moment more.
    refetchInterval: (x) => (x.state.data?.status === "paid" || (returned === "paid" && x.state.data?.status === "awaiting_payment") ? 3000 : false),
  });
  const capture = useMutation({
    mutationFn: () => unwrap(api.POST(returned === "check" ? "/store/orders/{id}/check-payment" : "/store/orders/{id}/paypal-capture", { params: { path: { id } } })),
    onSettled: () => void qc.invalidateQueries({ queryKey: key }),
  });
  const once = useRef(false);
  useEffect(() => {
    if ((returned === "paypal" || returned === "check") && !once.current) { once.current = true; capture.mutate(); }
  }, [returned, capture]);
  const pay = useMutation({
    mutationFn: (method: string) => unwrap(api.POST("/store/orders/{id}/pay", { params: { path: { id } }, body: { method } })),
    onSuccess: (r) => { if (r.checkout_url) window.location.href = r.checkout_url; },
  });
  if (q.isPending || capture.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const v = q.data;
  const open = v.status === "awaiting_payment";
  return (
    <Card className="space-y-4 print:border-0 print:shadow-none">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <CardTitle>{v.title || (v.number ? t("invoice.numbered", { n: v.number }) : t("invoice.title"))}</CardTitle>
          <div className="text-sm text-slate-500">{t("invoice.made", { date: fmtDate(v.created_at) })}{open && v.due_at ? ` · ${t("invoice.due", { date: fmtDate(v.due_at) })}` : ""}</div>
        </div>
        <span className={statusClass(v.status)}>{t(`invoice.status.${v.status}`)}{v.refunded ? ` · ${t("billing.refunded")}` : ""}</span>
      </div>
      {returned === "canceled" && open && <Alert kind="info">{t("invoice.canceledPayment")}</Alert>}
      {v.status === "paid" && <Alert kind="info">{t(v.kind === "new" ? "store.settingHelp" : "invoice.applying")}</Alert>}
      {v.status === "needs_attention" && <Alert kind="info">{t("invoice.attention")}</Alert>}
      <ErrorAlert error={capture.error ?? pay.error} />
      <div className="grid gap-4 text-sm sm:grid-cols-2">
        <Party title={t("invoice.from")} lines={[v.seller.name, v.seller.address, v.seller.tax_id && `${t("billing.taxId")}: ${v.seller.tax_id}`]} />
        <Party title={t("invoice.to")} lines={buyerLines(v.buyer, v.email, t("billing.taxId"))} />
      </div>
      {v.header && <p className="whitespace-pre-line text-xs text-slate-500">{v.header}</p>}
      <table className="w-full text-left text-sm">
        <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
          <tr><th className="py-2 font-medium">{t("invoice.item")}</th><th className="py-2 text-right font-medium">{t("myPlan.amount")}</th></tr>
        </thead>
        <tbody>
          {(v.lines.length ? v.lines : [{ description: describe(v, t), amount_minor: v.price_minor ?? v.amount_minor }]).map((l, i) => (
            <tr key={i} className="border-t border-slate-100 dark:border-slate-800"><td className="py-2">{l.description}</td><td className="py-2 text-right">{money(l.amount_minor, v.currency)}</td></tr>
          ))}
        </tbody>
        <tfoot className="text-slate-600 dark:text-slate-300">
          {!!v.discount_minor && <Sum label={t("invoice.discount")} value={`-${money(v.discount_minor, v.currency)}`} />}
          {(v.tax_minor > 0 || v.reverse_charge) && <Sum label={t("invoice.net")} value={money(v.net_minor, v.currency)} />}
          {v.tax_minor > 0 && <Sum label={`${v.tax_name || v.seller.tax_name} ${(v.tax_bp ?? v.seller.tax_bp) / 100}%`} value={money(v.tax_minor - (v.tax2_minor ?? 0), v.currency)} />}
          {!!v.tax2_name && <Sum label={`${v.tax2_name} ${(v.tax2_bp ?? 0) / 100}%`} value={money(v.tax2_minor ?? 0, v.currency)} />}
          <Sum label={t("invoice.total")} value={money(v.amount_minor, v.currency)} strong />
          {!!v.credit_minor && <Sum label={t("invoice.credit")} value={`-${money(v.credit_minor, v.currency)}`} />}
          {open && <Sum label={t("invoice.toPay")} value={money(v.due_minor, v.currency)} strong />}
        </tfoot>
      </table>
      {v.reverse_charge && <p className="text-xs text-slate-500">{t("invoice.reverseCharge")}</p>}
      {v.footer && <p className="whitespace-pre-line text-sm text-slate-600 dark:text-slate-300">{v.footer}</p>}
      {!open && v.method && !v.payments?.length && <p className="text-sm text-slate-500">{t("invoice.paidBy", { method: t(`invoice.methods.${v.method}`, { defaultValue: v.method }) })}</p>}
      {!!v.payments?.length && (
        <div className="text-sm">
          <h2 className="font-medium">{t("invoice.payments")}</h2>
          <ul className="text-slate-600 dark:text-slate-400">
            {v.payments.map((p) => <li key={p.id}>{fmtDate(p.created_at)} · {t(`invoice.paymentKinds.${p.kind}`)} {p.kind === "refund" ? "-" : ""}{money(p.amount_minor, p.currency)} · {t(`invoice.methods.${p.method}`, { defaultValue: p.method })}{p.reference && ` · ${p.reference}`}
              {!!p.credit_no && <> · <a className="text-blue-700 hover:underline dark:text-blue-400" href={`/api/v1/store/orders/${encodeURIComponent(id)}/credit-notes/${p.credit_no}`}>{t("invoice.creditNote", { n: p.credit_no })}</a></>}</li>)}
          </ul>
        </div>
      )}
      {open && (
        <div className="space-y-3 print:hidden">
          <div className="flex flex-wrap gap-2">
            {v.methods.includes("stripe") && <Button disabled={pay.isPending} onClick={() => pay.mutate("stripe")}>{t("invoice.payCard", { price: money(v.due_minor, v.currency) })}</Button>}
            {v.methods.includes("paypal") && <Button variant="secondary" disabled={pay.isPending} onClick={() => pay.mutate("paypal")}>{t("invoice.payPayPal")}</Button>}
            {v.gateways?.map((g) => <Button key={g.id} variant="secondary" disabled={pay.isPending} onClick={() => pay.mutate(g.id)}>{t("invoice.payWith", { name: g.name })}</Button>)}
          </div>
          {v.methods.includes("bank") && v.bank_instructions && (
            <div className="rounded-xl border border-slate-200 p-3 text-sm dark:border-slate-700">
              <div className="font-medium">{t("invoice.bank")}</div>
              <p className="whitespace-pre-line">{v.bank_instructions}</p>
              <p className="mt-2">{t("invoice.bankReference")} <span className="select-all rounded bg-slate-100 px-1.5 py-0.5 font-mono font-semibold dark:bg-slate-800">{v.id}</span></p>
              <p className="text-slate-500">{t("invoice.bankReferenceNote")}</p>
            </div>
          )}
          {v.methods.length === 0 && <Alert kind="info">{t("invoice.noMethods")}</Alert>}
        </div>
      )}
      <div className="flex flex-wrap gap-2 print:hidden">
        <Button variant="ghost" onClick={() => window.print()}>{t("store.print")}</Button>
        <a className="inline-flex items-center rounded-xl px-3 py-2 text-sm font-medium text-blue-700 hover:underline dark:text-blue-400" href={`/api/v1/store/orders/${encodeURIComponent(id)}/invoice.pdf`}>{t("store.pdf")}</a>
      </div>
    </Card>
  );
}

function describe(v: Invoice, t: (k: string) => string) {
  const kind = v.kind === "new" ? "" : ` (${t(`invoice.kinds.${v.kind}`)})`;
  return `${v.package}${v.domain ? ` · ${v.domain}` : ""}${kind}`;
}

function buyerLines(b: Profile | undefined, email: string, taxLabel: string) {
  if (!b) return [email];
  const place = [b.postcode, b.city].filter(Boolean).join(" ");
  return [b.company, b.name, b.address, [place, b.region].filter(Boolean).join(", "), b.country?.toUpperCase(), b.tax_id && `${taxLabel}: ${b.tax_id}`, email];
}

function Party({ title, lines }: { title: string; lines: (string | undefined | false)[] }) {
  return (
    <div>
      <div className="text-xs uppercase tracking-wide text-slate-500">{title}</div>
      {lines.filter(Boolean).map((l, i) => <div key={i}>{l}</div>)}
    </div>
  );
}

function Sum({ label, value, strong }: { label: string; value: string; strong?: boolean }) {
  return <tr><td className={strong ? "pt-2 font-semibold" : "pt-1"}>{label}</td><td className={strong ? "pt-2 text-right font-semibold" : "pt-1 text-right"}>{value}</td></tr>;
}

function statusClass(s: string) {
  const base = "rounded-full px-2.5 py-0.5 text-xs font-medium ";
  if (s === "awaiting_payment") return base + "bg-amber-100 text-amber-900 dark:bg-amber-900/40 dark:text-amber-200";
  if (s === "cancelled") return base + "bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300";
  if (s === "needs_attention") return base + "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200";
  return base + "bg-emerald-100 text-emerald-900 dark:bg-emerald-900/40 dark:text-emerald-200";
}
