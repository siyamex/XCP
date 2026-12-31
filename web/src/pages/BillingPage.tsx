import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { useMe } from "../auth";
import { fmtDateTime } from "../lib/format";
import { cn } from "../lib/cn";
import { OfferedDomainsCard } from "./OfferedDomainsCard";
import { BulkBar, EditInvoiceForm, FraudCard, PrivacyCard, ReconcileCard } from "./BillingCatalogue";
import { EmailLogCard, EmailTextsCard, GatewayLogCard } from "./BillingLogs";
import { BundlesCard } from "./BundlesCard";
import { CustomerGroupsCard, CustomerMetaCard, DownloadsAdminCard, DuplicatesCard, QuotesCard } from "./CustomersCards";
import { AccountBilling, AddonsAdminCard, AffiliatesAdminCard, CouponsCard, DeliveriesCard, DomainRegistrationsCard, ItemsCard, MoreSettingsCard, RECURRING, ReportsCard } from "./BillingAdmin";
import { RegistrarCard } from "./RegistrarCard";

type Plan = components["schemas"]["StorePlan"];
type Order = components["schemas"]["StoreOrder"];

export const money = (minor: number, cur: string) => new Intl.NumberFormat(undefined, { style: "currency", currency: cur.toUpperCase() }).format(minor / 100);

/** The query that names the caller's store on public store addresses: a reseller's own store (ADR-0182), or none for the admins'. */
function useStoreQuery() {
  const me = useMe().data;
  return me?.role === "reseller" ? `seller=${encodeURIComponent(me.username)}` : "";
}

/** The storefront: Stripe keys, prices of the packages, and the orders (ADR-0127). A reseller runs a store of their own (ADR-0182). */
export function BillingPage() {
  const { t } = useTranslation();
  const sq = useStoreQuery();
  const admin = !sq;
  const staff = useMe().data?.staff_areas; // a staff login without the store's settings area does not get that tab (ADR-0208)
  const tabs = (admin ? TABS : TABS.filter((k) => k !== "domains" && k !== "reports")).filter((k) => k !== "settings" || !staff || staff.includes("billing_settings"));
  const [tab, setTab] = useState<Tab>(() => tabs.find((k) => window.location.hash === `#${k}`) ?? "orders");
  const choose = (k: Tab) => { setTab(k); window.history.replaceState(null, "", `#${k}`); };
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("billing.title")}</h1>
      <p className="text-sm text-slate-500">{t("billing.intro", { path: sq ? `/store?${sq}` : "/store" })}{admin && ` ${t("billing.introDomains")}`}</p>
      {!admin && <p className="text-sm text-slate-500">{t("billing.resellerHelp")}</p>}
      <div className="flex flex-wrap gap-1 border-b border-slate-200 dark:border-slate-800" role="tablist">
        {tabs.map((k) => (
          <button key={k} type="button" role="tab" aria-selected={tab === k} onClick={() => choose(k)}
            className={cn("-mb-px border-b-2 px-3 py-2 text-sm font-medium", tab === k ? "border-brand text-brand" : "border-transparent text-slate-500 hover:text-slate-800 dark:hover:text-slate-200")}>
            {t(`billing.tabs.${k}`)}
          </button>
        ))}
      </div>
      {tab === "orders" && <><SummaryCard />{admin && <DeliveriesCard />}<OrdersCard />{admin && <QuotesCard />}</>}
      {tab === "products" && <><PricesCard />{admin && <><AddonsAdminCard /><BundlesCard /><CouponsCard /><AffiliatesAdminCard /></>}<DownloadsAdminCard admin={admin} /></>}
      {tab === "customers" && <><SubscriptionsCard /><CustomerGroupsCard /><DuplicatesCard /></>}
      {tab === "domains" && admin && <><OfferedDomainsCard /><DomainPricesCard /><DomainRegistrationsCard /></>}
      {tab === "reports" && admin && <ReportsCard />}
      {tab === "logs" && <><ReconcileCard /><EmailLogCard /><GatewayLogCard /></>}
      {tab === "settings" && <><SettingsCard />{admin && <RegistrarCard />}<MoreSettingsCard admin={admin} /><FraudCard />{admin && <PrivacyCard />}<EmailTextsCard /></>}
    </div>
  );
}

const TABS = ["orders", "products", "customers", "domains", "reports", "logs", "settings"] as const;
type Tab = (typeof TABS)[number];

function SettingsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-settings"], queryFn: () => unwrap(api.GET("/billing/settings")), retry: false });
  const sq = useStoreQuery();
  const [key, setKey] = useState("");
  const [hook, setHook] = useState("");
  const [site, setSite] = useState<string>();
  const [seller, setSeller] = useState<components["schemas"]["StoreSeller"]>();
  const [page, setPage] = useState<components["schemas"]["StorePageText"]>();
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/billing/settings", { body: { stripe_key: key, stripe_webhook_secret: hook, site_url: site ?? q.data?.site_url ?? "", seller: seller ?? q.data?.seller, page: page ?? q.data?.page } })),
    onSuccess: () => { setKey(""); setHook(""); void qc.invalidateQueries({ queryKey: ["billing-settings"] }); },
  });
  const remove = useMutation({
    mutationFn: () => unwrap(api.PUT("/billing/settings", { body: { stripe_remove: true, site_url: q.data?.site_url ?? "" } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["billing-settings"] }),
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const s = q.data;
  const hookUrl = `${site ?? s.site_url ?? ""}/api/v1/store/stripe-webhook${sq && `?${sq}`}`;
  return (
    <Card className="space-y-3">
      <CardTitle>{t("billing.stripe")}</CardTitle>
      <p className="text-sm text-slate-500">{t("billing.stripeHelp", { url: hookUrl })}</p>
      {s.stripe_key_set && s.stripe_webhook_set && <Alert kind="info">{t("billing.saved")}</Alert>}
      <form className="grid gap-3 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        <Field id="b-site" label={t("billing.siteUrl")}>
          <Input id="b-site" required placeholder="https://panel.example.com" value={site ?? s.site_url} onChange={(e) => setSite(e.target.value)} />
        </Field>
        <span />
        <Field id="b-key" label={t("billing.secretKey")}>
          <Input id="b-key" type="password" autoComplete="new-password" value={key} placeholder={s.stripe_key_set ? t("billing.keep") : "sk_live_..."} onChange={(e) => setKey(e.target.value)} />
        </Field>
        <Field id="b-hook" label={t("billing.webhookSecret")}>
          <Input id="b-hook" type="password" autoComplete="new-password" value={hook} placeholder={s.stripe_webhook_set ? t("billing.keep") : "whsec_..."} onChange={(e) => setHook(e.target.value)} />
        </Field>
        <SellerFields value={seller ?? s.seller} onChange={setSeller} />
        <PageFields value={page ?? s.page} onChange={setPage} />
        <div className="sm:col-span-2"><ErrorAlert error={save.error ?? remove.error} /></div>
        <div className="flex gap-2">
          <Button type="submit" disabled={save.isPending}>{t("billing.save")}</Button>
          {(s.stripe_key_set || s.stripe_webhook_set) && <Button type="button" variant="ghost" disabled={remove.isPending} onClick={() => window.confirm(t("billing.confirmRemoveStripe")) && remove.mutate()}>{t("billing.removeStripe")}</Button>}
        </div>
      </form>
    </Card>
  );
}

function PriceRow({ plan }: { plan: Plan }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [price, setPrice] = useState((plan.price_minor / 100).toFixed(2));
  const [cur, setCur] = useState(plan.currency);
  const [sale, setSale] = useState(plan.for_sale);
  const [cycle, setCycle] = useState(plan.cycle);
  const [blurb, setBlurb] = useState(plan.blurb);
  const [more, setMore] = useState(false);
  const [opts, setOpts] = useState(false);
  const [category, setCategory] = useState(plan.category);
  const [setup, setSetup] = useState(plan.setup_minor ? (plan.setup_minor / 100).toFixed(2) : "");
  const [over, setOver] = useState(plan.over_minor ? (plan.over_minor / 100).toFixed(2) : "");
  const [hidden, setHidden] = useState(plan.hidden);
  const [trial, setTrial] = useState(plan.trial_days ? String(plan.trial_days) : "");
  const [stock, setStock] = useState(plan.stock < 0 ? "" : String(plan.stock));
  const [once, setOnce] = useState(plan.once_per_customer);
  const [approval, setApproval] = useState(plan.approval);
  // One question a line; a trailing * makes it required.
  const [questions, setQuestions] = useState(plan.fields.map((f) => f.label + (f.required ? " *" : "")).join("\n"));
  // The other cycles the package is sold on: empty means not sold on it.
  const [others, setOthers] = useState<Record<string, string>>(() => Object.fromEntries((plan.cycles ?? []).filter((c) => c.cycle !== plan.cycle).map((c) => [c.cycle, (c.price_minor / 100).toFixed(2)])));
  const extra = cycle === "once" ? [] : RECURRING.filter((c) => c !== cycle && others[c]).map((c) => ({ cycle: c, price_minor: Math.round(parseFloat(others[c] ?? "0") * 100) }));
  const save = useMutation({
    mutationFn: () => {
      const main = Math.round(parseFloat(price || "0") * 100);
      return unwrap(api.PUT("/billing/prices/{id}", { params: { path: { id: plan.package_id } }, body: {
        price_minor: main, currency: cur, for_sale: sale, blurb, cycle, cycles: [{ cycle, price_minor: main }, ...extra],
        category, setup_minor: Math.round(parseFloat(setup || "0") * 100), hidden, over_minor: cycle === "once" ? 0 : Math.round(parseFloat(over || "0") * 100), trial_days: cycle === "once" ? 0 : parseInt(trial || "0", 10), stock: stock === "" ? -1 : parseInt(stock, 10), once_per_customer: once, approval,
        fields: questions.split("\n").map((l) => l.trim()).filter(Boolean).map((l) => ({ id: "", label: l.replace(/\s*\*$/, ""), required: l.endsWith("*") })),
      } }));
    },
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["billing-prices"] }),
  });
  return (
    <>
      <tr className="border-t border-slate-100 align-top dark:border-slate-800">
        <td className="px-4 py-3 font-medium">{plan.name}{extra.length > 0 && <div className="text-xs font-normal text-slate-500">{t("billing2.alsoSold", { n: extra.length })}</div>}</td>
        <td className="px-4 py-3"><Input aria-label={t("billing.price")} className="w-24" inputMode="decimal" value={price} onChange={(e) => setPrice(e.target.value)} /></td>
        <td className="px-4 py-3"><Input aria-label={t("billing.currency")} className="w-20" maxLength={3} value={cur} onChange={(e) => setCur(e.target.value.toLowerCase())} /></td>
        <td className="px-4 py-3">
          <select aria-label={t("billing.cycle")} className="rounded-xl border border-slate-200 bg-white px-2 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={cycle} onChange={(e) => setCycle(e.target.value as Plan["cycle"])}>{["once", ...RECURRING].map((c) => <option key={c} value={c}>{t(`billing.cycles.${c}`)}</option>)}</select>
          {cycle !== "once" && <button type="button" className="mt-1 block text-xs text-blue-700 hover:underline dark:text-blue-400" onClick={() => setMore(!more)}>{t("billing2.otherCycles")}</button>}
          <button type="button" className="mt-1 block text-xs text-blue-700 hover:underline dark:text-blue-400" onClick={() => setOpts(!opts)}>{t("catalogue.options")}</button>
        </td>
        <td className="px-4 py-3"><Input aria-label={t("billing.blurb")} value={blurb} maxLength={300} onChange={(e) => setBlurb(e.target.value)} /></td>
        <td className="px-4 py-3"><label className="flex items-center gap-2 whitespace-nowrap text-sm"><input type="checkbox" checked={sale} onChange={(e) => setSale(e.target.checked)} />{t("billing.forSale")}</label></td>
        <td className="px-4 py-3"><Button variant="secondary" disabled={save.isPending} onClick={() => save.mutate()}>{t("billing.save")}</Button><ErrorAlert error={save.error} /></td>
      </tr>
      {opts && (
        <tr><td colSpan={7} className="px-4 pb-3">
          <div className="grid gap-3 sm:grid-cols-4">
            <label className="text-xs">{t("catalogue.category")}<Input className="mt-1" maxLength={40} value={category} onChange={(e) => setCategory(e.target.value)} /></label>
            <label className="text-xs">{t("catalogue.setup")}<Input className="mt-1" inputMode="decimal" placeholder="0.00" value={setup} onChange={(e) => setSetup(e.target.value)} /></label>
            {cycle !== "once" && <label className="text-xs">{t("catalogue.trial")}<Input className="mt-1" inputMode="numeric" placeholder="0" value={trial} onChange={(e) => setTrial(e.target.value)} /></label>}
            {cycle !== "once" && <label className="text-xs" title={t("items.overHelp")}>{t("items.over")}<Input className="mt-1" inputMode="decimal" placeholder="0.00" value={over} onChange={(e) => setOver(e.target.value)} /></label>}
            <label className="text-xs">{t("catalogue.stock")}<Input className="mt-1" inputMode="numeric" placeholder={t("catalogue.noLimit")} value={stock} onChange={(e) => setStock(e.target.value)} /></label>
          </div>
          {cycle !== "once" && over !== "" && <p className="mt-1 text-xs text-slate-500">{t("items.overHelp")}</p>}
          <div className="mt-3 flex flex-wrap gap-4 text-sm">
            <label className="flex items-center gap-2"><input type="checkbox" checked={hidden} onChange={(e) => setHidden(e.target.checked)} />{t("catalogue.hidden")}</label>
            <label className="flex items-center gap-2"><input type="checkbox" checked={once} onChange={(e) => setOnce(e.target.checked)} />{t("catalogue.once")}</label>
            <label className="flex items-center gap-2"><input type="checkbox" checked={approval} onChange={(e) => setApproval(e.target.checked)} />{t("catalogue.approval")}</label>
          </div>
          {plan.hidden && <p className="mt-2 text-xs text-slate-500">{t("catalogue.link")} <code>{`${location.origin}/store?package=${encodeURIComponent(plan.package_id)}`}</code></p>}
          <label className="mt-3 block text-xs">{t("catalogue.questions")}
            <textarea className="mt-1 block w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" rows={3} value={questions} onChange={(e) => setQuestions(e.target.value)} />
          </label>
          <p className="mt-1 text-xs text-slate-500">{t("catalogue.questionsHelp")}</p>
        </td></tr>
      )}
      {more && cycle !== "once" && (
        <tr><td colSpan={7} className="px-4 pb-3">
          <p className="mb-2 text-xs text-slate-500">{t("billing2.otherCyclesHelp")}</p>
          <div className="flex flex-wrap gap-3">
            {RECURRING.filter((c) => c !== cycle).map((c) => (
              <label key={c} className="text-xs">{t(`billing.cycles.${c}`)}<Input className="mt-1 w-24" inputMode="decimal" placeholder="-" value={others[c] ?? ""} onChange={(e) => setOthers({ ...others, [c]: e.target.value })} /></label>
            ))}
          </div>
        </td></tr>
      )}
    </>
  );
}

