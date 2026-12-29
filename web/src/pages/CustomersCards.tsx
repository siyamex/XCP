import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, getCsrfToken, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { money } from "./BillingPage";

type Group = components["schemas"]["CustomerGroup"];
type Addr = components["schemas"]["CustomerAddress"];
type Sub = components["schemas"]["StoreSubscription"];

const selectClass = "rounded-xl border border-slate-200 bg-white px-2 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const pct = (bp: number) => String(bp / 100);
const toBP = (s: string) => Math.round((parseFloat(s) || 0) * 100);

/** Customer groups and the discount each gives on renewals and add-ons (ADR-0231). */
export function CustomerGroupsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["customer-groups"], queryFn: () => unwrap(api.GET("/billing/customer-groups")), retry: false });
  const done = () => void qc.invalidateQueries({ queryKey: ["customer-groups"] });
  const [f, setF] = useState({ name: "", pct: "" });
  const add = useMutation({ mutationFn: () => unwrap(api.POST("/billing/customer-groups", { body: { name: f.name, discount_bp: toBP(f.pct) } })), onSuccess: () => { setF({ name: "", pct: "" }); done(); } });
  const put = useMutation({ mutationFn: (g: Group) => unwrap(api.PUT("/billing/customer-groups/{id}", { params: { path: { id: g.id! } }, body: g })), onSuccess: done });
  const del = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/billing/customer-groups/{id}", { params: { path: { id } } })), onSuccess: done });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("customers.groups")}</CardTitle>
      <p className="text-sm text-slate-500">{t("customers.groupsHelp")}</p>
      <ErrorAlert error={q.error ?? add.error ?? put.error ?? del.error} />
      {q.isPending && <Spinner />}
      <ul className="space-y-2">
        {q.data?.items.map((g) => (
          <li key={g.id} className="flex flex-wrap items-center gap-2">
            <Input aria-label={t("customers.groupName")} className="w-48" maxLength={60} defaultValue={g.name} onBlur={(e) => e.target.value !== g.name && put.mutate({ ...g, name: e.target.value })} />
            <Input aria-label={t("customers.discount")} className="w-20" inputMode="decimal" defaultValue={pct(g.discount_bp)} onBlur={(e) => toBP(e.target.value) !== g.discount_bp && put.mutate({ ...g, discount_bp: toBP(e.target.value) })} />
            <span className="text-sm">%</span>
            <span className="text-xs text-slate-500">{t("customers.members", { count: g.members ?? 0 })}</span>
            <Button variant="ghost" disabled={del.isPending} onClick={() => window.confirm(t("customers.confirmDelete", { name: g.name })) && del.mutate(g.id!)}>{t("billing.remove")}</Button>
          </li>
        ))}
      </ul>
      <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
        <Field id="cg-name" label={t("customers.groupName")}><Input id="cg-name" required maxLength={60} placeholder={t("customers.groupPlaceholder")} value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} /></Field>
        <Field id="cg-pct" label={t("customers.discount")}><Input id="cg-pct" className="w-24" inputMode="decimal" placeholder="10" value={f.pct} onChange={(e) => setF({ ...f, pct: e.target.value })} /></Field>
        <Button type="submit" variant="secondary" disabled={add.isPending}>{t("customers.addGroup")}</Button>
      </form>
    </Card>
  );
}

/** Customers who may be one person twice (ADR-0231). */
export function DuplicatesCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["customer-duplicates"], queryFn: () => unwrap(api.GET("/billing/duplicates")), retry: false });
  if (!q.data) return q.isPending ? null : <ErrorAlert error={q.error} />;
  return (
    <Card className="space-y-2">
      <CardTitle>{t("customers.duplicates")}</CardTitle>
      <p className="text-sm text-slate-500">{t("customers.duplicatesHelp")}</p>
      {q.data.items.length === 0 ? <p className="text-sm text-slate-500">{t("customers.noDuplicates")}</p> : (
        <ul className="space-y-1 text-sm">
          {q.data.items.map((d, i) => (
            <li key={i}><span className="font-medium">{t(`customers.reasons.${d.reason}`)}</span> {d.value}: {d.accounts.map((a) => `${a.username} (${a.email})`).join(", ")}</li>
          ))}
        </ul>
      )}
    </Card>
  );
}

