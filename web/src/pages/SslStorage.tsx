import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDate } from "../lib/format";

type Stored = components["schemas"]["StoredCertificate"];
type TLS = components["schemas"]["TLSSettings"];

const textareaClass = "w-full rounded-md border border-slate-300 bg-white px-3 py-2 font-mono text-xs dark:border-slate-700 dark:bg-slate-900";
const selectCls = "w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Certificates the admin keeps and installs on any domain (ADM-SSL-03). */
export function SslStorageCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const list = useQuery({ queryKey: ["ssl-store"], queryFn: () => unwrap(api.GET("/server/ssl/store")), retry: false });
  const [adding, setAdding] = useState(false);
  const [form, setForm] = useState({ label: "", certificate: "", chain: "", key: "" });
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/server/ssl/store", { body: form })),
    onSuccess: () => { setForm({ label: "", certificate: "", chain: "", key: "" }); setAdding(false); void qc.invalidateQueries({ queryKey: ["ssl-store"] }); },
  });
  return (
    <Card className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <CardTitle id="storage" className="scroll-mt-24">{t("sslStore.title")}</CardTitle>
        {!adding && <Button variant="secondary" onClick={() => setAdding(true)}>{t("sslStore.add")}</Button>}
      </div>
      <p className="text-sm text-slate-500">{t("sslStore.help")}</p>
      {adding && (
        <form className="space-y-3 rounded-lg border border-slate-200 p-3 dark:border-slate-800" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
          <Field id="st-label" label={t("sslStore.label")}>
            <Input id="st-label" required maxLength={100} value={form.label} onChange={(e) => setForm({ ...form, label: e.target.value })} placeholder={t("sslStore.labelHint")} />
          </Field>
          <div className="grid gap-3 md:grid-cols-3">
            {(["certificate", "chain", "key"] as const).map((k) => (
              <Field key={k} id={`st-${k}`} label={t(`ssl.fields.${k}`)}>
                <textarea id={`st-${k}`} rows={5} className={textareaClass} required={k !== "chain"} value={form[k]} spellCheck={false} autoComplete="off"
                  placeholder={k === "key" ? "-----BEGIN PRIVATE KEY-----" : "-----BEGIN CERTIFICATE-----"} onChange={(e) => setForm({ ...form, [k]: e.target.value })} />
              </Field>
            ))}
          </div>
          <ErrorAlert error={add.error} />
          <div className="flex gap-2">
            <Button type="submit" disabled={add.isPending}>{t("sslStore.store")}</Button>
            <Button type="button" variant="ghost" onClick={() => setAdding(false)}>{t("common.cancel")}</Button>
          </div>
        </form>
      )}
      {list.isPending ? <Spinner /> : !list.data ? <ErrorAlert error={list.error} /> : list.data.items.length === 0
        ? <p className="text-sm text-slate-500">{t("sslStore.empty")}</p>
        : <ul className="space-y-3">{list.data.items.map((c) => <StoredRow key={c.id} c={c} />)}</ul>}
    </Card>
  );
}

