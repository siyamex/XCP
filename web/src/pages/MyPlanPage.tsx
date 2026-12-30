import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { MailPrefsCard } from "./BillingLogs";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { MyDomainsCard } from "../components/Nameservers";
import { Tabs } from "../components/Tabs";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDate } from "../lib/format";
import { money } from "./BillingPage";
import { MyCardCard, MyDataCard } from "./BillingCatalogue";
import { MyAddressesCard, MyDownloadsCard, MyQuotesCard } from "./CustomersCards";

/** The end of a store address for the store that bills the customer: a reseller's (ADR-0182) or "" for the admins'. */
function useStoreTail() {
  const store = useQuery({ queryKey: ["my-billing"], queryFn: () => unwrap(api.GET("/me/billing")), retry: false }).data?.store;
  return store ? `&seller=${encodeURIComponent(store)}` : "";
}

/** The customer's own plan: when it is paid until, a renew button, and the receipts (ADR-0138). */
export function MyPlanPage() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["my-billing"], queryFn: () => unwrap(api.GET("/me/billing")), retry: false });
  const qc = useQueryClient();
  const flip = useMutation({
    mutationFn: (stop: boolean) => unwrap(stop ? api.POST("/me/billing/cancel") : api.POST("/me/billing/resume")),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["my-billing"] }),
  });
  const store = q.data?.store;
  const tail = useStoreTail();
  const plans = useQuery({ queryKey: ["store-plans", store], enabled: !!q.data, queryFn: () => unwrap(api.GET("/store/plans", { params: { query: { seller: store || undefined } } })), retry: false });
  const setPlan = useMutation({
    mutationFn: (v: { id: string; cycle?: string }) => unwrap(api.PUT("/me/billing/plan", { body: { package_id: v.id, cycle: v.cycle } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["my-billing"] }),
  });
  const renew = useMutation({
    mutationFn: () => unwrap(api.POST("/me/billing/renew")),
    onSuccess: (r) => { window.location.href = r.checkout_url ?? `/store?order=${r.id}${tail}`; },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const { subscription: s, receipts, invoices, credit, pending } = q.data;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("myPlan.title")}</h1>
      {!s && receipts.length === 0 && invoices.length === 0 && <Alert kind="info">{t("myPlan.none")}</Alert>}
      {credit.length > 0 && <Alert kind="info">{t("myPlan.credit", { amount: credit.map((c) => money(c.amount_minor, c.currency)).join(" · ") })}</Alert>}
      <Tabs tabs={[
        { id: "plan", label: t("tabs.myPlan"), content: <>
      {invoices.length > 0 && <OpenInvoices invoices={invoices} credit={credit} />}
      {pending.length > 0 && (
        <Card className="space-y-2">
          <CardTitle>{t("items.pending")}</CardTitle>
          <ul className="text-sm">{pending.map((x) => <li key={x.id} className="flex justify-between gap-3"><span>{x.description}</span><span>{money(x.amount_minor, x.currency)}</span></li>)}</ul>
        </Card>
      )}
      <MyQuotesCard />
      <Card className="flex flex-wrap items-center gap-3">
        <div className="min-w-60 flex-1">
          <CardTitle>{t("myPlan.orderTitle")}</CardTitle>
          <p className="text-sm text-slate-500">{t("myPlan.orderHelp")}</p>
        </div>
        <a href={store ? `/store?seller=${encodeURIComponent(store)}` : "/store"}><Button variant="secondary">{t("myPlan.orderNew")}</Button></a>
      </Card>
      {s && (
        <Card className="space-y-3">
          <CardTitle>{s.package}</CardTitle>
          <p className="text-sm">{t("myPlan.price", { price: money(s.amount_minor, s.currency), cycle: t(`billing.cycles.${s.cycle}`).toLowerCase() })}</p>
          <p className="text-sm">{t("myPlan.paidUntil", { date: fmtDate(s.paid_until) })}</p>
          {s.state === "suspended" && <Alert kind="error">{t("myPlan.suspended")}</Alert>}
          {s.cancelled && <Alert kind="info">{t("myPlan.ends", { date: fmtDate(s.paid_until) })}</Alert>}
          <ErrorAlert error={renew.error ?? flip.error} />
          <div className="flex flex-wrap gap-2">
            <Button disabled={renew.isPending} onClick={() => renew.mutate()}>{t("myPlan.renew")}</Button>
            {s.state === "active" && (s.cancelled
              ? <Button variant="secondary" disabled={flip.isPending} onClick={() => flip.mutate(false)}>{t("myPlan.keep")}</Button>
              : <Button variant="ghost" disabled={flip.isPending} onClick={() => window.confirm(t("myPlan.confirmCancel", { date: fmtDate(s.paid_until) })) && flip.mutate(true)}>{t("myPlan.cancel")}</Button>)}
          </div>
          <PlanChoice sub={s} plans={plans.data?.items ?? []} busy={setPlan.isPending} error={setPlan.error} onPick={(id, cycle) => setPlan.mutate({ id, cycle })} />
        </Card>
      )}
      {s && !store && <AddonsCard />}
        </> },
        { id: "receipts", label: t("tabs.receipts"), content: <>
      {receipts.length > 0 && (
        <Card className="overflow-x-auto p-0">
          <div className="px-4 pt-4"><CardTitle>{t("myPlan.receipts")}</CardTitle></div>
          <table className="w-full text-left text-sm">
            <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
              <tr>{["myPlan.no", "billing.when", "billing.package", "myPlan.amount", ""].map((k) => <th key={k} className="px-4 py-3 font-medium">{k && t(k)}</th>)}</tr>
            </thead>
            <tbody>
              {receipts.map((x) => (
                <tr key={x.order_id} className="border-t border-slate-100 dark:border-slate-800">
                  <td className="px-4 py-3">{x.number}</td>
                  <td className="px-4 py-3">{fmtDate(x.date)}</td>
                  <td className="px-4 py-3">{x.package}{x.kind !== "new" && <span className="text-xs text-slate-500"> ({t(`invoice.kinds.${x.kind}`)})</span>}</td>
                  <td className="px-4 py-3">{money(x.amount_minor, x.currency)}{x.refunded && <span className="text-xs text-slate-500"> · {t("billing.refunded")}</span>}</td>
                  <td className="px-4 py-3 text-right"><a className="text-blue-700 hover:underline dark:text-blue-400" href={`/store?invoice=${x.order_id}${tail}`}>{t("myPlan.open")}</a></td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      )}
          {receipts.length === 0 && <p className="text-sm text-slate-500">{t("myPlan.noReceipts")}</p>}
        </> },
        { id: "extras", label: t("tabs.domainsDownloads"), content: <><MyDownloadsCard />{!store && <MyDomainsCard />}{!store && <AffiliateCard />}</> },
        { id: "details", label: t("tabs.myDetails"), content: <>{(s || receipts.length > 0) && <><ProfileCard /><MyAddressesCard /></>}<MailPrefsCard />{s && <MyCardCard />}{(s || receipts.length > 0) && <MyDataCard />}</> },
      ]} />
    </div>
  );
}

type Plan = components["schemas"]["StorePlan"];
type Sub = components["schemas"]["StoreSubscription"];
type Invoice = components["schemas"]["StoreInvoice"];
type Money = components["schemas"]["StoreMoney"];

const priceOn = (p: Plan, cycle: string) => (p.cycles?.length ? p.cycles.find((c) => c.cycle === cycle)?.price_minor : p.cycle === cycle ? p.price_minor : undefined);

/** A bigger package on the same cycle can be had now, for the rest of the period; any other change waits for the renewal. */
function PlanChoice({ sub, plans, busy, error, onPick }: { sub: Sub; plans: Plan[]; busy: boolean; error: unknown; onPick: (id: string, cycle?: string) => void }) {
  const { t } = useTranslation();
  const [pick, setPick] = useState("");
  const tail = useStoreTail();
  const upgrade = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/me/billing/upgrade", { body: { package_id: id } })),
    onSuccess: (r) => { window.location.href = `/store?invoice=${r.id}${tail}`; },
  });
  const qc = useQueryClient();
  const down = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/me/billing/downgrade", { body: { package_id: id } })),
    onSuccess: () => { setPick(""); void qc.invalidateQueries({ queryKey: ["my-billing"] }); },
  });
  const options = plans.filter((p) => p.cycle !== "once" && p.package_id !== sub.package_id);
  const queued = plans.find((p) => p.package_id === sub.next_package_id);
  const mine = plans.find((p) => p.package_id === sub.package_id);
  const cycles = (mine?.cycles ?? []).filter((c) => c.cycle !== "once" && c.cycle !== sub.cycle); // ADR-0231
  if (options.length === 0 && !queued && cycles.length === 0 && !sub.next_cycle) return null;
  const label = (p: Plan) => `${p.name}: ${money(priceOn(p, sub.cycle) ?? p.price_minor, p.currency)} ${t(`billing.cycles.${priceOn(p, sub.cycle) != null ? sub.cycle : p.cycle}`).toLowerCase()}`;
  const chosen = options.find((p) => p.package_id === pick);
  const same = chosen && sub.state === "active" && chosen.currency.toLowerCase() === sub.currency.toLowerCase() && priceOn(chosen, sub.cycle) != null;
  const now = same && (priceOn(chosen, sub.cycle) ?? 0) > sub.amount_minor;
  const downNow = same && !now;
  return (
    <div className="space-y-2 border-t border-slate-200 pt-3 dark:border-slate-800">
      <div className="text-sm font-medium">{t("myPlan.changeTitle")}</div>
      <p className="text-xs text-slate-500">{t("myPlan.changeHelp2")}</p>
      {queued && (
        <Alert kind="info">
          {t("myPlan.queued", { plan: label(queued) })}{" "}
          <button type="button" className="underline" disabled={busy} onClick={() => onPick("")}>{t("myPlan.undo")}</button>
        </Alert>
      )}
      {sub.next_cycle && (
        <Alert kind="info">
          {t("myPlan.queuedCycle", { cycle: t(`billing.cycles.${sub.next_cycle}`).toLowerCase() })}{" "}
          <button type="button" className="underline" disabled={busy} onClick={() => onPick("")}>{t("myPlan.undo")}</button>
        </Alert>
      )}
      <ErrorAlert error={error ?? upgrade.error ?? down.error} />
      {down.data && <Alert kind="success">{t("myPlan.downgraded", { credit: money(down.data.credit_minor, down.data.currency) })}</Alert>}
      <div className="flex flex-wrap items-center gap-2">
        <select aria-label={t("myPlan.changeTitle")} className="rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={pick} onChange={(e) => setPick(e.target.value)}>
          <option value="">{t("myPlan.choose")}</option>
          {options.map((p) => <option key={p.package_id} value={p.package_id}>{label(p)}</option>)}
        </select>
        {now && <Button disabled={upgrade.isPending} onClick={() => upgrade.mutate(pick)}>{t("myPlan.upgradeNow")}</Button>}
        {downNow && <Button disabled={down.isPending} onClick={() => window.confirm(t("myPlan.confirmDowngrade")) && down.mutate(pick)}>{t("myPlan.downgradeNow")}</Button>}
        <Button variant="secondary" disabled={busy || !pick} onClick={() => { onPick(pick); setPick(""); }}>{t("myPlan.change")}</Button>
      </div>
      {cycles.length > 0 && mine && (
        <div className="flex flex-wrap items-center gap-2">
          <select aria-label={t("myPlan.cycleTitle")} className="rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value="" disabled={busy} onChange={(e) => e.target.value && onPick("", e.target.value)}>
            <option value="">{t("myPlan.cycleTitle")}</option>
            {cycles.map((c) => <option key={c.cycle} value={c.cycle}>{t(`billing.cycles.${c.cycle}`)}: {money(c.price_minor, mine.currency)}</option>)}
          </select>
        </div>
      )}
    </div>
  );
}

