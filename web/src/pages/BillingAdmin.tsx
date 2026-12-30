import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { DomainControls, NameserversEditor } from "../components/Nameservers";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDate } from "../lib/format";
import { money } from "./BillingPage";
import { ProfileCard } from "./MyPlanPage";
import { InsightsCard, TimelineCard } from "./BillingCatalogue";

type Coupon = components["schemas"]["StoreCoupon"];
type Addon = components["schemas"]["StoreAddon"];
type Tax = components["schemas"]["StoreTax"];
type Invoicing = components["schemas"]["StoreInvoicing"];

export const RECURRING = ["monthly", "quarterly", "semiannually", "yearly", "biennially", "triennially"] as const;
const selectClass = "rounded-xl border border-slate-200 bg-white px-2 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const toMinor = (s: string) => Math.round(parseFloat(s || "0") * 100);

/** Tax by country, invoicing times and PayPal (ADR-0170, ADR-0171). Saved with the rest of the store settings. */
export function MoreSettingsCard({ admin = true }: { admin?: boolean }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-settings"], queryFn: () => unwrap(api.GET("/billing/settings")), retry: false });
  const [tax, setTax] = useState<Tax>();
  const [inv, setInv] = useState<Invoicing>();
  const [pp, setPP] = useState<{ client_id: string; secret: string; sandbox: boolean }>();
  const [af, setAF] = useState<{ percent_bp: number; recurring: boolean }>();
  const [gw, setGW] = useState<{ id: string; kind: "" | "mollie" | "razorpay"; name: string; url: string; secret: string }[]>();
  const [tr, setTR] = useState<{ name: string; url: string; tlds: string[]; secret: string }[]>();
  const [cf, setCF] = useState<{ id: string; label: string }[]>();
  const [cu, setCU] = useState<{ base: string; sync: boolean; rates: { code: string; rate: string }[] }>();
  const [rg, setRG] = useState<{ kind: string; url: string; nameservers: string[]; api_user: string; username: string; client_ip: string; api_key: string; sandbox: boolean }>();
  const save = useMutation({
    mutationFn: () => {
      const s = q.data!;
      return unwrap(api.PUT("/billing/settings", { body: { site_url: s.site_url, seller: s.seller, page: s.page, tax: tax ?? s.tax, invoicing: inv ?? s.invoicing, paypal: pp, gateways: gw, registrar: rg, tld_registrars: tr, affiliates: af, customer_fields: cf,
        currencies: cu && { base: cu.base, sync: cu.sync, rates: cu.rates.map((x) => ({ code: x.code, rate_micro: Math.round((parseFloat(x.rate) || 0) * 1e6) })) } } }));
    },
    onSuccess: () => { setTax(undefined); setInv(undefined); setPP(undefined); setGW(undefined); setRG(undefined); setTR(undefined); setAF(undefined); setCU(undefined); setCF(undefined); void qc.invalidateQueries({ queryKey: ["billing-settings"] }); },
  });
  if (!q.data) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  const s = q.data;
  const tx: Tax = tax ?? s.tax ?? { exclusive: false, country: "", reverse_charge: false, rules: [] };
  const iv: Invoicing = inv ?? s.invoicing ?? { days_before: 0, grace_days: 3, terminate_days: 0, bank: "" };
  const p = pp ?? { client_id: s.paypal?.client_id ?? "", secret: "", sandbox: s.paypal?.sandbox ?? false };
  const gws = gw ?? (s.gateways ?? []).map((x) => ({ id: x.id, kind: x.kind as "" | "mollie" | "razorpay", name: x.name, url: x.url, secret: "" }));
  const setGate = (i: number, x: Partial<(typeof gws)[number]>) => setGW(gws.map((y, j) => (j === i ? { ...y, ...x } : y)));
  const fa = af ?? s.affiliates ?? { percent_bp: 0, recurring: false };
  const g = rg ?? { kind: s.registrar?.kind ?? "", url: s.registrar?.url ?? "", nameservers: s.registrar?.nameservers ?? [], api_user: s.registrar?.api_user ?? "", username: s.registrar?.username ?? "", client_ip: s.registrar?.client_ip ?? "", api_key: "", sandbox: s.registrar?.sandbox ?? false };
  const trs = tr ?? (s.tld_registrars ?? []).map((x) => ({ name: x.name, url: x.url, tlds: x.tlds, secret: "" }));
  const setTld = (i: number, x: Partial<(typeof trs)[number]>) => setTR(trs.map((y, j) => (j === i ? { ...y, ...x } : y)));
  const cur = cu ?? { base: s.currencies?.base || "usd", sync: !!s.currencies?.sync, rates: (s.currencies?.rates ?? []).map((x) => ({ code: x.code, rate: String(x.rate_micro / 1e6) })) };
  const setRate = (i: number, x: Partial<(typeof cur.rates)[number]>) => setCU({ ...cur, rates: cur.rates.map((y, j) => (j === i ? { ...y, ...x } : y)) });
  const cfs = cf ?? s.customer_fields ?? [];
  const rules = tx.rules ?? [];
  const setRule = (i: number, r: Partial<(typeof rules)[number]>) => setTax({ ...tx, rules: rules.map((x, j) => (j === i ? { ...x, ...r } : x)) });
  const num = (v: string) => Math.max(0, parseInt(v || "0", 10) || 0);
  return (
    <Card className="space-y-4">
      <CardTitle>{t(admin ? "billing2.moreTitle" : "billing2.moreTitleReseller")}</CardTitle>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        <fieldset className="space-y-2">
          <legend className="font-medium">{t("billing2.tax")}</legend>
          <p className="text-sm text-slate-500">{t("billing2.taxHelp")}</p>
          <div className="flex flex-wrap items-end gap-3">
            <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={!!tx.exclusive} onChange={(e) => setTax({ ...tx, exclusive: e.target.checked })} />{t("billing2.exclusive")}</label>
            <Field id="tx-country" label={t("billing2.homeCountry")}><Input id="tx-country" className="w-20" maxLength={2} placeholder="DE" value={tx.country ?? ""} onChange={(e) => setTax({ ...tx, country: e.target.value.toUpperCase() })} /></Field>
            <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={!!tx.reverse_charge} onChange={(e) => setTax({ ...tx, reverse_charge: e.target.checked })} />{t("billing2.reverseCharge")}</label>
          </div>
          {rules.map((r, i) => (
            <div key={i} className="flex flex-wrap items-end gap-2">
              <Input aria-label={t("profile.country")} className="w-20" maxLength={2} placeholder="*" value={r.country} onChange={(e) => setRule(i, { country: e.target.value.toUpperCase() })} />
              <Input aria-label={t("profile.region")} className="w-24" maxLength={40} placeholder={t("billing2.anyRegion")} value={r.region ?? ""} onChange={(e) => setRule(i, { region: e.target.value })} />
              <Input aria-label={t("billing.taxName")} className="w-28" maxLength={20} placeholder="VAT" value={r.name} onChange={(e) => setRule(i, { name: e.target.value })} />
              <Input aria-label={t("billing.taxRate")} className="w-20" inputMode="decimal" value={String(r.bp / 100)} onChange={(e) => setRule(i, { bp: Math.round((parseFloat(e.target.value) || 0) * 100) })} />
              <span className="text-sm">%</span>
              <Input aria-label={t("billing2.tax2Name")} className="w-24" maxLength={20} placeholder={t("billing2.tax2Name")} value={r.name2 ?? ""} onChange={(e) => setRule(i, { name2: e.target.value })} />
              <Input aria-label={t("billing2.tax2Rate")} className="w-20" inputMode="decimal" placeholder="0" value={r.bp2 ? String(r.bp2 / 100) : ""} onChange={(e) => setRule(i, { bp2: Math.round((parseFloat(e.target.value) || 0) * 100) })} />
              <label className="flex items-center gap-1 text-sm"><input type="checkbox" checked={!!r.compound} disabled={!r.bp2} onChange={(e) => setRule(i, { compound: e.target.checked })} />{t("billing2.compound")}</label>
              <Button type="button" variant="ghost" onClick={() => setTax({ ...tx, rules: rules.filter((_, j) => j !== i) })}>{t("billing.remove")}</Button>
            </div>
          ))}
          <Button type="button" variant="secondary" onClick={() => setTax({ ...tx, rules: [...rules, { country: "", name: "VAT", bp: 2000 }] })}>{t("billing2.addRule")}</Button>
        </fieldset>
        <fieldset className="grid gap-3 sm:grid-cols-3">
          <legend className="mb-1 font-medium">{t("billing2.invoicing")}</legend>
          <Field id="iv-before" label={t("billing2.daysBefore")}><Input id="iv-before" inputMode="numeric" value={iv.days_before} onChange={(e) => setInv({ ...iv, days_before: num(e.target.value) })} /></Field>
          <Field id="iv-grace" label={t("billing2.graceDays")}><Input id="iv-grace" inputMode="numeric" value={iv.grace_days} onChange={(e) => setInv({ ...iv, grace_days: num(e.target.value) })} /></Field>
          <Field id="iv-term" label={t("billing2.terminateDays")}><Input id="iv-term" inputMode="numeric" value={iv.terminate_days} onChange={(e) => setInv({ ...iv, terminate_days: num(e.target.value) })} /></Field>
          <Field id="iv-fee" label={t("invoiceEdit.lateFee")}><Input id="iv-fee" inputMode="decimal" placeholder="0" defaultValue={(iv.late_fee_bp ?? 0) / 100 || ""} onChange={(e) => setInv({ ...iv, late_fee_bp: Math.round(parseFloat(e.target.value || "0") * 100) || 0 })} /></Field>
          <Field id="iv-feedays" label={t("invoiceEdit.lateFeeDays")}><Input id="iv-feedays" inputMode="numeric" value={iv.late_fee_days ?? 0} onChange={(e) => setInv({ ...iv, late_fee_days: num(e.target.value) })} /></Field>
          <label className="flex items-center gap-2 text-sm sm:col-span-3"><input type="checkbox" checked={!!iv.auto_charge} onChange={(e) => setInv({ ...iv, auto_charge: e.target.checked })} />{t("cards.autoCharge")}</label>
          <p className="text-sm text-slate-500 sm:col-span-3">{t("billing2.invoicingHelp")}</p>
          <Field id="iv-title" label={t("invoiceText.title")}><Input id="iv-title" maxLength={40} placeholder={t("invoiceText.titlePlaceholder")} value={iv.invoice_title ?? ""} onChange={(e) => setInv({ ...iv, invoice_title: e.target.value })} /></Field>
          <Field id="iv-proforma" label={t("invoiceText.proforma")}><Input id="iv-proforma" maxLength={40} placeholder={t("invoiceText.proformaPlaceholder")} value={iv.proforma_title ?? ""} onChange={(e) => setInv({ ...iv, proforma_title: e.target.value })} /></Field>
          <Field id="iv-prefix" label={t("invoiceText.prefix")}><Input id="iv-prefix" maxLength={12} placeholder="INV-" value={iv.number_prefix ?? ""} onChange={(e) => setInv({ ...iv, number_prefix: e.target.value })} /></Field>
          <div className="sm:col-span-3"><Field id="iv-header" label={t("invoiceText.header")}>
            <textarea id="iv-header" rows={2} maxLength={1000} className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" placeholder={t("invoiceText.headerPlaceholder")} value={iv.header ?? ""} onChange={(e) => setInv({ ...iv, header: e.target.value })} />
          </Field></div>
          <div className="sm:col-span-3"><Field id="iv-footer" label={t("invoiceText.footer")}>
            <textarea id="iv-footer" rows={3} maxLength={2000} className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" placeholder={t("invoiceText.footerPlaceholder")} value={iv.footer ?? ""} onChange={(e) => setInv({ ...iv, footer: e.target.value })} />
          </Field></div>
          <div className="sm:col-span-3">
            <Field id="iv-bank" label={t("billing2.bank")}>
              <textarea id="iv-bank" rows={3} maxLength={1000} className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" placeholder={t("billing2.bankPlaceholder")} value={iv.bank} onChange={(e) => setInv({ ...iv, bank: e.target.value })} />
            </Field>
          </div>
        </fieldset>
        <fieldset className="grid gap-3 sm:grid-cols-2">
          <legend className="mb-1 font-medium">PayPal</legend>
          <p className="text-sm text-slate-500 sm:col-span-2">{t("billing2.paypalHelp")}</p>
          {s.paypal?.secret_set && <div className="sm:col-span-2"><Alert kind="info">{t("billing2.paypalSet")}</Alert></div>}
          <Field id="pp-id" label={t("billing2.paypalClient")}><Input id="pp-id" autoComplete="off" value={p.client_id} onChange={(e) => setPP({ ...p, client_id: e.target.value })} /></Field>
          <Field id="pp-secret" label={t("billing2.paypalSecret")}><Input id="pp-secret" type="password" autoComplete="new-password" placeholder={s.paypal?.secret_set ? t("billing.keep") : ""} value={p.secret} onChange={(e) => setPP({ ...p, secret: e.target.value })} /></Field>
          <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={p.sandbox} onChange={(e) => setPP({ ...p, sandbox: e.target.checked })} />{t("billing2.sandbox")}</label>
        </fieldset>
        <fieldset className="space-y-2">
          <legend className="mb-1 font-medium">{t("gateways.title")}</legend>
          <p className="text-sm text-slate-500">{t("gateways.help", { callback: `${s.site_url || "https://panel.example.com"}/api/v1/store/gateways/ID/callback` })}</p>
          {gws.map((x, i) => (
            <div key={i} className="flex flex-wrap items-end gap-2">
              <select aria-label={t("gateways.kind")} className={selectClass + " w-40"} value={x.kind} onChange={(e) => { const k = e.target.value as typeof x.kind; setGate(i, { kind: k, id: k, name: k ? t(`gateways.kinds.${k}`) : "", url: "", secret: "" }); }}>
                {(["mollie", "razorpay"] as const).map((k) => <option key={k} value={k}>{t(`gateways.kinds.${k}`)}</option>)}
                <option value="">{t("gateways.kinds.bridge")}</option>
              </select>
              {!x.kind && <Input aria-label={t("gateways.id")} className="w-28" maxLength={20} placeholder="paystack" value={x.id} onChange={(e) => setGate(i, { id: e.target.value.toLowerCase() })} />}
              <Input aria-label={t("gateways.name")} className="w-40" maxLength={40} placeholder={t("gateways.name")} value={x.name} onChange={(e) => setGate(i, { name: e.target.value })} />
              {!x.kind && <Input aria-label={t("gateways.url")} className="min-w-64 flex-1" placeholder="https://pay-bridge.example.com/xcp" value={x.url} onChange={(e) => setGate(i, { url: e.target.value })} />}
              <Input aria-label={t(x.kind ? `gateways.keys.${x.kind}` : "gateways.secret")} className={x.kind ? "min-w-64 flex-1" : "w-48"} type="password" autoComplete="new-password" placeholder={s.gateways?.some((y) => y.id === x.id && y.kind === x.kind && y.secret_set) ? t("billing.keep") : t(x.kind ? `gateways.keys.${x.kind}` : "gateways.secret")} value={x.secret} onChange={(e) => setGate(i, { secret: e.target.value })} />
              <Button type="button" variant="ghost" onClick={() => setGW(gws.filter((_, j) => j !== i))}>{t("billing.remove")}</Button>
            </div>
          ))}
          <Button type="button" variant="secondary" onClick={() => setGW([...gws, { id: "mollie", kind: "mollie", name: t("gateways.kinds.mollie"), url: "", secret: "" }])}>{t("gateways.add")}</Button>
        </fieldset>
        <fieldset className="space-y-2">
          <legend className="mb-1 font-medium">{t("customers.fields")}</legend>
          <p className="text-sm text-slate-500">{t("customers.fieldsHelp")}</p>
          {cfs.map((x, i) => (
            <div key={i} className="flex flex-wrap items-end gap-2">
              <Input aria-label={t("customers.fieldId")} className="w-40" maxLength={30} placeholder="vat_office" value={x.id} onChange={(e) => setCF(cfs.map((y, j) => (j === i ? { ...y, id: e.target.value.toLowerCase() } : y)))} />
              <Input aria-label={t("customers.fieldLabel")} className="w-56" maxLength={60} placeholder={t("customers.fieldLabel")} value={x.label} onChange={(e) => setCF(cfs.map((y, j) => (j === i ? { ...y, label: e.target.value } : y)))} />
              <Button type="button" variant="ghost" onClick={() => setCF(cfs.filter((_, j) => j !== i))}>{t("billing.remove")}</Button>
            </div>
          ))}
          <Button type="button" variant="secondary" disabled={cfs.length >= 10} onClick={() => setCF([...cfs, { id: "", label: "" }])}>{t("customers.addField")}</Button>
        </fieldset>
        {admin && <><fieldset className="grid gap-3 sm:grid-cols-2">
          <legend className="mb-1 font-medium">{t("registrar.title")}</legend>
          <p className="text-sm text-slate-500 sm:col-span-2">{t("registrar.help")}</p>
          <Field id="rg-kind" label={t("registrar.kind")}>
            <select id="rg-kind" className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={g.kind} onChange={(e) => setRG({ ...g, kind: e.target.value })}>
              <option value="">{t("registrar.byHand")}</option>
              <option value="namecheap">Namecheap</option>
              <option value="bridge">{t("registrar.bridge")}</option>
            </select>
          </Field>
          {g.kind !== "" && <Field id="rg-ns" label={t("registrar.nameservers")}><Input id="rg-ns" placeholder="ns1.example.com, ns2.example.com" value={g.nameservers.join(", ")} onChange={(e) => setRG({ ...g, nameservers: e.target.value.split(/[\s,]+/).filter(Boolean) })} /></Field>}
          {g.kind === "bridge" && <>
            <Field id="rg-url" label={t("gateways.url")}><Input id="rg-url" autoComplete="off" placeholder="https://registrar-bridge.example.com/xcp" value={g.url} onChange={(e) => setRG({ ...g, url: e.target.value })} /></Field>
            <Field id="rg-secret" label={t("gateways.secret")}><Input id="rg-secret" type="password" autoComplete="new-password" placeholder={s.registrar?.kind === "bridge" && s.registrar.key_set ? t("billing.keep") : ""} value={g.api_key} onChange={(e) => setRG({ ...g, api_key: e.target.value })} /></Field>
          </>}
          {g.kind === "namecheap" && <>
            <Field id="rg-user" label={t("registrar.apiUser")}><Input id="rg-user" autoComplete="off" value={g.api_user} onChange={(e) => setRG({ ...g, api_user: e.target.value })} /></Field>
            <Field id="rg-name" label={t("registrar.username")}><Input id="rg-name" autoComplete="off" placeholder={g.api_user} value={g.username} onChange={(e) => setRG({ ...g, username: e.target.value })} /></Field>
            <Field id="rg-ip" label={t("registrar.clientIP")}><Input id="rg-ip" autoComplete="off" placeholder="203.0.113.5" value={g.client_ip} onChange={(e) => setRG({ ...g, client_ip: e.target.value })} /></Field>
            <Field id="rg-key" label={t("registrar.apiKey")}><Input id="rg-key" type="password" autoComplete="new-password" placeholder={s.registrar?.key_set ? t("billing.keep") : ""} value={g.api_key} onChange={(e) => setRG({ ...g, api_key: e.target.value })} /></Field>
            <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={g.sandbox} onChange={(e) => setRG({ ...g, sandbox: e.target.checked })} />{t("registrar.sandbox")}</label>
          </>}
        </fieldset>
        <fieldset className="space-y-3">
          <legend className="mb-1 font-medium">{t("tldRegs.title")}</legend>
          <p className="text-sm text-slate-500">{t("tldRegs.help")}</p>
          {trs.map((x, i) => (
            <div key={i} className="grid gap-2 sm:grid-cols-5 sm:items-end">
              <Field id={`tr-name-${i}`} label={t("tldRegs.name")}><Input id={`tr-name-${i}`} autoComplete="off" placeholder="mvnic" value={x.name} onChange={(e) => setTld(i, { name: e.target.value })} /></Field>
              <Field id={`tr-tlds-${i}`} label={t("tldRegs.tlds")}><Input id={`tr-tlds-${i}`} placeholder="mv, com.mv" value={x.tlds.join(", ")} onChange={(e) => setTld(i, { tlds: e.target.value.split(/[\s,]+/).filter(Boolean) })} /></Field>
              <Field id={`tr-url-${i}`} label={t("gateways.url")}><Input id={`tr-url-${i}`} autoComplete="off" placeholder="https://registrar-bridge.example.com/xcp" value={x.url} onChange={(e) => setTld(i, { url: e.target.value })} /></Field>
              <Field id={`tr-secret-${i}`} label={t("gateways.secret")}><Input id={`tr-secret-${i}`} type="password" autoComplete="new-password" placeholder={s.tld_registrars?.some((y) => y.name === x.name && y.secret_set) ? t("billing.keep") : ""} value={x.secret} onChange={(e) => setTld(i, { secret: e.target.value })} /></Field>
              <Button type="button" variant="ghost" onClick={() => setTR(trs.filter((_, j) => j !== i))}>{t("billing.remove")}</Button>
            </div>
          ))}
          <Button type="button" variant="secondary" onClick={() => setTR([...trs, { name: "", url: "", tlds: [], secret: "" }])}>{t("tldRegs.add")}</Button>
        </fieldset>
        <fieldset className="space-y-2">
          <legend className="mb-1 font-medium">{t("currencies.title")}</legend>
          <p className="text-sm text-slate-500">{t("currencies.help")}</p>
          <div className="flex flex-wrap items-end gap-3">
            <Field id="cu-base" label={t("currencies.base")}><Input id="cu-base" className="w-24" maxLength={3} value={cur.base} onChange={(e) => setCU({ ...cur, base: e.target.value.toLowerCase() })} /></Field>
            <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={cur.sync} onChange={(e) => setCU({ ...cur, sync: e.target.checked })} />{t("currencies.sync")}</label>
            {s.currencies?.synced_at && <span className="text-xs text-slate-500">{t("currencies.synced", { when: new Date(s.currencies.synced_at).toLocaleString() })}</span>}
          </div>
          {cur.rates.map((x, i) => (
            <div key={i} className="flex flex-wrap items-end gap-2">
              <Input aria-label={t("currencies.code")} className="w-24" maxLength={3} placeholder="eur" value={x.code} onChange={(e) => setRate(i, { code: e.target.value.toLowerCase() })} />
              <span className="text-sm">{t("currencies.per", { base: cur.base.toUpperCase() })}</span>
              <Input aria-label={t("currencies.rate")} className="w-32" inputMode="decimal" placeholder="0.92" value={x.rate} onChange={(e) => setRate(i, { rate: e.target.value })} />
              <Button type="button" variant="ghost" onClick={() => setCU({ ...cur, rates: cur.rates.filter((_, j) => j !== i) })}>{t("billing.remove")}</Button>
            </div>
          ))}
          <Button type="button" variant="secondary" onClick={() => setCU({ ...cur, rates: [...cur.rates, { code: "", rate: "" }] })}>{t("currencies.add")}</Button>
        </fieldset>
        <fieldset className="flex flex-wrap items-end gap-3">
          <legend className="mb-1 font-medium">{t("affiliate.adminTitle")}</legend>
          <p className="w-full text-sm text-slate-500">{t("affiliate.adminHelp")}</p>
          <Field id="af-pct" label={t("affiliate.percent")}><Input id="af-pct" className="w-24" inputMode="decimal" value={String(fa.percent_bp / 100)} onChange={(e) => setAF({ ...fa, percent_bp: Math.round((parseFloat(e.target.value) || 0) * 100) })} /></Field>
          <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={fa.recurring} onChange={(e) => setAF({ ...fa, recurring: e.target.checked })} />{t("affiliate.recurring")}</label>
        </fieldset></>}
        <ErrorAlert error={save.error} />
        <Button type="submit" disabled={save.isPending || (!tax && !inv && !pp && !gw && !rg && !af)}>{t("billing.save")}</Button>
      </form>
    </Card>
  );
}

