import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useRouterState } from "@tanstack/react-router";
import { ChevronLeft } from "lucide-react";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { NotPointingAlert } from "../components/PointDomain";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { generatePassword } from "../lib/password";

type Recipe = components["schemas"]["AppRecipe"];

const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

const statusStyle: Record<string, string> = {
  ok: "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-200",
  failed: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
  installing: "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200",
  removing: "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200",
};

/** The app installer (USR-APP-01, ADR-0060). */
export function InstallerPage() {
  const { t } = useTranslation();
  const me = useMe();
  if (me.isPending) return <Spinner />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("installer.title")}</h1>
      {me.data?.account_id ? <InstallerPanel accountId={me.data.account_id} />
        : me.data?.role === "admin" || me.data?.role === "reseller" ? <ManagedInstaller />
          : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

/** For the admin and resellers (ADR-0174): every install in the accounts they manage, and the installer for any one of them. */
function ManagedInstaller() {
  const { t } = useTranslation();
  const accounts = useQuery({ queryKey: ["accounts", "for-installer"], queryFn: () => unwrap(api.GET("/accounts")), retry: false });
  const all = useQuery({
    queryKey: ["app-installs-all"], queryFn: () => unwrap(api.GET("/app-installs")), retry: false,
    refetchInterval: (q) => (q.state.data?.items.some((i) => i.status === "installing" || i.status === "removing") ? 2000 : false),
  });
  const [account, setAccount] = useState("");
  const items = all.data?.items ?? [];
  return (
    <>
      <Card className="space-y-3">
        <CardTitle>{t("installer.forAccount")}</CardTitle>
        <p className="text-sm text-slate-500">{t("installer.forAccountHelp")}</p>
        <select aria-label={t("installer.forAccount")} className={selectClass + " max-w-sm"} value={account} onChange={(e) => setAccount(e.target.value)}>
          <option value="">{t("installer.pickAccount")}</option>
          {(accounts.data?.items ?? []).map((a) => <option key={a.id} value={a.id}>{a.username} · {a.primary_domain}</option>)}
        </select>
        <ErrorAlert error={accounts.error} />
      </Card>
      {account && <InstallerPanel key={account} accountId={account} />}
      <Card className="overflow-x-auto p-0">
        <div className="px-4 pt-4"><CardTitle>{t("installer.everyInstall")}</CardTitle></div>
        <ErrorAlert error={all.error} />
        <table className="w-full text-left text-sm">
          <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
            <tr>{["installer.colAccount", "installer.colApp", "installer.colAddress", "installer.colState"].map((k) => <th key={k} className="px-4 py-3 font-medium">{t(k)}</th>)}</tr>
          </thead>
          <tbody>
            {items.map((i) => (
              <tr key={i.id} className="border-t border-slate-100 dark:border-slate-800">
                <td className="px-4 py-3"><button type="button" className="text-blue-700 hover:underline dark:text-blue-400" onClick={() => setAccount(i.account_id)}>{i.username}</button></td>
                <td className="px-4 py-3">{i.name || i.recipe} <span className="text-xs text-slate-500">{i.version}{i.can_update && i.latest && i.latest !== i.version ? ` → ${i.latest}` : ""}</span></td>
                <td className="px-4 py-3"><a className="text-blue-700 hover:underline dark:text-blue-400" href={i.url} target="_blank" rel="noreferrer">{i.url}</a>{i.admin_url && <> · <a className="text-blue-700 hover:underline dark:text-blue-400" href={i.admin_url} target="_blank" rel="noreferrer">{t("installer.admin")}</a></>}</td>
                <td className="px-4 py-3"><span className={cn("rounded-full px-2 py-0.5 text-xs font-medium", statusStyle[i.status])}>{i.status}</span></td>
              </tr>
            ))}
            {items.length === 0 && <tr><td colSpan={4} className="px-4 py-6 text-center text-slate-500">{t("installer.noneAnywhere")}</td></tr>}
          </tbody>
        </table>
      </Card>
    </>
  );
}

export function InstallerPanel({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["app-installs", accountId];
  const [jobId, setJobId] = useState<string>();
  const [chosen, setChosen] = useState<Recipe>();
  const catalog = useQuery({ queryKey: ["app-catalog"], queryFn: () => unwrap(api.GET("/app-catalog")) });
  const [search, setSearch] = useState("");
  const [category, setCategory] = useState("");
  const all = catalog.data?.items ?? [];
  const categories = [...new Set(all.map((r) => r.category))].sort();
  const q = search.trim().toLowerCase();
  const shown = all.filter((r) => (!category || r.category === category) && (!q || [r.name, r.description, ...(r.tags ?? [])].some((s) => s.toLowerCase().includes(q))));
  const installs = useQuery({
    queryKey: key, retry: false,
    queryFn: () => unwrap(api.GET("/accounts/{id}/app-installs", { params: { path: { id: accountId } } })),
    refetchInterval: (q) => (q.state.data?.items.some((i) => i.status === "installing" || i.status === "removing") ? 2000 : false),
  });
  const refresh = () => { void qc.invalidateQueries({ queryKey: key }); void qc.invalidateQueries({ queryKey: ["app-installs-all"] }); };
  const started = (r: { job_id?: string }) => { setJobId(r.job_id); refresh(); };
  const choose = (r: Recipe) => { setChosen(r); window.scrollTo({ top: 0 }); };
  // A link to /installer#wordpress opens that app's form.
  const hash = useRouterState({ select: (st) => st.location.hash });
  const linked = catalog.data?.items.find((r) => r.id === hash);
  useEffect(() => { if (linked) setChosen(linked); }, [linked]);
  // Without a search, the best known apps come first then the others.
  const top = q || category ? [] : POPULAR.flatMap((id) => shown.filter((r) => r.id === id));
  const sections: [string, Recipe[]][] = [
    [t("installer.popular"), top] as [string, Recipe[]],
    [t(top.length ? "installer.moreApps" : "installer.results"), shown.filter((r) => !top.includes(r))] as [string, Recipe[]],
  ].filter(([, apps]) => apps.length > 0);
  const installed = (
      <Card className="overflow-x-auto p-0">
        <div className="px-4 pt-4"><CardTitle id="installed" className="scroll-mt-24">{t("installer.installed")}</CardTitle></div>
        {installs.data && (
          <table className="w-full text-left text-sm">
            <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
              <tr>{["installer.app", "installer.where", "installer.database", "installer.status", ""].map((k) => <th key={k} className="px-4 py-3 font-medium">{k && t(k)}</th>)}</tr>
            </thead>
            <tbody>
              {installs.data.items.map((i) => <InstallRow key={i.id} accountId={accountId} item={i} onStarted={started} />)}
            </tbody>
          </table>
        )}
      </Card>
  );
  return (
    <>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("installer.intro")}</p>
      <JobNotice jobId={jobId} onDone={refresh} />
      {chosen ? (
        <div className="space-y-4">
          <Button type="button" variant="ghost" onClick={() => setChosen(undefined)}><ChevronLeft className="h-4 w-4" />{t("installer.allApps")}</Button>
          <InstallForm key={chosen.id} accountId={accountId} recipe={chosen} onStarted={(r) => { setChosen(undefined); started(r); }} />
        </div>
      ) : (
        <>
          {(installs.data?.items.length ?? 0) > 0 && installed}
          <div className="flex flex-wrap items-center gap-3">
            <Input aria-label={t("installer.search")} type="search" className="max-w-xs" value={search} onChange={(e) => setSearch(e.target.value)} placeholder={t("installer.searchHint")} />
            <select aria-label={t("installer.category")} className={selectClass + " sm:w-56"} value={category} onChange={(e) => setCategory(e.target.value)}>
              <option value="">{t("installer.allCategories")}</option>
              {categories.map((c) => <option key={c} value={c}>{c}</option>)}
            </select>
          </div>
          {catalog.isPending && <Spinner />}
          <ErrorAlert error={catalog.error ?? installs.error} />
          {shown.length === 0 && catalog.data && <p className="text-sm text-slate-500">{t("installer.noMatch")}</p>}
          {sections.map(([title, apps]) => (
            <section key={title} className="space-y-3">
              <h2 className="font-semibold">{title}</h2>
              <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
                {apps.map((r) => <AppCard key={r.id} r={r} onChoose={() => choose(r)} />)}
              </div>
            </section>
          ))}
        </>
      )}
    </>
  );
}

const POPULAR = ["wordpress", "joomla", "opencart", "nextcloud", "drupal", "mediawiki"];

function AppCard({ r, onChoose }: { r: Recipe; onChoose: () => void }) {
  const { t } = useTranslation();
  const needs = [r.php_min && t("installer.phpMin", { v: r.php_min }), r.php_ext?.length && t("installer.phpExt", { list: r.php_ext.join(", ") })].filter(Boolean);
  return (
    <Card className="flex flex-col gap-3 p-5">
      <div className="flex items-center gap-3">
        <span aria-hidden="true" className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-sky-50 text-lg font-semibold text-sky-600 dark:bg-sky-400/15 dark:text-sky-300">{r.name.slice(0, 1)}</span>
        <div><h3 className="font-semibold">{r.name}</h3><p className="text-xs text-slate-500">{t("installer.version", { v: r.version })}</p></div>
      </div>
      <p className="flex-1 text-sm text-slate-600 dark:text-slate-400">{r.description}</p>
      {needs.length > 0 && (
        <details className="text-xs text-slate-500">
          <summary className="cursor-pointer">{t("installer.requirements")}</summary>
          {needs.map((n) => <p key={String(n)} className="mt-1">{n}</p>)}
        </details>
      )}
      <Button variant="secondary" className="self-start" aria-label={t("installer.installApp", { name: r.name })} onClick={onChoose}>{t("installer.install")}</Button>
    </Card>
  );
}

function InstallRow({ accountId, item, onStarted }: { accountId: string; item: components["schemas"]["AppInstall"]; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const path = { params: { path: { id: item.id } } };
  const [backup, setBackup] = useState(true);
  const [copying, setCopying] = useState(false);
  const [pushing, setPushing] = useState(false);
  const update = useMutation({ mutationFn: () => unwrap(api.POST("/app-installs/{id}/update", { ...path, body: { backup } })), onSuccess: onStarted });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/app-installs/{id}", path)), onSuccess: onStarted });
  const busy = item.status === "installing" || item.status === "removing";
  return (
    <>
    <tr className="border-t border-slate-100 align-top dark:border-slate-800">
      <td className="px-4 py-3 font-medium">{item.name} <span className="font-normal text-slate-500">{item.version}</span></td>
      <td className="px-4 py-3"><a className="text-blue-700 hover:underline dark:text-blue-400" href={item.url} target="_blank" rel="noreferrer">{item.url}</a>{item.admin_url && <> · <a className="text-blue-700 hover:underline dark:text-blue-400" href={item.admin_url} target="_blank" rel="noreferrer">{t("installer.admin")}</a></>}<div className="text-xs text-slate-500">~/{item.folder}</div></td>
      <td className="px-4 py-3">{item.database || "-"}</td>
      <td className="px-4 py-3">
        <span className={cn("rounded-full px-2 py-0.5 text-xs font-medium", statusStyle[item.status])}>{t(`installer.statuses.${item.status}`)}</span>
        {item.detail && <p className="mt-1 max-w-md whitespace-pre-wrap text-xs text-red-700 dark:text-red-400">{item.detail}</p>}
        <ErrorAlert error={update.error ?? remove.error} />
      </td>
      <td className="whitespace-nowrap px-4 py-3 text-right">
        {item.can_update && <>
          <label className="mr-2 inline-flex items-center gap-1 text-xs text-slate-500" title={t("installer.backupFirstHelp")}><input type="checkbox" checked={backup} onChange={(e) => setBackup(e.target.checked)} />{t("installer.backupFirst")}</label>
          <Button variant="ghost" disabled={busy || update.isPending} onClick={() => update.mutate()}>{t("installer.update")}</Button>
        </>}
        {item.can_clone && item.status === "ok" && <Button variant="ghost" onClick={() => setCopying(!copying)}>{t("installer.copy")}</Button>}
        {item.push_to && item.status === "ok" && <Button variant="ghost" onClick={() => setPushing(!pushing)}>{t("installer.push")}</Button>}
        <Button variant="ghost" disabled={item.status === "removing" || remove.isPending}
          onClick={() => window.confirm(t("installer.confirmRemove", { name: item.name, folder: item.folder })) && remove.mutate()}>{t("installer.remove")}</Button>
      </td>
    </tr>
    {copying && <tr><td colSpan={5} className="px-4 pb-4"><CloneForm accountId={accountId} item={item} onStarted={(r) => { setCopying(false); onStarted(r); }} /></td></tr>}
    {pushing && item.push_to && <tr><td colSpan={5} className="px-4 pb-4"><PushForm id={item.id} url={item.push_to} onStarted={(r) => { setPushing(false); onStarted(r); }} /></td></tr>}
    </>
  );
}

/** Brings a copy's files, and its database when asked, back to the original (ADR-0251). */
function PushForm({ id, url, onStarted }: { id: string; url: string; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const [database, setDatabase] = useState(false);
  const [backup, setBackup] = useState(true);
  const push = useMutation({ mutationFn: () => unwrap(api.POST("/app-installs/{id}/push", { params: { path: { id } }, body: { database, backup } })), onSuccess: onStarted });
  return (
    <form className="space-y-3 rounded-md border border-slate-200 p-3 text-sm dark:border-slate-800" onSubmit={(e) => { e.preventDefault(); push.mutate(); }}>
      <p className="text-slate-500">{t("installer.pushHelp", { url })}</p>
      <label className="flex items-center gap-2"><input type="checkbox" checked={backup} onChange={(e) => setBackup(e.target.checked)} />{t("installer.backupFirst")}</label>
      <label className="flex items-center gap-2"><input type="checkbox" checked={database} onChange={(e) => setDatabase(e.target.checked)} />{t("installer.pushDatabase")}</label>
      {database && <p role="alert" className="text-amber-700 dark:text-amber-400">{t("installer.pushDatabaseHelp", { url })}</p>}
      <Button type="submit" disabled={push.isPending}>{t("installer.pushStart", { url })}</Button>
      <ErrorAlert error={push.error} />
    </form>
  );
}

/** Copies an install to an empty folder of another domain, or another folder (ADR-0180). */
function CloneForm({ accountId, item, onStarted }: { accountId: string; item: components["schemas"]["AppInstall"]; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const own = useOwnDomains(accountId);
  const [domainId, setDomainId] = useState("");
  const [path, setPath] = useState("");
  const clone = useMutation({
    mutationFn: () => unwrap(api.POST("/app-installs/{id}/clone", { params: { path: { id: item.id } }, body: { domain_id: domainId || own[0]?.id || "", path } })),
    onSuccess: onStarted,
  });
  return (
    <form className="grid gap-3 rounded-md border border-slate-200 p-3 sm:grid-cols-3 dark:border-slate-800" onSubmit={(e) => { e.preventDefault(); clone.mutate(); }}>
      <p className="text-sm text-slate-500 sm:col-span-3">{t("installer.copyHelp", { name: item.name })}</p>
      <Field id={`cl-domain-${item.id}`} label={t("installer.domain")}>
        <select id={`cl-domain-${item.id}`} className={selectClass} value={domainId || own[0]?.id} onChange={(e) => setDomainId(e.target.value)}>
          {own.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
        </select>
      </Field>
      <Field id={`cl-path-${item.id}`} label={t("installer.path")}>
        <Input id={`cl-path-${item.id}`} placeholder={t("installer.pathHint")} value={path} onChange={(e) => setPath(e.target.value)} />
      </Field>
      <div className="self-end"><Button type="submit" disabled={clone.isPending}>{t("installer.copyStart")}</Button></div>
      <div className="sm:col-span-3"><ErrorAlert error={clone.error} /></div>
    </form>
  );
}

/** The account's domains an app can go into: not aliases or wildcards, which show another domain's folder. */
function useOwnDomains(accountId: string) {
  const domains = useQuery({
    queryKey: ["domains", accountId], retry: false,
    queryFn: () => unwrap(api.GET("/accounts/{id}/domains", { params: { path: { id: accountId } } })),
  });
  return (domains.data?.items ?? []).filter((d) => d.kind !== "alias" && !d.name.startsWith("*."));
}

function InstallForm({ accountId, recipe, onStarted }: { accountId: string; recipe: Recipe; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const own = useOwnDomains(accountId);
  const [domainId, setDomainId] = useState("");
  const [path, setPath] = useState("");
  const [inputs, setInputs] = useState<Record<string, string>>(() =>
    Object.fromEntries(recipe.inputs.map((i) => [i.name, i.secret ? generatePassword() : i.default ?? ""])));
  const install = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/app-installs", {
      params: { path: { id: accountId } }, body: { recipe: recipe.id, domain_id: domainId || own[0]?.id || "", path, inputs },
    })),
    onSuccess: onStarted,
  });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("installer.installName", { name: recipe.name, version: recipe.version })}</CardTitle>
      {recipe.database && <p className="text-sm text-slate-500">{t("installer.dbNote")}</p>}
      <form className="grid gap-3 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); install.mutate(); }}>
        <Field id="in-domain" label={t("installer.domain")}>
          <select id="in-domain" className={selectClass} value={domainId || own[0]?.id} onChange={(e) => setDomainId(e.target.value)}>
            {own.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
          </select>
        </Field>
        <Field id="in-path" label={t("installer.path")}>
          <Input id="in-path" placeholder={t("installer.pathHint")} value={path} onChange={(e) => setPath(e.target.value)} />
        </Field>
        {recipe.inputs.map((i) => (
          <Field key={i.name} id={`in-${i.name}`} label={i.label}>
            <div className="flex gap-1">
              <Input id={`in-${i.name}`} required autoComplete={i.secret ? "new-password" : "off"} maxLength={i.max} value={inputs[i.name] ?? ""}
                onChange={(e) => setInputs({ ...inputs, [i.name]: e.target.value })} />
              {i.secret && <Button type="button" variant="ghost" onClick={() => setInputs({ ...inputs, [i.name]: generatePassword() })}>{t("databases.generate")}</Button>}
            </div>
          </Field>
        ))}
        <div className="space-y-3 sm:col-span-2"><NotPointingAlert domainId={domainId || own[0]?.id} /><ErrorAlert error={install.error} /></div>
        <div><Button type="submit" disabled={install.isPending}>{t("installer.install")}</Button></div>
      </form>
    </Card>
  );
}
