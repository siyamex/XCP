import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useFeature, useMe } from "../auth";
import { DestinationsCard, DestinationSelect, OwnCtx, RemoteBadges } from "./BackupDestinations";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Tabs } from "../components/Tabs";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { formatBytes } from "./StatsPage";
import { BackupReportCard, SystemBackupsCard } from "./SystemBackups";
import { fmtDate, fmtDateTime } from "../lib/format";

type Backup = components["schemas"]["Backup"];
type Schedule = components["schemas"]["BackupSchedule"];

const selectClass = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Backups: the account's own for users, the schedule for admins (USR-BAK-01, ADM-BAK-01). */
export function BackupsPage() {
  const { t } = useTranslation();
  const me = useMe();
  if (me.isPending) return <Spinner />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("backups.title")}</h1>
      {me.data?.role === "admin" ? <Tabs tabs={[
        { id: "report", label: t("tabs.overview"), content: <><BackupReportCard /></> },
        { id: "schedule", label: t("tabs.schedule"), content: <><ScheduleCard /></> },
        { id: "destinations", label: t("tabs.destinations"), content: <><DestinationsCard /></> },
        { id: "system", label: t("tabs.systemBackups"), content: <><SystemBackupsCard /></> },
        { id: "removed", label: t("tabs.removed"), content: <><RemovedAccounts /></> },
      ]} />
        : me.data?.role === "reseller" ? <OwnCtx.Provider value><ResellerBackups /></OwnCtx.Provider>
          : me.data?.account_id ? <OwnCtx.Provider value><Tabs tabs={[
        { id: "backups", label: t("tabs.backups"), content: <><AccountBackups accountId={me.data.account_id} /></> },
        { id: "schedule", label: t("tabs.ownBackups"), cards: ["destinations"], content: <><OwnBackupCards optional /></> },
      ]} /></OwnCtx.Provider> : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

/** A reseller's backups: its customers' accounts one at a time, then its own destinations and schedule (RSL-BAK-01, RSL-BAK-02). */
function ResellerBackups() {
  const { t } = useTranslation();
  const list = useQuery({ queryKey: ["accounts", "for-backups"], queryFn: () => unwrap(api.GET("/accounts")), retry: false });
  const [id, setId] = useState("");
  const items = list.data?.items ?? [];
  const current = items.find((a) => a.id === id) ?? items[0];
  return (
    <Tabs tabs={[
        { id: "backups", label: t("tabs.customers"), content: <>
      <Card className="space-y-3">
        <CardTitle>{t("backups.customers")}</CardTitle>
        {list.isPending && <Spinner />}
        <ErrorAlert error={list.error} />
        {list.data && !current && <p className="text-sm text-slate-500">{t("backups.noCustomers")}</p>}
        {current && (
          <Field id="bk-customer" label={t("backups.customer")}>
            <select id="bk-customer" className={selectClass} value={current.id} onChange={(e) => setId(e.target.value)}>
              {items.map((a) => <option key={a.id} value={a.id}>{a.username}</option>)}
            </select>
          </Field>
        )}
      </Card>
      {current && <AccountBackups key={current.id} accountId={current.id} />}
        </> },
        { id: "schedule", label: t("tabs.ownBackups"), cards: ["destinations"], content: <><OwnBackupCards /></> },
      ]} />
  );
}

/** The caller's own destinations and schedule; a customer sees them only when the package allows it. */
function OwnBackupCards({ optional }: { optional?: boolean }) {
  const probe = useQuery({ queryKey: ["backup-destinations", true], queryFn: () => unwrap(api.GET("/backup-destinations")), retry: false, enabled: useFeature("backup_remote") });
  if (optional && (probe.isPending || probe.isError)) return null;
  return <><DestinationsCard /><ScheduleCard own /></>;
}

export function AccountBackups({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["backups", accountId];
  const q = useQuery({
    queryKey: key,
    queryFn: () => unwrap(api.GET("/accounts/{id}/backups", { params: { path: { id: accountId } } })),
    retry: false,
    // A running backup finishes by itself.
    refetchInterval: (query) => (query.state.data?.backups.some((b) => b.status === "running") ? 3000 : false),
  });
  const refresh = () => void qc.invalidateQueries({ queryKey: key });
  const [parts, setParts] = useState<Part[]>([...ALL_PARTS]);
  const create = useMutation({
    mutationFn: (incremental: boolean) => unwrap(api.POST("/accounts/{id}/backups", { params: { path: { id: accountId } }, body: { parts, incremental } })),
    onSuccess: refresh,
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const o = q.data;
  return (
    <div className="space-y-6">
      <p className="max-w-2xl text-sm text-slate-600 dark:text-slate-400">{t("backups.intro", { max: o.max_manual })}</p>
      <Card>
        <div className="flex flex-wrap items-center gap-3">
          <Button disabled={create.isPending || parts.length === 0 || o.backups.some((b) => b.status === "running")} onClick={() => create.mutate(false)}>
            {parts.length === ALL_PARTS.length ? t("backups.create") : t("backups.createPartial")}
          </Button>
          {parts.length === ALL_PARTS.length && o.backups.some((b) => b.status === "ok") && (
            <Button variant="secondary" disabled={create.isPending || o.backups.some((b) => b.status === "running")} onClick={() => create.mutate(true)} title={t("backups.incrementalHint")}>
              {t("backups.createIncremental")}
            </Button>
          )}
          {ALL_PARTS.map((p) => (
            <label key={p} className="flex items-center gap-1 text-sm">
              <input type="checkbox" checked={parts.includes(p)} onChange={(e) => setParts(e.target.checked ? [...parts, p] : parts.filter((x) => x !== p))} />
              {t(`backups.parts.${p}`)}
            </label>
          ))}
          {o.schedule.enabled && <span className="text-sm text-slate-500">{t("backups.scheduledNote", { hour: o.schedule.hour, keep: o.schedule.keep })}</span>}
        </div>
        <div className="mt-3"><ErrorAlert error={create.error} /></div>
      </Card>
      <Card className="overflow-x-auto p-0">
        <div className="px-4 pt-4"><CardTitle>{t("backups.list")}</CardTitle></div>
        <table className="w-full text-left text-sm">
          <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
            <tr>{["backups.when", "backups.kind", "backups.size", "backups.status", ""].map((k) => <th key={k} className="px-4 py-3 font-medium">{k && t(k)}</th>)}</tr>
          </thead>
          <tbody>
            {o.backups.map((b) => <Row key={b.id} b={b} onChanged={refresh} />)}
            {o.backups.length === 0 && <tr><td colSpan={5} className="px-4 py-6 text-center text-slate-500">{t("backups.none")}</td></tr>}
          </tbody>
        </table>
      </Card>
      <p className="text-xs text-slate-500">{t("backups.hint")}</p>
    </div>
  );
}

type Part = "files" | "mail" | "databases";
const ALL_PARTS: Part[] = ["files", "mail", "databases"];

function Row({ b, onChanged }: { b: Backup; onChanged: () => void }) {
  const { t } = useTranslation();
  const [browsing, setBrowsing] = useState(false);
  const partial = b.parts && b.parts.length < ALL_PARTS.length;
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/backups/{id}", { params: { path: { id: b.id } } })), onSuccess: onChanged });
  const ok = b.status === "ok";
  return (
    <>
      <tr className="border-t border-slate-100 align-top dark:border-slate-800">
        <td className="whitespace-nowrap px-4 py-3">{fmtDateTime(b.created_at)}</td>
        <td className="px-4 py-3">
          {t(`backups.${b.kind}`)}{b.incremental && <span className="ml-2 rounded-full bg-slate-100 px-1.5 py-0.5 text-xs dark:bg-slate-800" title={t("backups.incrementalHint")}>{t("backups.incremental")}</span>}
          {partial && <div className="text-xs text-slate-500">{b.parts!.map((p) => t(`backups.parts.${p}`)).join(", ")}</div>}
        </td>
        <td className="px-4 py-3">{ok ? formatBytes(b.size) : "-"}</td>
        <td className="px-4 py-3">
          <span className={b.status === "failed" ? "text-red-700 dark:text-red-400" : ok ? "text-green-700 dark:text-green-400" : "text-slate-500"}>{t(`backups.${b.status}`)}</span>
          {b.detail && <div className="max-w-md break-words text-xs text-slate-500">{b.detail}</div>}
          <RemoteBadges copies={b.remote} backupId={ok ? b.id : undefined} onChanged={onChanged} />
        </td>
        <td className="whitespace-nowrap px-4 py-3 text-right">
          {ok && <Button variant="ghost" onClick={() => setBrowsing(!browsing)}>{t("backups.restoreFiles")}</Button>}
          {ok && <a className="mr-3 text-blue-700 hover:underline dark:text-blue-400" href={`/api/v1/backups/${b.id}/download`}>{t("backups.download")}</a>}
          <Button variant="ghost" disabled={remove.isPending || b.status === "running"}
            onClick={() => window.confirm(t("backups.confirmDelete")) && remove.mutate()}>{t("common.delete")}</Button>
        </td>
      </tr>
      {remove.error && <tr><td colSpan={5} className="px-4 pb-3"><ErrorAlert error={remove.error} /></td></tr>}
      {browsing && <tr><td colSpan={5} className="px-4 pb-4"><RestoreFiles backupId={b.id} /></td></tr>}
    </>
  );
}

/** Browse a backup and put chosen files, folders and databases back (USR-FILE-08). */
function RestoreFiles({ backupId }: { backupId: string }) {
  const { t } = useTranslation();
  const [path, setPath] = useState("");
  const [picked, setPicked] = useState<string[]>([]);
  const [dbs, setDbs] = useState<string[]>([]);
  const [overwrite, setOverwrite] = useState(false);
  const [jobId, setJobId] = useState<string>();
  const q = useQuery({
    queryKey: ["backup-browse", backupId, path],
    queryFn: () => unwrap(api.GET("/backups/{id}/browse", { params: { path: { id: backupId }, query: { path } } })),
  });
  const restore = useMutation({
    mutationFn: () => unwrap(api.POST("/backups/{id}/restore-files", { params: { path: { id: backupId } }, body: { paths: picked, databases: dbs, overwrite } })),
    onSuccess: (r) => { setJobId(r.job_id); setPicked([]); setDbs([]); },
  });
  const toggle = <T,>(list: T[], v: T, on: boolean) => (on ? [...list, v] : list.filter((x) => x !== v));
  const crumbs = path ? path.split("/") : [];
  const l = q.data;
  return (
    <div className="space-y-3 rounded-xl border border-slate-200 p-3 dark:border-slate-800">
      <nav className="flex flex-wrap items-center gap-1 text-sm" aria-label={t("backups.folder")}>
        <button type="button" className="text-blue-700 hover:underline dark:text-blue-400" onClick={() => setPath("")}>{t("backups.home")}</button>
        {crumbs.map((c, i) => (
          <span key={i}>/ <button type="button" className="text-blue-700 hover:underline dark:text-blue-400" onClick={() => setPath(crumbs.slice(0, i + 1).join("/"))}>{c}</button></span>
        ))}
      </nav>
      <ErrorAlert error={q.error} />
      {q.isPending && <Spinner />}
      {l && (
        <>
          <ul className="max-h-72 divide-y divide-slate-100 overflow-y-auto rounded-xl border border-slate-100 text-sm dark:divide-slate-800 dark:border-slate-800">
            {l.entries.map((e) => {
              const full = (path ? path + "/" : "") + e.name;
              return (
                <li key={e.name} className="flex items-center gap-2 px-2 py-1">
                  <input type="checkbox" aria-label={full} checked={picked.includes(full)} onChange={(ev) => setPicked(toggle(picked, full, ev.target.checked))} />
                  {e.dir
                    ? <button type="button" className="font-medium text-blue-700 hover:underline dark:text-blue-400" onClick={() => setPath(full)}>{e.name}/</button>
                    : <span>{e.name}{e.link && <span className="text-slate-500"> → {e.link}</span>}</span>}
                  <span className="ml-auto whitespace-nowrap text-xs text-slate-500">{!e.dir && formatBytes(e.size)} {fmtDate(e.modified)}</span>
                </li>
              );
            })}
            {l.entries.length === 0 && <li className="px-2 py-2 text-slate-500">{t("backups.emptyFolder")}</li>}
          </ul>
          {l.truncated && <p className="text-xs text-amber-700 dark:text-amber-400">{t("backups.truncated")}</p>}
          {l.databases.length > 0 && (
            <div className="flex flex-wrap items-center gap-3 text-sm">
              <span className="font-medium">{t("backups.databases")}</span>
              {l.databases.map((d) => (
                <label key={d} className="flex items-center gap-1 font-mono text-xs">
                  <input type="checkbox" checked={dbs.includes(d)} onChange={(e) => setDbs(toggle(dbs, d, e.target.checked))} />{d}
                </label>
              ))}
            </div>
          )}
        </>
      )}
      {picked.length > 0 && <p className="text-xs text-slate-500">{t("backups.picked", { list: picked.join(", ") })}</p>}
      <div className="flex flex-wrap items-center gap-3">
        <label className="flex items-center gap-1 text-sm"><input type="checkbox" checked={overwrite} onChange={(e) => setOverwrite(e.target.checked)} />{t("backups.overwrite")}</label>
        <Button disabled={restore.isPending || (picked.length === 0 && dbs.length === 0)}
          onClick={() => (dbs.length === 0 || window.confirm(t("backups.confirmDatabases", { list: dbs.join(", ") }))) && restore.mutate()}>
          {t("backups.restoreChosen")}
        </Button>
      </div>
      <ErrorAlert error={restore.error} />
      <JobNotice jobId={jobId} onDone={() => void q.refetch()} />
    </div>
  );
}

const days = ["sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"] as const;

/** The backup schedule for admins (ADM-BAK-01). */
function ScheduleCard({ own }: { own?: boolean }) {
  const q = useQuery({
    queryKey: ["backup-schedule", !!own],
    queryFn: () => unwrap(own ? api.GET("/backup-schedule") : api.GET("/server/backups/schedule")),
    retry: false,
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  return <ScheduleForm initial={q.data} own={own} />;
}

function ScheduleForm({ initial, own }: { initial: Schedule; own?: boolean }) {
  const { t } = useTranslation();
  const [s, setS] = useState<Schedule>(initial);
  const save = useMutation({
    mutationFn: () => unwrap(own ? api.PUT("/backup-schedule", { body: s }) : api.PUT("/server/backups/schedule", { body: s })),
    onSuccess: (r) => setS(r),
  });
  const num = (k: "hour" | "day" | "keep") => (e: React.ChangeEvent<HTMLInputElement>) => setS({ ...s, [k]: Number(e.target.value) });
  return (
    <Card>
      <CardTitle id="schedule" className="scroll-mt-24">{t(own ? "backups.ownSchedule" : "backups.schedule")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t(own ? "backups.ownScheduleHint" : "backups.scheduleHint")}</p>
      <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-4">
        <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={s.enabled} onChange={(e) => setS({ ...s, enabled: e.target.checked })} /> {t("backups.enabled")}</label>
        <div className="flex flex-wrap items-end gap-4">
          <Field id="bk-freq" label={t("backups.frequency")}>
            <select id="bk-freq" className={selectClass} value={s.frequency} onChange={(e) => setS({ ...s, frequency: e.target.value as Schedule["frequency"] })}>
              {(["daily", "weekly", "monthly"] as const).map((f) => <option key={f} value={f}>{t(`backups.${f}`)}</option>)}
            </select>
          </Field>
          {s.frequency === "weekly" && (
            <Field id="bk-weekday" label={t("backups.weekday")}>
              <select id="bk-weekday" className={selectClass} value={s.weekday} onChange={(e) => setS({ ...s, weekday: Number(e.target.value) })}>
                {days.map((d, i) => <option key={d} value={i}>{t(`backups.${d}`)}</option>)}
              </select>
            </Field>
          )}
          {s.frequency === "monthly" && (
            <Field id="bk-day" label={t("backups.day")}><Input id="bk-day" type="number" min={1} max={28} value={s.day} onChange={num("day")} /></Field>
          )}
          <Field id="bk-hour" label={t("backups.hour")}><Input id="bk-hour" type="number" min={0} max={23} value={s.hour} onChange={num("hour")} /></Field>
          <Field id="bk-inc" label={t("backups.scheduleIncremental")}>
            <label className="flex items-center gap-2 py-2 text-sm"><input id="bk-inc" type="checkbox" checked={!!s.incremental} onChange={(e) => setS({ ...s, incremental: e.target.checked })} />{t("backups.scheduleIncrementalHint")}</label>
          </Field>
          {s.incremental && <Field id="bk-full" label={t("backups.fullEvery")}><Input id="bk-full" type="number" min={0} max={30} value={s.full_every ?? 0} onChange={(e) => setS({ ...s, full_every: Number(e.target.value) })} /></Field>}
          <Field id="bk-keep" label={t("backups.keep")}><Input id="bk-keep" type="number" min={1} max={own ? 14 : 90} value={s.keep} onChange={num("keep")} /></Field>
        </div>
        <div className="flex flex-wrap items-end gap-4">
          <Field id="bk-dest" label={t("backups.destination")}>
            <DestinationSelect id="bk-dest" value={s.destination_id} onChange={(v) => setS({ ...s, destination_id: v })} none={t("backups.nowhere")} />
          </Field>
          {s.destination_id && (
            <Field id="bk-rkeep" label={t("backups.remoteKeep")}>
              <Input id="bk-rkeep" type="number" min={0} max={365} value={s.remote_keep} onChange={(e) => setS({ ...s, remote_keep: Number(e.target.value) })} />
            </Field>
          )}
        </div>
        {s.destination_id && <p className="text-sm text-slate-500">{t("backups.remoteHint")}</p>}
        <ErrorAlert error={save.error} />
        {save.isSuccess && <Alert kind="success">{t("common.saved")}</Alert>}
        <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
      </form>
    </Card>
  );
}

type Orphan = components["schemas"]["OrphanBackup"];

/** Backups of removed accounts: restore one into a new account, or delete it. */
function RemovedAccounts() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["orphan-backups"], queryFn: () => unwrap(api.GET("/server/backups")), retry: false });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  return (
    <Card className="overflow-x-auto p-0">
      <div className="px-4 pt-4"><CardTitle id="removed" className="scroll-mt-24">{t("backups.removed")}</CardTitle></div>
      <p className="px-4 pb-2 text-sm text-slate-500">{t("backups.removedHint")}</p>
      <table className="w-full text-left text-sm">
        <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
          <tr>{["backups.account", "backups.when", "backups.size", ""].map((k) => <th key={k} className="px-4 py-3 font-medium">{k && t(k)}</th>)}</tr>
        </thead>
        <tbody>
          {q.data.items.map((o) => <RemovedRow key={o.id} o={o} />)}
          {q.data.items.length === 0 && <tr><td colSpan={4} className="px-4 py-6 text-center text-slate-500">{t("backups.noneRemoved")}</td></tr>}
        </tbody>
      </table>
    </Card>
  );
}

function RemovedRow({ o }: { o: Orphan }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [jobId, setJobId] = useState<string>();
  const done = () => void qc.invalidateQueries({ queryKey: ["orphan-backups"] });
  const restore = useMutation({
    mutationFn: () => unwrap(api.POST("/server/backups/{id}/restore", { params: { path: { id: o.id } }, body: {} })),
    onSuccess: (r) => setJobId(r.job_id),
  });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/backups/{id}", { params: { path: { id: o.id } } })), onSuccess: done });
  return (
    <>
      <tr className="border-t border-slate-100 align-top dark:border-slate-800">
        <td className="px-4 py-3 font-medium">{o.username}<RemoteBadges copies={o.remote} onChanged={done} /></td>
        <td className="whitespace-nowrap px-4 py-3">{fmtDateTime(o.created_at)}</td>
        <td className="px-4 py-3">{formatBytes(o.size)}</td>
        <td className="whitespace-nowrap px-4 py-3 text-right">
          <a className="mr-3 text-blue-700 hover:underline dark:text-blue-400" href={`/api/v1/backups/${o.id}/download`}>{t("backups.download")}</a>
          <Button variant="ghost" disabled={restore.isPending || !!jobId} onClick={() => window.confirm(t("backups.confirmRestore", { name: o.username })) && restore.mutate()}>{t("backups.restore")}</Button>
          <Button variant="ghost" disabled={remove.isPending} onClick={() => window.confirm(t("backups.confirmDelete")) && remove.mutate()}>{t("common.delete")}</Button>
        </td>
      </tr>
      {(restore.error || remove.error || jobId) && (
        <tr><td colSpan={4} className="space-y-2 px-4 pb-3">
          <ErrorAlert error={restore.error ?? remove.error} />
          {jobId && <JobNotice jobId={jobId} onDone={done} />}
        </td></tr>
      )}
    </>
  );
}
