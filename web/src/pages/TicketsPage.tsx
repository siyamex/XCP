import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { HelpArticles, SuggestedArticles } from "../components/Knowledgebase";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDateTime } from "../lib/format";

type Ticket = components["schemas"]["Ticket"];
type Options = components["schemas"]["TicketOptions"];
type Upload = components["schemas"]["TicketFileUpload"];
type Status = NonNullable<Ticket["status"]>;
type Priority = NonNullable<Ticket["priority"]>;

const statuses: Status[] = ["open", "answered", "in_progress", "on_hold", "closed"];
const priorities: Priority[] = ["low", "normal", "high", "urgent"];
const statusClass: Record<string, string> = {
  open: "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200",
  answered: "bg-sky-100 text-sky-800 dark:bg-sky-900/40 dark:text-sky-200",
  in_progress: "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-200",
  on_hold: "bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300",
  closed: "bg-slate-200 text-slate-700 dark:bg-slate-800 dark:text-slate-300",
};
const prioClass: Record<string, string> = {
  high: "bg-orange-100 text-orange-800 dark:bg-orange-900/40 dark:text-orange-200",
  urgent: "bg-red-600 text-white",
};
const selectClass = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const areaClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Reads picked files as base64 for the API (at most three of 2 MiB, ADR-0213). */
async function uploads(list: FileList | null): Promise<Upload[]> {
  const out: Upload[] = [];
  for (const f of Array.from(list ?? []).slice(0, 3)) {
    const buf = new Uint8Array(await f.arrayBuffer());
    let bin = "";
    for (let i = 0; i < buf.length; i += 0x8000) bin += String.fromCharCode(...buf.subarray(i, i + 0x8000));
    out.push({ name: f.name, data: btoa(bin) });
  }
  return out;
}

function useOptions() {
  return useQuery({ queryKey: ["ticket-options"], queryFn: () => unwrap(api.GET("/tickets/options")), retry: false });
}

/** Tickets between customers, resellers and the admin (ADM-SUP-01, RSL-SUP-01, USR-SUP-01, ADR-0106, ADR-0213). */
export function TicketsPage() {
  const { t } = useTranslation();
  const me = useMe();
  const qc = useQueryClient();
  const [status, setStatus] = useState("");
  const [priority, setPriority] = useState("");
  const [department, setDepartment] = useState("");
  const [mineOnly, setMineOnly] = useState(false);
  const [search, setSearch] = useState("");
  const [all, setAll] = useState(false);
  const [open, setOpen] = useState<string>();
  const [composing, setComposing] = useState(false);
  const [panel, setPanel] = useState<"" | "desk" | "report">("");
  const role = me.data?.role;
  const opts = useOptions();
  const query = {
    ...(status ? { status: status as Status } : {}), ...(all ? { scope: "all" as const } : {}), ...(priority ? { priority: priority as Priority } : {}),
    ...(department ? { department } : {}), ...(mineOnly ? { assignee: "me" } : {}), ...(search.trim() ? { q: search.trim() } : {}),
  };
  const q = useQuery({
    queryKey: ["tickets", query],
    queryFn: () => unwrap(api.GET("/tickets", { params: { query } })),
    retry: false, refetchInterval: 30_000,
  });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["tickets"] });
  if (me.isPending || q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const canOpen = role === "user" || role === "reseller";
  const answers = role === "admin" || role === "reseller";
  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center gap-3">
        <h1 className="text-2xl font-bold">{t("tickets.title")}</h1>
        {q.data.waiting > 0 && <span className="rounded-full bg-amber-500 px-2 py-0.5 text-xs font-semibold text-white">{t("tickets.waiting", { n: q.data.waiting })}</span>}
        <span className="ml-auto flex flex-wrap items-center gap-2">
          {answers && <Button variant="ghost" onClick={() => setPanel(panel === "report" ? "" : "report")}>{t("tickets.report")}</Button>}
          {answers && <Button variant="ghost" onClick={() => setPanel(panel === "desk" ? "" : "desk")}>{t("tickets.desk")}</Button>}
          {canOpen && <Button onClick={() => setComposing(!composing)}>{t("tickets.new")}</Button>}
        </span>
      </div>
      <p className="text-sm text-slate-500">{t(role === "user" ? "tickets.helpUser" : role === "reseller" ? "tickets.helpReseller" : "tickets.helpAdmin")}</p>
      {panel === "desk" && opts.data && <DeskCard o={opts.data} admin={role === "admin"} />}
      {panel === "report" && <ReportCard />}
      {!me.data?.sub_user && <HelpArticles writer={answers} admin={role === "admin"} />}
      <div className="flex flex-wrap items-center gap-2">
        <Input aria-label={t("tickets.search")} placeholder={t("tickets.search")} className="max-w-xs" value={search} onChange={(e) => setSearch(e.target.value)} />
        <select aria-label={t("tickets.filter")} className={selectClass} value={status} onChange={(e) => setStatus(e.target.value)}>
          <option value="">{t("tickets.allStates")}</option>
          {statuses.map((s) => <option key={s} value={s}>{t(`tickets.status.${s}`)}</option>)}
        </select>
        <select aria-label={t("tickets.priority")} className={selectClass} value={priority} onChange={(e) => setPriority(e.target.value)}>
          <option value="">{t("tickets.allPriorities")}</option>
          {priorities.map((p) => <option key={p} value={p}>{t(`tickets.prio.${p}`)}</option>)}
        </select>
        {answers && (opts.data?.departments.length ?? 0) > 0 && (
          <select aria-label={t("tickets.department")} className={selectClass} value={department} onChange={(e) => setDepartment(e.target.value)}>
            <option value="">{t("tickets.allDepartments")}</option>
            {opts.data?.departments.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
          </select>
        )}
        {role === "admin" && <label className="flex items-center gap-1 text-sm"><input type="checkbox" checked={mineOnly} onChange={(e) => setMineOnly(e.target.checked)} />{t("tickets.assignedToMe")}</label>}
        {role === "admin" && <label className="flex items-center gap-1 text-sm"><input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} />{t("tickets.everyone")}</label>}
      </div>
      {composing && <Compose options={opts.data} onDone={(id) => { setComposing(false); setOpen(id); refresh(); }} />}
      {q.data.items.length === 0 && <p className="text-sm text-slate-500">{t("tickets.none")}</p>}
      <ul className="space-y-2">
        {q.data.items.map((x) => <Row key={x.id} x={x} options={opts.data} all={q.data.items} onOpen={setOpen} open={open === x.id} onToggle={() => setOpen(open === x.id ? undefined : x.id)} onChange={refresh} />)}
      </ul>
    </div>
  );
}