const emptyCoupon = { code: "", kind: "percent" as Coupon["kind"], value: "10", currency: "usd", recurring: false, expires: "", max_uses: "0", packages: [] as string[], cycles: [] as string[] };

/** Coupons for the order form (ADR-0172). */
export function CouponsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-coupons"], queryFn: () => unwrap(api.GET("/billing/coupons")), retry: false });
  const plans = useQuery({ queryKey: ["billing-prices"], queryFn: () => unwrap(api.GET("/billing/prices")), retry: false });
  const [f, setF] = useState(emptyCoupon);
  const toggle = (k: "packages" | "cycles", v: string) => setF({ ...f, [k]: f[k].includes(v) ? f[k].filter((x) => x !== v) : [...f[k], v] });
  const done = () => void qc.invalidateQueries({ queryKey: ["billing-coupons"] });
  const put = useMutation({
    mutationFn: () => unwrap(api.PUT("/billing/coupons/{code}", {
      params: { path: { code: f.code.trim() } },
      body: {
        kind: f.kind, value: f.kind === "percent" ? Math.round(parseFloat(f.value || "0") * 100) : toMinor(f.value), currency: f.kind === "fixed" ? f.currency : "",
        recurring: f.recurring, max_uses: parseInt(f.max_uses || "0", 10) || 0, expires_at: f.expires ? new Date(`${f.expires}T23:59:59Z`).toISOString() : undefined,
        packages: f.packages, cycles: f.cycles,
      },
    })),
    onSuccess: () => { setF(emptyCoupon); done(); },
  });
  const del = useMutation({ mutationFn: (code: string) => unwrap(api.DELETE("/billing/coupons/{code}", { params: { path: { code } } })), onSuccess: done });
  const set = (k: "code" | "value" | "expires" | "max_uses") => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value });
  const off = (c: Coupon) => (c.kind === "percent" ? `${c.value / 100}%` : money(c.value, c.currency || "usd"));
  return (
    <Card className="space-y-3">
      <CardTitle>{t("billing2.coupons")}</CardTitle>
      <p className="text-sm text-slate-500">{t("billing2.couponsHelp")}</p>
      <ErrorAlert error={put.error ?? del.error} />
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : (
        <table className="w-full text-left text-sm">
          <tbody>
            {q.data.items.map((c) => (
              <tr key={c.code} className="border-t border-slate-100 dark:border-slate-800">
                <td className="py-2 font-mono font-medium">{c.code}</td>
                <td className="py-2">{t("billing2.off", { off: off(c) })}{c.recurring ? ` · ${t("billing2.recurring")}` : ""}</td>
                <td className="py-2 text-slate-500">{t("billing2.used", { n: c.uses, max: c.max_uses || "∞" })}{c.expires_at ? ` · ${t("billing2.until", { date: fmtDate(c.expires_at) })}` : ""}</td>
                <td className="py-2 text-right"><Button variant="ghost" disabled={del.isPending} onClick={() => window.confirm(t("billing2.confirmDeleteCoupon", { code: c.code })) && del.mutate(c.code ?? "")}>{t("billing.remove")}</Button></td>
              </tr>
            ))}
            {q.data.items.length === 0 && <tr><td className="py-3 text-slate-500">{t("billing2.noCoupons")}</td></tr>}
          </tbody>
        </table>
      )}
      <form className="grid gap-3 sm:grid-cols-4" onSubmit={(e) => { e.preventDefault(); put.mutate(); }}>
        <Field id="cp-code" label={t("billing2.code")}><Input id="cp-code" required maxLength={40} placeholder="SPRING10" value={f.code} onChange={set("code")} /></Field>
        <Field id="cp-kind" label={t("billing2.kind")}>
          <select id="cp-kind" className={selectClass + " w-full"} value={f.kind} onChange={(e) => setF({ ...f, kind: e.target.value as Coupon["kind"] })}>
            <option value="percent">{t("billing2.percent")}</option><option value="fixed">{t("billing2.fixed")}</option>
          </select>
        </Field>
        <Field id="cp-value" label={f.kind === "percent" ? t("billing2.percentOff") : t("billing2.amountOff")}><Input id="cp-value" inputMode="decimal" value={f.value} onChange={set("value")} /></Field>
        {f.kind === "fixed" ? <Field id="cp-cur" label={t("billing.currency")}><Input id="cp-cur" maxLength={3} value={f.currency} onChange={(e) => setF({ ...f, currency: e.target.value.toLowerCase() })} /></Field> : <span />}
        <Field id="cp-exp" label={t("billing2.expires")}><Input id="cp-exp" type="date" value={f.expires} onChange={set("expires")} /></Field>
        <Field id="cp-max" label={t("billing2.maxUses")}><Input id="cp-max" inputMode="numeric" value={f.max_uses} onChange={set("max_uses")} /></Field>
        <fieldset className="sm:col-span-2">
          <legend className="text-sm font-medium">{t("billing2.onlyPackages")}</legend>
          <div className="flex flex-wrap gap-x-4 gap-y-1 text-sm">
            {(plans.data?.items ?? []).filter((p) => p.for_sale).map((p) => <label key={p.package_id} className="flex items-center gap-1"><input type="checkbox" checked={f.packages.includes(p.package_id)} onChange={() => toggle("packages", p.package_id)} />{p.name}</label>)}
          </div>
        </fieldset>
        <fieldset className="sm:col-span-2">
          <legend className="text-sm font-medium">{t("billing2.onlyCycles")}</legend>
          <div className="flex flex-wrap gap-x-4 gap-y-1 text-sm">
            {["once", ...RECURRING].map((c) => <label key={c} className="flex items-center gap-1"><input type="checkbox" checked={f.cycles.includes(c)} onChange={() => toggle("cycles", c)} />{t(`billing.cycles.${c}`)}</label>)}
          </div>
        </fieldset>
        <label className="flex items-center gap-2 text-sm sm:col-span-3"><input type="checkbox" checked={f.recurring} onChange={(e) => setF({ ...f, recurring: e.target.checked })} />{t("billing2.recurringHelp")}</label>
        <div><Button type="submit" disabled={put.isPending}>{t("billing.addTld")}</Button></div>
      </form>
    </Card>
  );
}