const ADDR_KEYS = ["name", "company", "address", "city", "region", "postcode", "country"] as const;

/** Up to five labelled addresses, for the customer or for staff. */
export function AddressesEditor({ id, value, onChange }: { id: string; value: Addr[]; onChange: (v: Addr[]) => void }) {
  const { t } = useTranslation();
  const set = (i: number, x: Partial<Addr>) => onChange(value.map((y, j) => (j === i ? { ...y, ...x } : y)));
  return (
    <div className="space-y-3">
      {value.map((a, i) => (
        <fieldset key={i} className="grid gap-2 rounded-xl border border-slate-200 p-3 sm:grid-cols-4 dark:border-slate-800">
          <Field id={`${id}-l${i}`} label={t("customers.addrLabel")}><Input id={`${id}-l${i}`} required maxLength={40} placeholder={t("customers.addrLabelPlaceholder")} value={a.label} onChange={(e) => set(i, { label: e.target.value })} /></Field>
          {ADDR_KEYS.map((k) => (
            <Field key={k} id={`${id}-${k}${i}`} label={t(`profile.${k}`)}>
              <Input id={`${id}-${k}${i}`} required={k === "address"} maxLength={k === "country" ? 2 : 200} value={a[k] ?? ""} onChange={(e) => set(i, { [k]: k === "country" ? e.target.value.toUpperCase() : e.target.value })} />
            </Field>
          ))}
          <div className="flex items-end"><Button type="button" variant="ghost" onClick={() => onChange(value.filter((_, j) => j !== i))}>{t("billing.remove")}</Button></div>
        </fieldset>
      ))}
      <Button type="button" variant="secondary" disabled={value.length >= 5} onClick={() => onChange([...value, { label: "", address: "" }])}>{t("customers.addAddress")}</Button>
    </div>
  );
}

/** The customer's own saved addresses (ADR-0231). */
export function MyAddressesCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["my-addresses"], queryFn: () => unwrap(api.GET("/me/billing/addresses")), retry: false });
  const [v, setV] = useState<Addr[]>();
  const save = useMutation({ mutationFn: (items: Addr[]) => unwrap(api.PUT("/me/billing/addresses", { body: { items } })), onSuccess: (r) => { setV(undefined); qc.setQueryData(["my-addresses"], r); } });
  if (!q.data) return q.isPending ? null : <ErrorAlert error={q.error} />;
  const items = v ?? q.data.items;
  return (
    <Card className="space-y-3">
      <CardTitle>{t("customers.addresses")}</CardTitle>
      <p className="text-sm text-slate-500">{t("customers.addressesHelp")}</p>
      <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); save.mutate(items); }}>
        <AddressesEditor id="my-addr" value={items} onChange={setV} />
        <ErrorAlert error={save.error} />
        <Button type="submit" disabled={save.isPending || !v}>{t("billing.save")}</Button>
      </form>
    </Card>
  );
}

