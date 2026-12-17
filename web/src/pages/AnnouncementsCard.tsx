import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { fmtDate, fmtDateTime } from "../lib/format";

type Input = components["schemas"]["AnnouncementInput"];
type Announcement = components["schemas"]["Announcement"];

const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

// datetime-local works in local time without a zone.
function toLocal(iso?: string | null) {
  if (!iso) return "";
  const d = new Date(iso);
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
}
function fromLocal(v: string) {
  return v ? new Date(v).toISOString() : null;
}

/** Writing announcements for dashboards (ADM-UI-03), for admins and resellers. */
export function AnnouncementsCard() {
  const { t } = useTranslation();
  const me = useMe();
  const isAdmin = me.data?.role === "admin";
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["announcements"], queryFn: () => unwrap(api.GET("/announcements")) });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["announcements"] });
  const empty = { audience: "customers" as Input["audience"], level: "info" as Input["level"], title: "", body: "", starts: "", ends: "" };
  const [form, setForm] = useState(empty);
  const [editing, setEditing] = useState<string>();
  const body = (): Input => ({ audience: form.audience, level: form.level, title: form.title, body: form.body, starts_at: fromLocal(form.starts), ends_at: fromLocal(form.ends) });
  const save = useMutation({
    mutationFn: () => editing
      ? unwrap(api.PUT("/announcements/{id}", { params: { path: { id: editing } }, body: body() }))
      : unwrap(api.POST("/announcements", { body: body() })),
    onSuccess: () => { setForm(empty); setEditing(undefined); refresh(); },
  });
  const remove = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/announcements/{id}", { params: { path: { id } } })), onSuccess: refresh });
  const edit = (a: Announcement) => {
    setEditing(a.id);
    setForm({ audience: a.audience, level: a.level, title: a.title, body: a.body, starts: toLocal(a.starts_at), ends: toLocal(a.ends_at) });
  };
  return (
    <Card className="space-y-4">
      <CardTitle>{t("announcements.title")}</CardTitle>
      <p className="text-sm text-slate-500">{isAdmin ? t("announcements.helpAdmin") : t("announcements.helpReseller")}</p>
      {q.isPending && <Spinner />}
      <ErrorAlert error={q.error ?? remove.error} />
      {q.data && q.data.items.length > 0 && (
        <ul className="divide-y divide-slate-100 text-sm dark:divide-slate-800">
          {q.data.items.map((a) => (
            <li key={a.id} className="flex flex-wrap items-start justify-between gap-2 py-2">
              <div className="min-w-0">
                <div className="font-medium">
                  {a.level === "warning" && <span className="mr-2 rounded-full bg-amber-100 px-1.5 text-xs text-amber-900 dark:bg-amber-900 dark:text-amber-100">{t("announcements.warning")}</span>}
                  {a.title}
                </div>
                <div className="text-xs text-slate-500">
                  {t(`announcements.states.${a.state}`)} · {t(`announcements.audiences.${a.audience}`)} · {fmtDateTime(a.starts_at)}
                  {a.ends_at && ` – ${fmtDateTime(a.ends_at)}`} · {t("announcements.dismissed", { count: a.dismissed })}
                </div>
              </div>
              <div className="flex gap-1">
                <Button variant="ghost" onClick={() => edit(a)}>{t("common.edit")}</Button>
                <Button variant="ghost" disabled={remove.isPending} onClick={() => window.confirm(t("announcements.confirmDelete", { title: a.title })) && remove.mutate(a.id)}>{t("common.delete")}</Button>
              </div>
            </li>
          ))}
        </ul>
      )}
      <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-3 border-t border-slate-100 pt-4 dark:border-slate-800">
        <div className="text-sm font-medium">{editing ? t("announcements.edit") : t("announcements.add")}</div>
        <Field id="an-title" label={t("announcements.titleField")}><Input id="an-title" required maxLength={200} value={form.title} onChange={(e) => setForm({ ...form, title: e.target.value })} /></Field>
        <Field id="an-body" label={t("announcements.body")}>
          <textarea id="an-body" rows={4} maxLength={4000} value={form.body} onChange={(e) => setForm({ ...form, body: e.target.value })}
            className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" />
        </Field>
        <div className="grid gap-3 sm:grid-cols-4">
          {isAdmin && (
            <Field id="an-aud" label={t("announcements.audience")}>
              <select id="an-aud" value={form.audience} onChange={(e) => setForm({ ...form, audience: e.target.value as Input["audience"] })} className={selectClass}>
                {(["customers", "resellers", "all"] as const).map((a) => <option key={a} value={a}>{t(`announcements.audiences.${a}`)}</option>)}
              </select>
            </Field>
          )}
          <Field id="an-level" label={t("announcements.level")}>
            <select id="an-level" value={form.level} onChange={(e) => setForm({ ...form, level: e.target.value as Input["level"] })} className={selectClass}>
              <option value="info">{t("announcements.info")}</option>
              <option value="warning">{t("announcements.warning")}</option>
            </select>
          </Field>
          <Field id="an-start" label={t("announcements.starts")}><Input id="an-start" type="datetime-local" value={form.starts} onChange={(e) => setForm({ ...form, starts: e.target.value })} /></Field>
          <Field id="an-end" label={t("announcements.ends")}><Input id="an-end" type="datetime-local" value={form.ends} onChange={(e) => setForm({ ...form, ends: e.target.value })} /></Field>
        </div>
        <ErrorAlert error={save.error} />
        <div className="flex gap-2">
          <Button type="submit" disabled={save.isPending}>{editing ? t("common.save") : t("announcements.publish")}</Button>
          {editing && <Button type="button" variant="ghost" onClick={() => { setEditing(undefined); setForm(empty); }}>{t("common.cancel")}</Button>}
        </div>
      </form>
    </Card>
  );
}

/** The current announcements on a customer's or reseller's dashboard. */
export function DashboardAnnouncements() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["my-announcements"], queryFn: () => unwrap(api.GET("/me/announcements")), retry: false });
  const dismiss = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/me/announcements/{id}/dismiss", { params: { path: { id } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["my-announcements"] }),
  });
  const items = q.data?.items ?? [];
  if (items.length === 0) return null;
  return (
    <section aria-label={t("announcements.title")} className="space-y-3">
      {items.map((a) => (
        <div key={a.id} className={cn("rounded-xl border px-4 py-3 text-sm",
          a.level === "warning" ? "border-amber-300 bg-amber-50 dark:border-amber-900 dark:bg-amber-950" : "border-blue-200 bg-blue-50 dark:border-blue-900 dark:bg-blue-950")}>
          <div className="flex items-start justify-between gap-2">
            <div className="font-medium">{a.title}</div>
            <button type="button" className="text-xs text-slate-500 hover:underline" onClick={() => dismiss.mutate(a.id)} disabled={dismiss.isPending}>{t("announcements.dismiss")}</button>
          </div>
          {a.body && <p className="mt-1 whitespace-pre-line text-slate-700 dark:text-slate-300">{a.body}</p>}
          <p className="mt-1 text-xs text-slate-500">{fmtDate(a.starts_at)}</p>
        </div>
      ))}
    </section>
  );
}