/** Add-ons for sale on top of packages (ADR-0172). */
export function AddonsAdminCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-addons"], queryFn: () => unwrap(api.GET("/billing/addons")), retry: false });
  const blank = { id: "", name: "", description: "", price: "5.00", currency: "usd", cycle: "monthly" as Addon["cycle"], limit: "disk_mb", amount: "10240", for_sale: true, fulfil: "" as NonNullable<Addon["fulfil"]>, module_url: "", module_secret: "" };
  const [f, setF] = useState(blank);
  const done = () => void qc.invalidateQueries({ queryKey: ["billing-addons"] });
  const save = useMutation({
    mutationFn: (a: Addon & { id?: string }) => {
      const body = { name: a.name, description: a.description, price_minor: a.price_minor, currency: a.currency, cycle: a.cycle, limits: a.limits, for_sale: a.for_sale, fulfil: a.fulfil, module_url: a.module_url, module_secret: a.module_secret || undefined };
      return unwrap(a.id ? api.PUT("/billing/addons/{id}", { params: { path: { id: a.id } }, body }) : api.POST("/billing/addons", { body }));
    },
    onSuccess: () => { setF(blank); done(); },
  });
  const del = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/billing/addons/{id}", { params: { path: { id } } })), onSuccess: done });
  const set = (k: keyof typeof f) => (e: { target: { value: string } }) => setF({ ...f, [k]: e.target.value });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("addons.adminTitle")}</CardTitle>
      <p className="text-sm text-slate-500">{t("addons.adminHelp")}</p>
      <ErrorAlert error={save.error ?? del.error} />
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : (
        <table className="w-full text-left text-sm">
          <tbody>
            {q.data.items.map((a) => (
              <tr key={a.id} className="border-t border-slate-100 dark:border-slate-800">
                <td className="py-2 font-medium">{a.name}<div className="text-xs font-normal text-slate-500">{a.fulfil ? t(`products.by.${a.fulfil}`) : Object.entries(a.limits).map(([k, v]) => `+${v} ${t(`addons.keys.${k}`, { defaultValue: k })}`).join(", ")}</div></td>
                <td className="py-2">{money(a.price_minor, a.currency)} {t(`store.per.${a.cycle}`)}</td>
                <td className="py-2"><label className="flex items-center gap-2"><input type="checkbox" checked={a.for_sale} onChange={(e) => save.mutate({ ...a, for_sale: e.target.checked })} />{t("billing.forSale")}</label></td>
                <td className="py-2 text-right"><Button variant="ghost" disabled={del.isPending} onClick={() => window.confirm(t("addons.confirmDelete", { name: a.name })) && del.mutate(a.id ?? "")}>{t("billing.remove")}</Button></td>
              </tr>
            ))}
            {q.data.items.length === 0 && <tr><td className="py-3 text-slate-500">{t("addons.none")}</td></tr>}
          </tbody>
        </table>
      )}
      <form className="grid gap-3 sm:grid-cols-4" onSubmit={(e) => { e.preventDefault(); save.mutate({ name: f.name, description: f.description, price_minor: toMinor(f.price), currency: f.currency, cycle: f.cycle, limits: f.fulfil ? {} : { [f.limit]: parseInt(f.amount || "0", 10) || 0 }, for_sale: f.for_sale, fulfil: f.fulfil, module_url: f.module_url, module_secret: f.module_secret }); }}>
        <Field id="ad-name" label={t("addons.name")}><Input id="ad-name" required maxLength={80} placeholder="10 GB more disk" value={f.name} onChange={set("name")} /></Field>
        <Field id="ad-fulfil" label={t("products.kind")}>
          <select id="ad-fulfil" className={selectClass + " w-full"} value={f.fulfil} onChange={(e) => setF({ ...f, fulfil: e.target.value as typeof f.fulfil })}>
            {(["", "manual", "module"] as const).map((k) => <option key={k} value={k}>{t(`products.kinds.${k || "limits"}`)}</option>)}
          </select>
        </Field>
        {f.fulfil === "module" && <>
          <Field id="ad-murl" label={t("gateways.url")}><Input id="ad-murl" required placeholder="https://licences.example.com/xcp" value={f.module_url} onChange={set("module_url")} /></Field>
          <Field id="ad-msecret" label={t("gateways.secret")}><Input id="ad-msecret" type="password" required minLength={16} autoComplete="new-password" value={f.module_secret} onChange={set("module_secret")} /></Field>
        </>}
        {!f.fulfil && <><Field id="ad-limit" label={t("addons.raises")}>
          <select id="ad-limit" className={selectClass + " w-full"} value={f.limit} onChange={set("limit")}>
            {ADDON_KEYS.map((k) => <option key={k} value={k}>{t(`addons.keys.${k}`, { defaultValue: k })}</option>)}
          </select>
        </Field>
        <Field id="ad-amount" label={t("addons.by")}><Input id="ad-amount" inputMode="numeric" value={f.amount} onChange={set("amount")} /></Field></>}
        <Field id="ad-cycle" label={t("billing.cycle")}>
          <select id="ad-cycle" className={selectClass + " w-full"} value={f.cycle} onChange={(e) => setF({ ...f, cycle: e.target.value as Addon["cycle"] })}>
            {RECURRING.map((c) => <option key={c} value={c}>{t(`billing.cycles.${c}`)}</option>)}
          </select>
        </Field>
        <Field id="ad-price" label={t("billing.price")}><Input id="ad-price" inputMode="decimal" value={f.price} onChange={set("price")} /></Field>
        <Field id="ad-cur" label={t("billing.currency")}><Input id="ad-cur" maxLength={3} value={f.currency} onChange={(e) => setF({ ...f, currency: e.target.value.toLowerCase() })} /></Field>
        <div className="sm:col-span-2"><Field id="ad-desc" label={t("billing.blurb")}><Input id="ad-desc" maxLength={300} value={f.description} onChange={set("description")} /></Field></div>
        <div><Button type="submit" disabled={save.isPending}>{t("addons.add")}</Button></div>
      </form>
    </Card>
  );
}

