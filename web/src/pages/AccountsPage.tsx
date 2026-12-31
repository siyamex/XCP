import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { Fragment, useEffect, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { useAccountPointing } from "../components/PointDomain";
import { Tabs } from "../components/Tabs";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { ClientBilling, LoginAs, QuickActions } from "./AccountActions";
import { ZoneList } from "./DnsPage";
import { DomainsPanel, domainAnchors } from "./DomainsPage";
import { usePackages } from "./PackagesPage";
import { AccountIPsCard } from "./IpsPage";
import { AccountSSL } from "./SslPage";
import { BulkAccountsBar } from "./BulkAccountsBar";
import { UsageHistoryCard } from "./UsageHistoryCard";
import { AccountIncludeCard } from "./CustomDirectives";
import { fmtDate, fmtDateTime } from "../lib/format";
import { cleanDomain, generatePassword, suggestUsername } from "../lib/hosting";

type Account = components["schemas"]["Account"];
type Status = Account["status"];

const statusStyle: Record<Status, string> = {
  creating: "bg-blue-100 text-blue-800 dark:bg-blue-950 dark:text-blue-200",
  active: "bg-green-100 text-green-800 dark:bg-green-950 dark:text-green-200",
  suspended: "bg-amber-100 text-amber-800 dark:bg-amber-950 dark:text-amber-200",
  terminating: "bg-slate-200 text-slate-700 dark:bg-slate-800 dark:text-slate-300",
  error: "bg-red-100 text-red-800 dark:bg-red-950 dark:text-red-200",
};

export function StatusBadge({ status }: { status: Status }) {
  const { t } = useTranslation();
  return <span className={cn("rounded-full px-2 py-0.5 text-xs font-medium", statusStyle[status])}>{t(`accounts.statuses.${status}`)}</span>;
}

export function AccountsPage() {
  const { t } = useTranslation();
  const [search, setSearch] = useState("");
  const [status, setStatus] = useState("");
  const [tag, setTag] = useState("");
  const role = useMe().data?.role;
  const isAdmin = role === "admin";
  const canPick = isAdmin || role === "reseller";
  const [openId, setOpenId] = useState("");
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const toggle = (id: string) => setPicked((s) => { const n = new Set(s); if (n.has(id)) n.delete(id); else n.add(id); return n; });
  const list = useQuery({
    queryKey: ["accounts", search, status, tag],
    queryFn: () => unwrap(api.GET("/accounts", { params: { query: { search: search || undefined, status: (status || undefined) as Status | undefined, tag: tag || undefined } } })),
    refetchInterval: (q) => (q.state.data?.items.some((a) => a.status === "creating" || a.status === "terminating") ? 2000 : false),
  });

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between gap-4">
        <h1 className="text-2xl font-bold">{t("accounts.title")}</h1>
        <Link to="/accounts/new"><Button>{t("accounts.new")}</Button></Link>
      </div>
      <div className="flex flex-wrap gap-2">
        <Input className="max-w-xs" placeholder={t("accounts.search")} value={search} onChange={(e) => setSearch(e.target.value)} />
        <select value={status} onChange={(e) => setStatus(e.target.value)} aria-label={t("accounts.status")}
          className="rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900">
          <option value="">{t("accounts.allStatuses")}</option>
          {(Object.keys(statusStyle) as Status[]).map((s) => <option key={s} value={s}>{t(`accounts.statuses.${s}`)}</option>)}
        </select>
        {tag && <Button type="button" variant="secondary" onClick={() => setTag("")}>{t("accounts.note.tagFilter", { tag })} ×</Button>}
      </div>
      <ErrorAlert error={list.error} />
      {canPick && picked.size > 0 && <BulkAccountsBar ids={[...picked]} onDone={() => setPicked(new Set())} />}
      {isAdmin && picked.size > 0 && <MoveBar ids={[...picked]} onDone={() => setPicked(new Set())} />}
      {list.isPending ? <Spinner /> : (
        <Card className="overflow-x-auto p-0">
          <table className="w-full text-left text-sm">
            <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
              <tr>{canPick && (
                <th className="w-8 px-4 py-3">
                  <input type="checkbox" aria-label={t("accounts.move.all")} checked={!!list.data?.items.length && list.data.items.every((a) => picked.has(a.id))}
                    onChange={(e) => setPicked(e.target.checked ? new Set(list.data?.items.map((a) => a.id)) : new Set())} />
                </th>)}{["accounts.domainColumn", "accounts.package", "accounts.status", "accounts.created", ""].map((k) => (
                <th key={k} className="px-4 py-3 font-medium">{k && t(k)}</th>))}</tr>
            </thead>
            <tbody>
              {list.data?.items.map((a) => (
                <Fragment key={a.id}>
                <tr className="border-t border-slate-100 align-top dark:border-slate-800">
                  {canPick && <td className="px-4 py-3"><input type="checkbox" aria-label={a.username} checked={picked.has(a.id)} onChange={() => toggle(a.id)} /></td>}
                  <td className="px-4 py-3">
                    <Link to="/accounts/$accountId" params={{ accountId: a.id }} className="font-medium text-brand hover:underline">{a.primary_domain}</Link>
                    <span className="ml-2 text-xs text-slate-500">{a.username}</span>
                    {a.tags?.map((g) => (
                      <button key={g} type="button" onClick={() => setTag(g)}
                        className="ml-2 rounded-full bg-slate-100 px-2 py-0.5 text-xs text-slate-600 hover:bg-slate-200 dark:bg-slate-800 dark:text-slate-300">{g}</button>
                    ))}
                  </td>
                  <td className="px-4 py-3">{a.package_name}</td>
                  <td className="px-4 py-3"><StatusBadge status={a.status} />{a.demo && <span className="ml-2 rounded-full bg-amber-100 px-1.5 py-0.5 text-xs text-amber-800 dark:bg-amber-950 dark:text-amber-200">{t("accounts.demoBadge")}</span>}</td>
                  <td className="px-4 py-3">{fmtDate(a.created_at)}</td>
                  <td className="whitespace-nowrap px-4 py-2 text-right">
                    {canPick && (a.status === "active" || a.status === "suspended") && <>
                      {a.status === "active" && <LoginAs account={a} />}{" "}
                      <Button variant="ghost" aria-expanded={openId === a.id} onClick={() => setOpenId(openId === a.id ? "" : a.id)}>{t(openId === a.id ? "accounts.closeRow" : "accounts.manageRow")}</Button>
                    </>}
                  </td>
                </tr>
                {openId === a.id && <tr><td colSpan={canPick ? 6 : 5} className="bg-slate-50 px-4 py-4 dark:bg-slate-900/40"><QuickActions account={a} /></td></tr>}
                </Fragment>
              ))}
              {list.data?.items.length === 0 && (
                <tr><td colSpan={canPick ? 6 : 5} className="px-4 py-6 text-center text-slate-500">{t("accounts.empty")}</td></tr>
              )}
            </tbody>
          </table>
        </Card>
      )}
    </div>
  );
}