export function PricesCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["billing-prices"], queryFn: () => unwrap(api.GET("/billing/prices")), retry: false });
  return (
    <Card className="overflow-x-auto p-0">
      <div className="px-4 pt-4"><CardTitle>{t("billing.prices")}</CardTitle></div>
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : (
        <table className="w-full text-left text-sm">
          <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
            <tr>{["billing.package", "billing.price", "billing.currency", "billing.cycle", "billing.blurb", "billing.forSale", ""].map((k) => <th key={k} className="px-4 py-3 font-medium">{k && t(k)}</th>)}</tr>
          </thead>
          <tbody>
            {q.data.items.map((p) => <PriceRow key={JSON.stringify(p)} plan={p} />)}
            {q.data.items.length === 0 && <tr><td colSpan={7} className="px-4 py-6 text-center text-slate-500">{t("billing.noPackages")}</td></tr>}
          </tbody>
        </table>
      )}
    </Card>
  );
}

const ORDERS_PER_PAGE = 25;

function OrdersCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const sq = useStoreQuery();
  const q = useQuery({ queryKey: ["billing-orders"], queryFn: () => unwrap(api.GET("/billing/orders")), retry: false, refetchInterval: 5000 });
  const done = () => void qc.invalidateQueries({ queryKey: ["billing-orders"] });
  const clear = useMutation({ mutationFn: (id: string) => unwrap(api.POST("/billing/orders/{id}/dispute-cleared", { params: { path: { id } } })), onSuccess: done });
  const retry = useMutation({ mutationFn: (id: string) => unwrap(api.POST("/billing/orders/{id}/retry", { params: { path: { id } } })), onSuccess: done });
  const registered = useMutation({ mutationFn: (id: string) => unwrap(api.POST("/billing/orders/{id}/registered", { params: { path: { id } } })), onSuccess: done });
  const cancel = useMutation({ mutationFn: (id: string) => unwrap(api.POST("/billing/orders/{id}/cancel", { params: { path: { id } } })), onSuccess: done });
  const [find, setFind] = useState("");
  const [page, setPage] = useState(0);
  const [picked, setPicked] = useState<string[]>([]); // unpaid invoices chosen for a bulk action (ADR-0218)
  const pick = (id: string, on: boolean) => setPicked(on ? [...picked, id] : picked.filter((x) => x !== id));
  const [open, setOpen] = useState<{ id: string; what: "pay" | "refund" | "edit" } | null>(null);
  const toggle = (id: string, what: "pay" | "refund" | "edit") => setOpen(open?.id === id && open.what === what ? null : { id, what });
  // shortcut: searched and paged in the browser over the newest 500 orders the API returns; move both to the API when stores outgrow that.
  const needle = find.trim().toLowerCase();
  const found = (q.data?.items ?? []).filter((o) => !needle || [o.email, o.username, o.domain, o.package, o.id].some((x) => x?.toLowerCase().includes(needle)));
  const pages = Math.max(1, Math.ceil(found.length / ORDERS_PER_PAGE));
  const cur = Math.min(page, pages - 1);
  const shown = found.slice(cur * ORDERS_PER_PAGE, (cur + 1) * ORDERS_PER_PAGE);
  const row = (o: Order) => [
    <tr key={o.id} className="border-t border-slate-100 align-top dark:border-slate-800">
      <td className="py-3 pl-4">{o.status === "awaiting_payment" && <input type="checkbox" aria-label={t("bulk.pick")} checked={picked.includes(o.id)} onChange={(e) => pick(o.id, e.target.checked)} />}</td>
      <td className="px-4 py-3">{fmtDateTime(o.created_at)}</td>
      <td className="px-4 py-3"><a className="hover:underline" href={`/store?invoice=${o.id}${sq && `&${sq}`}`} target="_blank" rel="noreferrer">{o.package}</a>{o.kind && o.kind !== "new" && <span className="text-xs text-slate-500"> ({t(`invoice.kinds.${o.kind}`)})</span>}<div className="text-xs text-slate-500">{money(o.amount_minor, o.currency)}</div></td>
      <td className="px-4 py-3">{o.username}<div className="text-xs text-slate-500">{o.domain} · {o.email}</div></td>
      <td className="px-4 py-3">{o.kind === "domain" && o.status === "active" ? t("billing.registered") : t(`invoice.status.${o.status}`)}{o.disputed && <span className="ml-1 rounded-full bg-red-100 px-1.5 py-0.5 text-xs font-medium text-red-800 dark:bg-red-900/40 dark:text-red-200">{t("billing.disputed")}</span>}{o.detail && <p className="max-w-md text-xs text-red-700 dark:text-red-400">{o.detail}</p>}{o.review && <p className="max-w-md text-xs text-amber-700 dark:text-amber-300">{t("catalogue.held", { why: o.review })}</p>}{!!o.trial_days && <p className="text-xs text-slate-500">{t("catalogue.trialN", { n: o.trial_days })}</p>}{o.answers?.map((a) => <p key={a.label} className="max-w-md text-xs text-slate-500">{a.label}: {a.answer}</p>)}</td>
      <td className="whitespace-nowrap px-4 py-3 text-right">
        {o.status === "awaiting_payment" && <Button variant="ghost" aria-expanded={open?.id === o.id && open.what === "pay"} onClick={() => toggle(o.id, "pay")}>{t("billing.markPaid")}</Button>}
        {o.status === "awaiting_payment" && <Button variant="ghost" aria-expanded={open?.id === o.id && open.what === "edit"} onClick={() => toggle(o.id, "edit")}>{t("invoiceEdit.edit")}</Button>}
        {o.status === "awaiting_payment" && <Button variant="ghost" disabled={cancel.isPending} onClick={() => window.confirm(t("billing2.confirmCancelInvoice", { email: o.email })) && cancel.mutate(o.id)}>{t("billing2.cancelInvoice")}</Button>}
        {o.status === "needs_attention" && <Button variant="ghost" disabled={retry.isPending} onClick={() => window.confirm(t("billing.confirmRetry")) && retry.mutate(o.id)}>{o.review ? t("catalogue.approve") : t("billing.retry")}</Button>}
        {o.disputed && <Button variant="ghost" disabled={clear.isPending} onClick={() => window.confirm(t("billing.confirmClear")) && clear.mutate(o.id)}>{t("billing.clearDispute")}</Button>}
        {o.transfer_code && <TransferCode id={o.id} />}
        {(o.kind === "domain" || o.kind === "domain_renewal") && (o.status === "paid" || o.status === "needs_attention") && <Button variant="ghost" disabled={registered.isPending} onClick={() => window.confirm(t("billing.confirmRegistered", { domain: o.domain })) && registered.mutate(o.id)}>{t("billing.markRegistered")}</Button>}
        {o.refunded ? <span className="text-xs text-slate-500">{t("billing.refunded")}</span> : o.status !== "awaiting_payment" && o.status !== "cancelled" && o.amount_minor > 0 && <>
          {!!o.refunded_minor && <span className="text-xs text-slate-500">{t("billing2.partRefunded", { amount: money(o.refunded_minor, o.currency) })}</span>}
          <Button variant="ghost" aria-expanded={open?.id === o.id && open.what === "refund"} onClick={() => toggle(o.id, "refund")}>{t("billing.refund")}</Button>
        </>}
      </td>
    </tr>,
    open?.id === o.id && <tr key={o.id + "-m"}><td colSpan={6} className="bg-slate-50 p-4 dark:bg-slate-900/40">
      {open.what === "pay" ? <MarkPaidForm order={o} onDone={() => { setOpen(null); done(); }} /> : open.what === "edit" ? <EditInvoiceForm order={o} onDone={() => { setOpen(null); done(); }} /> : <RefundForm order={o} onDone={() => { setOpen(null); done(); }} />}
    </td></tr>,
  ];
  return (
    <Card className="overflow-x-auto p-0">
      <div className="flex flex-wrap items-center justify-between gap-2 px-4 pt-4">
        <CardTitle>{t("billing.orders")}</CardTitle>
        <Input aria-label={t("billing.findOrder")} placeholder={t("billing.findOrder")} className="max-w-xs" type="search" value={find} onChange={(e) => { setFind(e.target.value); setPage(0); }} />
      </div>
      <div className="px-4"><ErrorAlert error={retry.error ?? registered.error ?? clear.error ?? cancel.error} /></div>
      {picked.length > 0 && <BulkBar ids={picked} onDone={() => { setPicked([]); done(); }} />}
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : (
        <table className="w-full text-left text-sm">
          <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
            <tr><th className="pl-4"><input type="checkbox" aria-label={t("bulk.pickAll")} checked={picked.length > 0 && shown.filter((o) => o.status === "awaiting_payment").every((o) => picked.includes(o.id))} onChange={(e) => setPicked(e.target.checked ? shown.filter((o) => o.status === "awaiting_payment").map((o) => o.id) : [])} /></th>{["billing.when", "billing.package", "billing.customer", "billing.status", ""].map((k) => <th key={k} className="px-4 py-3 font-medium">{k && t(k)}</th>)}</tr>
          </thead>
          <tbody>
            {shown.map(row)}
            {shown.length === 0 && <tr><td colSpan={6} className="px-4 py-6 text-center text-slate-500">{t("billing.noOrders")}</td></tr>}
          </tbody>
        </table>
      )}
      {pages > 1 && (
        <div className="flex items-center justify-end gap-2 px-4 py-3 text-sm">
          <Button variant="ghost" disabled={cur === 0} onClick={() => setPage(cur - 1)}>{t("billing.prevPage")}</Button>
          <span className="text-slate-500">{t("billing.pageOf", { page: cur + 1, pages })}</span>
          <Button variant="ghost" disabled={cur >= pages - 1} onClick={() => setPage(cur + 1)}>{t("billing.nextPage")}</Button>
        </div>
      )}
    </Card>
  );
}

