import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, setCsrfToken, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDate } from "../lib/format";
import { generatePassword } from "../lib/hosting";
import { AccountBilling, ItemsCard } from "./BillingAdmin";
import { money } from "./BillingPage";
import { CustomerMetaCard } from "./CustomersCards";
import { usePackages } from "./PackagesPage";

type Account = components["schemas"]["Account"];
const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Opens the customer's own panel (RSL-ACC-05). The server wants a recent password; it is asked for only then. */
export function LoginAs({ account }: { account: Account }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [ask, setAsk] = useState(false);
  const [password, setPassword] = useState("");
  const enter = useMutation({
    mutationFn: async (pw: string) => {
      if (pw) await unwrap(api.POST("/me/reauth", { body: { password: pw } }));
      return unwrap(api.POST("/accounts/{id}/impersonate", { params: { path: { id: account.id } } }));
    },
    onSuccess: (r) => {
      setCsrfToken(r.csrf_token);
      qc.clear();
      window.location.assign("/");
    },
    onError: (e) => { if (e instanceof ApiError && e.code === "reauth_required") setAsk(true); },
  });
  const wantsPassword = enter.error instanceof ApiError && enter.error.code === "reauth_required";
  return (
    <span className="inline-block text-left">
      {ask ? (
        <form onSubmit={(e) => { e.preventDefault(); enter.mutate(password); }} className="flex items-center gap-2">
          <Input autoFocus type="password" required autoComplete="current-password" className="w-44" aria-label={t("accounts.yourPassword")} placeholder={t("accounts.yourPassword")} value={password} onChange={(e) => setPassword(e.target.value)} />
          <Button type="submit" disabled={enter.isPending}>{t("accounts.logIn")}</Button>
        </form>
      ) : (
        <Button variant="secondary" disabled={enter.isPending || account.status !== "active"} onClick={() => window.confirm(t("accounts.impersonateHelp", { name: account.username })) && enter.mutate("")}>{t("accounts.logIn")}</Button>
      )}
      {!wantsPassword && <ErrorAlert error={enter.error} />}
    </span>
  );
}