/** Gives the picked accounts to a reseller or the admins (ADM-ACC-08). */
function MoveBar({ ids, onDone }: { ids: string[]; onDone: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [owner, setOwner] = useState("");
  const [pkg, setPkg] = useState("");
  const resellers = useQuery({ queryKey: ["resellers"], queryFn: () => unwrap(api.GET("/resellers")) });
  const pkgs = useQuery({
    queryKey: ["packages", "of", owner],
    queryFn: () => unwrap(api.GET("/packages", { params: { query: { owner: owner || undefined } } })),
  });
  useEffect(() => { setPkg(pkgs.data?.items[0]?.id ?? ""); }, [pkgs.data]);
  const move = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/move", { body: { account_ids: ids, owner_id: owner, package_id: pkg } })),
    onSuccess: (r) => { void qc.invalidateQueries({ queryKey: ["accounts"] }); if (r.items.every((x) => !x.error)) onDone(); },
  });
  const failed = move.data?.items.filter((x) => x.error) ?? [];
  const sel = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
  return (
    <Card className="space-y-3">
      <form onSubmit={(e) => { e.preventDefault(); move.mutate(); }} className="flex flex-wrap items-end gap-2">
        <span className="py-2 text-sm font-medium">{t("accounts.move.picked", { count: ids.length })}</span>
        <label className="text-sm">{t("accounts.move.to")}{" "}
          <select className={sel} value={owner} onChange={(e) => setOwner(e.target.value)}>
            <option value="">{t("accounts.move.admins")}</option>
            {resellers.data?.items.map((r) => <option key={r.id} value={r.id}>{r.username}</option>)}
          </select>
        </label>
        <label className="text-sm">{t("accounts.package")}{" "}
          <select className={sel} value={pkg} onChange={(e) => setPkg(e.target.value)} required>
            {pkgs.data?.items.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
        </label>
        <Button type="submit" disabled={move.isPending || !pkg}>{t("accounts.move.go")}</Button>
        <Button type="button" variant="ghost" onClick={onDone}>{t("common.cancel")}</Button>
      </form>
      {pkgs.data && pkgs.data.items.length === 0 && <p className="text-sm text-amber-700 dark:text-amber-400">{t("accounts.move.noPackages")}</p>}
      <ErrorAlert error={move.error ?? resellers.error ?? pkgs.error} />
      {move.data && (failed.length === 0
        ? <Alert kind="success">{t("accounts.move.done", { count: move.data.items.length })}</Alert>
        : <Alert>{t("accounts.move.someFailed")}<ul className="mt-1 list-disc pl-5">{failed.map((x) => <li key={x.id}>{x.username || x.id}: {x.error}</li>)}</ul></Alert>)}
    </Card>
  );
}

