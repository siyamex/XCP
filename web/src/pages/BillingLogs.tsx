import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Input, Spinner } from "../components/ui";
import { fmtDateTime } from "../lib/format";

type Template = components["schemas"]["MailTemplate"];

const areaClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const selectClass = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const stateClass: Record<string, string> = { sent: "text-emerald-700 dark:text-emerald-300", queued: "text-amber-700 dark:text-amber-300", failed: "text-red-700 dark:text-red-300" };

/** The store's own text for each kind of email, with {{variables}} (ADR-0214). */
export function EmailTextsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-settings"], queryFn: () => unwrap(api.GET("/billing/settings")) });
  const [kind, setKind] = useState("hosting_ready");
  const [edits, setEdits] = useState<Record<string, Template>>();
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/billing/settings", { body: { site_url: q.data?.site_url ?? "", templates: edits ?? q.data?.templates ?? {} } })),
    onSuccess: (s) => { qc.setQueryData(["billing-settings"], s); setEdits(s.templates); },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const all = edits ?? q.data.templates;
  const cur = all[kind] ?? { subject: "", body: "" };
  const k = q.data.mail_kinds.find((x) => x.kind === kind);
  const set = (v: Template) => setEdits({ ...all, [kind]: v });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("billingMail.textsTitle")}</CardTitle>
      <p className="text-sm text-slate-500">{t("billingMail.textsHelp")}</p>
      <select aria-label={t("billingMail.kind")} className={selectClass} value={kind} onChange={(e) => setKind(e.target.value)}>
        {q.data.mail_kinds.map((m) => <option key={m.kind} value={m.kind}>{t(`billingMail.kinds.${m.kind}`)}{all[m.kind] ? " ✎" : ""}</option>)}
      </select>
      <p className="text-xs text-slate-500">{t("billingMail.vars")} {["subject", "body", "store_url", "email", ...(k?.vars ?? [])].map((v) => `{{${v}}}`).join(" ")}</p>
      <Input aria-label={t("billingMail.subject")} placeholder={t("billingMail.subjectDefault")} value={cur.subject} maxLength={200} onChange={(e) => set({ ...cur, subject: e.target.value })} />
      <textarea aria-label={t("billingMail.body")} className={areaClass} rows={8} placeholder={t("billingMail.bodyDefault")} value={cur.body} onChange={(e) => set({ ...cur, body: e.target.value })} />
      <ErrorAlert error={save.error} />
      <div className="flex gap-2">
        <Button disabled={save.isPending} onClick={() => save.mutate()}>{t("billingMail.save")}</Button>
        <Button variant="ghost" onClick={() => set({ subject: "", body: "" })}>{t("billingMail.builtIn")}</Button>
      </div>
      {save.isSuccess && <Alert kind="success">{t("billingMail.saved")}</Alert>}
    </Card>
  );
}

/** What the store sent, with the failures, and sending one again (ADR-0214). */
export function EmailLogCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [to, setTo] = useState("");
  const [status, setStatus] = useState("");
  const [open, setOpen] = useState<string>();
  const query = { ...(to.trim() ? { to: to.trim() } : {}), ...(status ? { status: status as "sent" } : {}) };
  const q = useQuery({ queryKey: ["billing-emails", query], queryFn: () => unwrap(api.GET("/billing/emails", { params: { query } })) });
  const resend = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/billing/emails/{id}/resend", { params: { path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["billing-emails"] }),
  });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("billingMail.logTitle")}</CardTitle>
      <div className="flex flex-wrap gap-2">
        <Input aria-label={t("billingMail.to")} placeholder={t("billingMail.to")} className="max-w-xs" value={to} onChange={(e) => setTo(e.target.value)} />
        <select aria-label={t("billingMail.state")} className={selectClass} value={status} onChange={(e) => setStatus(e.target.value)}>
          <option value="">{t("billingMail.anyState")}</option>
          {["sent", "queued", "failed"].map((s) => <option key={s} value={s}>{t(`billingMail.states.${s}`)}</option>)}
        </select>
      </div>
      <ErrorAlert error={q.error ?? resend.error} />
      {q.data?.length === 0 && <p className="text-sm text-slate-500">{t("billingMail.none")}</p>}
      <ul className="divide-y divide-slate-200 text-sm dark:divide-slate-800">
        {q.data?.map((m) => (
          <li key={m.id} className="py-2">
            <button type="button" className="flex w-full flex-wrap items-center gap-2 text-left" aria-expanded={open === m.id} onClick={() => setOpen(open === m.id ? undefined : m.id)}>
              <span className="font-medium">{m.subject}</span>
              <span className="text-slate-500">→ {m.to}</span>
              <span className={stateClass[m.status]}>{t(`billingMail.states.${m.status}`)}{m.attempts > 1 && ` (${m.attempts})`}</span>
              <span className="ml-auto text-xs text-slate-500">{fmtDateTime(m.created_at)}</span>
            </button>
            {open === m.id && (
              <div className="mt-2 space-y-2">
                {m.error && <Alert kind="error">{m.error}</Alert>}
                <pre className="whitespace-pre-wrap rounded-xl bg-slate-100 p-3 text-xs dark:bg-slate-900">{m.body}</pre>
                <Button variant="secondary" disabled={resend.isPending} onClick={() => resend.mutate(m.id)}>{t("billingMail.resend")}</Button>
              </div>
            )}
          </li>
        ))}
      </ul>
    </Card>
  );
}

