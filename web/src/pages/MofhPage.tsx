import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDateTime } from "../lib/format";

type Test = components["schemas"]["MofhTestResult"];
type Account = components["schemas"]["MofhAccount"];

/** The connection to a MyOwnFreeHost reseller account, and the accounts made through it (ADR-0104). */
export function MofhPage() {
  const { t } = useTranslation();
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("mofh.title")}</h1>
      <p className="text-sm text-slate-500">{t("mofh.intro")}</p>
      <ConnectionCard />
      <AccountsCard />
    </div>
  );
}

function ConnectionCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["mofh"], queryFn: () => unwrap(api.GET("/mofh")), retry: false });
  const [user, setUser] = useState("");
  const [pass, setPass] = useState("");
  const [insecure, setInsecure] = useState<boolean | undefined>();
  const [result, setResult] = useState<Test>();
  const body = () => ({ api_user: user, api_password: pass, insecure_tls: insecure ?? q.data?.insecure_tls ?? false });
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/mofh", { body: body() })),
    onSuccess: () => { setPass(""); setUser(""); void qc.invalidateQueries({ queryKey: ["mofh"] }); },
  });
  const test = useMutation({ mutationFn: () => unwrap(api.POST("/mofh/test", { body: body() })), onSuccess: setResult });
  const forget = useMutation({
    mutationFn: () => unwrap(api.DELETE("/mofh")),
    onSuccess: () => { setResult(undefined); void qc.invalidateQueries({ queryKey: ["mofh"] }); },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const c = q.data;
  return (
    <Card className="space-y-3">
      <CardTitle id="connection" className="scroll-mt-24">{t("mofh.connection")}</CardTitle>
      <p className="text-sm text-slate-500">{t("mofh.help")}</p>
      {c.configured && <Alert kind="info">{t("mofh.saved", { hint: c.user_hint ?? "", when: c.saved_at ? fmtDateTime(c.saved_at) : "" })}</Alert>}
      <div className="grid gap-3 sm:grid-cols-2">
        <Field id="mofh-user" label={t("mofh.apiUser")}>
          <Input id="mofh-user" autoComplete="off" value={user} placeholder={c.configured ? t("mofh.keep") : ""} onChange={(e) => setUser(e.target.value)} />
        </Field>
        <Field id="mofh-pass" label={t("mofh.apiPassword")}>
          <Input id="mofh-pass" type="password" autoComplete="new-password" value={pass} placeholder={c.configured ? t("mofh.keep") : ""} onChange={(e) => setPass(e.target.value)} />
        </Field>
      </div>
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={insecure ?? c.insecure_tls} onChange={(e) => setInsecure(e.target.checked)} />
        {t("mofh.insecure")}
      </label>
      {(insecure ?? c.insecure_tls) && <Alert kind="error">{t("mofh.insecureWarn")}</Alert>}
      <p className="text-xs text-slate-500">{t("mofh.ipHint")}</p>
      <ErrorAlert error={save.error ?? test.error ?? forget.error} />
      <div className="flex flex-wrap gap-2">
        <Button variant="secondary" disabled={test.isPending || (!c.configured && (!user || !pass))} onClick={() => test.mutate()}>{t("mofh.test")}</Button>
        <Button disabled={save.isPending || (!c.configured && (!user || !pass)) || (!user && !pass && insecure === undefined)} onClick={() => save.mutate()}>{t("common.save")}</Button>
        {c.configured && <Button variant="ghost" disabled={forget.isPending} onClick={() => forget.mutate()}>{t("mofh.forget")}</Button>}
      </div>
      {result && <TestResult r={result} />}
    </Card>
  );
}

function TestResult({ r }: { r: Test }) {
  const { t } = useTranslation();
  return (
    <div className="space-y-1">
      <Alert kind={r.ok ? "success" : "error"}>
        <strong>{t(`mofh.state.${r.state}`)}</strong> {r.detail}
        {r.seen_ip && <> {t("mofh.seenIp", { ip: r.seen_ip })}</>}
      </Alert>
      <p className="text-xs text-slate-500">
        {r.version ? t("mofh.version", { v: r.version }) : ""}
        {r.login_checked ? ` · ${t("mofh.plans", { n: r.packages.length })}: ${r.packages.join(", ")}` : ` · ${t("mofh.loginNotChecked")}`}
      </p>
    </div>
  );
}

function AccountsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const conn = useQuery({ queryKey: ["mofh"], queryFn: () => unwrap(api.GET("/mofh")), retry: false });
  const list = useQuery({ queryKey: ["mofh-accounts"], queryFn: () => unwrap(api.GET("/mofh/accounts")), retry: false });
  const [f, setF] = useState({ username: "", password: "", email: "", domain: "", plan: "" });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["mofh-accounts"] });
  const create = useMutation({
    mutationFn: () => unwrap(api.POST("/mofh/accounts", { body: f })),
    onSuccess: () => { setF({ username: "", password: "", email: "", domain: "", plan: "" }); refresh(); },
  });
  if (!conn.data?.configured) return null;
  const set = (k: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement>) => setF({ ...f, [k]: e.target.value });
  return (
    <Card className="space-y-3">
      <CardTitle id="accounts" className="scroll-mt-24">{t("mofh.accounts")}</CardTitle>
      <p className="text-sm text-slate-500">{t("mofh.accountsHelp")}</p>
      {list.data?.items.length === 0 && <p className="text-sm text-slate-500">{t("mofh.none")}</p>}
      <ul className="space-y-2">{(list.data?.items ?? []).map((a) => <Row key={a.id} a={a} onChange={refresh} />)}</ul>
      <form className="grid gap-3 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
        <Field id="mofh-u" label={t("mofh.username")}><Input id="mofh-u" value={f.username} onChange={set("username")} /></Field>
        <Field id="mofh-pw" label={t("mofh.password")}><Input id="mofh-pw" type="password" autoComplete="new-password" value={f.password} onChange={set("password")} /></Field>
        <Field id="mofh-e" label={t("mofh.email")}><Input id="mofh-e" type="email" value={f.email} onChange={set("email")} /></Field>
        <Field id="mofh-d" label={t("mofh.domain")}><Input id="mofh-d" value={f.domain} onChange={set("domain")} placeholder="site.example.com" /></Field>
        <Field id="mofh-p" label={t("mofh.plan")}><Input id="mofh-p" value={f.plan} onChange={set("plan")} /></Field>
        <div className="flex items-end"><Button type="submit" disabled={create.isPending || Object.values(f).some((v) => !v)}>{t("mofh.create")}</Button></div>
      </form>
      <ErrorAlert error={create.error} />
    </Card>
  );
}