function usePHPVersions() {
  return useQuery({ queryKey: ["php-versions"], queryFn: () => unwrap(api.GET("/server/php-versions")), staleTime: 300_000 });
}

function PHPSelect({ id, value, onChange }: { id: string; value: string; onChange: (v: string) => void }) {
  const { t } = useTranslation();
  const php = usePHPVersions().data;
  const versions = php?.items ?? [];
  return (
    <select id={id} value={value} onChange={(e) => onChange(e.target.value)} className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900">
      <option value="">{t("accounts.phpDefault", { version: php?.default || "?" })}</option>
      {versions.map((v) => <option key={v} value={v}>PHP {v}</option>)}
    </select>
  );
}

export function AccountCreatePage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const packages = usePackages();
  const [form, setForm] = useState({ domain: "", package_id: "", email: "", php_version: "", node_id: "" });
  const [username, setUsername] = useState<string>(); // undefined: the one suggested from the domain
  const [password, setPassword] = useState(generatePassword);
  const isAdmin = useMe().data?.role === "admin";
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: () => unwrap(api.GET("/server/nodes")), retry: false, enabled: isAdmin }); // only an admin gets the list
  const set = (k: keyof typeof form) => (e: { target: { value: string } }) => setForm({ ...form, [k]: e.target.value });
  const name = username ?? suggestUsername(form.domain);
  const pkg = form.package_id || (packages.data?.items[0]?.id ?? "");
  const create = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts", { body: { ...form, domain: cleanDomain(form.domain), package_id: pkg, username: name, password, email: form.email || undefined, node_id: form.node_id || undefined } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["accounts"] }),
  });

  if (create.data) return <AccountMade account={create.data} password={password} onAnother={() => { create.reset(); setForm({ ...form, domain: "", email: "" }); setUsername(undefined); setPassword(generatePassword()); }} />;
  return (
    <form onSubmit={(e: FormEvent) => { e.preventDefault(); create.mutate(); }} className="space-y-6">
      <div className="flex items-center justify-between">
        <h1 className="text-2xl font-bold">{t("accounts.new")}</h1>
        <Link to="/accounts"><Button type="button" variant="secondary">{t("common.back")}</Button></Link>
      </div>
      <ErrorAlert error={create.error} />
      {packages.data?.items.length === 0 && <Alert>{t("accounts.noPackage")} <Link to="/packages/$packageId" params={{ packageId: "new" }} className="font-medium underline">{t("packages.new")}</Link></Alert>}
      <Card className="grid gap-4 md:grid-cols-2">
        <Field id="domain" label={t("accounts.domain")}>
          <Input id="domain" required autoFocus autoCapitalize="none" spellCheck={false} placeholder="example.com" value={form.domain} onChange={set("domain")} />
          <p className="text-xs text-slate-500">{t("accounts.domainHint")}</p>
        </Field>
        <Field id="package" label={t("accounts.package")}>
          <select id="package" required value={pkg} onChange={set("package_id")}
            className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900">
            {packages.data?.items.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
        </Field>
        <Field id="username" label={t("accounts.username")}>
          <Input id="username" required maxLength={16} pattern="[a-z][a-z0-9]{0,15}" autoComplete="off" value={name} onChange={(e) => setUsername(e.target.value)} />
          <p className="text-xs text-slate-500">{t("accounts.usernameHint")}</p>
        </Field>
        <Field id="password" label={t("accounts.password")}>
          <div className="flex gap-2">
            <Input id="password" required minLength={10} autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />
            <Button type="button" variant="secondary" onClick={() => setPassword(generatePassword())}>{t("accounts.generate")}</Button>
          </div>
        </Field>
        <Field id="email" label={t("accounts.email")}>
          <Input id="email" type="email" value={form.email} onChange={set("email")} />
        </Field>
      </Card>
      <details className="rounded-2xl border border-slate-200 px-5 py-4 dark:border-slate-800">
        <summary className="cursor-pointer text-sm font-medium">{t("common.moreOptions")}</summary>
        <div className="mt-4 grid gap-4 md:grid-cols-2">
          <Field id="php" label={t("accounts.phpVersion")}>
            <PHPSelect id="php" value={form.php_version} onChange={(v) => setForm({ ...form, php_version: v })} />
          </Field>
          {nodes.data && nodes.data.items.length > 0 && (
            <Field id="node" label={t("accounts.node")}>
              <select id="node" value={form.node_id} onChange={set("node_id")}
                className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900">
                <option value="">{t("accounts.nodeThis")}</option>
                {nodes.data.items.map((n) => <option key={n.id} value={n.id} disabled={n.status !== "online"}>{n.name}{n.status !== "online" ? ` (${t(`nodes.status.${n.status}`)})` : ""}</option>)}
              </select>
              <p className="text-xs text-slate-500">{t("accounts.nodeHint")}</p>
            </Field>
          )}
        </div>
      </details>
      <Button type="submit" disabled={create.isPending || !pkg}>{t("accounts.createGo")}</Button>
    </form>
  );
}

