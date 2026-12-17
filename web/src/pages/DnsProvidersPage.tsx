import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDateTime } from "../lib/format";

type Provider = components["schemas"]["DNSProvider"];
type Status = components["schemas"]["ZoneProviderStatus"];

const selectClass = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** External DNS providers, and which zones are kept at them as well (ADM-DNS-08, ADR-0107). */
export function DnsProvidersPage() {
  const { t } = useTranslation();
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("dnsProviders.title")}</h1>
      <p className="text-sm text-slate-500">{t("dnsProviders.intro")}</p>
      <ProvidersCard />
      <ZoneCard />
    </div>
  );
}

function ProvidersCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["dns-providers"], queryFn: () => unwrap(api.GET("/server/dns-providers")), retry: false });
  const [f, setF] = useState({ name: "", kind: "cloudflare" as "cloudflare" | "route53", api_token: "", account_id: "" });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["dns-providers"] });
  const create = useMutation({
    mutationFn: () => unwrap(api.POST("/server/dns-providers", { body: { name: f.name, kind: f.kind, api_token: f.api_token, account_id: f.account_id } })),
    onSuccess: () => { setF({ name: "", kind: f.kind, api_token: "", account_id: "" }); refresh(); },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  return (
    <Card className="space-y-3">
      <CardTitle id="providers" className="scroll-mt-24">{t("dnsProviders.providers")}</CardTitle>
      {q.data.items.length === 0 && <p className="text-sm text-slate-500">{t("dnsProviders.none")}</p>}
      <ul className="space-y-2">{q.data.items.map((p) => <ProviderRow key={p.id} p={p} onChange={refresh} />)}</ul>
      <form className="grid gap-3 sm:grid-cols-3" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
        <Field id="dp-kind" label={t("dnsProviders.kind")}>
          <select id="dp-kind" className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={f.kind} onChange={(e) => setF({ ...f, kind: e.target.value as "cloudflare" | "route53" })}>
            <option value="cloudflare">Cloudflare</option>
            <option value="route53">Amazon Route 53</option>
          </select>
        </Field>
        <Field id="dp-name" label={t("dnsProviders.name")}><Input id="dp-name" value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} placeholder="Cloudflare" /></Field>
        <Field id="dp-token" label={t("dnsProviders.token")}><Input id="dp-token" type="password" autoComplete="off" value={f.api_token} onChange={(e) => setF({ ...f, api_token: e.target.value })} /></Field>
        <Field id="dp-acct" label={t("dnsProviders.account")}><Input id="dp-acct" autoComplete="off" value={f.account_id} onChange={(e) => setF({ ...f, account_id: e.target.value })} /></Field>
        <p className="text-xs text-slate-500 sm:col-span-3">{f.kind === "route53" ? t("dnsProviders.tokenHelpRoute53") : t("dnsProviders.tokenHelp")}</p>
        <div className="sm:col-span-3"><Button type="submit" disabled={create.isPending || !f.name || !f.api_token}>{t("dnsProviders.add")}</Button></div>
      </form>
      <ErrorAlert error={create.error} />
    </Card>
  );
}

function ProviderRow({ p, onChange }: { p: Provider; onChange: () => void }) {
  const { t } = useTranslation();
  const [token, setToken] = useState("");
  const path = { params: { path: { id: p.id } } };
  const test = useMutation({ mutationFn: () => unwrap(api.POST("/server/dns-providers/{id}/test", { ...path, body: { api_token: token } })) });
  const save = useMutation({ mutationFn: () => unwrap(api.PUT("/server/dns-providers/{id}", { ...path, body: { api_token: token } })), onSuccess: () => { setToken(""); onChange(); } });
  const del = useMutation({ mutationFn: () => unwrap(api.DELETE("/server/dns-providers/{id}", path)), onSuccess: onChange });
  return (
    <li className="space-y-2 rounded-xl border border-slate-200 p-3 dark:border-slate-800">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{p.name}</span>
        <span className="rounded-full bg-slate-200 px-2 py-0.5 text-xs dark:bg-slate-800">{p.kind}</span>
        <span className="text-xs text-slate-500">{t("dnsProviders.zones", { n: p.zones })}</span>
        <span className="ml-auto flex gap-2">
          <Button variant="secondary" disabled={test.isPending} onClick={() => test.mutate()}>{t("dnsProviders.test")}</Button>
          <Button variant="danger" disabled={del.isPending || p.zones > 0} onClick={() => window.confirm(t("dnsProviders.confirmDelete", { name: p.name })) && del.mutate()}>{t("common.delete")}</Button>
        </span>
      </div>
      <div className="flex flex-wrap gap-2">
        <Input aria-label={t("dnsProviders.newToken")} type="password" autoComplete="off" className="w-64" value={token} placeholder={t("dnsProviders.newToken")} onChange={(e) => setToken(e.target.value)} />
        <Button variant="ghost" disabled={!token || save.isPending} onClick={() => save.mutate()}>{t("dnsProviders.saveToken")}</Button>
      </div>
      {test.data && <Alert kind={test.data.ok ? "success" : "error"}><strong>{t(`dnsProviders.state.${test.data.state}`)}</strong> {test.data.detail}</Alert>}
      <ErrorAlert error={test.error ?? save.error ?? del.error} />
    </li>
  );
}

function ZoneCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const providers = useQuery({ queryKey: ["dns-providers"], queryFn: () => unwrap(api.GET("/server/dns-providers")), retry: false });
  const zones = useQuery({ queryKey: ["dns-zones-all"], queryFn: () => unwrap(api.GET("/dns/zones", { params: { query: {} } })), retry: false });
  const [zoneId, setZoneId] = useState("");
  const [providerId, setProviderId] = useState("");
  const [cleanup, setCleanup] = useState(false);
  const path = { params: { path: { id: zoneId } } };
  const status = useQuery({
    queryKey: ["dns-zone-provider", zoneId], enabled: !!zoneId, retry: false, refetchInterval: 10_000,
    queryFn: () => unwrap(api.GET("/server/dns-zone-provider/{id}", path)),
  });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["dns-zone-provider", zoneId] }).then(() => qc.invalidateQueries({ queryKey: ["dns-providers"] }));
  const assign = useMutation({ mutationFn: () => unwrap(api.PUT("/server/dns-zone-provider/{id}", { ...path, body: { provider_id: providerId } })), onSuccess: refresh });
  const sync = useMutation({ mutationFn: () => unwrap(api.POST("/server/dns-zone-provider/{id}/sync", path)), onSuccess: refresh });
  const detach = useMutation({
    mutationFn: () => unwrap(api.DELETE("/server/dns-zone-provider/{id}", { params: { path: { id: zoneId }, query: { cleanup } } })),
    onSuccess: refresh,
  });
  if (providers.isPending || zones.isPending) return <Spinner />;
  if (!providers.data || !zones.data) return <ErrorAlert error={providers.error ?? zones.error} />;
  if (providers.data.items.length === 0) return null;
  const st = status.data;
  return (
    <Card className="space-y-3">
      <CardTitle id="zones" className="scroll-mt-24">{t("dnsProviders.zoneTitle")}</CardTitle>
      <p className="text-sm text-slate-500">{t("dnsProviders.zoneHelp")}</p>
      <select aria-label={t("dnsProviders.zone")} className={selectClass} value={zoneId} onChange={(e) => setZoneId(e.target.value)}>
        <option value="">{t("dnsProviders.pickZone")}</option>
        {zones.data.items.map((z) => <option key={z.id} value={z.id}>{z.display_name || z.name}</option>)}
      </select>
      {zoneId && st && <ZoneStatus st={st} />}
      {zoneId && st && !st.assigned && (
        <div className="flex flex-wrap gap-2">
          <select aria-label={t("dnsProviders.provider")} className={selectClass} value={providerId} onChange={(e) => setProviderId(e.target.value)}>
            <option value="">{t("dnsProviders.pickProvider")}</option>
            {providers.data.items.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
          <Button disabled={!providerId || assign.isPending} onClick={() => assign.mutate()}>{t("dnsProviders.keepThere")}</Button>
        </div>
      )}
      {zoneId && st?.assigned && (
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="secondary" disabled={sync.isPending} onClick={() => sync.mutate()}>{t("dnsProviders.syncNow")}</Button>
          <label className="flex items-center gap-1 text-sm"><input type="checkbox" checked={cleanup} onChange={(e) => setCleanup(e.target.checked)} />{t("dnsProviders.cleanup")}</label>
          <Button variant="danger" disabled={detach.isPending} onClick={() => window.confirm(t("dnsProviders.confirmDetach")) && detach.mutate()}>{t("dnsProviders.takeOff")}</Button>
        </div>
      )}
      <ErrorAlert error={assign.error ?? sync.error ?? detach.error ?? status.error} />
    </Card>
  );
}

function ZoneStatus({ st }: { st: Status }) {
  const { t } = useTranslation();
  if (!st.assigned) return <p className="text-sm text-slate-500">{t("dnsProviders.notThere")}</p>;
  return (
    <div className="space-y-1 text-sm">
      <p>{t("dnsProviders.keptAt", { name: st.provider ?? "" })}{st.last_at ? ` · ${t("dnsProviders.lastSync", { when: fmtDateTime(st.last_at) })}` : ` · ${t("dnsProviders.notSynced")}`}</p>
      {st.last_at && !st.last_error && <p className="text-xs text-slate-500">{t("dnsProviders.counts", { records: st.records, extra: st.extra, skipped: st.skipped })}</p>}
      {st.last_error && <Alert kind="error">{st.last_error}</Alert>}
      {st.name_servers.length > 0 && <p className="text-xs text-slate-500">{t("dnsProviders.nameServers")}: <span className="font-mono">{st.name_servers.join(", ")}</span></p>}
    </div>
  );
}
