import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDateTime } from "../lib/format";

type Hook = components["schemas"]["Webhook"];
type Delivery = components["schemas"]["WebhookDelivery"];

const PLACEHOLDER: Record<Hook["format"], string> = {
  json: "https://billing.example.com/xcp-hook",
  slack: "https://hooks.slack.com/services/T000/B000/XXXX",
  discord: "https://discord.com/api/webhooks/123/abc",
  telegram: "https://api.telegram.org/bot<token>/sendMessage?chat_id=<chat>",
};

/** Webhooks for the events of a reseller's (or the admin's) accounts (RSL-DEV-02, ADR-0105). */
export function WebhooksPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["webhooks"], queryFn: () => unwrap(api.GET("/webhooks")), retry: false });
  const [url, setUrl] = useState("");
  const [format, setFormat] = useState<Hook["format"]>("json");
  const [picked, setPicked] = useState<string[]>([]);
  const [secret, setSecret] = useState<string>();
  const refresh = () => void qc.invalidateQueries({ queryKey: ["webhooks"] });
  const create = useMutation({
    mutationFn: () => unwrap(api.POST("/webhooks", { body: { url, format, events: picked as never } })),
    onSuccess: (h) => { if (h.format === "json") setSecret(h.secret); setUrl(""); setPicked([]); refresh(); },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const toggle = (e: string) => setPicked(picked.includes(e) ? picked.filter((x) => x !== e) : [...picked, e]);
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("webhooks.title")}</h1>
      <p className="text-sm text-slate-500">{t("webhooks.intro")}</p>
      {secret && (
        <Alert kind="success">
          <p>{t("webhooks.secretShown")}</p>
          <p className="mt-1 break-all font-mono text-sm">{secret}</p>
          <Button variant="secondary" className="mt-2" onClick={() => setSecret(undefined)}>{t("webhooks.secretDone")}</Button>
        </Alert>
      )}
      {q.data.items.map((h) => <HookCard key={h.id} h={h} events={q.data.events} onChange={refresh} onSecret={setSecret} />)}
      {q.data.items.length < q.data.max && (
        <Card className="space-y-3">
          <CardTitle id="new" className="scroll-mt-24">{t("webhooks.new")}</CardTitle>
          <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
            <Field id="wh-format" label={t("webhooks.format")}>
              <select id="wh-format" className="rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={format} onChange={(e) => setFormat(e.target.value as Hook["format"])}>
                {(["json", "slack", "discord", "telegram"] as const).map((f) => <option key={f} value={f}>{t(`webhooks.formats.${f}`)}</option>)}
              </select>
            </Field>
            <p className="text-xs text-slate-500">{t(`webhooks.formatHelp.${format}`)}</p>
            <Field id="wh-url" label={t("webhooks.url")}>
              <Input id="wh-url" value={url} placeholder={PLACEHOLDER[format]} onChange={(e) => setUrl(e.target.value)} />
            </Field>
            <fieldset className="flex flex-wrap gap-x-4 gap-y-1">
              <legend className="text-sm font-medium">{t("webhooks.events")}</legend>
              {q.data.events.map((e) => (
                <label key={e} className="flex items-center gap-2 text-sm">
                  <input type="checkbox" checked={picked.includes(e)} onChange={() => toggle(e)} />
                  <span className="font-mono">{e}</span>
                </label>
              ))}
            </fieldset>
            <ErrorAlert error={create.error} />
            <Button type="submit" disabled={create.isPending || !url || picked.length === 0}>{t("webhooks.create")}</Button>
          </form>
        </Card>
      )}
      <Card className="space-y-2">
        <CardTitle>{t("webhooks.verify")}</CardTitle>
        <p className="text-sm text-slate-500">{t("webhooks.verifyHelp")}</p>
        <pre className="overflow-x-auto rounded-xl bg-slate-100 p-3 text-xs dark:bg-slate-900">{`expected = "sha256=" + hex(HMAC_SHA256(secret, raw_request_body))
compare it, in constant time, with the X-XCP-Signature header`}</pre>
      </Card>
    </div>
  );
}

