import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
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