/** Requests to the store's payment gateways and their callbacks (ADR-0214). */
export function GatewayLogCard() {
  const { t } = useTranslation();
  const [invoice, setInvoice] = useState("");
  const query = invoice.trim() ? { invoice: invoice.trim() } : {};
  const q = useQuery({ queryKey: ["gateway-log", query], queryFn: () => unwrap(api.GET("/billing/gateway-log", { params: { query } })) });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("billingMail.gwTitle")}</CardTitle>
      <p className="text-sm text-slate-500">{t("billingMail.gwHelp")}</p>
      <Input aria-label={t("billingMail.invoice")} placeholder={t("billingMail.invoice")} className="max-w-xs" value={invoice} onChange={(e) => setInvoice(e.target.value)} />
      <ErrorAlert error={q.error} />
      {q.data?.length === 0 && <p className="text-sm text-slate-500">{t("billingMail.gwNone")}</p>}
      <ul className="divide-y divide-slate-200 text-sm dark:divide-slate-800">
        {q.data?.map((e) => (
          <li key={e.id} className="py-2">
            <p className="flex flex-wrap gap-2">
              <span className={e.ok ? "text-emerald-700 dark:text-emerald-300" : "text-red-700 dark:text-red-300"}>{e.ok ? "✓" : "✗"}</span>
              <strong>{e.gateway}</strong>
              <span>{e.direction === "out" ? "→" : "←"} {e.action}</span>
              {e.order_id && <code className="text-xs">{e.order_id}</code>}
              <span className="ml-auto text-xs text-slate-500">{fmtDateTime(e.created_at)}</span>
            </p>
            <p className="break-all font-mono text-xs text-slate-500">{e.detail}</p>
          </li>
        ))}
      </ul>
    </Card>
  );
}

/** The customer's choice of the store's emails (ADR-0214). */
export function MailPrefsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["mail-prefs"], queryFn: () => unwrap(api.GET("/me/billing/mail-prefs")), retry: false });
  const save = useMutation({
    mutationFn: (off: string[]) => unwrap(api.PUT("/me/billing/mail-prefs", { body: { off } })),
    onSuccess: (p) => qc.setQueryData(["mail-prefs"], p),
  });
  if (q.isPending || !q.data) return null; // no billing email: nothing to choose
  const off = q.data.off;
  return (
    <Card className="space-y-3">
      <CardTitle>{t("billingMail.prefsTitle")}</CardTitle>
      <p className="text-sm text-slate-500">{t("billingMail.prefsHelp", { email: q.data.email })}</p>
      {q.data.optional.map((k) => (
        <label key={k} className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={!off.includes(k)} disabled={save.isPending} onChange={(e) => save.mutate(e.target.checked ? off.filter((x) => x !== k) : [...off, k])} />
          {t(`billingMail.kinds.${k}`)}
        </label>
      ))}
      <ErrorAlert error={save.error} />
    </Card>
  );
}
