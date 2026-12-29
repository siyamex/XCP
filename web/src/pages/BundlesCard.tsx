import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Button, Card, CardTitle, Field, Input } from "../components/ui";
import { RECURRING } from "./BillingAdmin";

type Bundle = components["schemas"]["Bundle"];
const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-2 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const empty: Bundle = { name: "", blurb: "", package_id: "", cycle: "monthly", addon_ids: [], coupon: "" };

/** Bundles of the admins' store: a package on a cycle with add-ons and a coupon, ordered as one (ADR-0238). */
export function BundlesCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["bundles"], queryFn: () => unwrap(api.GET("/billing/bundles")), retry: false });
  const prices = useQuery({ queryKey: ["billing-prices"], queryFn: () => unwrap(api.GET("/billing/prices")), retry: false });
  const addons = useQuery({ queryKey: ["billing-addons"], queryFn: () => unwrap(api.GET("/billing/addons")), retry: false });
  const [f, setF] = useState<Bundle>(empty);
  const done = () => void qc.invalidateQueries({ queryKey: ["bundles"] });
  const save = useMutation({
    mutationFn: (b: Bundle) => unwrap(b.id ? api.PUT("/billing/bundles/{id}", { params: { path: { id: b.id } }, body: { ...b, id: undefined } }) : api.POST("/billing/bundles", { body: b })),
    onSuccess: () => { setF(empty); done(); },
  });
  const del = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/billing/bundles/{id}", { params: { path: { id } } })), onSuccess: done });
  const pkgName = (id: string) => prices.data?.items.find((p) => p.package_id === id)?.name ?? id;
  const addonName = (id: string) => addons.data?.items.find((a) => a.id === id)?.name ?? id;
  const picked = f.addon_ids ?? [];
  return (
    <Card className="space-y-3">
      <CardTitle>{t("bundles.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("bundles.help")}</p>
      <ErrorAlert error={q.error ?? del.error} />
      <ul className="space-y-1 text-sm">
        {q.data?.items.map((b) => (
          <li key={b.id} className="flex flex-wrap items-center gap-2">
            <span className="font-medium">{b.name}</span>
            <span className="text-xs text-slate-500">{[pkgName(b.package_id), ...(b.addon_ids ?? []).map(addonName)].join(" + ")} · {t(`billing.cycles.${b.cycle}`)}{b.coupon ? ` · ${b.coupon}` : ""}</span>
            <Button variant="ghost" onClick={() => setF(b)}>{t("bundles.edit")}</Button>
            <Button variant="ghost" disabled={del.isPending} onClick={() => window.confirm(t("bundles.confirmDelete", { name: b.name })) && del.mutate(b.id!)}>{t("billing.remove")}</Button>
          </li>
        ))}
      </ul>
      <form className="grid gap-2 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); save.mutate(f); }}>
        <Field id="bu-name" label={t("bundles.name")}><Input id="bu-name" required maxLength={60} placeholder={t("bundles.namePlaceholder")} value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} /></Field>
        <Field id="bu-coupon" label={t("bundles.coupon")}><Input id="bu-coupon" maxLength={40} placeholder="PACK20" value={f.coupon ?? ""} onChange={(e) => setF({ ...f, coupon: e.target.value.toUpperCase() })} /></Field>
        <div className="sm:col-span-2"><Field id="bu-blurb" label={t("bundles.blurb")}><Input id="bu-blurb" maxLength={300} value={f.blurb ?? ""} onChange={(e) => setF({ ...f, blurb: e.target.value })} /></Field></div>
        <Field id="bu-pkg" label={t("billing.package")}>
          <select id="bu-pkg" required className={selectClass} value={f.package_id} onChange={(e) => setF({ ...f, package_id: e.target.value })}>
            <option value="">{t("bundles.pickPackage")}</option>
            {prices.data?.items.filter((p) => p.for_sale).map((p) => <option key={p.package_id} value={p.package_id}>{p.name}</option>)}
          </select>
        </Field>
        <Field id="bu-cycle" label={t("billing.cycle")}>
          <select id="bu-cycle" className={selectClass} value={f.cycle} onChange={(e) => setF({ ...f, cycle: e.target.value })}>
            {RECURRING.map((c) => <option key={c} value={c}>{t(`billing.cycles.${c}`)}</option>)}
          </select>
        </Field>
        {!!addons.data?.items.length && <fieldset className="space-y-1 sm:col-span-2">
          <legend className="text-sm font-medium">{t("catalogue.addons")}</legend>
          {addons.data.items.filter((a) => a.for_sale).map((a) => (
            <label key={a.id} className="mr-4 inline-flex items-center gap-1 text-sm">
              <input type="checkbox" checked={picked.includes(a.id!)} disabled={!picked.includes(a.id!) && picked.length >= 5} onChange={(e) => setF({ ...f, addon_ids: e.target.checked ? [...picked, a.id!] : picked.filter((x) => x !== a.id) })} />{a.name}
            </label>
          ))}
        </fieldset>}
        <div className="sm:col-span-2"><ErrorAlert error={save.error} /></div>
        <div className="flex gap-2">
          <Button type="submit" disabled={save.isPending}>{f.id ? t("billing.save") : t("bundles.add")}</Button>
          {f.id && <Button type="button" variant="ghost" onClick={() => setF(empty)}>{t("bundles.cancel")}</Button>}
        </div>
      </form>
    </Card>
  );
}