/** For staff: the customer's group, the store's own fields, saved addresses and an own renewal price (ADR-0231). */
export function CustomerMetaCard({ sub }: { sub: Sub }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const id = sub.account_id;
  const key = ["customer-meta", id];
  const q = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/billing/customers/{id}/meta", { params: { path: { id } } })), retry: false });
  const groups = useQuery({ queryKey: ["customer-groups"], queryFn: () => unwrap(api.GET("/billing/customer-groups")), retry: false });
  const settings = useQuery({ queryKey: ["billing-settings"], queryFn: () => unwrap(api.GET("/billing/settings")), retry: false });
  const [f, setF] = useState<{ group_id: string; fields: Record<string, string>; addresses: Addr[] }>();
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/billing/customers/{id}/meta", { params: { path: { id } }, body: f ?? {} })),
    onSuccess: (r) => { setF(undefined); qc.setQueryData(key, r); void qc.invalidateQueries({ queryKey: ["customer-groups"] }); },
  });
  const [price, setPrice] = useState("");
  const own = useMutation({
    mutationFn: () => unwrap(api.PUT("/billing/subscriptions/{id}", { params: { path: { id } }, body: { amount_minor: Math.round(parseFloat(price) * 100) } })),
    onSuccess: () => { setPrice(""); void qc.invalidateQueries({ queryKey: ["billing-subs"] }); },
  });
  if (!q.data) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  const v = f ?? { group_id: q.data.group_id, fields: q.data.fields, addresses: q.data.addresses };
  const defs = settings.data?.customer_fields ?? [];
  return (
    <Card className="space-y-3 lg:col-span-2">
      <CardTitle>{t("customers.record")}</CardTitle>
      <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); own.mutate(); }}>
        <Field id={`own-${id}`} label={t("customers.ownPrice", { cur: sub.currency.toUpperCase() })}>
          <Input id={`own-${id}`} className="w-32" inputMode="decimal" required placeholder={(sub.amount_minor / 100).toFixed(2)} value={price} onChange={(e) => setPrice(e.target.value)} />
        </Field>
        <Button type="submit" variant="secondary" disabled={own.isPending || !price}>{t("customers.setPrice")}</Button>
        <span className="text-xs text-slate-500">{t("customers.ownPriceHelp", { now: money(sub.amount_minor, sub.currency) })}</span>
      </form>
      <ErrorAlert error={own.error} />
      <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        <Field id={`grp-${id}`} label={t("customers.group")}>
          <select id={`grp-${id}`} className={selectClass} value={v.group_id} onChange={(e) => setF({ ...v, group_id: e.target.value })}>
            <option value="">{t("customers.noGroup")}</option>
            {groups.data?.items.map((g) => <option key={g.id} value={g.id}>{g.name} (−{pct(g.discount_bp)}%)</option>)}
          </select>
        </Field>
        {defs.length > 0 && (
          <div className="grid gap-2 sm:grid-cols-2">
            {defs.map((d) => (
              <Field key={d.id} id={`cf-${id}-${d.id}`} label={d.label}>
                <Input id={`cf-${id}-${d.id}`} maxLength={500} value={v.fields[d.id] ?? ""} onChange={(e) => setF({ ...v, fields: { ...v.fields, [d.id]: e.target.value } })} />
              </Field>
            ))}
          </div>
        )}
        <div className="text-sm font-medium">{t("customers.addresses")}</div>
        <AddressesEditor id={`addr-${id}`} value={v.addresses} onChange={(addresses) => setF({ ...v, addresses })} />
        <ErrorAlert error={save.error} />
        {save.isSuccess && !f && <Alert kind="success">{t("customers.saved")}</Alert>}
        <Button type="submit" disabled={save.isPending || !f}>{t("billing.save")}</Button>
      </form>
    </Card>
  );
}

type Download = components["schemas"]["Download"];
const fmtSize = (n: number) => (n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : `${Math.max(1, Math.round(n / 1024))} KB`);

