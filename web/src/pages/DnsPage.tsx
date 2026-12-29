import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { useEffect, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Tabs } from "../components/Tabs";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { fmtDateTime } from "../lib/format";

type Zone = components["schemas"]["Zone"];
type DNSRecord = components["schemas"]["Record"];
type RecordType = DNSRecord["type"];
type MailRouting = Zone["mail_routing"];
type Settings = components["schemas"]["DNSSettings"];

const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const types: RecordType[] = ["A", "AAAA", "CNAME", "MX", "TXT", "SRV", "CAA", "NS", "TLSA", "HTTPS", "SVCB"];
// Types with separate fields in simple mode; the others take one value.
const composed: RecordType[] = ["MX", "SRV", "CAA"];

/** Zones: all of them for admins, the account's own for users. */
export function ZonesPage() {
  const { t } = useTranslation();
  const me = useMe();
  const [search, setSearch] = useState("");
  const isAdmin = me.data?.role === "admin";
  const own = useQuery({ queryKey: ["zones", "", ""], queryFn: () => unwrap(api.GET("/dns/zones", { params: { query: {} } })), retry: false, enabled: me.data?.role === "user" });
  if (me.isPending || own.isLoading) return <Spinner />;
  const only = own.data?.items.length === 1 ? own.data.items[0] : undefined;
  if (only) return <ZoneEditor zoneId={only.id} />; // an owner with one zone needs no list
  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h1 className="text-2xl font-bold">{t("dns.title")}</h1>
        {isAdmin && <Link to="/dns/settings"><Button variant="secondary">{t("dns.settings.title")}</Button></Link>}
      </div>
      {isAdmin && <Input placeholder={t("dns.search")} value={search} onChange={(e) => setSearch(e.target.value)} className="max-w-sm" />}
      <ZoneList search={search} />
    </div>
  );
}

/** A list of zones with links to the editor; accountId limits it to one account. */
export function ZoneList({ accountId, search = "" }: { accountId?: string; search?: string }) {
  const { t } = useTranslation();
  const zones = useQuery({
    queryKey: ["zones", accountId ?? "", search],
    queryFn: () => unwrap(api.GET("/dns/zones", { params: { query: { account_id: accountId, search: search || undefined } } })),
    retry: false,
  });
  if (zones.isPending) return <Spinner />;
  if (!zones.data) return <ErrorAlert error={zones.error} />;
  return (
    <Card className="overflow-x-auto p-0">
      <table className="w-full text-left text-sm">
        <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
          <tr><th className="px-4 py-3 font-medium">{t("dns.zone")}</th>{!accountId && <th className="px-4 py-3 font-medium">{t("dns.account")}</th>}<th className="px-4 py-3 font-medium">{t("dns.changed")}</th></tr>
        </thead>
        <tbody>
          {zones.data.items.map((z) => (
            <tr key={z.id} className="border-t border-slate-100 dark:border-slate-800">
              <td className="px-4 py-3"><Link to="/dns/$zoneId" params={{ zoneId: z.id }} className="font-medium text-brand hover:underline">{z.display_name}</Link></td>
              {!accountId && <td className="px-4 py-3">{z.account}</td>}
              <td className="px-4 py-3">{fmtDateTime(z.updated_at)}</td>
            </tr>
          ))}
          {zones.data.items.length === 0 && <tr><td colSpan={3} className="px-4 py-6 text-center text-slate-500">{t("dns.empty")}</td></tr>}
        </tbody>
      </table>
    </Card>
  );
}

/** The zone editor (USR-DNS-01..03). */
export function ZonePage() {
  const { zoneId = "" } = useParams({ strict: false }) as { zoneId?: string };
  return <ZoneEditor key={zoneId} zoneId={zoneId} back />;
}