/** What is done most to an account, below its row in the list (as in WHM's List Accounts); the rest is on its page. */
export function QuickActions({ account: a }: { account: Account }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const packages = usePackages();
  const [pkg, setPkg] = useState(a.package_id);
  const [password, setPassword] = useState("");
  const [saved, setSaved] = useState("");
  const [jobId, setJobId] = useState<string>();
  const path = { params: { path: { id: a.id } } };
  const refresh = () => void qc.invalidateQueries({ queryKey: ["accounts"] });
  const started = (r: Account) => { setJobId(r.job_id); refresh(); };
  const change = useMutation({ mutationFn: () => unwrap(api.PUT("/accounts/{id}", { ...path, body: { package_id: pkg, email: a.email, php_version: a.php_version } })), onSuccess: started });
  const setPw = useMutation({ mutationFn: () => unwrap(api.POST("/accounts/{id}/password", { ...path, body: { password, must_change: false } })), onSuccess: () => { setSaved(password); setPassword(""); } });
  const suspend = useMutation({ mutationFn: () => unwrap(api.POST("/accounts/{id}/suspend", { ...path, body: { reason: "" } })), onSuccess: started });
  const unsuspend = useMutation({ mutationFn: () => unwrap(api.POST("/accounts/{id}/unsuspend", path)), onSuccess: started });
  return (
    <div className="space-y-3">
      <JobNotice jobId={jobId} onDone={refresh} />
      <ErrorAlert error={change.error ?? setPw.error ?? suspend.error ?? unsuspend.error} />
      {saved && <Alert kind="success">{t("accounts.passwordNow")} <code className="select-all">{saved}</code></Alert>}
      <div className="flex flex-wrap items-end gap-x-6 gap-y-3">
        <form className="flex items-end gap-2" onSubmit={(e) => { e.preventDefault(); change.mutate(); }}>
          <Field id={`qa-pkg-${a.id}`} label={t("accounts.package")}>
            <select id={`qa-pkg-${a.id}`} className={selectClass} value={pkg} onChange={(e) => setPkg(e.target.value)}>
              {!packages.data?.items.some((p) => p.id === a.package_id) && <option value={a.package_id}>{a.package_name}</option>}
              {packages.data?.items.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>
          </Field>
          <Button type="submit" variant="secondary" disabled={pkg === a.package_id || change.isPending}>{t("accounts.changeShort")}</Button>
        </form>
        <form className="flex items-end gap-2" onSubmit={(e) => { e.preventDefault(); setPw.mutate(); }}>
          <Field id={`qa-pw-${a.id}`} label={t("accounts.newPassword")}>
            <Input id={`qa-pw-${a.id}`} required minLength={10} autoComplete="new-password" className="w-56" value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          <Button type="button" variant="ghost" onClick={() => setPassword(generatePassword())}>{t("accounts.generate")}</Button>
          <Button type="submit" variant="secondary" disabled={!password || setPw.isPending}>{t("accounts.changeShort")}</Button>
        </form>
        {a.status === "suspended"
          ? <Button variant="secondary" disabled={unsuspend.isPending} onClick={() => unsuspend.mutate()}>{t("accounts.unsuspend")}</Button>
          : <Button variant="secondary" disabled={a.status !== "active" || suspend.isPending} onClick={() => window.confirm(t("accounts.suspendConfirm", { name: a.primary_domain })) && suspend.mutate()}>{t("accounts.suspend")}</Button>}
        <span className="flex gap-4 py-2 text-sm">
          <Link to="/accounts/$accountId" params={{ accountId: a.id }} className="font-medium text-brand hover:underline">{t("accounts.openAll")}</Link>
          <Link to="/accounts/$accountId" params={{ accountId: a.id }} hash="danger" className="font-medium text-red-700 hover:underline dark:text-red-400">{t("accounts.terminate")}</Link>
        </span>
      </div>
    </div>
  );
}

/** What the client pays and owns, on the account's page, so one page has everything about one client (as WHMCS's client profile). */
export function ClientBilling({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const reseller = useMe().data?.role === "reseller"; // credit, add-ons and domains are the admins' store's
  const subs = useQuery({ queryKey: ["billing-subs"], queryFn: () => unwrap(api.GET("/billing/subscriptions")), retry: false });
  const regs = useQuery({ queryKey: ["billing-domain-registrations"], queryFn: () => unwrap(api.GET("/billing/domain-registrations")), retry: false, enabled: !reseller });
  if (subs.isPending) return <Spinner />;
  if (!subs.data) return <ErrorAlert error={subs.error} />;
  const sub = subs.data.items.find((s) => s.account_id === accountId);
  const domains = regs.data?.items.filter((d) => d.account_id === accountId) ?? [];
  return (
    <>
      <Card>
        <CardTitle>{t("client.pays")}</CardTitle>
        {sub ? (
          <dl className="grid gap-3 text-sm sm:grid-cols-4">
            {[["billing.package", sub.package], ["client.price", `${money(sub.amount_minor, sub.currency)} · ${t(`billing.cycles.${sub.cycle}`)}`], ["billing.paidUntil", fmtDate(sub.paid_until)], ["billing.status", t(`billing.subStates.${sub.state}`)]].map(([k, v]) => (
              <div key={k}><dt className="text-slate-500">{t(k!)}</dt><dd className="font-medium">{v}</dd></div>
            ))}
          </dl>
        ) : <p className="text-sm text-slate-500">{t("client.noSub")}</p>}
      </Card>
      {domains.length > 0 && (
        <Card>
          <CardTitle>{t("client.domains")}</CardTitle>
          <ul className="divide-y divide-slate-100 text-sm dark:divide-slate-800">
            {domains.map((d) => <li key={d.domain} className="flex justify-between gap-3 py-2"><span className="font-medium">{d.domain}</span><span className="text-slate-500">{t("client.ends", { date: fmtDate(d.expires_at) })}</span></li>)}
          </ul>
          <Link to="/billing" hash="domains" className="text-sm font-medium text-brand hover:underline">{t("client.manageDomains")}</Link>
        </Card>
      )}
      {sub && <><CustomerMetaCard sub={sub} />{reseller ? <ItemsCard accountId={accountId} currency={sub.currency} /> : <AccountBilling accountId={accountId} currency={sub.currency} />}</>}
    </>
  );
}