/** The new account's sign-in details, to hand to the client: the password is not shown again. */
function AccountMade({ account: a, password, onAnother }: { account: Account; password: string; onAnother: () => void }) {
  const { t } = useTranslation();
  const [ready, setReady] = useState(!a.job_id);
  const [copied, setCopied] = useState(false);
  const pointing = useAccountPointing(ready ? a.id : undefined, a.primary_domain);
  const rows: [string, string][] = [["accounts.made.address", window.location.origin], ["accounts.username", a.username], ["accounts.made.password", password], ["accounts.domain", a.primary_domain]];
  if (pointing?.nameservers.length) rows.push(["accounts.made.nameservers", pointing.nameservers.join(", ")]);
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("accounts.made.title", { domain: a.primary_domain })}</h1>
      <JobNotice jobId={a.job_id} onDone={() => setReady(true)} />
      <Card className="max-w-2xl space-y-4">
        <p className="text-sm text-slate-500">{t("accounts.made.help")}</p>
        <dl className="grid gap-2 text-sm sm:grid-cols-[auto_1fr] sm:gap-x-6">
          {rows.map(([k, v]) => <Fragment key={k}><dt className="text-slate-500">{t(k)}</dt><dd className="select-all break-all font-mono">{v}</dd></Fragment>)}
        </dl>
        <Button type="button" variant="secondary" onClick={() => void navigator.clipboard.writeText(rows.map(([k, v]) => `${t(k)}: ${v}`).join("\n")).then(() => setCopied(true))}>{t(copied ? "accounts.made.copied" : "accounts.made.copy")}</Button>
      </Card>
      <div className="flex flex-wrap gap-2">
        <Link to="/accounts/$accountId" params={{ accountId: a.id }}><Button>{t("accounts.made.open")}</Button></Link>
        <Button variant="secondary" onClick={onAnother}>{t("accounts.made.another")}</Button>
      </div>
    </div>
  );
}

