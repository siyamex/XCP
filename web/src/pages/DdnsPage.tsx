import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDateTime } from "../lib/format";

type Host = components["schemas"]["DDNSHost"];
type Created = components["schemas"]["DDNSCreated"];

const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Dynamic DNS (USR-DNS-06, ADR-0070): names that a router or script keeps pointed at its own address. */
export function DdnsPage() {
  const { t } = useTranslation();
  const me = useMe();
  if (me.isPending) return <Spinner />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("ddns.title")}</h1>
      {me.data?.account_id ? <DdnsPanel accountId={me.data.account_id} /> : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

function DdnsPanel({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["ddns", accountId];
  const path = { params: { path: { id: accountId } } };
  const q = useQuery({ queryKey: key, retry: false, queryFn: () => unwrap(api.GET("/accounts/{id}/ddns", path)) });
  const zones = useQuery({ queryKey: ["ddns-zones", accountId], queryFn: () => unwrap(api.GET("/dns/zones", { params: { query: { account_id: accountId } } })) });
  // The token of a host just made or renewed: shown once, until the page is left.
  const [fresh, setFresh] = useState<Created>();
  const [zoneId, setZoneId] = useState("");
  const [name, setName] = useState("");
  const refresh = () => void qc.invalidateQueries({ queryKey: key });
  const create = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/ddns", { ...path, body: { zone_id: zoneId || zones.data?.items[0]?.id || "", name: name.trim().toLowerCase() } })),
    onSuccess: (h) => { setFresh(h); setName(""); refresh(); },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const zoneList = zones.data?.items ?? [];
  return (
    <>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("ddns.intro")}</p>
      {fresh && <Token host={fresh} onClose={() => setFresh(undefined)} />}
      <Card className="space-y-3">
        <CardTitle id="add" className="scroll-mt-24">{t("ddns.add")}</CardTitle>
        <form className="flex flex-wrap items-end gap-3" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
          <Field id="dd-name" label={t("ddns.name")}>
            <Input id="dd-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="home" autoComplete="off" required />
          </Field>
          <Field id="dd-zone" label={t("ddns.zone")}>
            <select id="dd-zone" className={selectClass} value={zoneId || zoneList[0]?.id || ""} onChange={(e) => setZoneId(e.target.value)}>
              {zoneList.map((z) => <option key={z.id} value={z.id}>{z.name}</option>)}
            </select>
          </Field>
          <Button type="submit" disabled={create.isPending || zoneList.length === 0}>{t("ddns.addButton")}</Button>
        </form>
        <p className="text-xs text-slate-500">{t("ddns.addHint")}</p>
        <ErrorAlert error={create.error} />
      </Card>
      <Card className="space-y-3">
        <CardTitle id="hosts" className="scroll-mt-24">{t("ddns.hosts")}</CardTitle>
        {q.data.items.length === 0 && <p className="text-sm text-slate-500">{t("ddns.none")}</p>}
        <div className="divide-y divide-slate-200 dark:divide-slate-800">
          {q.data.items.map((h) => <HostRow key={h.id} h={h} onFresh={setFresh} onDone={refresh} />)}
        </div>
      </Card>
    </>
  );
}

function HostRow({ h, onFresh, onDone }: { h: Host; onFresh: (c: Created) => void; onDone: () => void }) {
  const { t } = useTranslation();
  const change = useMutation({
    mutationFn: (body: { enabled?: boolean }) => unwrap(api.PUT("/ddns/{id}", { params: { path: { id: h.id } }, body })),
    onSuccess: onDone,
  });
  const renew = useMutation({
    mutationFn: () => unwrap(api.POST("/ddns/{id}/token", { params: { path: { id: h.id } } })),
    onSuccess: (c) => { onFresh(c); onDone(); },
  });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/ddns/{id}", { params: { path: { id: h.id } } })), onSuccess: onDone });
  const busy = change.isPending || renew.isPending || remove.isPending;
  const [showHistory, setShowHistory] = useState(false);
  return (
    <div className="space-y-2 py-3">
      <div className="flex flex-wrap items-center gap-3">
        <span className="font-mono text-sm font-semibold">{h.fqdn}</span>
        <span className={`rounded px-2 py-0.5 text-xs font-semibold ${h.enabled ? "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-300" : "bg-slate-200 text-slate-700 dark:bg-slate-700 dark:text-slate-200"}`}>
          {h.enabled ? t("ddns.on") : t("ddns.off")}
        </span>
      </div>
      <p className="text-sm text-slate-600 dark:text-slate-400">
        {h.ip4 || h.ip6
          ? t("ddns.points", { addresses: [h.ip4, h.ip6].filter(Boolean).join(", "), at: h.last_update_at ? fmtDateTime(h.last_update_at) : "", from: h.last_source })
          : t("ddns.notYet")}
      </p>
      <div className="flex flex-wrap gap-2">
        <Button variant="secondary" disabled={busy} onClick={() => window.confirm(t("ddns.confirmRenew", { name: h.fqdn })) && renew.mutate()}>{t("ddns.newToken")}</Button>
        <Button variant="secondary" disabled={busy} onClick={() => change.mutate({ enabled: !h.enabled })}>{h.enabled ? t("ddns.switchOff") : t("ddns.switchOn")}</Button>
        <Button variant="ghost" onClick={() => setShowHistory(!showHistory)} aria-expanded={showHistory}>{t("ddns.history")}</Button>
        <Button variant="ghost" disabled={busy} onClick={() => window.confirm(t("ddns.confirmRemove", { name: h.fqdn })) && remove.mutate()}>{t("ddns.remove")}</Button>
      </div>
      {showHistory && <History id={h.id} />}
      <ErrorAlert error={change.error ?? renew.error ?? remove.error} />
    </div>
  );
}

/** The newest 50 address changes of a host (ADR-0239). */
function History({ id }: { id: string }) {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["ddns-history", id], queryFn: () => unwrap(api.GET("/ddns/{id}/history", { params: { path: { id } } })) });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  if (q.data.items.length === 0) return <p className="text-sm text-slate-500">{t("ddns.historyNone")}</p>;
  return (
    <ul className="space-y-1 text-sm">
      {q.data.items.map((u, i) => (
        <li key={i} className="font-mono text-xs">
          {t("ddns.historyRow", { at: fmtDateTime(u.at), addresses: [u.ip4, u.ip6].filter(Boolean).join(", "), from: u.source })}
        </li>
      ))}
    </ul>
  );
}