/** Files the store offers its customers, to all or to a package's or an add-on's (ADR-0234). */
export function DownloadsAdminCard({ admin }: { admin: boolean }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["downloads"], queryFn: () => unwrap(api.GET("/billing/downloads")), retry: false });
  const plans = useQuery({ queryKey: ["billing-prices"], queryFn: () => unwrap(api.GET("/billing/prices")), retry: false });
  const addons = useQuery({ queryKey: ["billing-addons"], enabled: admin, queryFn: () => unwrap(api.GET("/billing/addons")), retry: false });
  const [f, setF] = useState({ title: "", description: "", package_id: "", addon_id: "" });
  const [file, setFile] = useState<File>();
  const add = useMutation({
    mutationFn: async () => {
      const qs = new URLSearchParams({ ...f, file_name: file!.name });
      const res = await fetch(`/api/v1/billing/downloads?${qs}`, { method: "POST", credentials: "same-origin", body: file, headers: { "Content-Type": "application/octet-stream", "X-CSRF-Token": getCsrfToken() } });
      if (!res.ok) throw new Error(((await res.json().catch(() => ({}))) as { detail?: string }).detail ?? res.statusText);
    },
    onSuccess: () => { setF({ title: "", description: "", package_id: "", addon_id: "" }); setFile(undefined); void qc.invalidateQueries({ queryKey: ["downloads"] }); },
  });
  const del = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/billing/downloads/{id}", { params: { path: { id } } })), onSuccess: () => void qc.invalidateQueries({ queryKey: ["downloads"] }) });
  const pkgName = (id: string) => plans.data?.items.find((p) => p.package_id === id)?.name ?? id;
  const addonName = (id: string) => addons.data?.items.find((a) => a.id === id)?.name ?? id;
  return (
    <Card className="space-y-3">
      <CardTitle>{t("downloads.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("downloads.help")}</p>
      <ErrorAlert error={q.error ?? del.error} />
      <ul className="space-y-1 text-sm">
        {q.data?.items.map((d: Download) => (
          <li key={d.id} className="flex flex-wrap items-center gap-2">
            <span className="font-medium">{d.title}</span>
            <span className="text-xs text-slate-500">{d.file_name} · {fmtSize(d.size)} · {d.package_id ? pkgName(d.package_id) : d.addon_id ? addonName(d.addon_id) : t("downloads.everyone")}</span>
            <Button variant="ghost" disabled={del.isPending} onClick={() => window.confirm(t("downloads.confirmDelete", { title: d.title })) && del.mutate(d.id)}>{t("billing.remove")}</Button>
          </li>
        ))}
      </ul>
      <form className="grid gap-2 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
        <Field id="dl-title" label={t("downloads.fileTitle")}><Input id="dl-title" required maxLength={100} value={f.title} onChange={(e) => setF({ ...f, title: e.target.value })} /></Field>
        <Field id="dl-file" label={t("downloads.file")}><input id="dl-file" type="file" required className="text-sm" onChange={(e) => setFile(e.target.files?.[0])} /></Field>
        <div className="sm:col-span-2"><Field id="dl-desc" label={t("downloads.description")}><Input id="dl-desc" maxLength={1000} value={f.description} onChange={(e) => setF({ ...f, description: e.target.value })} /></Field></div>
        <Field id="dl-who" label={t("downloads.who")}>
          <select id="dl-who" className={selectClass} value={f.package_id ? `p:${f.package_id}` : f.addon_id ? `a:${f.addon_id}` : ""}
            onChange={(e) => { const [k, id] = e.target.value.split(":"); setF({ ...f, package_id: k === "p" ? id! : "", addon_id: k === "a" ? id! : "" }); }}>
            <option value="">{t("downloads.everyone")}</option>
            {plans.data?.items.map((p) => <option key={p.package_id} value={`p:${p.package_id}`}>{t("downloads.onPackage", { name: p.name })}</option>)}
            {addons.data?.items.map((a) => <option key={a.id} value={`a:${a.id}`}>{t("downloads.withAddon", { name: a.name })}</option>)}
          </select>
        </Field>
        <div className="flex items-end"><Button type="submit" disabled={add.isPending || !file || (file?.size ?? 0) > 25 * 1024 * 1024}>{add.isPending ? t("downloads.uploading") : t("downloads.add")}</Button></div>
        <div className="sm:col-span-2"><ErrorAlert error={add.error} /></div>
      </form>
    </Card>
  );
}

/** The files the customer may download (ADR-0234); hidden when there are none. */
export function MyDownloadsCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["my-downloads"], queryFn: () => unwrap(api.GET("/me/billing/downloads")), retry: false });
  if (!q.data?.items.length) return null;
  return (
    <Card className="space-y-2">
      <CardTitle>{t("downloads.mine")}</CardTitle>
      <ul className="space-y-2 text-sm">
        {q.data.items.map((d) => (
          <li key={d.id}>
            <a className="font-medium text-blue-700 hover:underline dark:text-blue-400" href={`/api/v1/me/billing/downloads/${d.id}`} download={d.file_name}>{d.title}</a>
            <span className="text-xs text-slate-500"> · {d.file_name} · {fmtSize(d.size)}</span>
            {d.description && <p className="text-xs text-slate-500">{d.description}</p>}
          </li>
        ))}
      </ul>
    </Card>
  );
}