export function AccountDetailPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const { accountId = "" } = useParams({ strict: false }) as { accountId?: string };
  const initialJob = new URLSearchParams(window.location.search).get("job") ?? undefined;
  const [jobId, setJobId] = useState<string | undefined>(initialJob);
  const me = useMe().data;
  const isAdminHere = me?.role === "admin";
  const staff = me?.staff_areas; // a staff login sees billing only with that area
  const account = useQuery({
    queryKey: ["accounts", accountId],
    queryFn: () => unwrap(api.GET("/accounts/{id}", { params: { path: { id: accountId } } })),
    retry: false,
  });
  const packages = usePackages();
  const [packageId, setPackageId] = useState("");
  const [email, setEmail] = useState("");
  const [php, setPhp] = useState("");
  const [reason, setReason] = useState("");
  const [password, setPassword] = useState("");
  const [mustChange, setMustChange] = useState(true);
  const [confirm, setConfirm] = useState("");

  useEffect(() => {
    if (account.data) {
      setPackageId(account.data.package_id);
      setEmail(account.data.email);
      setPhp(account.data.php_version);
    }
  }, [account.data]);

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["accounts"] });
  };
  const started = (a: Account) => {
    setJobId(a.job_id);
    refresh();
  };
  const path = { params: { path: { id: accountId } } };
  const update = useMutation({ mutationFn: () => unwrap(api.PUT("/accounts/{id}", { ...path, body: { package_id: packageId, email, php_version: php } })), onSuccess: started });
  const suspend = useMutation({ mutationFn: () => unwrap(api.POST("/accounts/{id}/suspend", { ...path, body: { reason } })), onSuccess: started });
  const unsuspend = useMutation({ mutationFn: () => unwrap(api.POST("/accounts/{id}/unsuspend", path)), onSuccess: started });
  const setPw = useMutation({ mutationFn: () => unwrap(api.POST("/accounts/{id}/password", { ...path, body: { password, must_change: mustChange } })), onSuccess: () => setPassword("") });
  const demo = useMutation({ mutationFn: (on: boolean) => unwrap(api.PUT("/accounts/{id}/demo", { ...path, body: { demo: on } })), onSuccess: refresh });
  const [newName, setNewName] = useState("");
  const rename = useMutation({ mutationFn: () => unwrap(api.POST("/accounts/{id}/rename", { ...path, body: { username: newName } })), onSuccess: (r) => { setNewName(""); started(r); } });
  const nodeList = useQuery({ queryKey: ["nodes"], queryFn: () => unwrap(api.GET("/server/nodes")), retry: false, enabled: isAdminHere }); // only an admin gets the list
  const [moveTo, setMoveTo] = useState<string | null>(null);
  const move = useMutation({ mutationFn: (to: string) => unwrap(api.POST("/accounts/{id}/node", { ...path, body: { node_id: to } })), onSuccess: (r) => { setMoveTo(null); started(r); } });
  const dbServers = useQuery({ queryKey: ["db-servers"], queryFn: () => unwrap(api.GET("/server/db-servers")), retry: false, enabled: isAdminHere });
  const [dbTo, setDbTo] = useState<string | null>(null);
  const moveDb = useMutation({ mutationFn: (to: string) => unwrap(api.POST("/accounts/{id}/db-server", { ...path, body: { db_server_id: to } })), onSuccess: (r) => { setDbTo(null); started(r); } });
  const terminate = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/terminate", { ...path, body: { confirm } })),
    onSuccess: (a) => { started(a); void navigate({ to: "/accounts" }); },
  });

  if (account.isPending) return <Spinner />;
  if (!account.data) return <ErrorAlert error={account.error} />;
  const a = account.data;
  const live = a.status === "active" || a.status === "suspended";
  const error = update.error ?? suspend.error ?? unsuspend.error ?? setPw.error ?? rename.error ?? move.error ?? moveDb.error ?? demo.error ?? terminate.error;

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between">
        <h1 className="flex flex-wrap items-center gap-3 text-2xl font-bold">{a.primary_domain} <span className="text-base font-normal text-slate-500">{a.username}</span> <StatusBadge status={a.status} /></h1>
        <div className="flex flex-wrap items-start justify-end gap-2">
          <LoginAs account={a} />
          <Link to="/accounts"><Button variant="secondary">{t("common.back")}</Button></Link>
        </div>
      </div>
      <JobNotice jobId={jobId} onDone={refresh} />
      <ErrorAlert error={error} />
      {a.status_detail && <Alert kind={a.status === "error" ? "error" : "info"}>{a.status_detail}</Alert>}

      <Tabs tabs={[
        { id: "overview", label: t("tabs.overview"), content: <>
      <Card>
        <CardTitle>{t("accounts.details")}</CardTitle>
        <dl className="grid gap-3 text-sm sm:grid-cols-2">
          {[["accounts.domain", a.primary_domain], ["accounts.uid", String(a.uid)], ["accounts.package", a.package_name], ["accounts.phpVersion", a.php_version || "default"],
            ["accounts.created", fmtDateTime(a.created_at)], ...(a.node_id ? [["accounts.node", a.node_id]] : [])].map(([k, v]) => (
            <div key={k}><dt className="text-slate-500">{t(k!)}</dt><dd className="font-medium">{v}</dd></div>
          ))}
        </dl>
      </Card>
          <UsageHistoryCard accountId={a.id} />
          <NoteCard id={a.id} onSaved={refresh} />
        </> },
        live && { id: "websites", label: t("tabs.websites"), cards: domainAnchors, content: <DomainsPanel accountId={a.id} readOnly={!isAdminHere} /> },
        live && isAdminHere && { id: "dns", label: t("tabs.dnsSsl"), content: <><ZoneList accountId={a.id} /><AccountSSL accountId={a.id} /><AccountIncludeCard accountId={a.id} /></> },
        live && (!staff || staff.includes("billing")) && { id: "billing", label: t("tabs.clientBilling"), content: <ClientBilling accountId={a.id} /> },
        { id: "manage", label: t("tabs.planLogin"), content: <>
      <Card>
        <CardTitle>{t("accounts.change")}</CardTitle>
        <form onSubmit={(e) => { e.preventDefault(); update.mutate(); }} className="grid gap-4 md:grid-cols-2">
          <Field id="pkg" label={t("accounts.package")}>
            <select id="pkg" value={packageId} onChange={(e) => setPackageId(e.target.value)}
              className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900">
              {packages.data?.items.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>
          </Field>
          <Field id="acc-email" label={t("accounts.email")}>
            <Input id="acc-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} />
          </Field>
          <Field id="acc-php" label={t("accounts.phpVersion")}>
            <PHPSelect id="acc-php" value={php} onChange={setPhp} />
          </Field>
          <div><Button type="submit" disabled={update.isPending}>{t("accounts.saveChanges")}</Button></div>
        </form>
      </Card>
      <Card>
        <CardTitle>{t("accounts.resetPassword")}</CardTitle>
        <form onSubmit={(e) => { e.preventDefault(); setPw.mutate(); }} className="max-w-md space-y-3">
          <Field id="newpw" label={t("accounts.newPassword")}>
            <Input id="newpw" required minLength={10} autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={mustChange} onChange={(e) => setMustChange(e.target.checked)} /> {t("accounts.mustChange")}
          </label>
          {setPw.isSuccess && <Alert kind="success">{t("accounts.passwordSet")}</Alert>}
          <Button type="submit" variant="secondary" disabled={setPw.isPending}>{t("accounts.resetPassword")}</Button>
        </form>
      </Card>
          <SignInCard id={a.id} />
          <AccountIPsCard accountId={a.id} />
          <MailHoldCard id={a.id} />
        </> },
        { id: "danger", label: t("tabs.suspendMove"), content: <>
      <Card>
        <CardTitle>{a.status === "suspended" ? t("accounts.unsuspend") : t("accounts.suspend")}</CardTitle>
        {a.status === "suspended" ? (
          <Button onClick={() => unsuspend.mutate()} disabled={unsuspend.isPending}>{t("accounts.unsuspend")}</Button>
        ) : (
          <form onSubmit={(e) => { e.preventDefault(); suspend.mutate(); }} className="flex max-w-xl flex-wrap items-end gap-2">
            <div className="flex-1">
              <Field id="reason" label={t("accounts.suspendReason")}>
                <Input id="reason" maxLength={500} value={reason} onChange={(e) => setReason(e.target.value)} />
              </Field>
            </div>
            <Button type="submit" variant="secondary" disabled={suspend.isPending || a.status !== "active"}>{t("accounts.suspend")}</Button>
          </form>
        )}
      </Card>
      {(a.status === "active" || a.status === "suspended") && (
        <Card>
          <CardTitle>{t("accounts.rename")}</CardTitle>
          <p className="mb-3 max-w-2xl text-sm text-slate-500">{t("accounts.renameHelp")}</p>
          <form onSubmit={(e) => { e.preventDefault(); if (window.confirm(t("accounts.renameConfirm", { from: a.username, to: newName }))) rename.mutate(); }} className="flex max-w-xl flex-wrap items-end gap-2">
            <div className="flex-1">
              <Field id="rename-to" label={t("accounts.renameTo")}>
                <Input id="rename-to" autoComplete="off" value={newName} onChange={(e) => setNewName(e.target.value)} />
              </Field>
            </div>
            <Button type="submit" variant="secondary" disabled={!newName || newName === a.username || rename.isPending}>{t("accounts.rename")}</Button>
          </form>
        </Card>
      )}
      {(a.status === "active" || a.status === "suspended") && nodeList.data && nodeList.data.items.length > 0 && (
        <Card>
          <CardTitle>{t("accounts.moveServer")}</CardTitle>
          <p className="mb-3 max-w-2xl text-sm text-slate-500">{t("accounts.moveHelp")}</p>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const to = moveTo ?? "";
              const name = to === "" ? t("accounts.nodeThis") : (nodeList.data.items.find((n) => n.id === to)?.name ?? to);
              if (window.confirm(t("accounts.moveConfirm", { name: a.username, to: name }))) move.mutate(to);
            }}
            className="flex max-w-xl flex-wrap items-end gap-2"
          >
            <div className="flex-1">
              <Field id="move-to" label={t("accounts.moveTo")}>
                <select id="move-to" value={moveTo ?? a.node_id ?? ""} onChange={(e) => setMoveTo(e.target.value)}
                  className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900">
                  <option value="">{t("accounts.nodeThis")}</option>
                  {nodeList.data.items.map((n) => <option key={n.id} value={n.id} disabled={n.status !== "online"}>{n.name}{n.status !== "online" ? ` (${t(`nodes.status.${n.status}`)})` : ""}</option>)}
                </select>
              </Field>
            </div>
            <Button type="submit" variant="secondary" disabled={moveTo === null || moveTo === (a.node_id ?? "") || move.isPending}>{t("accounts.moveButton")}</Button>
          </form>
        </Card>
      )}
      {(a.status === "active" || a.status === "suspended") && !a.node_id && dbServers.data && dbServers.data.items.length > 0 && (
        <Card>
          <CardTitle>{t("accounts.moveDb")}</CardTitle>
          <p className="mb-3 max-w-2xl text-sm text-slate-500">{t("accounts.moveDbHelp")}</p>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const to = dbTo ?? "";
              const name = to === "" ? t("accounts.moveDbLocal") : (dbServers.data.items.find((s) => s.id === to)?.name ?? to);
              if (window.confirm(t("accounts.moveDbConfirm", { name: a.username, to: name }))) moveDb.mutate(to);
            }}
            className="flex max-w-xl flex-wrap items-end gap-2"
          >
            <div className="flex-1">
              <Field id="move-db-to" label={t("accounts.moveTo")}>
                <select id="move-db-to" value={dbTo ?? "__"} onChange={(e) => setDbTo(e.target.value)}
                  className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900">
                  <option value="__" disabled>{t("accounts.moveDbChoose")}</option>
                  <option value="">{t("accounts.moveDbLocal")}</option>
                  {dbServers.data.items.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
                </select>
              </Field>
            </div>
            <Button type="submit" variant="secondary" disabled={dbTo === null || moveDb.isPending}>{t("accounts.moveButton")}</Button>
          </form>
        </Card>
      )}
      <Card>
        <CardTitle>{t("accounts.demo")}</CardTitle>
        <p className="mb-3 max-w-2xl text-sm text-slate-500">{t("accounts.demoHelp")}</p>
        <Button variant={a.demo ? "primary" : "secondary"} disabled={demo.isPending} onClick={() => demo.mutate(!a.demo)}>{t(a.demo ? "accounts.demoOff" : "accounts.demoOn")}</Button>
      </Card>
      <Card className="border-red-200 dark:border-red-900">
        <CardTitle>{t("accounts.terminate")}</CardTitle>
        <p className="mb-3 text-sm">{t("accounts.terminateHelp")}</p>
        <form onSubmit={(e) => { e.preventDefault(); terminate.mutate(); }} className="flex max-w-xl flex-wrap items-end gap-2">
          <div className="flex-1">
            <Field id="confirm" label={t("accounts.terminateConfirm", { name: a.username })}>
              <Input id="confirm" autoComplete="off" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
            </Field>
          </div>
          <Button type="submit" variant="danger" disabled={confirm !== a.username || terminate.isPending}>{t("accounts.terminate")}</Button>
        </form>
      </Card>
        </> },
      ]} />
    </div>
  );
}