const PAY_METHODS = ["bank", "cash", "cheque", "card", "stripe", "paypal", "other"] as const;
const SELECT = "rounded-xl border border-slate-200 bg-white px-2 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Records how the money of an invoice arrived (B6, ADR-0203): always the whole amount due. */
function MarkPaidForm({ order: o, onDone }: { order: Order; onDone: () => void }) {
  const { t } = useTranslation();
  const [f, setF] = useState({ method: "bank" as (typeof PAY_METHODS)[number], reference: "", note: "" });
  const [amount, setAmount] = useState(""); // empty: all that is due
  const minor = Math.round(parseFloat(amount || "0") * 100);
  const pay = useMutation({ mutationFn: () => unwrap(api.POST("/billing/orders/{id}/paid", { params: { path: { id: o.id } }, body: { ...f, amount_minor: minor } })), onSuccess: onDone });
  return (
    <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); pay.mutate(); }}>
      <p className="text-sm text-slate-500">{t("billing2.payHelp")}</p>
      <div className="grid gap-3 sm:grid-cols-3">
        <Field id={`mp-m-${o.id}`} label={t("billing2.paidHow")}>
          <select id={`mp-m-${o.id}`} className={SELECT} value={f.method} onChange={(e) => setF({ ...f, method: e.target.value as typeof f.method })}>{PAY_METHODS.map((m) => <option key={m} value={m}>{t(`invoice.methods.${m}`)}</option>)}</select>
        </Field>
        <Field id={`mp-r-${o.id}`} label={t("billing2.reference")}><Input id={`mp-r-${o.id}`} maxLength={100} placeholder={t("billing2.referenceHelp")} value={f.reference} onChange={(e) => setF({ ...f, reference: e.target.value })} /></Field>
        <Field id={`mp-n-${o.id}`} label={t("billing2.note")}><Input id={`mp-n-${o.id}`} maxLength={500} value={f.note} onChange={(e) => setF({ ...f, note: e.target.value })} /></Field>
        {o.account_id && <Field id={`mp-a-${o.id}`} label={t("invoiceEdit.amount")}><Input id={`mp-a-${o.id}`} inputMode="decimal" placeholder={t("invoiceEdit.allDue")} value={amount} onChange={(e) => setAmount(e.target.value)} /></Field>}
      </div>
      <ErrorAlert error={pay.error} />
      <Button type="submit" disabled={pay.isPending}>{minor > 0 ? t("invoiceEdit.recordPart", { amount: money(minor, o.currency) }) : t("billing2.recordPayment", { amount: money(o.amount_minor, o.currency) })}</Button>
    </form>
  );
}