/** A host's token, once, with the lines to put in a router or a script. */
function Token({ host, onClose }: { host: Created; onClose: () => void }) {
  const { t } = useTranslation();
  const origin = window.location.origin;
  const url = `${origin}/api/v1/ddns/update`;
  const lines = [
    `# ${t("ddns.exCurl")}`,
    `curl -fsS -H "Authorization: Bearer ${host.token}" ${url}`,
    "",
    `# ${t("ddns.exRouter")}`,
    `${url.replace("://", `://${host.name === "@" ? "host" : host.name}:${host.token}@`)}`,
    "",
    `# ${t("ddns.exDyndns")}`,
    `${t("ddns.exServer")}: ${window.location.host}  ${t("ddns.exHostname")}: ${host.fqdn}  ${t("ddns.exPassword")}: ${host.token}`,
    "",
    `# ${t("ddns.exCron")}`,
    `*/5 * * * * curl -fsS -H "Authorization: Bearer ${host.token}" ${url} >/dev/null`,
  ];
  return (
    <Alert kind="success">
      <div className="space-y-2">
        <p className="font-semibold">{t("ddns.tokenFor", { name: host.fqdn })}</p>
        <p className="break-all font-mono text-sm">{host.token}</p>
        <p className="text-sm">{t("ddns.tokenOnce")}</p>
        <pre className="overflow-x-auto rounded-xl bg-slate-950 p-3 font-mono text-xs text-slate-100">{lines.join("\n")}</pre>
        <p className="text-xs">{t("ddns.tokenHow")}</p>
        <Button variant="secondary" onClick={onClose}>{t("ddns.done")}</Button>
      </div>
    </Alert>
  );
}