/** Products waiting to be delivered by hand, and failed module calls (ADR-0230). */
export function DeliveriesCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-deliveries"], queryFn: () => unwrap(api.GET("/billing/deliveries")), retry: false });
  const [detail, setDetail] = useState<Record<string, string>>({});
  const act = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/billing/deliveries/{id}", { params: { path: { id } }, body: { detail: detail[id] ?? "" } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["billing-deliveries"] }),
  });
  if (!q.data?.items.length) return null;
  return (
    <Card className="space-y-3">
      <CardTitle>{t("products.deliverTitle")}</CardTitle>
      <p className="text-sm text-slate-500">{t("products.deliverHelp")}</p>
      <ErrorAlert error={act.error} />
      <ul className="divide-y divide-slate-100 text-sm dark:divide-slate-800">
        {q.data.items.map((d) => (
          <li key={d.id} className="flex flex-wrap items-end gap-2 py-2">
            <div className="min-w-48 flex-1">
              <div className="font-medium">{d.product} · {d.username || d.account_id}</div>
              <div className="text-xs text-slate-500">{d.email}{d.error && <span className="text-red-700 dark:text-red-400"> · {d.error}</span>}</div>
            </div>
            {d.fulfil === "manual" && <Input aria-label={t("products.detail")} className="min-w-64 flex-1" maxLength={2000} placeholder={t("products.detail")} value={detail[d.id] ?? ""} onChange={(e) => setDetail({ ...detail, [d.id]: e.target.value })} />}
            <Button variant="secondary" disabled={act.isPending} onClick={() => act.mutate(d.id)}>{t(d.fulfil === "manual" ? "products.markDone" : "products.retry")}</Button>
          </li>
        ))}
      </ul>
    </Card>
  );
}

