import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "./ErrorAlert";
import { Alert, Button, Card, CardTitle, Input, Spinner } from "./ui";

type Report = components["schemas"]["ZoneNameservers"]["report"];

/** The address every name server needs, and whether the internet has it already. */
export function NameserverAddresses({ report, ipv4, ipv6 }: { report: Report; ipv4: string; ipv6: string }) {
  const { t } = useTranslation();
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-left text-sm">
        <thead className="text-slate-500"><tr>{["name", "address", "status"].map((k) => <th key={k} className="py-1 pr-4 font-medium">{t(`customNs.${k}`)}</th>)}</tr></thead>
        <tbody>
          {report.map((c) => (
            <tr key={c.name} className="border-t border-slate-100 align-top dark:border-slate-800">
              <td className="py-2 pr-4 font-mono">{c.name}</td>
              <td className="py-2 pr-4 font-mono">{ipv4 || ipv6}</td>
              <td className={c.ok ? "py-2 text-green-700 dark:text-green-400" : "py-2 text-amber-700 dark:text-amber-400"}>
                {c.ok ? t("customNs.works") : c.addresses.length ? t("customNs.elsewhere", { addresses: c.addresses.join(", ") }) : t("customNs.missing")}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function Steps() {
  const { t } = useTranslation();
  return (
    <ol className="list-decimal space-y-1 pl-5 text-sm">
      <li>{t("customNs.step1")}</li>
      <li>{t("customNs.step1b")}</li>
      <li>{t("customNs.step2")}</li>
    </ol>
  );
}

/** A domain's own name servers: ns1 and ns2 of itself (ADR-0263). */
export function ZoneNameserversCard({ zoneId, onChanged }: { zoneId: string; onChanged: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["zone-nameservers", zoneId];
  const q = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/dns/zones/{id}/nameservers", { params: { path: { id: zoneId } } })), retry: false });
  const save = useMutation({
    mutationFn: (own: boolean) => unwrap(api.PUT("/dns/zones/{id}/nameservers", { params: { path: { id: zoneId } }, body: { own } })),
    onSuccess: (d) => { qc.setQueryData(key, d); onChanged(d); },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const d = q.data;
  const inUse = d.nameservers.join() === d.own_names.join();
  return (
    <Card className="space-y-4">
      <CardTitle>{t("customNs.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("customNs.help", { names: d.own_names.join(", ") })}</p>
      <p className="text-sm">{t("customNs.now")} <span className="font-mono">{d.nameservers.join(", ")}</span></p>
      <ErrorAlert error={save.error} />
      {inUse && <>
        <NameserverAddresses report={d.report} ipv4={d.ipv4} ipv6={d.ipv6} />
        {!d.report.every((c) => c.ok) && <Steps />}
      </>}
      <div className="flex flex-wrap gap-2">
        {!inUse && <Button disabled={save.isPending} onClick={() => save.mutate(true)}>{t("customNs.create", { names: d.own_names.join(", ") })}</Button>}
        {d.own && <Button variant="secondary" disabled={save.isPending} onClick={() => window.confirm(t("customNs.confirmOff")) && save.mutate(false)}>{t("customNs.off")}</Button>}
        {inUse && <Button variant="ghost" disabled={q.isFetching} onClick={() => void q.refetch()}>{t("customNs.check")}</Button>}
      </div>
    </Card>
  );
}

/** A reseller's name servers for all their customers' domains (RSL-DNS-02). */
export function ResellerNameserversCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["reseller-nameservers"];
  const q = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/reseller/nameservers")), retry: false });
  const [names, setNames] = useState<string[]>();
  useEffect(() => {
    if (q.data && !names) setNames(q.data.nameservers.length ? q.data.nameservers : ["", ""]);
  }, [q.data, names]);
  const save = useMutation({
    mutationFn: (nameservers: string[]) => unwrap(api.PUT("/reseller/nameservers", { body: { nameservers } })),
    onSuccess: (d) => { qc.setQueryData(key, d); setNames(d.nameservers.length ? d.nameservers : ["", ""]); },
  });
  if (q.isPending || !names) return q.error ? <ErrorAlert error={q.error} /> : <Spinner />;
  const d = q.data!;
  return (
    <Card className="space-y-4">
      <CardTitle id="nameservers" className="scroll-mt-24">{t("customNs.resellerTitle")}</CardTitle>
      <p className="text-sm text-slate-500">{t("customNs.resellerHelp")}</p>
      {d.nameservers.length === 0 && <Alert kind="info">{d.server.length ? t("customNs.resellerNone", { names: d.server.join(", ") }) : t("customNs.resellerNoneOwn")}</Alert>}
      <form onSubmit={(e) => { e.preventDefault(); save.mutate(names.filter((n) => n.trim())); }} className="space-y-4">
        <div className="grid gap-3 md:grid-cols-2">
          {names.map((n, i) => (
            <Input key={i} aria-label={`NS ${i + 1}`} placeholder={`ns${i + 1}.example.com`} value={n} onChange={(e) => setNames(names.map((x, j) => (j === i ? e.target.value : x)))} />
          ))}
        </div>
        <ErrorAlert error={save.error} />
        {save.isSuccess && <Alert kind="success">{t("dns.settings.saved", { count: save.data.zones_queued })}</Alert>}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
          <Button type="button" variant="ghost" disabled={names.length >= 13} onClick={() => setNames([...names, ""])}>{t("dns.settings.addNameserver")}</Button>
          {d.nameservers.length > 0 && <Button type="button" variant="ghost" disabled={q.isFetching} onClick={() => void q.refetch()}>{t("customNs.check")}</Button>}
        </div>
      </form>
      {d.nameservers.length > 0 && <>
        <NameserverAddresses report={d.report} ipv4={d.ipv4} ipv6={d.ipv6} />
        {!d.report.every((c) => c.ok) && <Steps />}
      </>}
    </Card>
  );
}
