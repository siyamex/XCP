import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Tabs } from "../components/Tabs";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { fmtDateTime } from "../lib/format";

type AlertView = components["schemas"]["Alert"];
type Settings = components["schemas"]["AlertSettings"];
type ContactInput = components["schemas"]["AlertContactInput"];
type Channel = ContactInput["channel"];
type Kind = NonNullable<ContactInput["kinds"]>[number];

const kinds: Kind[] = ["service_down", "disk_full", "high_load", "mail_queue", "ssl_expiry", "backup_failure", "brute_force", "quota", "bandwidth", "update_available", "store", "job_failed"];
const channels: Channel[] = ["email", "webhook", "slack", "discord", "telegram"];
const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Admin alerts: what is wrong, who is told, the thresholds (ADM-NOT-01, ADM-NOT-02). */
export function AlertsPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["alerts"], queryFn: () => unwrap(api.GET("/server/alerts")), refetchInterval: 60_000 });
  const [jobId, setJobId] = useState<string>();
  const check = useMutation({ mutationFn: () => unwrap(api.POST("/server/alerts/check")), onSuccess: (r) => setJobId(r.job_id) });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const o = q.data;
  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h1 className="text-2xl font-bold">{t("alerts.title")}</h1>
        <Button variant="secondary" disabled={check.isPending || !!jobId} onClick={() => check.mutate()}>{t("alerts.checkNow")}</Button>
      </div>
      <JobNotice jobId={jobId} onDone={() => { setJobId(undefined); void qc.invalidateQueries({ queryKey: ["alerts"] }); }} />
      <ErrorAlert error={check.error} />
      <p className="text-sm text-slate-500">
        {t("alerts.intro")} {o.checked_at && t("alerts.checkedAt", { when: fmtDateTime(o.checked_at) })}
      </p>
      <Tabs tabs={[
        { id: "open", label: t("tabs.alerts"), content: <>
      <Card className="space-y-3">
        <CardTitle>{t("alerts.open")}</CardTitle>
        {o.open.length === 0 ? <Alert kind="success">{t("alerts.allGood")}</Alert> : o.open.map((a) => <AlertRow key={a.id} a={a} />)}
      </Card>
      {o.resolved.length > 0 && (
        <Card className="space-y-3">
          <CardTitle>{t("alerts.resolved")}</CardTitle>
          {o.resolved.map((a) => <AlertRow key={a.id} a={a} />)}
        </Card>
      )}
        </> },
        { id: "contacts", label: t("tabs.contacts"), content: <><ContactsCard /></> },
        { id: "settings", label: t("tabs.settings"), cards: ["autorestart"], content: <><SettingsCard /></> },
      ]} />
    </div>
  );
}

function AlertRow({ a }: { a: AlertView }) {
  const { t } = useTranslation();
  const tone = a.resolved_at ? "border-slate-200 dark:border-slate-800" : a.severity === "critical" ? "border-red-300 bg-red-50 dark:border-red-900 dark:bg-red-950" : "border-amber-300 bg-amber-50 dark:border-amber-900 dark:bg-amber-950";
  return (
    <div className={cn("rounded-xl border p-3 text-sm", tone)}>
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <span className="font-medium">{a.subject}</span>
        <span className="text-xs text-slate-500">
          {t(`alerts.kinds.${a.kind}`)} · {t(`alerts.severity.${a.severity}`)} · {fmtDateTime(a.opened_at)}
          {a.resolved_at && ` → ${fmtDateTime(a.resolved_at)}`}
        </span>
      </div>
      <p className="mt-1 text-slate-600 dark:text-slate-300">{a.detail}</p>
    </div>
  );
}

const emptyContact: ContactInput = { name: "", channel: "email", to: "", url: "", secret: "", token: "", chat: "", kinds: [], enabled: true };

function ContactsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["alert-contacts"], queryFn: () => unwrap(api.GET("/server/alert-contacts")) });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["alert-contacts"] });
  const [form, setForm] = useState<ContactInput>(emptyContact);
  const [editing, setEditing] = useState<string>();
  const [jobId, setJobId] = useState<string>();
  const save = useMutation({
    mutationFn: () => editing
      ? unwrap(api.PUT("/server/alert-contacts/{id}", { params: { path: { id: editing } }, body: form }))
      : unwrap(api.POST("/server/alert-contacts", { body: form })),
    onSuccess: () => { setForm(emptyContact); setEditing(undefined); refresh(); },
  });
  const remove = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/server/alert-contacts/{id}", { params: { path: { id } } })), onSuccess: refresh });
  const test = useMutation({ mutationFn: (id: string) => unwrap(api.POST("/server/alert-contacts/{id}/test", { params: { path: { id } } })), onSuccess: (r) => setJobId(r.job_id) });
  if (!q.data) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  const set = (k: keyof ContactInput, v: string) => setForm({ ...form, [k]: v });
  const toggleKind = (k: Kind) => setForm({ ...form, kinds: form.kinds?.includes(k) ? form.kinds.filter((x) => x !== k) : [...(form.kinds ?? []), k] });
  const keepHint = editing ? t("alerts.contacts.keep") : undefined;
  return (
    <Card className="overflow-x-auto p-0">
      <div className="px-4 pt-4"><CardTitle>{t("alerts.contacts.title")}</CardTitle></div>
      <p className="px-4 text-sm text-slate-500">{t("alerts.contacts.help")}</p>
      <div className="px-4 pt-2"><JobNotice jobId={jobId} onDone={() => setJobId(undefined)} /></div>
      <table className="mt-2 w-full text-left text-sm">
        <tbody>
          {q.data.items.map((c) => (
            <tr key={c.id} className="border-t border-slate-100 dark:border-slate-800">
              <td className="px-4 py-2 font-medium">{c.name}{!c.enabled && <span className="ml-2 text-xs text-slate-500">({t("alerts.contacts.paused")})</span>}</td>
              <td className="px-4 py-2">{t(`alerts.channels.${c.channel}`)}</td>
              <td className="break-all px-4 py-2 font-mono text-xs">{c.hint}</td>
              <td className="px-4 py-2 text-xs">{c.kinds.length === 0 ? t("alerts.contacts.allKinds") : c.kinds.map((k) => t(`alerts.kinds.${k}`)).join(", ")}</td>
              <td className="whitespace-nowrap px-4 py-2 text-right">
                <Button variant="ghost" disabled={test.isPending} onClick={() => test.mutate(c.id)}>{t("alerts.contacts.test")}</Button>
                <Button variant="ghost" onClick={() => { setEditing(c.id); setForm({ ...emptyContact, name: c.name, channel: c.channel, kinds: c.kinds as Kind[], enabled: c.enabled }); }}>{t("common.edit")}</Button>
                <Button variant="ghost" disabled={remove.isPending} onClick={() => window.confirm(t("alerts.contacts.confirmDelete", { name: c.name })) && remove.mutate(c.id)}>{t("common.delete")}</Button>
              </td>
            </tr>
          ))}
          {q.data.items.length === 0 && <tr><td className="px-4 py-4 text-center text-slate-500">{t("alerts.contacts.none")}</td></tr>}
        </tbody>
      </table>
      <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-3 border-t border-slate-100 p-4 dark:border-slate-800">
        <div className="text-sm font-medium">{editing ? t("alerts.contacts.edit") : t("alerts.contacts.add")}</div>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field id="ac-name" label={t("alerts.contacts.name")}><Input id="ac-name" required maxLength={100} value={form.name} onChange={(e) => set("name", e.target.value)} /></Field>
          <Field id="ac-channel" label={t("alerts.contacts.channel")}>
            <select id="ac-channel" value={form.channel} onChange={(e) => set("channel", e.target.value)} className={selectClass}>
              {channels.map((c) => <option key={c} value={c}>{t(`alerts.channels.${c}`)}</option>)}
            </select>
          </Field>
          {form.channel === "email" && <Field id="ac-to" label={t("alerts.contacts.to")}><Input id="ac-to" type="email" required={!editing} placeholder={keepHint} value={form.to} onChange={(e) => set("to", e.target.value)} /></Field>}
          {(form.channel === "webhook" || form.channel === "slack" || form.channel === "discord") && (
            <Field id="ac-url" label={t(`alerts.contacts.url_${form.channel}`)}><Input id="ac-url" type="url" required={!editing} placeholder={keepHint ?? "https://"} value={form.url} onChange={(e) => set("url", e.target.value)} /></Field>
          )}
          {form.channel === "webhook" && <Field id="ac-secret" label={t("alerts.contacts.secret")}><Input id="ac-secret" autoComplete="off" placeholder={keepHint} value={form.secret} onChange={(e) => set("secret", e.target.value)} /></Field>}
          {form.channel === "telegram" && (
            <>
              <Field id="ac-token" label={t("alerts.contacts.token")}><Input id="ac-token" autoComplete="off" required={!editing} placeholder={keepHint} value={form.token} onChange={(e) => set("token", e.target.value)} /></Field>
              <Field id="ac-chat" label={t("alerts.contacts.chat")}><Input id="ac-chat" required={!editing} placeholder={keepHint} value={form.chat} onChange={(e) => set("chat", e.target.value)} /></Field>
            </>
          )}
        </div>
        <fieldset>
          <legend className="mb-1 text-sm font-medium">{t("alerts.contacts.kinds")}</legend>
          <div className="flex flex-wrap gap-x-4 gap-y-1 text-sm">
            {kinds.map((k) => (
              <label key={k} className="flex items-center gap-1.5">
                <input type="checkbox" checked={form.kinds?.includes(k) ?? false} onChange={() => toggleKind(k)} /> {t(`alerts.kinds.${k}`)}
              </label>
            ))}
          </div>
          <p className="mt-1 text-xs text-slate-500">{t("alerts.contacts.kindsHelp")}</p>
        </fieldset>
        <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={form.enabled} onChange={(e) => setForm({ ...form, enabled: e.target.checked })} /> {t("alerts.contacts.enabled")}</label>
        <ErrorAlert error={save.error ?? remove.error ?? test.error} />
        <div className="flex gap-2">
          <Button type="submit" disabled={save.isPending}>{editing ? t("common.save") : t("alerts.contacts.add")}</Button>
          {editing && <Button type="button" variant="ghost" onClick={() => { setEditing(undefined); setForm(emptyContact); }}>{t("common.cancel")}</Button>}
        </div>
      </form>
    </Card>
  );
}

