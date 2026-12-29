import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Tabs } from "../components/Tabs";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { AnnouncementsCard } from "./AnnouncementsCard";
import { JobNotice } from "../components/JobNotice";

type Template = components["schemas"]["MessageTemplate"];

const areaClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Email to customers for admins and resellers: the welcome message and a message to all (RSL-ACC-09, RSL-UI-03). */
export function MessagesPage() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["welcome"], queryFn: () => unwrap(api.GET("/messages/welcome")), retry: false });
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("messages.title")}</h1>
      <Tabs tabs={[
        { id: "announcements", label: t("tabs.announcements"), content: <><AnnouncementsCard /></> },
        { id: "broadcast", label: t("tabs.broadcast"), content: <><Broadcast variables={q.data?.variables ?? []} /></> },
        { id: "welcome", label: t("tabs.welcome"), content: <>{q.isPending && <Spinner />}<ErrorAlert error={q.error} />{q.data && <Welcome initial={q.data} />}</> },
        { id: "notices", label: t("tabs.notices"), content: <><Notices /></> },
      ]} />
    </div>
  );
}

function Variables({ list }: { list: string[] }) {
  const { t } = useTranslation();
  return <p className="text-sm text-slate-500">{t("messages.variables")} {list.map((v) => `{{${v}}}`).join("  ")}</p>;
}

function Welcome({ initial }: { initial: Template }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [subject, setSubject] = useState(initial.subject);
  const [body, setBody] = useState(initial.body);
  const save = useMutation({
    mutationFn: (v: { subject: string; body: string }) => unwrap(api.PUT("/messages/welcome", { body: v })),
    onSuccess: (r) => { setSubject(r.subject); setBody(r.body); void qc.invalidateQueries({ queryKey: ["welcome"] }); },
  });
  return (
    <Card>
      <CardTitle>{t("messages.welcome")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t(initial.custom ? "messages.welcomeCustom" : "messages.welcomeDefault")}</p>
      <form onSubmit={(e) => { e.preventDefault(); save.mutate({ subject, body }); }} className="space-y-3">
        <Field id="w-sub" label={t("messages.subject")}><Input id="w-sub" required value={subject} onChange={(e) => setSubject(e.target.value)} /></Field>
        <Field id="w-body" label={t("messages.body")}><textarea id="w-body" rows={8} required className={areaClass} value={body} onChange={(e) => setBody(e.target.value)} /></Field>
        <Variables list={initial.variables} />
        {save.isError && <ErrorAlert error={save.error} />}
        {save.isSuccess && <Alert kind="success">{t("messages.saved")}</Alert>}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
          <Button type="button" variant="ghost" disabled={save.isPending} onClick={() => save.mutate({ subject: "", body: "" })}>{t("messages.reset")}</Button>
          <TryIt subject={subject} body={body} />
        </div>
      </form>
    </Card>
  );
}

function Broadcast({ variables }: { variables: string[] }) {
  const { t } = useTranslation();
  const [subject, setSubject] = useState("");
  const [body, setBody] = useState("");
  const [jobId, setJobId] = useState<string>();
  const send = useMutation({
    mutationFn: () => unwrap(api.POST("/messages/broadcast", { body: { subject, body } })),
    onSuccess: (r) => { setJobId(r.job_id); setSubject(""); setBody(""); },
  });
  return (
    <Card>
      <CardTitle>{t("messages.broadcast")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("messages.broadcastHint")}</p>
      <form
        onSubmit={(e) => { e.preventDefault(); if (window.confirm(t("messages.confirmBroadcast"))) send.mutate(); }}
        className="space-y-3"
      >
        <Field id="b-sub" label={t("messages.subject")}><Input id="b-sub" required value={subject} onChange={(e) => setSubject(e.target.value)} /></Field>
        <Field id="b-body" label={t("messages.body")}><textarea id="b-body" rows={8} required className={areaClass} value={body} onChange={(e) => setBody(e.target.value)} /></Field>
        <Variables list={variables} />
        {send.isError && <ErrorAlert error={send.error} />}
        {jobId && <JobNotice jobId={jobId} onDone={() => undefined} />}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" disabled={send.isPending}>{t("messages.send")}</Button>
          <TryIt subject={subject} body={body} />
        </div>
      </form>
    </Card>
  );
}

