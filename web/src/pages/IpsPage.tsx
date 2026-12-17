import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

function useServerIPs(enabled = true) {
  return useQuery({ queryKey: ["server-ips"], queryFn: () => unwrap(api.GET("/server/ips")), enabled, retry: false });
}

/** The server's IP addresses: main, extra (shared or dedicated) and unused (ADM-IP-01..03). */
export function IpsPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useServerIPs();
  const isAdmin = useMe().data?.role === "admin";
  const resellers = useQuery({ queryKey: ["resellers"], queryFn: () => unwrap(api.GET("/resellers")), enabled: isAdmin, retry: false });
  const delegate = useMutation({
    mutationFn: ({ id, reseller }: { id: string; reseller: string }) => unwrap(api.PUT("/server/ips/{id}/reseller", { params: { path: { id } }, body: { reseller_id: reseller } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["server-ips"] }),
  });
  const isReseller = useMe().data?.role === "reseller";
  // The shared address of each family now; choosing one changes that family only.
  const mainId = (family: number) => q.data?.items.find((ip) => ip.main && ip.family === family)?.id ?? "";
  const setMain = useMutation({
    mutationFn: ({ family, id }: { family: number; id: string }) =>
      unwrap(api.PUT("/server/ips/main", { body: { ipv4: family === 4 ? id : mainId(4), ipv6: family === 6 ? id : mainId(6) } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["server-ips"] }),
  });
  const [form, setForm] = useState({ address: "", public: "", note: "" });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["server-ips"] });
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/server/ips", { body: form })),
    onSuccess: () => { setForm({ address: "", public: "", note: "" }); refresh(); },
  });
  const remove = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/server/ips/{id}", { params: { path: { id } } })), onSuccess: refresh });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const o = q.data;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("ips.title")}</h1>
      <Card>
        <CardTitle>{t("ips.main")}</CardTitle>
        <p className="text-sm">{[o.main.ipv4, o.main.ipv6].filter(Boolean).join(", ") || "—"}</p>
        <p className="mt-1 text-sm text-slate-500">{t("ips.mainHelp", { count: o.main.accounts })}</p>
      </Card>
      <Card className="overflow-x-auto p-0">
        <div className="px-4 pt-4"><CardTitle>{t("ips.extra")}</CardTitle></div>
        <table className="w-full text-left text-sm">
          <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
            <tr>{["ips.address", "ips.public", "ips.usedBy", ...(isAdmin ? ["ips.reseller"] : []), "ips.note", ""].map((k, i) => <th key={i} className="px-4 py-2 font-medium">{k && t(k)}</th>)}</tr>
          </thead>
          <tbody>
            {o.items.map((ip) => (
              <tr key={ip.id} className="border-t border-slate-100 dark:border-slate-800">
                <td className="px-4 py-2 font-mono">
                  {ip.address}
                  {!ip.on_server && <span className="ml-2 rounded-full bg-red-100 px-1.5 text-xs text-red-800 dark:bg-red-900 dark:text-red-200">{t("ips.missing")}</span>}
                  {ip.main && <span className="ml-2 rounded-full bg-green-100 px-1.5 text-xs text-green-800 dark:bg-green-900 dark:text-green-200">{t("ips.sharedBadge")}</span>}
                </td>
                <td className="px-4 py-2 font-mono">{ip.public || "—"}</td>
                <td className="px-4 py-2">
                  {ip.account
                    ? <Link to="/accounts/$accountId" params={{ accountId: ip.account.id }} className="text-blue-600 hover:underline dark:text-blue-400">{ip.account.username}</Link>
                    : <span className="text-slate-500">{t("ips.free")}</span>}
                </td>
                {isAdmin && (
                  <td className="px-4 py-2">
                    <select aria-label={t("ips.reseller")} className={selectClass} value={ip.reseller?.id ?? ""} disabled={delegate.isPending}
                      onChange={(e) => delegate.mutate({ id: ip.id, reseller: e.target.value })}>
                      <option value="">{t("ips.notDelegated")}</option>
                      {(resellers.data?.items ?? []).map((r) => <option key={r.id} value={r.id}>{r.username}</option>)}
                    </select>
                  </td>
                )}
                <td className="px-4 py-2">{ip.note}</td>
                <td className="px-4 py-2 text-right">
                  {isReseller && ip.main && <Button variant="ghost" disabled={setMain.isPending} onClick={() => setMain.mutate({ family: ip.family, id: "" })}>{t("ips.stopShared")}</Button>}
                  {isReseller && !ip.main && !ip.account && <Button variant="ghost" disabled={setMain.isPending} onClick={() => window.confirm(t("ips.confirmShared", { ip: ip.address })) && setMain.mutate({ family: ip.family, id: ip.id })}>{t("ips.makeShared")}</Button>}
                  {isAdmin && !ip.account && !ip.main && <Button variant="ghost" disabled={remove.isPending} onClick={() => window.confirm(t("ips.confirmRemove", { ip: ip.address })) && remove.mutate(ip.id)}>{t("common.delete")}</Button>}
                </td>
              </tr>
            ))}
            {o.items.length === 0 && <tr><td colSpan={6} className="px-4 py-6 text-center text-slate-500">{t(isAdmin ? "ips.none" : "ips.noneDelegated")}</td></tr>}
          </tbody>
        </table>
        {(delegate.error || setMain.error) && <div className="px-4 pb-2"><ErrorAlert error={delegate.error ?? setMain.error} /></div>}
        {!isAdmin && <p className="px-4 pb-4 text-sm text-slate-500">{t("ips.resellerHelp")} {t("ips.sharedHelp")}</p>}
        {isAdmin && <form onSubmit={(e) => { e.preventDefault(); add.mutate(); }} className="space-y-3 border-t border-slate-100 p-4 dark:border-slate-800">
          <p className="text-sm text-slate-500">{t("ips.addHelp")}</p>
          <div className="flex flex-wrap items-end gap-2">
            <Field id="ip-address" label={t("ips.address")}>
              {o.unused.length > 0 ? (
                <select id="ip-address" required value={form.address} onChange={(e) => setForm({ ...form, address: e.target.value })} className={selectClass}>
                  <option value="">{t("ips.choose")}</option>
                  {o.unused.map((a) => <option key={a} value={a}>{a}</option>)}
                </select>
              ) : (
                <Input id="ip-address" required value={form.address} onChange={(e) => setForm({ ...form, address: e.target.value })} placeholder="203.0.113.7" />
              )}
            </Field>
            <Field id="ip-public" label={t("ips.publicNat")}><Input id="ip-public" value={form.public} onChange={(e) => setForm({ ...form, public: e.target.value })} /></Field>
            <Field id="ip-note" label={t("ips.note")}><Input id="ip-note" maxLength={200} value={form.note} onChange={(e) => setForm({ ...form, note: e.target.value })} /></Field>
            <Button type="submit" disabled={add.isPending}>{t("ips.add")}</Button>
          </div>
          <ErrorAlert error={add.error ?? remove.error} />
        </form>}
      </Card>
    </div>
  );
}