type Quote = components["schemas"]["Quote"];
const QUOTE_TONE: Record<Quote["status"], string> = { sent: "text-blue-700 dark:text-blue-300", accepted: "text-emerald-700 dark:text-emerald-300", declined: "text-slate-500", withdrawn: "text-slate-500", expired: "text-slate-500" };

/** Quotes to customers of the admins' store: send one, see what came of it, withdraw it (ADR-0235). */
export function QuotesCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["quotes"], queryFn: () => unwrap(api.GET("/billing/quotes")), retry: false });
  const subs = useQuery({ queryKey: ["billing-subs"], queryFn: () => unwrap(api.GET("/billing/subscriptions")), retry: false });
  const empty = { account_id: "", title: "", currency: "usd", note: "", valid_days: "14" };
  const [f, setF] = useState(empty);
  const [lines, setLines] = useState([{ description: "", amount: "" }]);
  const done = () => void qc.invalidateQueries({ queryKey: ["quotes"] });
  const send = useMutation({
    mutationFn: () => unwrap(api.POST("/billing/quotes", { body: { ...f, valid_days: parseInt(f.valid_days, 10) || 0, lines: lines.filter((l) => l.description).map((l) => ({ description: l.description, amount_minor: Math.round(parseFloat(l.amount || "0") * 100) })) } })),
    onSuccess: () => { setF(empty); setLines([{ description: "", amount: "" }]); done(); },
  });
  const withdraw = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/billing/quotes/{id}", { params: { path: { id } } })), onSuccess: done });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("quotes.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("quotes.help")}</p>
      <ErrorAlert error={q.error ?? withdraw.error} />
      {q.data && q.data.items.length > 0 && (
        <ul className="space-y-1 text-sm">
          {q.data.items.map((x) => (
            <li key={x.id} className="flex flex-wrap items-center gap-2">
              <span className="font-medium">{x.title}</span>
              <span className="text-xs text-slate-500">{x.username} · {money(x.total_minor, x.currency)} · {t("quotes.until", { date: new Date(x.valid_until).toLocaleDateString() })}</span>
              <span className={`text-xs ${QUOTE_TONE[x.status]}`}>{t(`quotes.status.${x.status}`)}</span>
              {x.invoice_id && <a className="text-xs underline" href={`/store?invoice=${x.invoice_id}`} target="_blank" rel="noreferrer">{t("quotes.invoice")}</a>}
              {x.status === "sent" && <Button variant="ghost" disabled={withdraw.isPending} onClick={() => window.confirm(t("quotes.confirmWithdraw", { title: x.title })) && withdraw.mutate(x.id)}>{t("quotes.withdraw")}</Button>}
            </li>
          ))}
        </ul>
      )}
      <form className="space-y-2" onSubmit={(e) => { e.preventDefault(); send.mutate(); }}>
        <div className="grid gap-2 sm:grid-cols-4">
          <Field id="qt-acc" label={t("billing.customer")}>
            <select id="qt-acc" required className={selectClass} value={f.account_id} onChange={(e) => setF({ ...f, account_id: e.target.value })}>
              <option value="">{t("quotes.pick")}</option>
              {subs.data?.items.map((s) => <option key={s.account_id} value={s.account_id}>{s.username} ({s.email})</option>)}
            </select>
          </Field>
          <div className="sm:col-span-2"><Field id="qt-title" label={t("quotes.what")}><Input id="qt-title" required maxLength={120} placeholder={t("quotes.whatPlaceholder")} value={f.title} onChange={(e) => setF({ ...f, title: e.target.value })} /></Field></div>
          <div className="flex gap-2">
            <Field id="qt-cur" label={t("currencies.code")}><Input id="qt-cur" className="w-20" maxLength={3} value={f.currency} onChange={(e) => setF({ ...f, currency: e.target.value.toLowerCase() })} /></Field>
            <Field id="qt-days" label={t("quotes.days")}><Input id="qt-days" className="w-20" inputMode="numeric" value={f.valid_days} onChange={(e) => setF({ ...f, valid_days: e.target.value })} /></Field>
          </div>
        </div>
        {lines.map((l, i) => (
          <div key={i} className="flex gap-2">
            <Input aria-label={t("invoice.item")} placeholder={t("billing2.linePlaceholder")} maxLength={200} value={l.description} onChange={(e) => setLines(lines.map((x, j) => (j === i ? { ...x, description: e.target.value } : x)))} />
            <Input aria-label={t("myPlan.amount")} className="w-28" inputMode="decimal" placeholder="0.00" value={l.amount} onChange={(e) => setLines(lines.map((x, j) => (j === i ? { ...x, amount: e.target.value } : x)))} />
          </div>
        ))}
        <Button type="button" variant="ghost" disabled={lines.length >= 50} onClick={() => setLines([...lines, { description: "", amount: "" }])}>{t("billing2.addLine")}</Button>
        <Field id="qt-note" label={t("quotes.note")}>
          <textarea id="qt-note" rows={2} maxLength={2000} className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={f.note} onChange={(e) => setF({ ...f, note: e.target.value })} />
        </Field>
        <ErrorAlert error={send.error} />
        <Button type="submit" disabled={send.isPending || !f.account_id || !lines.some((l) => l.description)}>{t("quotes.send")}</Button>
      </form>
    </Card>
  );
}