function ZoneEditor({ zoneId, back }: { zoneId: string; back?: boolean }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [jobId, setJobId] = useState<string>();
  const [editing, setEditing] = useState<DNSRecord>();
  const [saves, setSaves] = useState(0); // a new form after each saved change
  const zone = useQuery({ queryKey: ["zone", zoneId], queryFn: () => unwrap(api.GET("/dns/zones/{id}", { params: { path: { id: zoneId } } })), retry: false });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["zone", zoneId] });
  const started = (r: { job_id?: string }) => {
    setJobId(r.job_id);
    setEditing(undefined);
    setSaves((n) => n + 1);
    refresh();
  };
  const remove = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/dns/records/{id}", { params: { path: { id } } })), onSuccess: started });

  if (zone.isPending) return <Spinner />;
  if (!zone.data) return <ErrorAlert error={zone.error} />;
  const z = zone.data;
  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h1 className="text-2xl font-bold">{t("dns.zoneOf", { domain: z.display_name })}</h1>
        {back && <Link to="/dns"><Button variant="secondary">{t("common.back")}</Button></Link>}
      </div>
      <JobNotice jobId={jobId} onDone={refresh} />
      {!z.serving && <Alert>{t("dns.notServing")}</Alert>}
      <Alert kind="info">{t("dns.nameserversHint", { names: (z.nameservers ?? []).join(", ") })}</Alert>
      <Tabs tabs={[
        { id: "records", label: t("tabs.records"), content: <>
      <ErrorAlert error={remove.error} />
      <Card className="overflow-x-auto p-0">
        <div className="px-4 pt-4"><CardTitle>{t("dns.records")}</CardTitle></div>
        <table className="w-full text-left text-sm">
          <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
            <tr>{["dns.name", "dns.type", "dns.ttl", "dns.value", ""].map((k) => <th key={k} className="px-4 py-3 font-medium">{k && t(k)}</th>)}</tr>
          </thead>
          <tbody>
            {(z.records ?? []).map((r) => (
              <tr key={r.id} className={cn("border-t border-slate-100 align-top dark:border-slate-800", editing?.id === r.id && "bg-brand/5")}>
                <td className="px-4 py-2 font-mono text-xs">{r.name}</td>
                <td className="px-4 py-2">{r.type}{r.managed && <span className="ml-2 rounded-full bg-slate-100 px-1.5 py-0.5 text-xs text-slate-600 dark:bg-slate-800 dark:text-slate-300" title={t("dns.managedHint")}>{t("dns.managed")}</span>}</td>
                <td className="px-4 py-2">{r.ttl}</td>
                <td className="max-w-md break-all px-4 py-2 font-mono text-xs">{r.content}</td>
                <td className="whitespace-nowrap px-4 py-2 text-right">
                  <Button variant="ghost" onClick={() => setEditing(r)}>{t("common.edit")}</Button>
                  <Button variant="ghost" disabled={remove.isPending}
                    onClick={() => window.confirm(t("dns.confirmDelete", { name: r.name, type: r.type })) && remove.mutate(r.id)}>{t("common.delete")}</Button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </Card>
      <RecordForm key={editing?.id ?? `new-${saves}`} zone={z} record={editing} onStarted={started} onCancel={() => setEditing(undefined)} />
        </> },
        { id: "check", label: t("tabs.dnsCheck"), content: <><DNSCheckCard zoneId={zoneId} /></> },
        { id: "routing", label: t("tabs.mailRouting"), content: <><MailRoutingCard zone={z} onSaved={refresh} /></> },
        { id: "dnssec", label: t("tabs.dnssec"), content: <><DNSSECCard zone={z} /></> },
        { id: "file", label: t("tabs.zoneFile"), content: <><ZoneFileCard zone={z} onStarted={started} /><ResetCard zone={z} onStarted={started} /></> },
      ]} />
    </div>
  );
}

function RecordForm({ zone, record, onStarted, onCancel }: { zone: Zone; record?: DNSRecord; onStarted: (r: { job_id?: string }) => void; onCancel: () => void }) {
  const { t } = useTranslation();
  const [name, setName] = useState(record?.name ?? "");
  const [type, setType] = useState<RecordType>(record?.type ?? "A");
  const [ttl, setTtl] = useState(record ? String(record.ttl) : "");
  // Editing shows the raw value; simple mode composes MX, SRV and CAA from fields.
  const [advanced, setAdvanced] = useState(!!record);
  const [value, setValue] = useState(record?.content ?? "");
  const [parts, setParts] = useState({ priority: "10", weight: "5", port: "", flags: "0", tag: "issue" });
  const simple = !advanced && composed.includes(type);
  const content = !simple ? value
    : type === "MX" ? `${parts.priority} ${value}`
    : type === "SRV" ? `${parts.priority} ${parts.weight} ${parts.port} ${value}`
    : `${parts.flags} ${parts.tag} "${value}"`;
  const body = { name, type, ttl: ttl ? Number(ttl) : 0, content };
  const save = useMutation({
    mutationFn: () => record
      ? unwrap(api.PUT("/dns/records/{id}", { params: { path: { id: record.id } }, body }))
      : unwrap(api.POST("/dns/zones/{id}/records", { params: { path: { id: zone.id } }, body })),
    onSuccess: onStarted,
  });
  const set = (k: keyof typeof parts) => (e: { target: { value: string } }) => setParts({ ...parts, [k]: e.target.value });

  function submit(e: FormEvent) {
    e.preventDefault();
    save.mutate();
  }

  return (
    <Card>
      <CardTitle>{record ? t("dns.editRecord") : t("dns.addRecord")}</CardTitle>
      <form onSubmit={submit} className="space-y-4">
        <div className="grid gap-4 md:grid-cols-4">
          <Field id="rec-name" label={t("dns.name")}>
            <Input id="rec-name" placeholder="@" value={name} onChange={(e) => setName(e.target.value)} />
            <p className="text-xs text-slate-500">{t("dns.nameHint", { zone: zone.name })}</p>
          </Field>
          <Field id="rec-type" label={t("dns.type")}>
            <select id="rec-type" className={selectClass} value={type} onChange={(e) => setType(e.target.value as RecordType)}>
              {types.map((ty) => <option key={ty} value={ty}>{ty}</option>)}
            </select>
          </Field>
          <Field id="rec-ttl" label={t("dns.ttl")}>
            <Input id="rec-ttl" type="number" min={60} max={604800} placeholder={t("dns.ttlDefault")} value={ttl} onChange={(e) => setTtl(e.target.value)} />
          </Field>
        </div>
        <div className="grid gap-4 md:grid-cols-4">
          {simple && (type === "MX" || type === "SRV") && (
            <Field id="rec-prio" label={t("dns.priority")}><Input id="rec-prio" type="number" min={0} max={65535} value={parts.priority} onChange={set("priority")} /></Field>
          )}
          {simple && type === "SRV" && <>
            <Field id="rec-weight" label={t("dns.weight")}><Input id="rec-weight" type="number" min={0} max={65535} value={parts.weight} onChange={set("weight")} /></Field>
            <Field id="rec-port" label={t("dns.port")}><Input id="rec-port" type="number" min={0} max={65535} required value={parts.port} onChange={set("port")} /></Field>
          </>}
          {simple && type === "CAA" && (
            <Field id="rec-tag" label={t("dns.caaTag")}>
              <select id="rec-tag" className={selectClass} value={parts.tag} onChange={set("tag")}>
                {["issue", "issuewild", "iodef"].map((tag) => <option key={tag} value={tag}>{tag}</option>)}
              </select>
            </Field>
          )}
          <div className={simple ? "md:col-span-2" : "md:col-span-4"}>
            <Field id="rec-value" label={simple ? t(`dns.valueFor.${type}`) : t("dns.value")}>
              <Input id="rec-value" required value={value} onChange={(e) => setValue(e.target.value)} placeholder={t(`dns.placeholders.${type}`)} />
              <p className="text-xs text-slate-500">{t(type === "TXT" ? "dns.txtHint" : "dns.valueHint")}</p>
            </Field>
          </div>
        </div>
        {composed.includes(type) && (
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={advanced} onChange={(e) => setAdvanced(e.target.checked)} /> {t("dns.advanced")}
          </label>
        )}
        <ErrorAlert error={save.error} />
        <div className="flex gap-2">
          <Button type="submit" disabled={save.isPending}>{record ? t("common.save") : t("dns.addRecord")}</Button>
          {record && <Button type="button" variant="secondary" onClick={onCancel}>{t("common.cancel")}</Button>}
        </div>
      </form>
    </Card>
  );
}

/** Download the zone as a zone file, or add the records of one. */
function ZoneFileCard({ zone, onStarted }: { zone: Zone; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const [text, setText] = useState("");
  const imp = useMutation({
    mutationFn: () => unwrap(api.POST("/dns/zones/{id}/import", { params: { path: { id: zone.id } }, body: { text } })),
    onSuccess: (r) => { setText(""); onStarted(r); },
  });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("dns.file.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("dns.file.help")}</p>
      <a className="inline-block text-sm text-blue-700 hover:underline dark:text-blue-400" href={`/api/v1/dns/zones/${zone.id}/export`}>{t("dns.file.export")}</a>
      <form onSubmit={(e) => { e.preventDefault(); imp.mutate(); }} className="space-y-3">
        <div className="flex flex-wrap items-center gap-3">
          <label className="text-sm text-slate-600 dark:text-slate-300">{t("dns.file.choose")}{" "}
            <input type="file" onChange={(e) => { const f = e.target.files?.[0]; if (f) void f.text().then(setText); }} />
          </label>
        </div>
        <Field id="zone-file" label={t("dns.file.text")}>
          <textarea id="zone-file" rows={8} className={`${selectClass} font-mono text-xs`} value={text} onChange={(e) => setText(e.target.value)} />
        </Field>
        <ErrorAlert error={imp.error} />
        {imp.data && (
          <Alert kind="success">
            {t("dns.file.done", { added: imp.data.added, existing: imp.data.existing })}
            {imp.data.unsupported.length > 0 && <> {t("dns.file.unsupported", { types: imp.data.unsupported.join(", ") })}</>}
          </Alert>
        )}
        <Button type="submit" variant="secondary" disabled={imp.isPending || text.trim() === ""}>{t("dns.file.import")}</Button>
      </form>
    </Card>
  );
}

function ResetCard({ zone, onStarted }: { zone: Zone; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const [confirm, setConfirm] = useState("");
  const reset = useMutation({
    mutationFn: () => unwrap(api.POST("/dns/zones/{id}/reset", { params: { path: { id: zone.id } }, body: { confirm } })),
    onSuccess: (r) => { setConfirm(""); onStarted(r); },
  });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("dns.reset.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("dns.reset.help")}</p>
      <form onSubmit={(e) => { e.preventDefault(); reset.mutate(); }} className="flex flex-wrap items-end gap-3">
        <Field id="reset-confirm" label={t("dns.reset.confirm", { zone: zone.name })}>
          <Input id="reset-confirm" autoComplete="off" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
        </Field>
        <Button type="submit" variant="danger" disabled={reset.isPending || confirm.trim().toLowerCase() !== zone.name}>{t("dns.reset.run")}</Button>
      </form>
      <ErrorAlert error={reset.error} />
      {reset.data && <Alert kind="success">{t("dns.reset.done", { removed: reset.data.removed, added: reset.data.added, kept: reset.data.kept })}</Alert>}
    </Card>
  );
}

function SyncCheck() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["dns-sync"], queryFn: () => unwrap(api.GET("/server/dns/sync")), enabled: false, retry: false });
  const repair = useMutation({
    mutationFn: () => unwrap(api.POST("/server/dns/sync")),
    onSuccess: () => qc.removeQueries({ queryKey: ["dns-sync"] }),
  });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("dns.sync.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("dns.sync.help")}</p>
      <Button type="button" variant="secondary" disabled={q.isFetching} onClick={() => void q.refetch()}>{t("dns.sync.check")}</Button>
      {q.isFetching && <Spinner />}
      {q.isError && <ErrorAlert error={q.error} />}
      <ErrorAlert error={repair.error} />
      {repair.data && <Alert kind="success">{t("dns.sync.queued", { count: repair.data.queued })}</Alert>}
      {q.data && !q.isFetching && (
        <>
          {q.data.items.length === 0
            ? <Alert kind="success">{t("dns.sync.ok", { zones: q.data.zones })}</Alert>
            : <Alert kind="info">{t("dns.sync.off", { count: q.data.items.length, zones: q.data.zones })}</Alert>}
          {q.data.orphans > 0 && <p className="text-sm text-slate-500">{t("dns.sync.orphans", { count: q.data.orphans })}</p>}
          <ul className="divide-y divide-slate-100 text-sm dark:divide-slate-800">
            {q.data.items.map((i) => (
              <li key={i.id} className="flex items-center justify-between gap-2 py-1">
                <span><Link className="font-mono text-brand hover:underline" to="/dns/$zoneId" params={{ zoneId: i.id }}>{i.name}</Link> <span className="text-slate-500">{i.account}</span></span>
                <span>{t(`dns.sync.${i.state}`)}</span>
              </li>
            ))}
          </ul>
          {q.data.items.length > 0 && (
            <Button type="button" disabled={repair.isPending} onClick={() => repair.mutate()}>{t("dns.sync.repair")}</Button>
          )}
        </>
      )}
    </Card>
  );
}