/** Gives back all or part of what was paid; the server sends it the way it came first, the rest to credit. */
function RefundForm({ order: o, onDone }: { order: Order; onDone: () => void }) {
  const { t } = useTranslation();
  const left = o.amount_minor - (o.refunded_minor ?? 0);
  const [f, setF] = useState({ amount: (left / 100).toFixed(2), toCredit: false, note: "" });
  const minor = Math.round(parseFloat(f.amount || "0") * 100);
  const refund = useMutation({ mutationFn: () => unwrap(api.POST("/billing/orders/{id}/refund", { params: { path: { id: o.id } }, body: { amount_minor: minor, to_credit: f.toCredit, note: f.note } })), onSuccess: onDone });
  return (
    <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); if (window.confirm(t(f.toCredit ? "billing2.confirmRefundCredit" : "billing.confirmRefund", { email: o.email, amount: money(minor, o.currency) }))) refund.mutate(); }}>
      <p className="text-sm text-slate-500">{t("billing2.refundHelp", { left: money(left, o.currency) })}</p>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field id={`rf-a-${o.id}`} label={t("billing2.refundAmount")}><Input id={`rf-a-${o.id}`} inputMode="decimal" required value={f.amount} onChange={(e) => setF({ ...f, amount: e.target.value })} /></Field>
        <Field id={`rf-n-${o.id}`} label={t("billing2.note")}><Input id={`rf-n-${o.id}`} maxLength={500} value={f.note} onChange={(e) => setF({ ...f, note: e.target.value })} /></Field>
      </div>
      {o.account_id && <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={f.toCredit} onChange={(e) => setF({ ...f, toCredit: e.target.checked })} />{t("billing2.refundToCredit")}</label>}
      <ErrorAlert error={refund.error} />
      <Button type="submit" disabled={refund.isPending || minor <= 0 || minor > left}>{t("billing2.doRefund", { amount: money(minor, o.currency) })}</Button>
    </form>
  );
}