/** An account's dedicated addresses, on its page (ADM-IP-02, ADM-IP-03). */
export function AccountIPsCard({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const me = useMe();
  const isAdmin = me.data?.role === "admin" || me.data?.role === "reseller";
  const qc = useQueryClient();
  const q = useServerIPs(isAdmin);
  const mine = (family: number) => q.data?.items.find((ip) => ip.family === family && ip.account?.id === accountId)?.id ?? "";
  const [sel, setSel] = useState({ ipv4: "", ipv6: "" });
  useEffect(() => { if (q.data) setSel({ ipv4: mine(4), ipv6: mine(6) }); }, [q.data]); // eslint-disable-line react-hooks/exhaustive-deps
  const [jobId, setJobId] = useState<string>();
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/accounts/{id}/ips", { params: { path: { id: accountId } }, body: sel })),
    onSuccess: (r) => { setJobId(r.job_id); void qc.invalidateQueries({ queryKey: ["server-ips"] }); },
  });
  if (!isAdmin || !q.data) return null;
  const o = q.data;
  const choices = (family: number) => o.items.filter((ip) => ip.family === family && (!ip.account || ip.account.id === accountId));
  if (choices(4).length === 0 && choices(6).length === 0 && !mine(4) && !mine(6)) return null;
  return (
    <Card>
      <CardTitle>{t("ips.dedicated")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("ips.dedicatedHelp")}</p>
      <JobNotice jobId={jobId} onDone={() => setJobId(undefined)} />
      <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="flex max-w-2xl flex-wrap items-end gap-2">
        {([[4, "ipv4", o.main.ipv4], [6, "ipv6", o.main.ipv6]] as const).filter(([family]) => choices(family).length > 0).map(([family, key, main]) => (
          <Field key={key} id={`acc-${key}`} label={t(`ips.${key}`)}>
            <select id={`acc-${key}`} value={sel[key]} onChange={(e) => setSel({ ...sel, [key]: e.target.value })} className={selectClass}>
              <option value="">{t("ips.shared", { ip: main || "—" })}</option>
              {choices(family).map((ip) => <option key={ip.id} value={ip.id}>{ip.public ? `${ip.public} (${ip.address})` : ip.address}</option>)}
            </select>
          </Field>
        ))}
        <Button type="submit" variant="secondary" disabled={save.isPending}>{t("common.save")}</Button>
      </form>
      <ErrorAlert error={save.error} />
      {save.isSuccess && <Alert kind="success">{t("ips.saved", { count: save.data.records_moved })}</Alert>}
    </Card>
  );
}
