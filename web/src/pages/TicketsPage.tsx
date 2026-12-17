import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDateTime } from "../lib/format";

type Ticket = components["schemas"]["Ticket"];

const statusClass: Record<string, string> = {
  open: "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200",
  answered: "bg-sky-100 text-sky-800 dark:bg-sky-900/40 dark:text-sky-200",
  closed: "bg-slate-200 text-slate-700 dark:bg-slate-800 dark:text-slate-300",
};
const selectClass = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const areaClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Tickets between customers, resellers and the admin (ADM-SUP-01, RSL-SUP-01, USR-SUP-01, ADR-0106). */
export function TicketsPage() {
  const { t } = useTranslation();
  const me = useMe();
  const qc = useQueryClient();
  const [status, setStatus] = useState("");
  const [all, setAll] = useState(false);
  const [open, setOpen] = useState<string>();
  const [composing, setComposing] = useState(false);
  const role = me.data?.role;
  const q = useQuery({
    queryKey: ["tickets", status, all],
    queryFn: () => unwrap(api.GET("/tickets", { params: { query: { ...(status ? { status: status as "open" } : {}), ...(all ? { scope: "all" as const } : {}) } } })),
    retry: false, refetchInterval: 30_000,
  });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["tickets"] });
  if (me.isPending || q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const canOpen = role === "user" || role === "reseller";
  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center gap-3">
        <h1 className="text-2xl font-bold">{t("tickets.title")}</h1>
        {q.data.waiting > 0 && <span className="rounded-full bg-amber-500 px-2 py-0.5 text-xs font-semibold text-white">{t("tickets.waiting", { n: q.data.waiting })}</span>}
        <span className="ml-auto flex items-center gap-2">
          <select aria-label={t("tickets.filter")} className={selectClass} value={status} onChange={(e) => setStatus(e.target.value)}>
            <option value="">{t("tickets.allStates")}</option>
            {["open", "answered", "closed"].map((s) => <option key={s} value={s}>{t(`tickets.status.${s}`)}</option>)}
          </select>
          {role === "admin" && <label className="flex items-center gap-1 text-sm"><input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} />{t("tickets.everyone")}</label>}
          {canOpen && <Button onClick={() => setComposing(!composing)}>{t("tickets.new")}</Button>}
        </span>
      </div>
      <p className="text-sm text-slate-500">{t(role === "user" ? "tickets.helpUser" : role === "reseller" ? "tickets.helpReseller" : "tickets.helpAdmin")}</p>
      {composing && <Compose onDone={(id) => { setComposing(false); setOpen(id); refresh(); }} />}
      {q.data.items.length === 0 && <p className="text-sm text-slate-500">{t("tickets.none")}</p>}
      <ul className="space-y-2">
        {q.data.items.map((x) => <Row key={x.id} x={x} open={open === x.id} onToggle={() => setOpen(open === x.id ? undefined : x.id)} onChange={refresh} />)}
      </ul>
    </div>
  );
}

function Row({ x, open, onToggle, onChange }: { x: Ticket; open: boolean; onToggle: () => void; onChange: () => void }) {
  const { t } = useTranslation();
  return (
    <li className={`rounded-xl border p-3 ${x.waiting ? "border-amber-400" : "border-slate-200 dark:border-slate-800"}`}>
      <button type="button" className="flex w-full flex-wrap items-center gap-2 text-left" onClick={onToggle} aria-expanded={open}>
        <span className="font-medium">{x.subject}</span>
        <span className={`rounded px-2 py-0.5 text-xs ${statusClass[x.status]}`}>{t(`tickets.status.${x.status}`)}</span>
        {x.waiting && <span className="rounded bg-amber-500 px-2 py-0.5 text-xs text-white">{t("tickets.waitsForYou")}</span>}
        {x.escalated && <span className="rounded-full bg-violet-100 px-2 py-0.5 text-xs text-violet-800 dark:bg-violet-900/40 dark:text-violet-200">{t("tickets.escalated")}</span>}
        <span className="ml-auto text-xs text-slate-500">{x.mine ? t("tickets.toHandler", { who: t(`tickets.handler.${x.handler}`) }) : t("tickets.from", { who: x.opener_name })} · {fmtDateTime(x.updated_at)}</span>
      </button>
      {open && <Thread id={x.id} onChange={onChange} />}
    </li>
  );
}