/** Hold or release the account's outgoing mail (ADM-MAIL-04). */
function MailHoldCard({ id }: { id: string }) {
  const { t } = useTranslation();
  const me = useMe();
  const isAdmin = me.data?.role === "admin";
  const qc = useQueryClient();
  const holds = useQuery({ queryKey: ["mail-holds"], queryFn: () => unwrap(api.GET("/server/mail/holds")), enabled: isAdmin, retry: false });
  const [reason, setReason] = useState("");
  const path = { params: { path: { id } } };
  const done = () => void qc.invalidateQueries({ queryKey: ["mail-holds"] });
  const hold = useMutation({ mutationFn: () => unwrap(api.PUT("/accounts/{id}/mail-hold", { ...path, body: { reason } })), onSuccess: () => { setReason(""); done(); } });
  const release = useMutation({ mutationFn: () => unwrap(api.DELETE("/accounts/{id}/mail-hold", path)), onSuccess: done });
  if (!isAdmin || !holds.data) return null;
  const mine = holds.data.items.find((h) => h.account_id === id);
  return (
    <Card>
      <CardTitle>{t("email.holds.title")}</CardTitle>
      <ErrorAlert error={hold.error ?? release.error} />
      {mine ? (
        <div className="flex flex-wrap items-center gap-3 text-sm">
          <span>{mine.reason}</span>
          <Button variant="secondary" disabled={release.isPending} onClick={() => release.mutate()}>{t("email.holds.release")}</Button>
        </div>
      ) : (
        <form onSubmit={(e) => { e.preventDefault(); hold.mutate(); }} className="flex max-w-xl flex-wrap items-end gap-2">
          <div className="flex-1">
            <Field id="hold-reason" label={t("accounts.suspendReason")}>
              <Input id="hold-reason" maxLength={300} value={reason} onChange={(e) => setReason(e.target.value)} />
            </Field>
          </div>
          <Button type="submit" variant="secondary" disabled={hold.isPending}>{t("email.holds.hold")}</Button>
        </form>
      )}
    </Card>
  );
}