function Row({ x, options, all, open, onOpen, onToggle, onChange }: { x: Ticket; options?: Options; all: Ticket[]; open: boolean; onOpen: (id: string) => void; onToggle: () => void; onChange: () => void }) {
  const { t } = useTranslation();
  return (
    <li className={`rounded-xl border p-3 ${x.waiting ? "border-amber-400" : "border-slate-200 dark:border-slate-800"}`}>
      <button type="button" className="flex w-full flex-wrap items-center gap-2 text-left" onClick={onToggle} aria-expanded={open}>
        <span className="font-medium">{x.subject}</span>
        <span className={`rounded px-2 py-0.5 text-xs ${statusClass[x.status]}`}>{t(`tickets.status.${x.status}`)}</span>
        {prioClass[x.priority] && <span className={`rounded px-2 py-0.5 text-xs ${prioClass[x.priority]}`}>{t(`tickets.prio.${x.priority}`)}</span>}
        {x.department && <span className="rounded bg-slate-100 px-2 py-0.5 text-xs dark:bg-slate-800">{x.department}</span>}
        {x.assignee && <span className="text-xs text-slate-500">→ {x.assignee}</span>}
        {x.waiting && <span className="rounded bg-amber-500 px-2 py-0.5 text-xs text-white">{t("tickets.waitsForYou")}</span>}
        {x.merged_into && <span className="rounded bg-slate-100 px-2 py-0.5 text-xs dark:bg-slate-800">{t("tickets.merged")}</span>}
        {!!x.rating && <span className="text-xs text-amber-600 dark:text-amber-400" title={t("tickets.rated", { n: x.rating })}>{"★".repeat(x.rating)}<span className="sr-only">{t("tickets.rated", { n: x.rating })}</span></span>}
        {x.escalated && <span className="rounded-full bg-violet-100 px-2 py-0.5 text-xs text-violet-800 dark:bg-violet-900/40 dark:text-violet-200">{t("tickets.escalated")}</span>}
        <span className="ml-auto text-xs text-slate-500">{x.mine ? t("tickets.toHandler", { who: t(`tickets.handler.${x.handler}`) }) : t("tickets.from", { who: x.opener_name })} · {fmtDateTime(x.updated_at)}</span>
      </button>
      {open && <Thread id={x.id} options={options} onOpen={onOpen} onChange={onChange} others={all.filter((o) => o.id !== x.id && !o.merged_into && o.opener_name === x.opener_name && o.opener_role === x.opener_role && o.handler === x.handler)} />}
    </li>
  );
}