function StoredRow({ c }: { c: Stored }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [picked, setPicked] = useState<string[]>([]);
  const refresh = () => { void qc.invalidateQueries({ queryKey: ["ssl-store"] }); void qc.invalidateQueries({ queryKey: ["certificates"] }); };
  const install = useMutation({
    mutationFn: () => unwrap(api.POST("/server/ssl/store/{id}/install", { params: { path: { id: c.id } }, body: { domain_ids: picked } })),
    onSuccess: () => { setPicked([]); refresh(); },
  });
  const remove = useMutation({
    mutationFn: () => unwrap(api.DELETE("/server/ssl/store/{id}", { params: { path: { id: c.id } } })),
    onSuccess: refresh,
  });
  const toggle = (id: string) => setPicked(picked.includes(id) ? picked.filter((x) => x !== id) : [...picked, id]);
  return (
    <li className="rounded-lg border border-slate-200 p-3 dark:border-slate-800">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <p className="font-medium">{c.label}</p>
          <p className="text-xs text-slate-500">{c.names.join(", ")} · {c.issuer} · {t("sslStore.until", { date: fmtDate(c.not_after), count: c.days_left })}</p>
        </div>
        <Button variant="ghost" disabled={remove.isPending} onClick={() => { if (window.confirm(t("sslStore.confirmRemove", { label: c.label }))) remove.mutate(); }}>{t("common.delete")}</Button>
      </div>
      {c.matches.length === 0 ? <p className="mt-2 text-xs text-slate-500">{t("sslStore.noMatches")}</p> : (
        <div className="mt-3 space-y-2">
          <p className="text-xs font-medium text-slate-600 dark:text-slate-400">{t("sslStore.matches")}</p>
          <div className="flex flex-wrap gap-x-4 gap-y-1">
            {c.matches.map((m) => (
              <label key={m.domain_id} className="flex items-center gap-1.5 text-sm">
                <input type="checkbox" checked={picked.includes(m.domain_id)} onChange={() => toggle(m.domain_id)} />
                {m.domain} <span className="text-xs text-slate-500">({m.account})</span>
              </label>
            ))}
          </div>
          <div className="flex gap-2">
            <Button variant="secondary" disabled={install.isPending || picked.length === 0} onClick={() => install.mutate()}>{t("sslStore.install", { count: picked.length })}</Button>
            <Button variant="ghost" onClick={() => setPicked(picked.length === c.matches.length ? [] : c.matches.map((m) => m.domain_id))}>{t("sslStore.all")}</Button>
          </div>
        </div>
      )}
      {install.isSuccess && <Alert kind="success">{t("sslStore.installed", { count: install.data.installed.length })}</Alert>}
      <ErrorAlert error={install.error ?? remove.error} />
    </li>
  );
}

/** The websites' TLS settings (ADM-SSL-04). */
export function TLSCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["server-tls"], queryFn: () => unwrap(api.GET("/server/tls")), retry: false });
  return (
    <Card className="space-y-4">
      <CardTitle id="tls" className="scroll-mt-24">{t("tls.title")}</CardTitle>
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : <TLSForm initial={q.data} />}
    </Card>
  );
}

function TLSForm({ initial }: { initial: TLS }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [v, setV] = useState<TLS>(initial);
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/server/tls", { body: v })),
    onSuccess: (d) => { qc.setQueryData(["server-tls"], d); setV(d); },
  });
  const set = (p: Partial<TLS>) => { save.reset(); setV({ ...v, ...p }); };
  const dirty = JSON.stringify(v) !== JSON.stringify(initial);
  return (
    <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
      <div className="grid gap-4 sm:grid-cols-2">
        <Field id="tls-profile" label={t("tls.profile")}>
          <select id="tls-profile" className={selectCls} value={v.profile} onChange={(e) => set({ profile: e.target.value as TLS["profile"] })}>
            {(["", "intermediate", "modern"] as const).map((p) => <option key={p} value={p}>{t(`tls.profiles.${p || "system"}`)}</option>)}
          </select>
        </Field>
        <Field id="tls-hsts" label={t("tls.hsts")}>
          <Input id="tls-hsts" type="number" min={0} max={730} value={v.hsts_max_age_days} onChange={(e) => set({ hsts_max_age_days: Number(e.target.value) })} />
        </Field>
      </div>
      <p className="text-xs text-slate-500">{t(`tls.profileHelp.${v.profile || "system"}`)}</p>
      <div className="flex flex-wrap gap-x-6 gap-y-2 text-sm">
        <label className="flex items-center gap-2"><input type="checkbox" checked={v.ocsp_stapling} onChange={(e) => set({ ocsp_stapling: e.target.checked })} />{t("tls.ocsp")}</label>
        <label className="flex items-center gap-2"><input type="checkbox" disabled={v.hsts_max_age_days === 0} checked={v.hsts_subdomains} onChange={(e) => set({ hsts_subdomains: e.target.checked })} />{t("tls.subdomains")}</label>
      </div>
      <p className="text-xs text-slate-500">{t("tls.help")}</p>
      {save.isSuccess && <Alert kind="success">{t("tls.saved")}</Alert>}
      <ErrorAlert error={save.error} />
      <div className="flex gap-2">
        <Button type="submit" disabled={save.isPending || !dirty}>{t("common.save")}</Button>
        <Button type="button" variant="ghost" disabled={!dirty} onClick={() => setV(initial)}>{t("common.cancel")}</Button>
      </div>
    </form>
  );
}