/** The admins' internal note and tags on an account (ADM-ACC-18). */
function NoteCard({ id, onSaved }: { id: string; onSaved: () => void }) {
  const { t } = useTranslation();
  const me = useMe();
  const isAdmin = me.data?.role === "admin";
  const path = { params: { path: { id } } };
  const q = useQuery({ queryKey: ["account-note", id], queryFn: () => unwrap(api.GET("/accounts/{id}/note", path)), enabled: isAdmin, retry: false });
  const [note, setNote] = useState("");
  const [tags, setTags] = useState("");
  useEffect(() => {
    if (q.data) {
      setNote(q.data.note);
      setTags(q.data.tags.join(", "));
    }
  }, [q.data]);
  const qc = useQueryClient();
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/accounts/{id}/note", { ...path, body: { note, tags: tags.split(/[\s,]+/).filter(Boolean) } })),
    onSuccess: (n) => { qc.setQueryData(["account-note", id], n); onSaved(); },
  });
  if (!isAdmin) return null;
  return (
    <Card>
      <CardTitle>{t("accounts.note.title")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("accounts.note.help")}</p>
      <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="max-w-2xl space-y-3">
        <Field id="acc-note" label={t("accounts.note.note")}>
          <textarea id="acc-note" rows={4} maxLength={5000} value={note} onChange={(e) => setNote(e.target.value)}
            className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" />
        </Field>
        <Field id="acc-tags" label={t("accounts.note.tags")}>
          <Input id="acc-tags" value={tags} onChange={(e) => setTags(e.target.value)} placeholder="vip, late-payer" />
        </Field>
        <ErrorAlert error={q.error ?? save.error} />
        {save.isSuccess && <Alert kind="success">{t("common.saved")}</Alert>}
        {q.data?.updated_at && <p className="text-xs text-slate-500">{t("accounts.note.updated", { who: q.data.updated_by, when: fmtDateTime(q.data.updated_at) })}</p>}
        <Button type="submit" variant="secondary" disabled={save.isPending}>{t("common.save")}</Button>
      </form>
    </Card>
  );
}