/** Invoices waiting for payment: open one to pay it, or pay it from credit when the credit covers it. */
function OpenInvoices({ invoices, credit }: { invoices: Invoice[]; credit: Money[] }) {
  const tail = useStoreTail();
  const { t } = useTranslation();
  const qc = useQueryClient();
  const use = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/me/billing/invoices/{id}/credit", { params: { path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["my-billing"] }),
  });
  const has = (v: Invoice) => (credit.find((c) => c.currency.toLowerCase() === v.currency.toLowerCase())?.amount_minor ?? 0) > 0;
  return (
    <Card className="space-y-3">
      <CardTitle>{t("myPlan.toPay")}</CardTitle>
      <ErrorAlert error={use.error} />
      <ul className="divide-y divide-slate-100 text-sm dark:divide-slate-800">
        {invoices.map((v) => (
          <li key={v.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
            <div>
              <div className="font-medium">{v.lines[0]?.description ?? v.package}</div>
              <div className="text-xs text-slate-500">{money(v.due_minor, v.currency)}{v.due_at ? ` · ${t("invoice.due", { date: fmtDate(v.due_at) })}` : ""}</div>
            </div>
            <div className="flex gap-2">
              {has(v) && <Button variant="secondary" disabled={use.isPending} onClick={() => use.mutate(v.id)}>{t("myPlan.useCredit")}</Button>}
              <a href={`/store?invoice=${v.id}${tail}`}><Button>{t("myPlan.payNow")}</Button></a>
            </div>
          </li>
        ))}
      </ul>
    </Card>
  );
}

