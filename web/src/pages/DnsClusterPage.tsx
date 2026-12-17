import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

type Secondary = components["schemas"]["DNSSecondary"];

/** The DNS cluster: secondary servers that pull this server's zones (ADM-DNS-06, ADR-0108). */
export function DnsClusterPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["dns-cluster"], queryFn: () => unwrap(api.GET("/server/dns-cluster")), retry: false });
  const [f, setF] = useState({ name: "", address: "", ns_name: "" });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["dns-cluster"] });
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/server/dns-cluster", { body: f })),
    onSuccess: () => { setF({ name: "", address: "", ns_name: "" }); refresh(); },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const primary = q.data.primary_ips.join(", ");
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("dnsCluster.title")}</h1>
      <p className="text-sm text-slate-500">{t("dnsCluster.intro")}</p>
      {add.data?.queued ? <Alert kind="info">{t("dnsCluster.queued", { n: add.data.queued })}</Alert> : null}
      <Card className="space-y-3">
        <CardTitle id="secondaries" className="scroll-mt-24">{t("dnsCluster.secondaries")}</CardTitle>
        {q.data.items.length === 0 && <p className="text-sm text-slate-500">{t("dnsCluster.none")}</p>}
        <ul className="space-y-2">{q.data.items.map((s) => <Row key={s.id} s={s} onChange={refresh} />)}</ul>
        {q.data.items.length < q.data.max && (
          <form className="grid gap-3 sm:grid-cols-3" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
            <Field id="dc-name" label={t("dnsCluster.name")}><Input id="dc-name" value={f.name} placeholder="ns3 Frankfurt" onChange={(e) => setF({ ...f, name: e.target.value })} /></Field>
            <Field id="dc-addr" label={t("dnsCluster.address")}><Input id="dc-addr" value={f.address} placeholder="198.51.100.7" onChange={(e) => setF({ ...f, address: e.target.value })} /></Field>
            <Field id="dc-ns" label={t("dnsCluster.nsName")}><Input id="dc-ns" value={f.ns_name} placeholder="ns3.example.net" onChange={(e) => setF({ ...f, ns_name: e.target.value })} /></Field>
            <div className="sm:col-span-3"><Button type="submit" disabled={add.isPending || !f.name || !f.address}>{t("dnsCluster.add")}</Button></div>
          </form>
        )}
        <ErrorAlert error={add.error} />
      </Card>
      <Card className="space-y-2">
        <CardTitle>{t("dnsCluster.howTitle")}</CardTitle>
        <p className="text-sm text-slate-500">{t("dnsCluster.how", { ips: primary })}</p>
        <pre className="overflow-x-auto rounded-xl bg-slate-100 p-3 text-xs dark:bg-slate-900">{`# PowerDNS secondary (pdns.conf: secondary=yes), for each zone:
pdnsutil create-secondary-zone example.com ${q.data.primary_ips[0] ?? "<this server>"}

# BIND secondary:
zone "example.com" { type secondary; primaries { ${q.data.primary_ips[0] ?? "<this server>"}; }; file "example.com.db"; };`}</pre>
      </Card>
    </div>
  );
}

const stateClass: Record<string, string> = {
  behind: "text-amber-700 dark:text-amber-300",
  missing: "text-red-700 dark:text-red-300",
  unreachable: "text-red-700 dark:text-red-300",
};

function Row({ s, onChange }: { s: Secondary; onChange: () => void }) {
  const { t } = useTranslation();
  const p = { params: { path: { id: s.id } } };
  const toggle = useMutation({ mutationFn: () => unwrap(api.PUT("/server/dns-cluster/{id}", { ...p, body: { enabled: !s.enabled } })), onSuccess: onChange });
  const del = useMutation({ mutationFn: () => unwrap(api.DELETE("/server/dns-cluster/{id}", p)), onSuccess: onChange });
  const check = useMutation({ mutationFn: () => unwrap(api.GET("/server/dns-cluster/{id}/status", p)) });
  const st = check.data;
  return (
    <li className="space-y-2 rounded-xl border border-slate-200 p-3 dark:border-slate-800">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{s.name}</span>
        <span className="font-mono text-sm">{s.address}</span>
        {s.ns_name && <span className="rounded-full bg-slate-200 px-2 py-0.5 font-mono text-xs dark:bg-slate-800">{s.ns_name}</span>}
        <span className={`rounded px-2 py-0.5 text-xs ${s.enabled ? "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-200" : "bg-slate-200 text-slate-700 dark:bg-slate-800 dark:text-slate-300"}`}>{s.enabled ? t("dnsCluster.on") : t("dnsCluster.off")}</span>
        <span className="ml-auto flex gap-2">
          <Button variant="secondary" disabled={check.isPending} onClick={() => check.mutate()}>{check.isPending ? t("dnsCluster.checking") : t("dnsCluster.check")}</Button>
          <Button variant="ghost" disabled={toggle.isPending} onClick={() => toggle.mutate()}>{s.enabled ? t("dnsCluster.switchOff") : t("dnsCluster.switchOn")}</Button>
          <Button variant="danger" disabled={del.isPending} onClick={() => window.confirm(t("dnsCluster.confirmDelete", { name: s.name })) && del.mutate()}>{t("common.delete")}</Button>
        </span>
      </div>
      <ErrorAlert error={toggle.error ?? del.error ?? check.error} />
      {st && (
        <div className="space-y-1 text-sm">
          <p>{t("dnsCluster.summary", { zones: st.zones, ok: st.in_sync, behind: st.behind, missing: st.missing, unreachable: st.unreachable })}</p>
          {st.items.length > 0 && (
            <ul className="text-xs">
              {st.items.map((i) => (
                <li key={i.zone}><span className="font-mono">{i.zone}</span> · <span className={stateClass[i.state]}>{t(`dnsCluster.state.${i.state}`)}</span>{i.detail ? ` · ${i.detail}` : ""}{i.state === "behind" ? ` (${i.secondary_serial} / ${i.primary_serial})` : ""}</li>
              ))}
            </ul>
          )}
          {st.truncated && <p className="text-xs text-slate-500">{t("dnsCluster.truncated")}</p>}
        </div>
      )}
    </li>
  );
}