/** How the customer signs in: 2FA state, reset it, or require a new password (RSL-ACC-06). */
function SignInCard({ id }: { id: string }) {
  const { t } = useTranslation();
  const path = { params: { path: { id } } };
  const q = useQuery({ queryKey: ["accounts", id, "sign-in"], queryFn: () => unwrap(api.GET("/accounts/{id}/sign-in", path)) });
  const [done, setDone] = useState("");
  const after = (msg: string) => () => { setDone(msg); void q.refetch(); };
  const reset = useMutation({ mutationFn: () => unwrap(api.POST("/accounts/{id}/sign-in/reset-2fa", path)), onSuccess: after("accounts.mfaReset") });
  const force = useMutation({ mutationFn: () => unwrap(api.POST("/accounts/{id}/sign-in/require-password-change", path)), onSuccess: after("accounts.changeRequired") });
  const s = q.data;
  return (
    <Card>
      <CardTitle>{t("accounts.signIn")}</CardTitle>
      <ErrorAlert error={q.error ?? reset.error ?? force.error} />
      {s && (
        <dl className="mb-3 grid gap-3 text-sm sm:grid-cols-4">
          <div><dt className="text-slate-500">{t("accounts.mfaApp")}</dt><dd className="font-medium">{s.totp ? t("accounts.on") : t("accounts.off")}</dd></div>
          <div><dt className="text-slate-500">{t("accounts.passkeys")}</dt><dd className="font-medium">{s.passkeys}</dd></div>
          <div><dt className="text-slate-500">{t("accounts.recoveryCodes")}</dt><dd className="font-medium">{s.recovery_codes}</dd></div>
          <div><dt className="text-slate-500">{t("accounts.lastLogin")}</dt><dd className="font-medium">{s.last_login_at ? fmtDateTime(s.last_login_at) : t("accounts.never")}</dd></div>
        </dl>
      )}
      {s?.must_change_password && <p className="mb-3 text-sm text-amber-700 dark:text-amber-400">{t("accounts.changePending")}</p>}
      {done && <Alert kind="success">{t(done)}</Alert>}
      <div className="flex flex-wrap gap-2">
        <Button variant="secondary" disabled={force.isPending || s?.must_change_password} onClick={() => force.mutate()}>{t("accounts.requireChange")}</Button>
        <Button variant="secondary" disabled={reset.isPending || !s || (!s.totp && s.passkeys === 0)}
          onClick={() => { if (window.confirm(t("accounts.mfaResetConfirm"))) reset.mutate(); }}>{t("accounts.resetMfa")}</Button>
      </div>
    </Card>
  );
}