type Sub = components["schemas"]["StoreSubscription"];

function SubscriptionsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-subs"], queryFn: () => unwrap(api.GET("/billing/subscriptions")), retry: false });
  const done = () => void qc.invalidateQueries({ queryKey: ["billing-subs"] });
  const move = useMutation({
    mutationFn: (v: { id: string; until: string }) => unwrap(api.PUT("/billing/subscriptions/{id}", { params: { path: { id: v.id } }, body: { paid_until: new Date(`${v.until}T23:59:59Z`).toISOString() } })),
    onSuccess: done,
  });
  const cancel = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/billing/subscriptions/{id}", { params: { path: { id } } })), onSuccess: done });
  const [open, setOpen] = useState("");
  const admin = !useStoreQuery(); // the account's credit, add-ons and profile are the admins' store's
  const row = (s: Sub) => [
    <tr key={s.account_id} className="border-t border-slate-100 align-top dark:border-slate-800">
      <td className="px-4 py-3"><Link to="/accounts/$accountId" params={{ accountId: s.account_id }} hash="billing" className="font-medium text-brand hover:underline">{s.username}</Link><div className="text-xs text-slate-500">{s.email}</div></td>
      <td className="px-4 py-3">{s.package}<div className="text-xs text-slate-500">{money(s.amount_minor, s.currency)} · {t(`billing.cycles.${s.cycle}`)}</div></td>
      <td className="px-4 py-3">
        <input type="date" aria-label={t("billing.paidUntil")} className="rounded-xl border border-slate-200 bg-white px-2 py-1 text-sm dark:border-slate-700 dark:bg-slate-900"
          defaultValue={s.paid_until.slice(0, 10)} onChange={(e) => e.target.value && window.confirm(t("billing.confirmMove", { user: s.username, date: e.target.value })) && move.mutate({ id: s.account_id, until: e.target.value })} />
      </td>
      <td className="px-4 py-3">{t(`billing.subStates.${s.state}`)}</td>
      <td className="whitespace-nowrap px-4 py-3 text-right">
        <Button variant="ghost" aria-expanded={open === s.account_id} onClick={() => setOpen(open === s.account_id ? "" : s.account_id)}>{t("billing2.accountBilling")}</Button>
        <Button variant="ghost" disabled={cancel.isPending} onClick={() => window.confirm(t("billing.confirmCancel", { user: s.username })) && cancel.mutate(s.account_id)}>{t("billing.cancelSub")}</Button>
      </td>
    </tr>,
    open === s.account_id && <tr key={s.account_id + "-b"}><td colSpan={5} className="space-y-4 bg-slate-50 p-4 dark:bg-slate-900/40"><CustomerMetaCard sub={s} />{admin ? <AccountBilling accountId={s.account_id} currency={s.currency} /> : <ItemsCard accountId={s.account_id} currency={s.currency} />}</td></tr>,
  ];
  return (
    <Card className="overflow-x-auto p-0">
      <div className="px-4 pt-4"><CardTitle>{t("billing.subscriptions")}</CardTitle></div>
      <div className="px-4"><ErrorAlert error={move.error ?? cancel.error} /></div>
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : (
        <table className="w-full text-left text-sm">
          <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
            <tr>{["billing.customer", "billing.package", "billing.paidUntil", "billing.status", ""].map((k) => <th key={k} className="px-4 py-3 font-medium">{k && t(k)}</th>)}</tr>
          </thead>
          <tbody>
            {q.data.items.map(row)}
            {q.data.items.length === 0 && <tr><td colSpan={5} className="px-4 py-6 text-center text-slate-500">{t("billing.noSubs")}</td></tr>}
          </tbody>
        </table>
      )}
    </Card>
  );
}