/** Extras on top of the package, each on its own cycle. */
function AddonsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["my-addons"], queryFn: () => unwrap(api.GET("/me/billing/addons")), retry: false });
  const buy = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/me/billing/addons", { body: { addon_id: id } })),
    onSuccess: (r) => { if (r.status === "paid") void qc.invalidateQueries({ queryKey: ["my-addons"] }); else window.location.href = `/store?invoice=${r.id}`; },
  });
  const stop = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/me/billing/addons/{id}/cancel", { params: { path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["my-addons"] }),
  });
  if (!q.data || (q.data.for_sale.length === 0 && q.data.mine.length === 0)) return null;
  const adds = (l: Record<string, number>) => Object.entries(l).map(([k, v]) => t(`addons.adds.${k}`, { value: k.endsWith("_mb") ? fmtMB(v) : v, defaultValue: `+${v} ${k}` })).join(", ");
  return (
    <Card className="space-y-3">
      <CardTitle>{t("addons.title")}</CardTitle>
      <ErrorAlert error={buy.error ?? stop.error} />
      {q.data.mine.length > 0 && (
        <ul className="divide-y divide-slate-100 text-sm dark:divide-slate-800">
          {q.data.mine.map((a) => (
            <li key={a.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
              <div>
                <div className="font-medium">{a.name} {Object.keys(a.limits).length > 0 && <span className="text-xs font-normal text-slate-500">({adds(a.limits)})</span>}</div>
                {a.fulfil_state === "pending" && <div className="text-xs text-amber-700 dark:text-amber-300">{t("products.settingUp")}</div>}
                {a.fulfil_state === "failed" && <div className="text-xs text-amber-700 dark:text-amber-300">{t("products.delayed")}</div>}
                {a.detail && <div className="whitespace-pre-wrap break-all rounded bg-slate-50 px-2 py-1 font-mono text-xs dark:bg-slate-900">{a.detail}</div>}
                <div className="text-xs text-slate-500">
                  {a.state === "active" ? (a.cancelled ? t("addons.ends", { date: fmtDate(a.paid_until) }) : t("addons.renews", { price: money(a.amount_minor, a.currency), cycle: t(`billing.cycles.${a.cycle}`).toLowerCase(), date: fmtDate(a.paid_until) })) : t(`addons.states.${a.state}`)}
                </div>
              </div>
              {a.state === "active" && !a.cancelled && <Button variant="ghost" disabled={stop.isPending} onClick={() => window.confirm(t("addons.confirmStop", { name: a.name, date: fmtDate(a.paid_until) })) && stop.mutate(a.id)}>{t("addons.stop")}</Button>}
            </li>
          ))}
        </ul>
      )}
      {q.data.for_sale.length > 0 && (
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {q.data.for_sale.map((a) => (
            <div key={a.id} className="space-y-1 rounded-xl border border-slate-200 p-3 text-sm dark:border-slate-700">
              <div className="font-medium">{a.name}</div>
              <div className="text-slate-500">{a.description || adds(a.limits)}</div>
              <div>{money(a.price_minor, a.currency)} {t(`store.per.${a.cycle}`)}</div>
              <Button variant="secondary" disabled={buy.isPending} onClick={() => buy.mutate(a.id ?? "")}>{t("addons.buy")}</Button>
            </div>
          ))}
        </div>
      )}
    </Card>
  );
}