function Thread({ id, options, others, onOpen, onChange }: { id: string; options?: Options; others: Ticket[]; onOpen: (id: string) => void; onChange: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [text, setText] = useState("");
  const [note, setNote] = useState(false);
  const [files, setFiles] = useState<FileList | null>(null);
  const [fileKey, setFileKey] = useState(0);
  const p = { params: { path: { id } } };
  const q = useQuery({ queryKey: ["ticket", id], queryFn: () => unwrap(api.GET("/tickets/{id}", p)), retry: false });
  const done = () => { void qc.invalidateQueries({ queryKey: ["ticket", id] }); onChange(); };
  const reply = useMutation({
    mutationFn: async () => unwrap(api.POST("/tickets/{id}/messages", { ...p, body: { body: text, note, files: await uploads(files) } })),
    onSuccess: () => { setText(""); setNote(false); setFiles(null); setFileKey(fileKey + 1); done(); },
  });
  const close = useMutation({ mutationFn: () => unwrap(api.POST("/tickets/{id}/close", p)), onSuccess: done });
  const update = useMutation({ mutationFn: (body: { priority?: Priority; department_id?: string; assignee_id?: string; status?: Status }) => unwrap(api.PATCH("/tickets/{id}", { ...p, body })), onSuccess: done });
  const merge = useMutation({ mutationFn: (into: string) => unwrap(api.POST("/tickets/{id}/merge", { ...p, body: { into } })), onSuccess: (th) => { void qc.invalidateQueries({ queryKey: ["ticket"] }); onChange(); onOpen(th.ticket.id); } });
  const escalate = useMutation({
    mutationFn: () => unwrap(api.POST("/tickets/{id}/escalate", { ...p, body: { why: window.prompt(t("tickets.why")) ?? "" } })),
    onSuccess: onChange,
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const th = q.data;
  const tk = th.ticket;
  if (tk.merged_into) {
    const into = tk.merged_into;
    return <div className="mt-3 text-sm">{t("tickets.mergedInto")} <Button variant="ghost" onClick={() => onOpen(into)}>{t("tickets.openOther")}</Button></div>;
  }
  return (
    <div className="mt-3 space-y-3">
      {th.can_note && (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <select aria-label={t("tickets.statusLabel")} className={selectClass} value={tk.status} onChange={(e) => update.mutate({ status: e.target.value as Status })}>
            {statuses.map((s) => <option key={s} value={s}>{t(`tickets.status.${s}`)}</option>)}
          </select>
          <select aria-label={t("tickets.priority")} className={selectClass} value={tk.priority} onChange={(e) => update.mutate({ priority: e.target.value as Priority })}>
            {priorities.map((x) => <option key={x} value={x}>{t(`tickets.prio.${x}`)}</option>)}
          </select>
          {(options?.departments.length ?? 0) > 0 && (
            <select aria-label={t("tickets.department")} className={selectClass} value={tk.department_id ?? ""} onChange={(e) => update.mutate({ department_id: e.target.value })}>
              <option value="">{t("tickets.noDepartment")}</option>
              {options?.departments.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
            </select>
          )}
          {tk.handler === "admin" && (options?.assignees.length ?? 0) > 0 && (
            <select aria-label={t("tickets.assignee")} className={selectClass} value={tk.assignee_id ?? ""} onChange={(e) => update.mutate({ assignee_id: e.target.value })}>
              <option value="">{t("tickets.nobody")}</option>
              {options?.assignees.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
            </select>
          )}
          {others.length > 0 && (
            <select aria-label={t("tickets.merge")} className={selectClass} value="" disabled={merge.isPending} onChange={(e) => {
              const o = others.find((x) => x.id === e.target.value);
              if (o && window.confirm(t("tickets.mergeConfirm", { subject: o.subject }))) merge.mutate(o.id);
            }}>
              <option value="">{t("tickets.merge")}</option>
              {others.map((o) => <option key={o.id} value={o.id}>{o.subject}</option>)}
            </select>
          )}
        </div>
      )}
      <ul className="space-y-2">
        {th.messages.map((m) => (
          <li key={m.id} className={`rounded-xl p-3 text-sm ${m.note ? "border border-dashed border-violet-400 bg-violet-50 dark:bg-violet-950/30" : m.mine ? "bg-sky-50 dark:bg-sky-950/30" : "bg-slate-100 dark:bg-slate-900"}`}>
            <p className="mb-1 text-xs text-slate-500">
              <strong>{m.author}</strong> ({t(`tickets.role.${m.role}`)}){m.note && ` · ${t("tickets.noteLabel")}`}{m.via === "email" && ` · ${t("tickets.byEmail")}`} · {fmtDateTime(m.created_at)}
            </p>
            <p className="whitespace-pre-wrap break-words">{m.body}</p>
            {m.files.length > 0 && (
              <ul className="mt-2 flex flex-wrap gap-2">
                {m.files.map((f) => (
                  <li key={f.id}><a className="text-xs text-sky-700 underline dark:text-sky-300" href={`/api/v1/tickets/${encodeURIComponent(id)}/attachments/${encodeURIComponent(f.id)}`} download={f.name}>📎 {f.name} ({Math.ceil(f.size / 1024)} KB)</a></li>
                ))}
              </ul>
            )}
          </li>
        ))}
      </ul>
      {tk.rating_note && <p className="text-sm text-slate-500">{t("tickets.ratingNote")} {tk.rating_note}</p>}
      {!th.can_note && (tk.status === "answered" || tk.status === "closed") && <Rate id={id} rating={tk.rating ?? 0} onDone={done} />}
      {th.can_note && (options?.canned.length ?? 0) > 0 && (
        <select aria-label={t("tickets.canned")} className={selectClass} value="" onChange={(e) => { const c = options?.canned.find((x) => x.id === e.target.value); if (c) setText(text ? `${text}\n\n${c.body}` : c.body); }}>
          <option value="">{t("tickets.insertCanned")}</option>
          {options?.canned.map((c) => <option key={c.id} value={c.id}>{c.title}</option>)}
        </select>
      )}
      <textarea aria-label={t("tickets.write")} className={areaClass} rows={4} value={text} placeholder={t("tickets.write")} onChange={(e) => setText(e.target.value)} />
      <input key={fileKey} type="file" multiple aria-label={t("tickets.attach")} className="text-sm" onChange={(e) => setFiles(e.target.files)} />
      {th.can_note && <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={note} onChange={(e) => setNote(e.target.checked)} />{t("tickets.asNote")}</label>}
      <ErrorAlert error={reply.error ?? close.error ?? escalate.error ?? update.error ?? merge.error} />
      <div className="flex flex-wrap gap-2">
        <Button disabled={!text.trim() || reply.isPending} onClick={() => reply.mutate()}>{note ? t("tickets.saveNote") : t("tickets.send")}</Button>
        {tk.status !== "closed" && <Button variant="secondary" disabled={close.isPending} onClick={() => close.mutate()}>{t("tickets.close")}</Button>}
        {tk.status === "closed" && <Button variant="secondary" disabled={update.isPending} onClick={() => update.mutate({ status: "open" })}>{t("tickets.reopen")}</Button>}
        {th.can_escalate && <Button variant="ghost" disabled={escalate.isPending} onClick={() => escalate.mutate()}>{t("tickets.escalate")}</Button>}
      </div>
      {escalate.isSuccess && <Alert kind="success">{t("tickets.escalatedDone")}</Alert>}
    </div>
  );
}

/** The opener's stars for the help (ADR-0250). */
function Rate({ id, rating, onDone }: { id: string; rating: number; onDone: () => void }) {
  const { t } = useTranslation();
  const [note, setNote] = useState("");
  const [stars, setStars] = useState(rating);
  const rate = useMutation({ mutationFn: () => unwrap(api.POST("/tickets/{id}/rating", { params: { path: { id } }, body: { rating: stars, note } })), onSuccess: onDone });
  return (
    <form className="flex flex-wrap items-center gap-2 text-sm" onSubmit={(e) => { e.preventDefault(); rate.mutate(); }}>
      <fieldset className="flex items-center">
        <legend className="float-left mr-2">{t("tickets.rate")}</legend>
        {[1, 2, 3, 4, 5].map((n) => (
          <label key={n} className={`cursor-pointer px-0.5 text-xl focus-within:outline focus-within:outline-2 ${n <= stars ? "text-amber-500" : "text-slate-300 dark:text-slate-600"}`}>
            <input type="radio" name={`rate-${id}`} className="sr-only" checked={stars === n} onChange={() => setStars(n)} />★<span className="sr-only">{t("tickets.rated", { n })}</span>
          </label>
        ))}
      </fieldset>
      {stars > 0 && (
        <>
          <Input aria-label={t("tickets.rateNote")} placeholder={t("tickets.rateNote")} className="max-w-xs" maxLength={500} value={note} onChange={(e) => setNote(e.target.value)} />
          <Button type="submit" variant="secondary" disabled={rate.isPending}>{t("tickets.rateSend")}</Button>
        </>
      )}
      {rate.isSuccess && <span className="text-green-700 dark:text-green-400">{t("tickets.rateThanks")}</span>}
      <ErrorAlert error={rate.error} />
    </form>
  );
}

function Compose({ options, onDone }: { options?: Options; onDone: (id: string) => void }) {
  const { t } = useTranslation();
  const [subject, setSubject] = useState("");
  const [body, setBody] = useState("");
  const [department, setDepartment] = useState("");
  const [priority, setPriority] = useState<Priority>("normal");
  const [files, setFiles] = useState<FileList | null>(null);
  const create = useMutation({
    mutationFn: async () => unwrap(api.POST("/tickets", { body: { subject, body, priority, ...(department ? { department_id: department } : {}), files: await uploads(files) } })),
    onSuccess: (th) => onDone(th.ticket.id),
  });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("tickets.new")}</CardTitle>
      <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
        <Field id="tk-subject" label={t("tickets.subject")}><Input id="tk-subject" value={subject} maxLength={150} onChange={(e) => setSubject(e.target.value)} /></Field>
        <SuggestedArticles subject={subject} />
        <div className="flex flex-wrap gap-2">
          {(options?.open.length ?? 0) > 0 && (
            <select aria-label={t("tickets.department")} className={selectClass} value={department} onChange={(e) => setDepartment(e.target.value)}>
              <option value="">{t("tickets.chooseDepartment")}</option>
              {options?.open.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
            </select>
          )}
          <select aria-label={t("tickets.priority")} className={selectClass} value={priority} onChange={(e) => setPriority(e.target.value as Priority)}>
            {priorities.map((p) => <option key={p} value={p}>{t(`tickets.prio.${p}`)}</option>)}
          </select>
        </div>
        <textarea aria-label={t("tickets.message")} className={areaClass} rows={6} value={body} placeholder={t("tickets.message")} onChange={(e) => setBody(e.target.value)} />
        <input type="file" multiple aria-label={t("tickets.attach")} className="text-sm" onChange={(e) => setFiles(e.target.files)} />
        <p className="text-xs text-slate-500">{t("tickets.attachHelp")}</p>
        <ErrorAlert error={create.error} />
        <Button type="submit" disabled={create.isPending || subject.trim().length < 3 || !body.trim()}>{t("tickets.open")}</Button>
      </form>
    </Card>
  );
}

/** The answering side's departments and canned replies, and (admin) the secret for tickets by email. */
function DeskCard({ o, admin }: { o: Options; admin: boolean }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [deps, setDeps] = useState(o.departments);
  const [canned, setCanned] = useState(o.canned);
  const [secret, setSecret] = useState("");
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/tickets/desk", { body: { departments: deps, canned } })),
    onSuccess: (n) => { setDeps(n.departments); setCanned(n.canned); qc.setQueryData(["ticket-options"], n); },
  });
  const mk = useMutation({
    mutationFn: () => unwrap(api.POST("/tickets/inbound-secret")),
    onSuccess: (r) => { setSecret(r.secret); void qc.invalidateQueries({ queryKey: ["ticket-options"] }); },
  });
  return (
    <Card className="space-y-4">
      <CardTitle>{t("tickets.desk")}</CardTitle>
      <fieldset className="space-y-2">
        <legend className="font-medium">{t("tickets.departments")}</legend>
        <p className="text-xs text-slate-500">{t("tickets.departmentsHelp")}</p>
        {deps.map((d, i) => (
          <div key={d.id || `n${i}`} className="flex flex-wrap gap-2">
            <Input aria-label={t("tickets.departmentName")} placeholder={t("tickets.departmentName")} className="max-w-xs" value={d.name} onChange={(e) => setDeps(deps.map((x, j) => j === i ? { ...x, name: e.target.value } : x))} />
            <Input aria-label={t("tickets.departmentEmail")} placeholder={t("tickets.departmentEmail")} className="max-w-xs" value={d.email} onChange={(e) => setDeps(deps.map((x, j) => j === i ? { ...x, email: e.target.value } : x))} />
            <Button variant="ghost" onClick={() => setDeps(deps.filter((_, j) => j !== i))}>{t("tickets.remove")}</Button>
          </div>
        ))}
        <Button variant="secondary" disabled={deps.length >= 20} onClick={() => setDeps([...deps, { id: "", name: "", email: "" }])}>{t("tickets.addDepartment")}</Button>
      </fieldset>
      <fieldset className="space-y-2">
        <legend className="font-medium">{t("tickets.cannedTitle")}</legend>
        {canned.map((c, i) => (
          <div key={c.id || `c${i}`} className="space-y-1 rounded-xl border border-slate-200 p-2 dark:border-slate-800">
            <div className="flex gap-2">
              <Input aria-label={t("tickets.cannedName")} placeholder={t("tickets.cannedName")} value={c.title} onChange={(e) => setCanned(canned.map((x, j) => j === i ? { ...x, title: e.target.value } : x))} />
              <Button variant="ghost" onClick={() => setCanned(canned.filter((_, j) => j !== i))}>{t("tickets.remove")}</Button>
            </div>
            <textarea aria-label={t("tickets.cannedBody")} className={areaClass} rows={3} value={c.body} onChange={(e) => setCanned(canned.map((x, j) => j === i ? { ...x, body: e.target.value } : x))} />
          </div>
        ))}
        <Button variant="secondary" onClick={() => setCanned([...canned, { id: "", title: "", body: "" }])}>{t("tickets.addCanned")}</Button>
      </fieldset>
      <ErrorAlert error={save.error ?? mk.error} />
      <Button disabled={save.isPending} onClick={() => save.mutate()}>{t("tickets.saveDesk")}</Button>
      {save.isSuccess && <Alert kind="success">{t("tickets.deskSaved")}</Alert>}
      {admin && (
        <fieldset className="space-y-2">
          <legend className="font-medium">{t("tickets.inbound")}</legend>
          <p className="text-xs text-slate-500">{t("tickets.inboundHelp")}</p>
          <p className="text-sm">{o.inbound ? t("tickets.inboundOn") : t("tickets.inboundOff")}</p>
          <Button variant="secondary" disabled={mk.isPending} onClick={() => { if (!o.inbound || window.confirm(t("tickets.inboundConfirm"))) mk.mutate(); }}>{t("tickets.inboundNew")}</Button>
          {secret && <Alert kind="info">{t("tickets.inboundShown")} <code className="break-all">{secret}</code></Alert>}
        </fieldset>
      )}
    </Card>
  );
}

function ReportCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["ticket-report"], queryFn: () => unwrap(api.GET("/tickets/report")), retry: false });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const r = q.data;
  const row = (m: Record<string, number>, label: (k: string) => string) => Object.entries(m).map(([k, n]) => <li key={k}>{label(k)}: <strong>{n}</strong></li>);
  return (
    <Card className="space-y-3">
      <CardTitle>{t("tickets.report")}</CardTitle>
      <div className="grid gap-4 text-sm sm:grid-cols-3">
        <div><h3 className="font-medium">{t("tickets.byStatus")}</h3><ul>{row(r.by_status, (k) => t(`tickets.status.${k}`))}</ul></div>
        <div><h3 className="font-medium">{t("tickets.byPriority")}</h3><ul>{row(r.by_priority, (k) => t(`tickets.prio.${k}`))}</ul></div>
        <div><h3 className="font-medium">{t("tickets.byDepartment")}</h3><ul>{row(r.by_department, (k) => k || t("tickets.noDepartment"))}</ul></div>
      </div>
      <p className="text-sm">{t("tickets.firstAnswer", { m: r.first_answer_minutes, n: r.answered })}</p>
      {r.rated > 0 && <p className="text-sm">{t("tickets.avgRating", { r: r.rating, n: r.rated })}</p>}
      <p className="text-sm">{t("tickets.opened30", { n: r.opened.reduce((a, d) => a + d.count, 0) })}</p>
    </Card>
  );
}