function Thread({ id, onChange }: { id: string; onChange: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [text, setText] = useState("");
  const [note, setNote] = useState(false);
  const p = { params: { path: { id } } };
  const q = useQuery({ queryKey: ["ticket", id], queryFn: () => unwrap(api.GET("/tickets/{id}", p)), retry: false });
  const done = () => { void qc.invalidateQueries({ queryKey: ["ticket", id] }); onChange(); };
  const reply = useMutation({ mutationFn: () => unwrap(api.POST("/tickets/{id}/messages", { ...p, body: { body: text, note } })), onSuccess: () => { setText(""); setNote(false); done(); } });
  const close = useMutation({ mutationFn: () => unwrap(api.POST("/tickets/{id}/close", p)), onSuccess: done });
  const escalate = useMutation({
    mutationFn: () => unwrap(api.POST("/tickets/{id}/escalate", { ...p, body: { why: window.prompt(t("tickets.why")) ?? "" } })),
    onSuccess: onChange,
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const th = q.data;
  return (
    <div className="mt-3 space-y-3">
      <ul className="space-y-2">
        {th.messages.map((m) => (
          <li key={m.id} className={`rounded-xl p-3 text-sm ${m.note ? "border border-dashed border-violet-400 bg-violet-50 dark:bg-violet-950/30" : m.mine ? "bg-sky-50 dark:bg-sky-950/30" : "bg-slate-100 dark:bg-slate-900"}`}>
            <p className="mb-1 text-xs text-slate-500">
              <strong>{m.author}</strong> ({t(`tickets.role.${m.role}`)}){m.note && ` · ${t("tickets.noteLabel")}`} · {fmtDateTime(m.created_at)}
            </p>
            <p className="whitespace-pre-wrap break-words">{m.body}</p>
          </li>
        ))}
      </ul>
      <textarea aria-label={t("tickets.write")} className={areaClass} rows={4} value={text} placeholder={t("tickets.write")} onChange={(e) => setText(e.target.value)} />
      {th.can_note && <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={note} onChange={(e) => setNote(e.target.checked)} />{t("tickets.asNote")}</label>}
      <ErrorAlert error={reply.error ?? close.error ?? escalate.error} />
      <div className="flex flex-wrap gap-2">
        <Button disabled={!text.trim() || reply.isPending} onClick={() => reply.mutate()}>{note ? t("tickets.saveNote") : t("tickets.send")}</Button>
        {th.ticket.status !== "closed" && <Button variant="secondary" disabled={close.isPending} onClick={() => close.mutate()}>{t("tickets.close")}</Button>}
        {th.can_escalate && <Button variant="ghost" disabled={escalate.isPending} onClick={() => escalate.mutate()}>{t("tickets.escalate")}</Button>}
      </div>
      {escalate.isSuccess && <Alert kind="success">{t("tickets.escalatedDone")}</Alert>}
    </div>
  );
}

function Compose({ onDone }: { onDone: (id: string) => void }) {
  const { t } = useTranslation();
  const [subject, setSubject] = useState("");
  const [body, setBody] = useState("");
  const create = useMutation({ mutationFn: () => unwrap(api.POST("/tickets", { body: { subject, body } })), onSuccess: (th) => onDone(th.ticket.id) });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("tickets.new")}</CardTitle>
      <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
        <Field id="tk-subject" label={t("tickets.subject")}><Input id="tk-subject" value={subject} maxLength={150} onChange={(e) => setSubject(e.target.value)} /></Field>
        <textarea aria-label={t("tickets.message")} className={areaClass} rows={6} value={body} placeholder={t("tickets.message")} onChange={(e) => setBody(e.target.value)} />
        <ErrorAlert error={create.error} />
        <Button type="submit" disabled={create.isPending || subject.trim().length < 3 || !body.trim()}>{t("tickets.open")}</Button>
      </form>
    </Card>
  );
}