function MailRoutingCard({ zone, onSaved }: { zone: Zone; onSaved: () => void }) {
  const { t } = useTranslation();
  const [routing, setRouting] = useState<MailRouting>(zone.mail_routing);
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/dns/zones/{id}", { params: { path: { id: zone.id } }, body: { mail_routing: routing } })),
    onSuccess: onSaved,
  });
  return (
    <Card>
      <CardTitle>{t("dns.mail.title")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("dns.mail.help")}</p>
      <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-3">
        {(["auto", "local", "backup", "remote"] as const).map((r) => (
          <label key={r} className="flex items-start gap-2 text-sm">
            <input type="radio" name="mail-routing" className="mt-1" checked={routing === r} onChange={() => setRouting(r)} />
            <span><b>{t(`dns.mail.${r}`)}</b>{r === "auto" && zone.mail_routing_effective && <> — {t("dns.mail.detected", { routing: t(`dns.mail.${zone.mail_routing_effective}`) })}</>}</span>
          </label>
        ))}
        <ErrorAlert error={save.error} />
        {save.isSuccess && <Alert kind="success">{t("common.saved")}</Alert>}
        <Button type="submit" variant="secondary" disabled={save.isPending || routing === zone.mail_routing}>{t("common.save")}</Button>
      </form>
    </Card>
  );
}