type Seller = components["schemas"]["StoreSeller"];

/** Who the receipts are from, and the tax the prices already include. */
function SellerFields({ value, onChange }: { value: Seller; onChange: (s: Seller) => void }) {
  const { t } = useTranslation();
  const set = (k: keyof Seller, v: string | number) => onChange({ ...value, [k]: v });
  return (
    <>
      <p className="text-sm text-slate-500 sm:col-span-2">{t("billing.sellerHelp")}</p>
      <Field id="b-sname" label={t("billing.sellerName")}><Input id="b-sname" maxLength={120} value={value.name} onChange={(e) => set("name", e.target.value)} /></Field>
      <Field id="b-staxid" label={t("billing.taxId")}><Input id="b-staxid" maxLength={60} value={value.tax_id} onChange={(e) => set("tax_id", e.target.value)} /></Field>
      <Field id="b-saddr" label={t("billing.sellerAddress")}><Input id="b-saddr" maxLength={400} value={value.address} onChange={(e) => set("address", e.target.value)} /></Field>
      <div className="flex gap-2">
        <Field id="b-staxname" label={t("billing.taxName")}><Input id="b-staxname" maxLength={20} placeholder="VAT" value={value.tax_name} onChange={(e) => set("tax_name", e.target.value)} /></Field>
        <Field id="b-staxrate" label={t("billing.taxRate")}><Input id="b-staxrate" inputMode="decimal" value={String(value.tax_bp / 100)} onChange={(e) => set("tax_bp", Math.round((parseFloat(e.target.value) || 0) * 100))} /></Field>
      </div>
    </>
  );
}

type DomainPrice = components["schemas"]["DomainPrice"];