const restartable = ["logd", "web", "mta", "imap", "spam", "dns", "db", "ftp", "ftpauth", "ssh", "cron"];

function SettingsCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["alert-settings"], queryFn: () => unwrap(api.GET("/server/alerts/settings")) });
  const [s, setS] = useState<Settings>();
  useEffect(() => { if (q.data) setS(q.data); }, [q.data]);
  const qc = useQueryClient();
  const save = useMutation({ mutationFn: () => unwrap(api.PUT("/server/alerts/settings", { body: s! })), onSuccess: (r) => qc.setQueryData(["alert-settings"], r) });
  if (!s) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  const num = (k: keyof Settings, step = 1) => (
    <Field id={`as-${k}`} label={t(`alerts.settings.${k}`)}>
      <Input id={`as-${k}`} type="number" step={step} value={String(s[k])} onChange={(e) => setS({ ...s, [k]: Number(e.target.value) })} />
    </Field>
  );
  return (
    <Card className="space-y-3">
      <CardTitle>{t("alerts.settings.title")}</CardTitle>
      <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-3">
        <div className="grid gap-3 sm:grid-cols-3">
          {num("disk_percent")}{num("load_per_core", 0.1)}{num("mail_queue")}{num("ssl_days")}{num("bans_per_hour")}
        </div>
        <fieldset>
          <legend className="mb-1 text-sm font-medium">{t("alerts.settings.checked")}</legend>
          <div className="flex flex-wrap gap-x-4 gap-y-1 text-sm">
            {kinds.map((k) => (
              <label key={k} className="flex items-center gap-1.5">
                <input type="checkbox" checked={!s.off.includes(k)} onChange={(e) => setS({ ...s, off: e.target.checked ? s.off.filter((x) => x !== k) : [...s.off, k] })} /> {t(`alerts.kinds.${k}`)}
              </label>
            ))}
          </div>
        </fieldset>
        <fieldset id="autorestart" className="scroll-mt-24 space-y-1">
          <legend className="mb-1 text-sm font-medium">{t("alerts.settings.restartTitle")}</legend>
          <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={s.auto_restart} onChange={(e) => setS({ ...s, auto_restart: e.target.checked })} /> {t("alerts.settings.autoRestart")}</label>
          <p className="text-xs text-slate-500">{t("alerts.settings.autoRestartHint")}</p>
          {s.auto_restart && (
            <div className="flex flex-wrap gap-x-4 gap-y-1 pt-1 text-sm">
              <span className="text-slate-500">{t("alerts.settings.noRestart")}</span>
              {restartable.map((id) => (
                <label key={id} className="flex items-center gap-1.5">
                  <input type="checkbox" checked={s.no_restart.includes(id)} onChange={(e) => setS({ ...s, no_restart: e.target.checked ? [...s.no_restart, id] : s.no_restart.filter((x) => x !== id) })} /> {id}
                </label>
              ))}
            </div>
          )}
        </fieldset>
        <ErrorAlert error={save.error} />
        {save.isSuccess && <Alert kind="success">{t("common.saved")}</Alert>}
        <Button type="submit" variant="secondary" disabled={save.isPending}>{t("common.save")}</Button>
      </form>
    </Card>
  );
}