function Orphans() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["dns-orphans"], queryFn: () => unwrap(api.GET("/server/dns/orphans")), retry: false });
  const del = useMutation({
    mutationFn: (name: string) => unwrap(api.DELETE("/server/dns/orphans/{name}", { params: { path: { name } } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["dns-orphans"] }),
  });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("dns.orphans.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("dns.orphans.help")}</p>
      {q.isPending && <Spinner />}
      {q.isError && <ErrorAlert error={q.error} />}
      <ErrorAlert error={del.error} />
      {q.data && q.data.items.length === 0 && <p className="text-sm text-slate-500">{t("dns.orphans.none")}</p>}
      <ul className="divide-y divide-slate-100 text-sm dark:divide-slate-800">
        {q.data?.items.map((n) => (
          <li key={n} className="flex items-center justify-between gap-2 py-1">
            <span className="font-mono">{n}</span>
            <Button type="button" variant="ghost" disabled={del.isPending}
              onClick={() => window.confirm(t("dns.orphans.confirm", { name: n })) && del.mutate(n)}>{t("common.delete")}</Button>
          </li>
        ))}
      </ul>
    </Card>
  );
}

function BulkMailRouting() {
  const { t } = useTranslation();
  const [routing, setRouting] = useState<MailRouting>("auto");
  const run = useMutation({ mutationFn: () => unwrap(api.POST("/server/dns/bulk-mail-routing", { body: { mail_routing: routing } })) });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("dns.bulkMail.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("dns.bulkMail.help")}</p>
      <div className="flex flex-wrap items-end gap-3">
        <Field id="bulk-mail" label={t("dns.mail.title")}>
          <select id="bulk-mail" className="rounded-xl border border-slate-200 px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900"
            value={routing} onChange={(e) => setRouting(e.target.value as MailRouting)}>
            {(["auto", "local", "backup", "remote"] as const).map((r) => <option key={r} value={r}>{t(`dns.mail.${r}`)}</option>)}
          </select>
        </Field>
        <Button type="button" variant="secondary" disabled={run.isPending}
          onClick={() => window.confirm(t("dns.bulkMail.confirm", { routing: t(`dns.mail.${routing}`) })) && run.mutate()}>{t("dns.bulk.apply")}</Button>
      </div>
      <ErrorAlert error={run.error} />
      {run.data && <Alert kind="success">{t("dns.bulkMail.done", { zones: run.data.zones })}</Alert>}
    </Card>
  );
}