function HookCard({ h, events, onChange, onSecret }: { h: Hook; events: string[]; onChange: () => void; onSecret: (s?: string) => void }) {
  const { t } = useTranslation();
  const p = { params: { path: { id: h.id } } };
  const [open, setOpen] = useState(false);
  const [result, setResult] = useState<Delivery>();
  const [evs, setEvs] = useState<string[]>(h.events);
  const [editing, setEditing] = useState(false);
  const update = useMutation({
    mutationFn: (body: components["schemas"]["WebhookInput"]) => unwrap(api.PUT("/webhooks/{id}", { ...p, body })),
    onSuccess: (r) => { if (r.secret) onSecret(r.secret); setEditing(false); onChange(); },
  });
  const test = useMutation({ mutationFn: () => unwrap(api.POST("/webhooks/{id}/test", p)), onSuccess: (d) => { setResult(d); onChange(); } });
  const del = useMutation({ mutationFn: () => unwrap(api.DELETE("/webhooks/{id}", p)), onSuccess: onChange });
  return (
    <Card className="space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        <span className="break-all font-mono text-sm">{h.url}</span>
        {h.format !== "json" && <span className="rounded bg-slate-100 px-2 py-0.5 text-xs dark:bg-slate-800">{t(`webhooks.formats.${h.format}`)}</span>}
        <span className={`rounded px-2 py-0.5 text-xs ${h.enabled ? "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-200" : "bg-slate-200 text-slate-700 dark:bg-slate-800 dark:text-slate-300"}`}>
          {h.enabled ? t("webhooks.on") : t("webhooks.off")}
        </span>
        {h.fails > 0 && <span className="rounded-full bg-red-100 px-2 py-0.5 text-xs text-red-800 dark:bg-red-900/40 dark:text-red-200">{t("webhooks.fails", { n: h.fails })}</span>}
      </div>
      <p className="text-xs text-slate-500">
        {h.events.join(", ")}
        {h.last_at && ` · ${t("webhooks.last", { status: h.last_status || "–", when: fmtDateTime(h.last_at) })}`}
        {!h.enabled && h.fails > 0 && ` · ${t("webhooks.switchedOff")}`}
      </p>
      {h.last_error && <p className="text-xs text-red-700 dark:text-red-300">{h.last_error}</p>}
      {editing && (
        <div className="flex flex-wrap gap-x-4 gap-y-1">
          {events.map((e) => (
            <label key={e} className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={evs.includes(e)} onChange={() => setEvs(evs.includes(e) ? evs.filter((x) => x !== e) : [...evs, e])} />
              <span className="font-mono">{e}</span>
            </label>
          ))}
          <Button disabled={update.isPending || evs.length === 0} onClick={() => update.mutate({ events: evs as never })}>{t("common.save")}</Button>
        </div>
      )}
      <div className="flex flex-wrap gap-2">
        <Button variant="secondary" disabled={test.isPending} onClick={() => test.mutate()}>{t("webhooks.test")}</Button>
        <Button variant="ghost" disabled={update.isPending} onClick={() => update.mutate({ enabled: !h.enabled })}>{h.enabled ? t("webhooks.switchOff") : t("webhooks.switchOn")}</Button>
        <Button variant="ghost" onClick={() => setEditing(!editing)}>{t("webhooks.editEvents")}</Button>
        <Button variant="ghost" disabled={update.isPending} onClick={() => window.confirm(t("webhooks.confirmRotate")) && update.mutate({ rotate_secret: true })}>{t("webhooks.rotate")}</Button>
        <Button variant="ghost" onClick={() => setOpen(!open)}>{t("webhooks.deliveries")}</Button>
        <Button variant="danger" disabled={del.isPending} onClick={() => window.confirm(t("webhooks.confirmDelete")) && del.mutate()}>{t("common.delete")}</Button>
      </div>
      <ErrorAlert error={update.error ?? test.error ?? del.error} />
      {result && (
        <Alert kind={result.status === "ok" ? "success" : "error"}>
          {t(`webhooks.status.${result.status}`)}{result.http_status ? ` (${result.http_status})` : ""} {result.detail}
        </Alert>
      )}
      {open && <Deliveries id={h.id} />}
    </Card>
  );
}

function Deliveries({ id }: { id: string }) {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["webhook-deliveries", id], queryFn: () => unwrap(api.GET("/webhooks/{id}/deliveries", { params: { path: { id } } })), retry: false });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  if (q.data.items.length === 0) return <p className="text-sm text-slate-500">{t("webhooks.noDeliveries")}</p>;
  return (
    <table className="w-full text-left text-xs">
      <tbody>
        {q.data.items.map((d) => (
          <tr key={d.id} className="border-t border-slate-200 dark:border-slate-800">
            <td className="py-1 pr-2">{fmtDateTime(d.created_at)}</td>
            <td className="pr-2 font-mono">{d.event}</td>
            <td className="pr-2">{t(`webhooks.status.${d.status}`)}{d.http_status ? ` ${d.http_status}` : ""}</td>
            <td className="pr-2">{d.attempts}×</td>
            <td className="text-slate-500">{d.detail}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