/** The customer's quotes, to accept (it becomes an invoice) or decline (ADR-0235); hidden when there are none. */
export function MyQuotesCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["my-quotes"], queryFn: () => unwrap(api.GET("/me/billing/quotes")), retry: false });
  const decide = useMutation({
    mutationFn: (v: { id: string; accept: boolean }) => unwrap(v.accept ? api.POST("/me/billing/quotes/{id}/accept", { params: { path: { id: v.id } } }) : api.POST("/me/billing/quotes/{id}/decline", { params: { path: { id: v.id } } })),
    onSuccess: (r) => { void qc.invalidateQueries({ queryKey: ["my-quotes"] }); void qc.invalidateQueries({ queryKey: ["my-billing"] }); if (r.invoice_id) window.location.href = `/store?invoice=${r.invoice_id}`; },
  });
  if (!q.data?.items.length) return null;
  return (
    <Card id="quotes" className="scroll-mt-24 space-y-3">
      <CardTitle>{t("quotes.mine")}</CardTitle>
      <ErrorAlert error={decide.error} />
      {q.data.items.map((x) => (
        <div key={x.id} className="space-y-1 border-t border-slate-100 pt-2 first:border-0 first:pt-0 dark:border-slate-800">
          <div className="flex flex-wrap items-center gap-2"><span className="font-medium">{x.title}</span><span className={`text-xs ${QUOTE_TONE[x.status]}`}>{t(`quotes.status.${x.status}`)}</span></div>
          <ul className="text-sm">{x.lines.map((l, i) => <li key={i} className="flex justify-between gap-4"><span>{l.description}</span><span>{money(l.amount_minor, x.currency)}</span></li>)}</ul>
          <div className="flex justify-between text-sm font-medium"><span>{t("quotes.total")}</span><span>{money(x.total_minor, x.currency)}</span></div>
          {x.note && <p className="whitespace-pre-line text-xs text-slate-500">{x.note}</p>}
          {x.status === "sent" && (
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-xs text-slate-500">{t("quotes.until", { date: new Date(x.valid_until).toLocaleDateString() })}</span>
              <Button disabled={decide.isPending} onClick={() => decide.mutate({ id: x.id, accept: true })}>{t("quotes.accept")}</Button>
              <Button variant="ghost" disabled={decide.isPending} onClick={() => window.confirm(t("quotes.confirmDecline")) && decide.mutate({ id: x.id, accept: false })}>{t("quotes.decline")}</Button>
            </div>
          )}
        </div>
      ))}
    </Card>
  );
}