/** The endings sold in the store, with a price for one year. The domain itself is registered by hand after the payment. */
function DomainPricesCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-domain-prices"], queryFn: () => unwrap(api.GET("/billing/domain-prices")), retry: false });
  const [f, setF] = useState({ tld: "", price: "10.00", currency: "usd" });
  const done = () => void qc.invalidateQueries({ queryKey: ["billing-domain-prices"] });
  const put = useMutation({
    mutationFn: (d: DomainPrice) => unwrap(api.PUT("/billing/domain-prices/{tld}", { params: { path: { tld: d.tld } }, body: { price_minor: d.price_minor, currency: d.currency, enabled: d.enabled } })),
    onSuccess: () => { setF({ ...f, tld: "" }); done(); },
  });
  const del = useMutation({ mutationFn: (tld: string) => unwrap(api.DELETE("/billing/domain-prices/{tld}", { params: { path: { tld } } })), onSuccess: done });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("billing.domains")}</CardTitle>
      <p className="text-sm text-slate-500">{t("billing.domainsHelp")}</p>
      <ErrorAlert error={put.error ?? del.error} />
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : (
        <table className="w-full text-left text-sm">
          <tbody>
            {q.data.items.map((d) => (
              <tr key={d.tld} className="border-t border-slate-100 dark:border-slate-800">
                <td className="py-2 font-medium">.{d.tld}</td>
                <td className="py-2">{money(d.price_minor, d.currency)} {t("billing.perYear")}</td>
                <td className="py-2">
                  <label className="flex items-center gap-2 whitespace-nowrap"><input type="checkbox" checked={d.enabled} onChange={(e) => put.mutate({ ...d, enabled: e.target.checked })} />{t("billing.forSale")}</label>
                </td>
                <td className="py-2 text-right"><Button variant="ghost" disabled={del.isPending} onClick={() => window.confirm(t("billing.confirmDeleteTld", { tld: d.tld })) && del.mutate(d.tld)}>{t("billing.remove")}</Button></td>
              </tr>
            ))}
            {q.data.items.length === 0 && <tr><td className="py-3 text-slate-500">{t("billing.noDomains")}</td></tr>}
          </tbody>
        </table>
      )}
      <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); put.mutate({ tld: f.tld, price_minor: Math.round(parseFloat(f.price || "0") * 100), currency: f.currency, enabled: true }); }}>
        <Field id="dp-tld" label={t("billing.tld")}><Input id="dp-tld" required placeholder="com" className="w-32" value={f.tld} onChange={(e) => setF({ ...f, tld: e.target.value })} /></Field>
        <Field id="dp-price" label={t("billing.price")}><Input id="dp-price" inputMode="decimal" className="w-28" value={f.price} onChange={(e) => setF({ ...f, price: e.target.value })} /></Field>
        <Field id="dp-cur" label={t("billing.currency")}><Input id="dp-cur" maxLength={3} className="w-20" value={f.currency} onChange={(e) => setF({ ...f, currency: e.target.value.toLowerCase() })} /></Field>
        <Button type="submit" disabled={put.isPending}>{t("billing.addTld")}</Button>
      </form>
    </Card>
  );
}

/** The store at a glance: what came in and what needs a look. */
function SummaryCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["billing-summary"], queryFn: () => unwrap(api.GET("/billing/summary")), retry: false, refetchInterval: 15000 });
  const admin = !useStoreQuery();
  if (!q.data) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  const s = q.data;
  const sum = (l: { amount_minor: number; currency: string }[]) => (l.length ? l.map((m) => money(m.amount_minor, m.currency)).join(" · ") : "-");
  const tile = (label: string, value: string | number, warn = false) => (
    <div className={cn("rounded-xl border p-3", warn ? "border-amber-400 bg-amber-50 dark:border-amber-700 dark:bg-amber-950/30" : "border-slate-200 dark:border-slate-800")}>
      <div className="text-xs text-slate-500">{label}</div>
      <div className="text-lg font-semibold">{value}</div>
    </div>
  );
  return (
    <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
      {tile(t("billing.sumMonth"), sum(s.revenue_month))}
      {tile(t("billing.sumAll"), sum(s.revenue))}
      {tile(t("billing.sumActive"), s.active_subscriptions)}
      {tile(t("billing.sumSuspended"), s.suspended_subscriptions, s.suspended_subscriptions > 0)}
      {tile(t("billing.sumDue"), s.due_soon)}
      {tile(t("billing.sumAttention"), s.needs_attention, s.needs_attention > 0)}
      {admin && tile(t("billing.sumRegister"), s.awaiting_registration, s.awaiting_registration > 0)}
      {tile(t("billing.sumDisputes"), s.disputes, s.disputes > 0)}
    </div>
  );
}

type PageText = components["schemas"]["StorePageText"];

/** The words on the public store page. */
function PageFields({ value, onChange }: { value: PageText; onChange: (p: PageText) => void }) {
  const { t } = useTranslation();
  const set = (k: keyof PageText, v: string) => onChange({ ...value, [k]: v });
  return (
    <>
      <p className="text-sm text-slate-500 sm:col-span-2">{t("billing.pageHelp")}</p>
      <Field id="b-ptitle" label={t("billing.pageTitle")}><Input id="b-ptitle" maxLength={80} value={value.title} onChange={(e) => set("title", e.target.value)} /></Field>
      <Field id="b-pterms" label={t("billing.termsUrl")}><Input id="b-pterms" type="url" maxLength={300} placeholder="https://example.com/terms" value={value.terms_url} onChange={(e) => set("terms_url", e.target.value)} /></Field>
      <div className="sm:col-span-2"><Field id="b-pintro" label={t("billing.pageIntro")}><Input id="b-pintro" maxLength={600} value={value.intro} onChange={(e) => set("intro", e.target.value)} /></Field></div>
    </>
  );
}

/** Shows the auth code of a domain transfer to make by hand; each look is audited (ADR-0211). */
function TransferCode({ id }: { id: string }) {
  const { t } = useTranslation();
  const show = useMutation({ mutationFn: () => unwrap(api.GET("/billing/orders/{id}/transfer-code", { params: { path: { id } } })) });
  if (show.data) return <code className="mr-2 rounded bg-slate-100 px-1.5 py-0.5 text-xs dark:bg-slate-800">{show.data.auth_code || "-"}</code>;
  return <Button variant="ghost" disabled={show.isPending} onClick={() => show.mutate()}>{t("billing2.showTransferCode")}</Button>;
}