function Row({ a, onChange }: { a: Account; onChange: () => void }) {
  const { t } = useTranslation();
  const p = { params: { path: { id: a.id } } };
  const [pw, setPw] = useState("");
  const [plan, setPlan] = useState("");
  const suspend = useMutation({
    mutationFn: () => unwrap(api.POST("/mofh/accounts/{id}/suspend", { ...p, body: { reason: window.prompt(t("mofh.reason")) || "" } })),
    onSuccess: onChange,
  });
  const unsuspend = useMutation({ mutationFn: () => unwrap(api.POST("/mofh/accounts/{id}/unsuspend", p)), onSuccess: onChange });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/mofh/accounts/{id}", p)), onSuccess: onChange });
  const password = useMutation({ mutationFn: () => unwrap(api.PUT("/mofh/accounts/{id}/password", { ...p, body: { password: pw } })), onSuccess: () => setPw("") });
  const move = useMutation({ mutationFn: () => unwrap(api.PUT("/mofh/accounts/{id}/plan", { ...p, body: { plan } })), onSuccess: () => { setPlan(""); onChange(); } });
  return (
    <li className="space-y-2 rounded-xl border border-slate-200 p-3 dark:border-slate-800">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-mono text-sm">{a.username}</span>
        {a.vp_username && <span className="font-mono text-xs text-slate-500">{a.vp_username}</span>}
        <span className="text-sm">{a.domain}</span>
        <span className="rounded-full bg-slate-200 px-2 py-0.5 text-xs dark:bg-slate-800">{a.plan}</span>
        <span className={`rounded px-2 py-0.5 text-xs ${a.status === "active" ? "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-200" : "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200"}`}>{t(`mofh.status.${a.status}`)}</span>
        <span className="ml-auto flex gap-2">
          {a.status === "active"
            ? <Button variant="secondary" disabled={suspend.isPending} onClick={() => suspend.mutate()}>{t("mofh.suspend")}</Button>
            : <><Button variant="secondary" disabled={unsuspend.isPending} onClick={() => unsuspend.mutate()}>{t("mofh.unsuspend")}</Button>
              <Button variant="danger" disabled={remove.isPending} onClick={() => window.confirm(t("mofh.confirmRemove", { name: a.username })) && remove.mutate()}>{t("mofh.remove")}</Button></>}
        </span>
      </div>
      <div className="flex flex-wrap gap-2">
        <Input aria-label={t("mofh.newPassword")} type="password" autoComplete="new-password" className="w-48" value={pw} placeholder={t("mofh.newPassword")} onChange={(e) => setPw(e.target.value)} />
        <Button variant="ghost" disabled={!pw || password.isPending} onClick={() => password.mutate()}>{t("mofh.changePassword")}</Button>
        <Input aria-label={t("mofh.newPlan")} className="w-40" value={plan} placeholder={t("mofh.newPlan")} onChange={(e) => setPlan(e.target.value)} />
        <Button variant="ghost" disabled={!plan || move.isPending} onClick={() => move.mutate()}>{t("mofh.changePlan")}</Button>
      </div>
      <ErrorAlert error={suspend.error ?? unsuspend.error ?? remove.error ?? password.error ?? move.error} />
      <p className="text-xs text-slate-500">{t("mofh.madeOn", { when: fmtDateTime(a.created_at) })}</p>
    </li>
  );
}