function BulkTtl() {
  const { t } = useTranslation();
  const [ttl, setTtl] = useState(3600);
  const run = useMutation({ mutationFn: () => unwrap(api.POST("/server/dns/bulk-ttl", { body: { ttl } })) });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("dns.bulk.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("dns.bulk.help")}</p>
      <div className="flex flex-wrap items-end gap-3">
        <Field id="bulk-ttl" label={t("dns.ttl")}><Input id="bulk-ttl" type="number" min={60} max={604800} value={ttl} onChange={(e) => setTtl(Number(e.target.value))} /></Field>
        <Button type="button" variant="secondary" disabled={run.isPending}
          onClick={() => window.confirm(t("dns.bulk.confirm", { ttl })) && run.mutate()}>{t("dns.bulk.apply")}</Button>
      </div>
      <ErrorAlert error={run.error} />
      {run.data && <Alert kind="success">{t("dns.bulk.done", { records: run.data.records, zones: run.data.zones })}</Alert>}
    </Card>
  );
}

/** Server DNS settings: name servers with a check, addresses, template (ADM-DNS-02/03). */
export function DnsSettingsPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const current = useQuery({ queryKey: ["dns-settings"], queryFn: () => unwrap(api.GET("/server/dns")), retry: false });
  const [form, setForm] = useState<Settings>();
  useEffect(() => {
    if (current.data && !form) {
      const { nameservers, ipv4, ipv6, ttl, template } = current.data;
      setForm({ nameservers: nameservers.length ? nameservers : ["", ""], ipv4, ipv6, ttl, template });
    }
  }, [current.data, form]);
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/server/dns", { body: { ...form!, nameservers: form!.nameservers.filter((n) => n.trim()) } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["dns-settings"] }),
  });
  if (current.isPending || !form) return current.error ? <ErrorAlert error={current.error} /> : <Spinner />;
  const v = current.data!;
  const setTpl = (i: number, k: "name" | "type" | "content", val: string) =>
    setForm({ ...form, template: form.template.map((r, j) => (j === i ? { ...r, [k]: val } : r)) });
  const saveButton = <Button type="submit" disabled={save.isPending}>{t("dns.settings.save")}</Button>;

  return (
    <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h1 className="text-2xl font-bold">{t("dns.settings.title")}</h1>
        <Link to="/dns"><Button type="button" variant="secondary">{t("common.back")}</Button></Link>
      </div>
      <ErrorAlert error={save.error} />
      {save.isSuccess && <Alert kind="success">{t("dns.settings.saved", { count: save.data.zones_queued })}</Alert>}

      <Tabs tabs={[
        { id: "nameservers", label: t("tabs.nameservers"), content: <>
      <Card className="space-y-4">
        <CardTitle>{t("dns.settings.nameservers")}</CardTitle>
        <p className="text-sm text-slate-500">{t("dns.settings.nameserversHelp")}</p>
        {v.nameservers.length === 0 && <Alert kind="info">{t("dns.settings.noNameservers")}</Alert>}
        <div className="grid gap-3 md:grid-cols-2">
          {form.nameservers.map((ns, i) => (
            <Input key={i} aria-label={`NS ${i + 1}`} placeholder={`ns${i + 1}.example.com`} value={ns}
              onChange={(e) => setForm({ ...form, nameservers: form.nameservers.map((n, j) => (j === i ? e.target.value : n)) })} />
          ))}
        </div>
        <Button type="button" variant="ghost" onClick={() => setForm({ ...form, nameservers: [...form.nameservers, ""] })}>{t("dns.settings.addNameserver")}</Button>
        {v.report.length > 0 && (
          <ul className="space-y-1 text-sm">
            {v.report.map((c) => (
              <li key={c.name}>
                <span className={c.ok ? "text-green-700 dark:text-green-400" : "text-amber-700 dark:text-amber-400"}>{c.ok ? "✓" : "!"}</span>{" "}
                <b>{c.name}</b> {c.addresses.length > 0 && <code className="text-xs">{c.addresses.join(", ")}</code>} {c.problem && <span className="text-slate-500">— {c.problem}</span>}
              </li>
            ))}
          </ul>
        )}
      </Card>

      <Card className="space-y-4">
        <CardTitle>{t("dns.settings.addresses")}</CardTitle>
        <p className="text-sm text-slate-500">{t("dns.settings.addressesHelp", { ips: v.detected_ips.join(", ") || "-" })}</p>
        <div className="grid gap-4 md:grid-cols-3">
          <Field id="ipv4" label="IPv4"><Input id="ipv4" value={form.ipv4} onChange={(e) => setForm({ ...form, ipv4: e.target.value })} /></Field>
          <Field id="ipv6" label="IPv6"><Input id="ipv6" value={form.ipv6} onChange={(e) => setForm({ ...form, ipv6: e.target.value })} /></Field>
          <Field id="ttl" label={t("dns.settings.ttl")}><Input id="ttl" type="number" min={60} max={604800} value={form.ttl} onChange={(e) => setForm({ ...form, ttl: Number(e.target.value) })} /></Field>
        </div>
      </Card>
          {saveButton}
        </> },
        { id: "template", label: t("tabs.dnsTemplate"), content: <>
      <Card className="space-y-3">
        <CardTitle>{t("dns.settings.template")}</CardTitle>
        <p className="text-sm text-slate-500">{t("dns.settings.templateHelp")}</p>
        {form.template.map((r, i) => (
          <div key={i} className="grid grid-cols-[1fr_7rem_2fr_auto] gap-2">
            <Input aria-label={t("dns.name")} value={r.name} onChange={(e) => setTpl(i, "name", e.target.value)} />
            <select aria-label={t("dns.type")} className={selectClass} value={r.type} onChange={(e) => setTpl(i, "type", e.target.value)}>
              {types.map((ty) => <option key={ty} value={ty}>{ty}</option>)}
            </select>
            <Input aria-label={t("dns.value")} value={r.content} onChange={(e) => setTpl(i, "content", e.target.value)} />
            <Button type="button" variant="ghost" onClick={() => setForm({ ...form, template: form.template.filter((_, j) => j !== i) })}>{t("common.delete")}</Button>
          </div>
        ))}
        <Button type="button" variant="ghost" onClick={() => setForm({ ...form, template: [...form.template, { name: "", type: "A", content: "" }] })}>{t("dns.settings.addTemplateRecord")}</Button>
      </Card>
          {saveButton}
        </> },
        { id: "sync", label: t("tabs.dnsSync"), content: <><SyncCheck /><Orphans /></> },
        { id: "bulk", label: t("tabs.bulk"), content: <><BulkTtl /><BulkMailRouting /></> },
      ]} />
    </form>
  );
}