type Notice = components["schemas"]["NoticeTemplate"];

/** The automatic notices (suspension, usage): each with its own text, the default or the sender's. */
function Notices() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["notices"], queryFn: () => unwrap(api.GET("/messages/notices")), retry: false });
  const [open, setOpen] = useState<string>();
  return (
    <Card>
      <CardTitle>{t("messages.notices")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("messages.noticesHint")}</p>
      {q.isPending && <Spinner />}
      {q.isError && <ErrorAlert error={q.error} />}
      <ul className="divide-y divide-slate-100 dark:divide-slate-800">
        {q.data?.items.map((n) => (
          <li key={n.kind} className="py-2">
            <div className="flex items-center justify-between gap-2 text-sm">
              <span className="font-medium">{t(`messages.notice.${n.kind}`)}{n.custom && <span className="ml-2 text-xs font-normal text-slate-500">{t("messages.welcomeCustomShort")}</span>}</span>
              <Button variant="ghost" onClick={() => setOpen(open === n.kind ? undefined : n.kind)}>{open === n.kind ? t("messages.close") : t("messages.edit")}</Button>
            </div>
            {open === n.kind && <NoticeEditor key={n.kind + n.subject + n.body} notice={n} variables={q.data?.variables ?? []} />}
          </li>
        ))}
      </ul>
    </Card>
  );
}

function NoticeEditor({ notice, variables }: { notice: Notice; variables: string[] }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [subject, setSubject] = useState(notice.subject);
  const [body, setBody] = useState(notice.body);
  const save = useMutation({
    mutationFn: (v: { subject: string; body: string }) => unwrap(api.PUT("/messages/notices/{kind}", { params: { path: { kind: notice.kind } }, body: v })),
    onSuccess: () => { void qc.invalidateQueries({ queryKey: ["notices"] }); },
  });
  return (
    <form onSubmit={(e) => { e.preventDefault(); save.mutate({ subject, body }); }} className="mt-2 space-y-3">
      <Field id={`n-sub-${notice.kind}`} label={t("messages.subject")}><Input id={`n-sub-${notice.kind}`} required value={subject} onChange={(e) => setSubject(e.target.value)} /></Field>
      <Field id={`n-body-${notice.kind}`} label={t("messages.body")}><textarea id={`n-body-${notice.kind}`} rows={7} required className={areaClass} value={body} onChange={(e) => setBody(e.target.value)} /></Field>
      <Variables list={variables} />
      {save.isError && <ErrorAlert error={save.error} />}
      {save.isSuccess && <Alert kind="success">{t("messages.saved")}</Alert>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
        <Button type="button" variant="ghost" disabled={save.isPending} onClick={() => save.mutate({ subject: "", body: "" })}>{t("messages.reset")}</Button>
        <TryIt subject={subject} body={body} />
      </div>
    </form>
  );
}

/** Preview a text with sample values and the sender's brand, or mail it to oneself (ADM-UI-05). */
function TryIt({ subject, body }: { subject: string; body: string }) {
  const { t } = useTranslation();
  const preview = useMutation({ mutationFn: () => unwrap(api.POST("/messages/preview", { body: { subject, body } })) });
  const test = useMutation({ mutationFn: () => unwrap(api.POST("/messages/test", { body: { subject, body } })) });
  const empty = !subject.trim() || !body.trim();
  return (
    <>
      <Button type="button" variant="secondary" disabled={empty || preview.isPending} onClick={() => { test.reset(); preview.mutate(); }}>{t("messages.preview")}</Button>
      <Button type="button" variant="ghost" disabled={empty || test.isPending} onClick={() => { preview.reset(); test.mutate(); }}>{t("messages.sendTest")}</Button>
      <div className="basis-full space-y-2">
        <ErrorAlert error={preview.error ?? test.error} />
        {test.isSuccess && <Alert kind="success">{t("messages.testSent", { to: test.data.sent_to })}</Alert>}
        {preview.data && (
          <div className="rounded-xl border border-slate-200 p-3 text-sm dark:border-slate-700">
            <div className="mb-2 font-medium">{preview.data.subject}</div>
            <pre className="whitespace-pre-wrap font-sans text-slate-700 dark:text-slate-300">{preview.data.body}</pre>
          </div>
        )}
      </div>
    </>
  );
}