const fmtMB = (mb: number) => (mb >= 1024 ? `${+(mb / 1024).toFixed(1)} GB` : `${mb} MB`);

/** The name, address and tax number put on invoices; a tax number from another EU country takes the tax off. */
export function ProfileCard({ accountId }: { accountId?: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["billing-profile", accountId ?? "me"];
  const q = useQuery({
    queryKey: key, retry: false,
    queryFn: () => unwrap(accountId ? api.GET("/billing/accounts/{id}/profile", { params: { path: { id: accountId } } }) : api.GET("/me/billing/profile")),
  });
  const [f, setF] = useState<Profile>();
  const save = useMutation({
    mutationFn: (body: Profile) => unwrap(accountId ? api.PUT("/billing/accounts/{id}/profile", { params: { path: { id: accountId } }, body }) : api.PUT("/me/billing/profile", { body })),
    onSuccess: () => { setF(undefined); void qc.invalidateQueries({ queryKey: key }); },
  });
  if (!q.data) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  const v = f ?? q.data;
  const field = (k: keyof Profile, auto?: string) => (
    <Field id={`bp-${k}-${accountId ?? "me"}`} label={t(k === "tax_id" ? "billing.taxId" : `profile.${k}`)}>
      <Input id={`bp-${k}-${accountId ?? "me"}`} autoComplete={auto} maxLength={k === "country" ? 2 : 200} value={v[k] ?? ""} onChange={(e) => setF({ ...v, [k]: k === "country" ? e.target.value.toUpperCase() : e.target.value })} />
    </Field>
  );
  return (
    <Card className="space-y-3">
      <CardTitle>{t("profile.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("profile.help")}</p>
      <form className="grid gap-3 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); save.mutate(v); }}>
        {field("name", "name")}{field("company", "organization")}{field("address", "street-address")}{field("city", "address-level2")}
        {field("region", "address-level1")}{field("postcode", "postal-code")}{field("country", "country")}{field("tax_id")}{field("phone", "tel")}
        <Field id={`bp-type-${accountId ?? "me"}`} label={t("crm.type")}>
          <select id={`bp-type-${accountId ?? "me"}`} className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={v.type ?? ""} onChange={(e) => setF({ ...v, type: e.target.value as Profile["type"] })}>
            {["", "individual", "company"].map((k) => <option key={k} value={k}>{t(`crm.types.${k || "none"}`)}</option>)}
          </select>
        </Field>
        <div className="sm:col-span-2"><Field id={`bp-cc-${accountId ?? "me"}`} label={t("crm.cc")}><Input id={`bp-cc-${accountId ?? "me"}`} placeholder="accounts@example.com, boss@example.com" value={v.invoice_cc ?? ""} onChange={(e) => setF({ ...v, invoice_cc: e.target.value })} /></Field><p className="mt-1 text-xs text-slate-500">{t("crm.ccHelp")}</p></div>
        <div className="sm:col-span-2"><ErrorAlert error={save.error} /></div>
        <div><Button type="submit" variant="secondary" disabled={save.isPending || !f}>{t("billing.save")}</Button></div>
      </form>
    </Card>
  );
}

type Profile = components["schemas"]["BillingProfile"];

/** The customer's affiliate link and earnings (ADR-0178); hidden when the store runs no program. */
function AffiliateCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["my-affiliate"], queryFn: () => unwrap(api.GET("/me/billing/affiliate")), retry: false });
  const join = useMutation({ mutationFn: () => unwrap(api.POST("/me/billing/affiliate")), onSuccess: (v) => qc.setQueryData(["my-affiliate"], v) });
  const [copied, setCopied] = useState(false);
  const a = q.data;
  if (!a?.program) return null;
  const sum = (l: { currency: string; minor: number }[]) => l.map((x) => money(x.minor, x.currency)).join(" · ") || t("affiliate.nothing");
  return (
    <Card className="space-y-3">
      <CardTitle>{t("affiliate.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t(a.recurring ? "affiliate.helpEvery" : "affiliate.helpFirst", { percent: a.percent_bp / 100 })}</p>
      <ErrorAlert error={join.error} />
      {!a.code ? <Button disabled={join.isPending} onClick={() => join.mutate()}>{t("affiliate.join")}</Button> : <>
        <div className="flex flex-wrap items-end gap-2">
          <div className="min-w-0 flex-1"><Field id="aff-link" label={t("affiliate.link")}><Input id="aff-link" readOnly value={a.link} onFocus={(e) => e.target.select()} /></Field></div>
          <Button type="button" variant="secondary" onClick={() => void navigator.clipboard?.writeText(a.link).then(() => setCopied(true))}>{copied ? t("affiliate.copied") : t("affiliate.copy")}</Button>
        </div>
        <p className="text-sm">{t("affiliate.stats", { referrals: a.referrals, pending: sum(a.pending), paid: sum(a.paid_out) })}</p>
        {a.commissions.length > 0 && (
          <table className="w-full text-left text-sm">
            <tbody>
              {a.commissions.map((c, i) => (
                <tr key={i} className="border-t border-slate-100 dark:border-slate-800">
                  <td className="py-1.5">{fmtDate(c.created_at)}</td>
                  <td className="py-1.5">{money(c.amount_minor, c.currency)}</td>
                  <td className="py-1.5 text-slate-500">{t(`affiliate.status.${c.status}`)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </>}
    </Card>
  );
}