/** What the internet sees of the zone (USR-DNS-07). */
function DNSCheckCard({ zoneId }: { zoneId: string }) {
  const { t } = useTranslation();
  const check = useMutation({ mutationFn: () => unwrap(api.GET("/dns/zones/{id}/check", { params: { path: { id: zoneId } } })) });
  const c = check.data;
  const mark = (ok: boolean) => <span className={ok ? "text-emerald-600 dark:text-emerald-400" : "text-red-600 dark:text-red-400"}>{ok ? "✓" : "✗"}</span>;
  return (
    <Card className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <CardTitle>{t("dns.check.title")}</CardTitle>
        <Button variant="secondary" disabled={check.isPending} onClick={() => check.mutate()}>{check.isPending ? t("dns.check.running") : t("dns.check.run")}</Button>
      </div>
      <p className="text-sm text-slate-500">{t("dns.check.help")}</p>
      <ErrorAlert error={check.error} />
      {c && (
        <div className="space-y-3 text-sm">
          <div>
            {mark(c.delegation_ok)} <span className="font-medium">{t("dns.check.delegation")}</span>{" "}
            {c.delegation_error ? <span className="text-red-600 dark:text-red-400">{c.delegation_error}</span>
              : <span className="font-mono text-xs">{c.delegated.join(", ") || "—"}</span>}
            {!c.delegation_ok && <p className="mt-1 text-slate-500">{t("dns.check.delegationFix", { names: c.ours.join(", ") })}</p>}
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="text-slate-500"><tr><th className="py-1 pr-3">{t("dns.name")}</th><th className="py-1 pr-3">{t("dns.type")}</th><th className="py-1 pr-3">{t("dns.check.here")}</th><th className="py-1">{t("dns.check.seen")}</th></tr></thead>
              <tbody>
                {c.records.map((r) => (
                  <tr key={r.name + r.type} className="border-t border-slate-100 align-top dark:border-slate-800">
                    <td className="py-1 pr-3 font-mono">{mark(r.ok)} {r.name}</td>
                    <td className="py-1 pr-3">{r.type}</td>
                    <td className="max-w-xs break-all py-1 pr-3 font-mono">{r.ours.join(" | ")}</td>
                    <td className="py-1">
                      {r.answers.map((a) => (
                        <div key={a.server} className="break-all">
                          {mark(a.match)} <span className="text-slate-500">{a.server}:</span>{" "}
                          <span className="font-mono">{a.error ? a.error : a.values.join(" | ") || t("dns.check.nothing")}</span>
                        </div>
                      ))}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </Card>
  );
}

/** DNSSEC: sign the zone, show the DS records for the registrar (ADM-DNS-05, USR-DNS-05). */
function DNSSECCard({ zone }: { zone: Zone }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["dnssec", zone.id];
  const q = useQuery({
    queryKey: key, retry: false,
    queryFn: () => unwrap(api.GET("/dns/zones/{id}/dnssec", { params: { path: { id: zone.id } } })),
    refetchInterval: (s) => (s.state.data?.enabled && s.state.data.keys.length === 0 ? 2000 : false),
  });
  const set = useMutation({
    mutationFn: (enabled: boolean) => unwrap(api.PUT("/dns/zones/{id}/dnssec", { params: { path: { id: zone.id } }, body: { enabled } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: key }),
  });
  const d = q.data;
  return (
    <Card className="space-y-3">
      <CardTitle id="dnssec" className="scroll-mt-24">DNSSEC</CardTitle>
      <p className="text-sm text-slate-500">{t("dns.dnssec.help")}</p>
      <ErrorAlert error={q.error ?? set.error} />
      {d && (
        <>
          <div className="flex flex-wrap items-center gap-3 text-sm">
            <span className={d.enabled ? "font-medium text-emerald-700 dark:text-emerald-400" : "text-slate-500"}>{t(d.enabled ? "dns.dnssec.on" : "dns.dnssec.off")}</span>
            <Button variant={d.enabled ? "ghost" : "secondary"} disabled={set.isPending}
              onClick={() => { if (!d.enabled || window.confirm(t("dns.dnssec.confirmOff"))) set.mutate(!d.enabled); }}>
              {t(d.enabled ? "dns.dnssec.disable" : "dns.dnssec.enable")}
            </Button>
          </div>
          {d.enabled && d.keys.length === 0 && <p className="text-xs text-slate-500">{t("dns.dnssec.signing")}</p>}
          {d.keys.flatMap((k) => k.ds).length > 0 && (
            <div className="space-y-1">
              <p className="text-xs font-medium">{t("dns.dnssec.ds")}</p>
              {d.keys.flatMap((k) => k.ds).map((ds) => <p key={ds} className="break-all rounded-xl bg-slate-100 p-2 font-mono text-[11px] dark:bg-slate-800">{ds}</p>)}
              <p className="text-xs text-slate-500">{t("dns.dnssec.dsHelp")}</p>
            </div>
          )}
        </>
      )}
    </Card>
  );
}