const ADDON_KEYS = ["disk_mb", "bandwidth_mb", "inodes", "mailboxes", "aliases", "forwarders", "mail_per_hour", "databases", "db_users", "addon_domains", "subdomains", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps", "php_workers"];

/** Work done and extras that wait for an account's next invoice (ADR-0255). */
export function ItemsCard({ accountId, currency }: { accountId: string; currency: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-items", accountId], queryFn: () => unwrap(api.GET("/billing/accounts/{id}/items", { params: { path: { id: accountId } } })), retry: false });
  const [f, setF] = useState({ what: "", qty: "1", each: "" });
  const fresh = () => { void qc.invalidateQueries({ queryKey: ["billing-items", accountId] }); void qc.invalidateQueries({ queryKey: ["billing-orders"] }); };
  const add = useMutation({
    mutationFn: () => {
      const n = parseFloat(f.qty) || 0;
      return unwrap(api.POST("/billing/accounts/{id}/items", { params: { path: { id: accountId } }, body: { currency, amount_minor: Math.round(n * toMinor(f.each)), description: n === 1 ? f.what : `${f.what} (${n} × ${money(toMinor(f.each), currency)})` } }));
    },
    onSuccess: () => { setF({ what: "", qty: "1", each: "" }); fresh(); },
  });
  const del = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/billing/items/{id}", { params: { path: { id } } })), onSuccess: fresh });
  const bill = useMutation({ mutationFn: () => unwrap(api.POST("/billing/accounts/{id}/items/invoice", { params: { path: { id: accountId } } })), onSuccess: fresh });
  const waiting = (q.data?.items ?? []).filter((x) => !x.order_id);
  return (
    <Card className="space-y-2">
      <CardTitle>{t("items.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("items.help")}</p>
      {q.data && waiting.length === 0 && <p className="text-sm">{t("items.none")}</p>}
      <ul className="text-sm">
        {waiting.map((x) => <li key={x.id} className="flex items-center justify-between gap-3"><span>{x.description}</span><span className="whitespace-nowrap">{money(x.amount_minor, x.currency)} <Button variant="ghost" aria-label={`${t("billing.remove")}: ${x.description}`} disabled={del.isPending} onClick={() => del.mutate(x.id)}>{t("billing.remove")}</Button></span></li>)}
      </ul>
      <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
        <Field id={`it-what-${accountId}`} label={t("items.what")}><Input id={`it-what-${accountId}`} required maxLength={150} value={f.what} onChange={(e) => setF({ ...f, what: e.target.value })} /></Field>
        <Field id={`it-qty-${accountId}`} label={t("items.qty")}><Input id={`it-qty-${accountId}`} className="w-20" required inputMode="decimal" value={f.qty} onChange={(e) => setF({ ...f, qty: e.target.value })} /></Field>
        <Field id={`it-each-${accountId}`} label={`${t("items.each")} (${currency.toUpperCase()})`}><Input id={`it-each-${accountId}`} className="w-28" required inputMode="decimal" placeholder="0.00" value={f.each} onChange={(e) => setF({ ...f, each: e.target.value })} /></Field>
        <Button type="submit" variant="secondary" disabled={add.isPending}>{t("items.add")}</Button>
        {waiting.length > 0 && <Button type="button" disabled={bill.isPending} onClick={() => bill.mutate()}>{t("items.invoiceNow")}</Button>}
      </form>
      {bill.data && <Alert kind="success">{t("items.made")} <a className="underline" href={`/store?invoice=${bill.data.id}`} target="_blank" rel="noreferrer">{t("myPlan.open")}</a></Alert>}
      <ErrorAlert error={q.error ?? add.error ?? del.error ?? bill.error} />
    </Card>
  );
}

/** Everything billing about one account, for the admin: credit, add-ons, details on invoices, and a new invoice. */
export function AccountBilling({ accountId, currency }: { accountId: string; currency: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const credit = useQuery({ queryKey: ["billing-credit", accountId], queryFn: () => unwrap(api.GET("/billing/accounts/{id}/credit", { params: { path: { id: accountId } } })), retry: false });
  const addons = useQuery({ queryKey: ["billing-account-addons", accountId], queryFn: () => unwrap(api.GET("/billing/accounts/{id}/addons", { params: { path: { id: accountId } } })), retry: false });
  const [c, setC] = useState({ amount: "", reason: "" });
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/billing/accounts/{id}/credit", { params: { path: { id: accountId } }, body: { amount_minor: toMinor(c.amount), currency, reason: c.reason } })),
    onSuccess: () => { setC({ amount: "", reason: "" }); void qc.invalidateQueries({ queryKey: ["billing-credit", accountId] }); },
  });
  const [lines, setLines] = useState([{ description: "", amount: "" }]);
  const [due, setDue] = useState("7");
  const [made, setMade] = useState("");
  const invoice = useMutation({
    mutationFn: () => unwrap(api.POST("/billing/invoices", { body: { account_id: accountId, currency, due_days: parseInt(due || "0", 10) || 0, lines: lines.filter((l) => l.description).map((l) => ({ description: l.description, amount_minor: toMinor(l.amount) })) } })),
    onSuccess: (v) => { setLines([{ description: "", amount: "" }]); setMade(v.id); void qc.invalidateQueries({ queryKey: ["billing-orders"] }); void qc.invalidateQueries({ queryKey: ["billing-credit", accountId] }); },
  });
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <Card className="space-y-2">
        <CardTitle>{t("billing2.credit")}</CardTitle>
        {credit.data && <div className="text-lg font-semibold">{credit.data.balance.length ? credit.data.balance.map((m) => money(m.amount_minor, m.currency)).join(" · ") : money(0, currency)}</div>}
        <ul className="max-h-40 space-y-0.5 overflow-y-auto text-xs text-slate-500">
          {credit.data?.entries.map((e) => <li key={e.id}>{fmtDate(e.created_at)} · {money(e.amount_minor, e.currency)} · {e.reason}</li>)}
        </ul>
        <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
          <Field id={`cr-amt-${accountId}`} label={t("billing2.creditAmount", { cur: currency.toUpperCase() })}><Input id={`cr-amt-${accountId}`} className="w-28" inputMode="decimal" required placeholder="-5.00" value={c.amount} onChange={(e) => setC({ ...c, amount: e.target.value })} /></Field>
          <Field id={`cr-why-${accountId}`} label={t("billing2.reason")}><Input id={`cr-why-${accountId}`} required maxLength={200} value={c.reason} onChange={(e) => setC({ ...c, reason: e.target.value })} /></Field>
          <Button type="submit" variant="secondary" disabled={add.isPending}>{t("billing2.addCredit")}</Button>
        </form>
        <ErrorAlert error={add.error ?? credit.error} />
      </Card>
      <Card className="space-y-2">
        <CardTitle>{t("billing2.newInvoice")}</CardTitle>
        {lines.map((l, i) => (
          <div key={i} className="flex gap-2">
            <Input aria-label={t("invoice.item")} placeholder={t("billing2.linePlaceholder")} maxLength={200} value={l.description} onChange={(e) => setLines(lines.map((x, j) => (j === i ? { ...x, description: e.target.value } : x)))} />
            <Input aria-label={t("myPlan.amount")} className="w-28" inputMode="decimal" placeholder="0.00" value={l.amount} onChange={(e) => setLines(lines.map((x, j) => (j === i ? { ...x, amount: e.target.value } : x)))} />
          </div>
        ))}
        <div className="flex flex-wrap items-end gap-2">
          <Button type="button" variant="ghost" disabled={lines.length >= 50} onClick={() => setLines([...lines, { description: "", amount: "" }])}>{t("billing2.addLine")}</Button>
          <Field id={`inv-due-${accountId}`} label={t("billing2.dueDays")}><Input id={`inv-due-${accountId}`} className="w-20" inputMode="numeric" value={due} onChange={(e) => setDue(e.target.value)} /></Field>
          <Button disabled={invoice.isPending || !lines.some((l) => l.description)} onClick={() => invoice.mutate()}>{t("billing2.sendInvoice", { cur: currency.toUpperCase() })}</Button>
        </div>
        {made && <Alert kind="success">{t("billing2.invoiceSent")} <a className="underline" href={`/store?invoice=${made}`} target="_blank" rel="noreferrer">{t("myPlan.open")}</a></Alert>}
        <ErrorAlert error={invoice.error} />
      </Card>
      <ItemsCard accountId={accountId} currency={currency} />
      {addons.data && addons.data.items.length > 0 && (
        <Card className="space-y-2">
          <CardTitle>{t("addons.title")}</CardTitle>
          <ul className="text-sm">
            {addons.data.items.map((a) => <li key={a.id}>{a.name} · {money(a.amount_minor, a.currency)} {t(`store.per.${a.cycle}`)} · {a.state === "active" ? (a.cancelled ? t("addons.ends", { date: fmtDate(a.paid_until) }) : t("billing.paidUntil") + " " + fmtDate(a.paid_until)) : t(`addons.states.${a.state}`)}</li>)}
          </ul>
        </Card>
      )}
      <ProfileCard accountId={accountId} />
      <TimelineCard accountId={accountId} />
    </div>
  );
}

/** What came in, the tax to declare, what is owed, and an export for the accountant (ADR-0173). */
export function ReportsCard() {
  const { t } = useTranslation();
  const year = new Date().getUTCFullYear();
  const [from, setFrom] = useState(`${year}-01-01`);
  const [to, setTo] = useState(new Date().toISOString().slice(0, 10));
  const q = useQuery({ queryKey: ["billing-report", from, to], retry: false, queryFn: () => unwrap(api.GET("/billing/report", { params: { query: { from, to } } })) });
  const sum = (l: { amount_minor: number; currency: string }[]) => (l.length ? l.map((m) => money(m.amount_minor, m.currency)).join(" · ") : "-");
  const r = q.data;
  const th = "px-3 py-2 font-medium";
  const td = "px-3 py-2";
  return (
    <>
    <Card className="space-y-3 overflow-x-auto">
      <CardTitle>{t("reports.title")}</CardTitle>
      <div className="flex flex-wrap items-end gap-3">
        <Field id="rp-from" label={t("reports.from")}><Input id="rp-from" type="date" value={from} onChange={(e) => setFrom(e.target.value)} /></Field>
        <Field id="rp-to" label={t("reports.to")}><Input id="rp-to" type="date" value={to} onChange={(e) => setTo(e.target.value)} /></Field>
        <a href={`/api/v1/billing/invoices.csv?from=${from}&to=${to}`} download><Button type="button" variant="secondary">{t("reports.csv")}</Button></a>
        <a href={`/api/v1/billing/report.pdf?from=${from}&to=${to}`} download><Button type="button" variant="secondary">{t("insights.pdf")}</Button></a>
      </div>
      <ErrorAlert error={q.error} />
      {r && (
        <>
          <div className="grid gap-3 sm:grid-cols-3">
            <div className="rounded-xl border border-slate-200 p-3 dark:border-slate-800"><div className="text-xs text-slate-500">{t("reports.mrr")}</div><div className="text-lg font-semibold">{sum(r.mrr)}</div></div>
            <div className="rounded-xl border border-slate-200 p-3 dark:border-slate-800"><div className="text-xs text-slate-500">{t("reports.outstanding")}</div><div className="text-lg font-semibold">{sum(r.outstanding)}</div></div>
            <div className="rounded-xl border border-slate-200 p-3 dark:border-slate-800"><div className="text-xs text-slate-500">{t("reports.overdue")}</div><div className="text-lg font-semibold">{r.overdue}</div></div>
          </div>
          <table className="w-full text-left text-sm">
            <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800"><tr>{["month", "invoices", "total", "net", "tax", "credit", "refunded"].map((k) => <th key={k} className={th}>{t(`reports.${k}`)}</th>)}</tr></thead>
            <tbody>
              {r.months.map((m) => (
                <tr key={m.month + m.currency} className="border-t border-slate-100 dark:border-slate-800">
                  <td className={td}>{m.month}</td><td className={td}>{m.invoices}</td><td className={td}>{money(m.total_minor, m.currency)}</td><td className={td}>{money(m.net_minor, m.currency)}</td>
                  <td className={td}>{money(m.tax_minor, m.currency)}</td><td className={td}>{money(m.credit_minor, m.currency)}</td><td className={td}>{money(m.refunded_minor, m.currency)}</td>
                </tr>
              ))}
              {r.months.length === 0 && <tr><td colSpan={7} className="px-3 py-4 text-slate-500">{t("reports.none")}</td></tr>}
            </tbody>
          </table>
          <p className="text-xs text-slate-500">{t("reports.refundsNote")}</p>
          {r.services.length > 0 && (
            <>
              <div className="font-medium">{t("reports.servicesTitle")}</div>
              <table className="w-full text-left text-sm">
                <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800"><tr>{["month", "newServices", "cancelled"].map((k) => <th key={k} className={th}>{t(`reports.${k}`)}</th>)}</tr></thead>
                <tbody>
                  {r.services.map((m) => <tr key={m.month} className="border-t border-slate-100 dark:border-slate-800"><td className={td}>{m.month}</td><td className={td}>{m.new}</td><td className={td}>{m.cancelled}</td></tr>)}
                </tbody>
              </table>
            </>
          )}
          {r.tax.length > 0 && (
            <>
              <div className="font-medium">{t("reports.taxTitle")}</div>
              <table className="w-full text-left text-sm">
                <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800"><tr>{["country", "rate", "invoices", "net", "tax"].map((k) => <th key={k} className={th}>{t(`reports.${k}`)}</th>)}</tr></thead>
                <tbody>
                  {r.tax.map((x, i) => (
                    <tr key={i} className="border-t border-slate-100 dark:border-slate-800">
                      <td className={td}>{x.country || t("reports.noCountry")}</td>
                      <td className={td}>{x.reverse_charge ? t("reports.reverse") : x.tax_bp ? `${x.tax_name} ${x.tax_bp / 100}%` : t("reports.noTax")}</td>
                      <td className={td}>{x.invoices}</td><td className={td}>{money(x.net_minor, x.currency)}</td><td className={td}>{money(x.tax_minor, x.currency)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </>
          )}
          {r.packages.length > 0 && (
            <ul className="text-sm text-slate-600 dark:text-slate-300">
              {r.packages.map((p, i) => <li key={i}>{p.name} <span className="text-xs text-slate-500">({t(`invoice.kinds.${p.kind}`, { defaultValue: p.kind })})</span>: {money(p.total_minor, p.currency)} · {t("reports.nInvoices", { count: p.invoices })}</li>)}
            </ul>
          )}
        </>
      )}
    </Card>
    <InsightsCard from={from} to={to} />
    </>
  );
}

/** The domains sold here and when each ends (ADR-0177). */
export function DomainRegistrationsCard() {
  const { t } = useTranslation();
  const [open, setOpen] = useState("");
  const q = useQuery({ queryKey: ["billing-domain-registrations"], queryFn: () => unwrap(api.GET("/billing/domain-registrations")), retry: false });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("registrar.listTitle")}</CardTitle>
      <p className="text-sm text-slate-500">{t("registrar.listHelp")}</p>
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : (
        <table className="w-full text-left text-sm">
          <thead className="text-slate-500"><tr>{["colDomain", "colHolder", "colRegistrar", "colEnds", ""].map((k) => <th key={k} className="py-2 font-medium">{k && t(`registrar.${k}`)}</th>)}</tr></thead>
          <tbody>
            {q.data.items.flatMap((d) => [
              <tr key={d.domain} className="border-t border-slate-100 dark:border-slate-800">
                <td className="py-2 font-medium">{d.domain}{d.status === "expired" && <span className="ml-1 rounded-full bg-red-100 px-1.5 py-0.5 text-xs font-medium text-red-800 dark:bg-red-900/40 dark:text-red-200">{t("registrar.expired")}</span>}</td>
                <td className="py-2">{d.email}</td>
                <td className="py-2">{d.registrar || t("registrar.byHand")}</td>
                <td className="py-2">{fmtDate(d.expires_at)}{d.sync_error && <span className="block text-xs text-red-600" title={d.sync_error}>{t("domainCtl.syncFailed")}</span>}</td>
                <td className="py-2 text-right">{d.registrar && <Button variant="ghost" aria-expanded={open === d.domain} onClick={() => setOpen(open === d.domain ? "" : d.domain)}>{t("nameservers.edit")}</Button>}</td>
              </tr>,
              open === d.domain && <tr key={`${d.domain}-ns`}><td colSpan={5} className="pb-3"><NameserversEditor domain={d.domain} mine={false} /><DomainControls domain={d.domain} mine={false} locked={d.locked} privacy={d.privacy} /></td></tr>,
            ])}
            {q.data.items.length === 0 && <tr><td colSpan={5} className="py-3 text-slate-500">{t("registrar.none")}</td></tr>}
          </tbody>
        </table>
      )}
    </Card>
  );
}

/** Affiliates and what each is owed; the admin pays by hand, then marks it paid (ADR-0178). */
export function AffiliatesAdminCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-affiliates"], queryFn: () => unwrap(api.GET("/billing/affiliates")), retry: false });
  const pay = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/billing/affiliates/{id}/payout", { params: { path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["billing-affiliates"] }),
  });
  const sum = (l: { currency: string; minor: number }[]) => l.map((x) => money(x.minor, x.currency)).join(" · ") || "-";
  if (!q.data?.items.length) return null;
  return (
    <Card className="space-y-3">
      <CardTitle>{t("affiliate.listTitle")}</CardTitle>
      <ErrorAlert error={pay.error} />
      <table className="w-full text-left text-sm">
        <thead className="text-slate-500"><tr>{["colWho", "colReferrals", "colOwed", "colPaid", ""].map((k) => <th key={k} className="py-2 font-medium">{k && t(`affiliate.${k}`)}</th>)}</tr></thead>
        <tbody>
          {q.data.items.map((a) => (
            <tr key={a.account_id} className="border-t border-slate-100 dark:border-slate-800">
              <td className="py-2 font-medium">{a.username || a.account_id}<div className="text-xs font-normal text-slate-500">{a.code}</div></td>
              <td className="py-2">{a.referrals}</td>
              <td className="py-2">{sum(a.pending)}</td>
              <td className="py-2">{sum(a.paid_out)}</td>
              <td className="py-2 text-right">{a.pending.length > 0 && <Button variant="ghost" disabled={pay.isPending} onClick={() => window.confirm(t("affiliate.confirmPaid", { who: a.username || a.account_id, amount: sum(a.pending) })) && pay.mutate(a.account_id)}>{t("affiliate.markPaid")}</Button>}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </Card>
  );
}
