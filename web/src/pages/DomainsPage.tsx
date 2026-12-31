import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ConvertDomain } from "./ConvertDomain";
import { ProtectedDirsCard } from "./ProtectedDirsCard";
import { PHPExtensionsCard } from "./PHPExtensionsCard";
import { UserDirectivesCard } from "./CustomDirectives";
import { EnvCard } from "./EnvCard";
import { PreviewCard } from "./PreviewCard";
import { MaintenanceCard } from "./MaintenanceCard";
import { WebSettingsCard } from "./WebSettingsCard";
import { DomainPHPCard } from "./DomainPHPCard";
import { ErrorAlert } from "../components/ErrorAlert";
import { FreeName } from "../components/FreeName";
import { JobNotice } from "../components/JobNotice";
import { PointingText, useAccountPointing } from "../components/PointDomain";
import { Tabs } from "../components/Tabs";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { placeDomain } from "../lib/hosting";

type Domain = components["schemas"]["Domain"];
type Redirect = components["schemas"]["Redirect"];
type Kind = components["schemas"]["DomainCreate"]["kind"];
type Canonical = Domain["canonical"];

const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

const kindStyle: Record<Domain["kind"], string> = {
  primary: "bg-brand/10 text-brand",
  addon: "bg-green-100 text-green-800 dark:bg-green-950 dark:text-green-200",
  sub: "bg-blue-100 text-blue-800 dark:bg-blue-950 dark:text-blue-200",
  alias: "bg-amber-100 text-amber-800 dark:bg-amber-950 dark:text-amber-200",
};

/** The Domains page of a user login: its own account's domains. */
export function MyDomainsPage() {
  const { t } = useTranslation();
  const me = useMe();
  if (me.isPending) return <Spinner />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("domains.title")}</h1>
      {me.data?.account_id ? <DomainsPanel accountId={me.data.account_id} /> : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

/** Domains and redirects of one account: on the account page for admins and on a user's Domains page. */
/** readOnly: a reseller looking at a customer's account sees the domains only; the rest is done signed in as the customer. */
/** Every address (#hash) inside the panel below, for a page that shows it in a tab of its own. */
export const domainAnchors = ["domains", "point", "add-domain", "redirects", "web", "protected", "php", "php-extensions", "maintenance", "preview", "env", "custom-directives"];

export function DomainsPanel({ accountId, readOnly }: { accountId: string; readOnly?: boolean }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [jobId, setJobId] = useState<string>();
  const path = { params: { path: { id: accountId } } };
  const domains = useQuery({ queryKey: ["domains", accountId], queryFn: () => unwrap(api.GET("/accounts/{id}/domains", path)), retry: false });
  // 403 when the package's feature list has no "redirects": the section is hidden then.
  const redirects = useQuery({ queryKey: ["redirects", accountId], queryFn: () => unwrap(api.GET("/accounts/{id}/redirects", path)), retry: false, enabled: !readOnly });
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["domains", accountId] });
    void qc.invalidateQueries({ queryKey: ["redirects", accountId] });
  };
  const started = (r: { job_id?: string }) => {
    setJobId(r.job_id);
    refresh();
  };

  if (domains.isPending) return <Spinner />;
  if (!domains.data) return <ErrorAlert error={domains.error} />;
  const list = domains.data.items;
  return (
    <>
      <JobNotice jobId={jobId} onDone={refresh} />
      {readOnly ? <DomainList domains={list} onStarted={started} readOnly /> : <Tabs tabs={[
        { id: "domains", label: t("tabs.domains"), cards: ["point"], content: <><DomainList domains={list} onStarted={started} /><PointCard accountId={accountId} domain={list.find((d) => d.kind === "primary")?.name} /></> },
        { id: "add-domain", label: t("tabs.addDomain"), content: <><AddDomain accountId={accountId} domains={list} onStarted={started} /></> },
        redirects.data && { id: "redirects", label: t("tabs.redirects"), content: <Redirects domains={list} redirects={redirects.data.items} onStarted={started} /> },
        { id: "web", label: t("tabs.website"), cards: ["protected"], content: <><WebSettingsCard domains={list} onStarted={started} /><ProtectedDirsCard domains={list} onStarted={started} /></> },
        { id: "php", label: t("tabs.php"), cards: ["php-extensions"], content: <><DomainPHPCard domains={list} onStarted={started} /><PHPExtensionsCard accountId={accountId} onStarted={started} /></> },
        { id: "maintenance", label: t("tabs.siteTools"), cards: ["preview", "env", "custom-directives"], content: <><MaintenanceCard domains={list} onStarted={started} /><PreviewCard domains={list} /><EnvCard domains={list} onStarted={started} /><UserDirectivesCard domains={list} /></> },
      ]} />}
    </>
  );
}

/** Where the domain must point to be served here, for an owner who has just bought hosting. */
function PointCard({ accountId, domain }: { accountId: string; domain?: string }) {
  const { t } = useTranslation();
  const pointing = useAccountPointing(accountId, domain);
  if (!pointing || (!pointing.nameservers.length && !pointing.ipv4 && !pointing.ipv6)) return null;
  return (
    <Card className="space-y-2">
      <CardTitle id="point" className="scroll-mt-24">{t("pointing.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("pointing.help", { domain })}</p>
      <PointingText {...pointing} />
    </Card>
  );
}

function DomainList({ domains, onStarted, readOnly }: { domains: Domain[]; onStarted: (r: { job_id?: string }) => void; readOnly?: boolean }) {
  const { t } = useTranslation();
  const [editing, setEditing] = useState<string>();
  const role = useMe().data?.role;
  const [converting, setConverting] = useState<string>();
  const remove = useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/domains/{id}", { params: { path: { id } } })),
    onSuccess: onStarted,
  });
  return (
    <Card className="overflow-x-auto p-0">
      <div className="px-4 pt-4"><CardTitle id="domains" className="scroll-mt-24">{t("domains.title")}</CardTitle></div>
      <div className="px-4"><ErrorAlert error={remove.error} /></div>
      <table className="w-full text-left text-sm">
        <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
          <tr>{["domains.name", "domains.kind", "domains.docroot", "domains.canonical", ""].map((k) => (
            <th key={k} className="px-4 py-3 font-medium">{k && t(k)}</th>))}</tr>
        </thead>
        <tbody>
          {domains.map((d) => (
            <tr key={d.id} className="border-t border-slate-100 align-top dark:border-slate-800">
              <td className="px-4 py-3">
                {d.name.startsWith("*.") ? <span className="font-medium">{d.display_name}</span> : (
                  <a href={`http://${d.name}/`} target="_blank" rel="noreferrer" className="font-medium text-brand hover:underline">{d.display_name}</a>
                )}
              </td>
              <td className="px-4 py-3">
                <span className={cn("rounded-full px-2 py-0.5 text-xs font-medium", kindStyle[d.kind])}>{t(`domains.kinds.${d.kind}`)}</span>
                {d.parent_name && <span className="ml-2 text-xs text-slate-500">{t(d.kind === "alias" ? "domains.showsSite" : "domains.under", { name: d.parent_name })}</span>}
              </td>
              <td className="px-4 py-3">
                {editing === d.id ? <EditDomain domain={d} onDone={(r) => { setEditing(undefined); if (r) onStarted(r); }} /> : <code className="text-xs">~/{d.docroot}</code>}
              </td>
              <td className="px-4 py-3">{editing === d.id ? null : t(`domains.canonicals.${d.canonical || "both"}`)}</td>
              <td className="whitespace-nowrap px-4 py-3 text-right">
                {!readOnly && editing !== d.id && <Button variant="ghost" onClick={() => setEditing(d.id)}>{t("common.edit")}</Button>}
                {d.kind === "addon" && editing !== d.id && (role === "admin" || role === "reseller") && (
                  <Button variant="ghost" onClick={() => setConverting(converting === d.id ? undefined : d.id)}>{t("convert.action")}</Button>
                )}
                {!readOnly && d.kind !== "primary" && editing !== d.id && (
                  <Button variant="ghost" disabled={remove.isPending}
                    onClick={() => window.confirm(t("domains.confirmDelete", { name: d.display_name })) && remove.mutate(d.id)}>
                    {t("common.delete")}
                  </Button>
                )}
              </td>
            </tr>
          ))}
          {domains.filter((d) => d.id === converting).map((d) => (
            <tr key={d.id + "-convert"}>
              <td colSpan={5} className="px-4 py-3"><ConvertDomain domainId={d.id} name={d.display_name} onDone={() => { setConverting(undefined); onStarted({}); }} /></td>
            </tr>
          ))}
        </tbody>
      </table>
    </Card>
  );
}

function EditDomain({ domain, onDone }: { domain: Domain; onDone: (r?: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const alias = domain.kind === "alias";
  const [docroot, setDocroot] = useState(alias ? "" : domain.docroot);
  const [canonical, setCanonical] = useState<Canonical>(domain.canonical);
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/domains/{id}", { params: { path: { id: domain.id } }, body: { docroot, canonical } })),
    onSuccess: onDone,
  });
  return (
    <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="min-w-64 space-y-2">
      <ErrorAlert error={save.error} />
      {!alias && (
        <Field id={`docroot-${domain.id}`} label={t("domains.docroot")}>
          <Input id={`docroot-${domain.id}`} required value={docroot} onChange={(e) => setDocroot(e.target.value)} />
        </Field>
      )}
      {!domain.name.startsWith("*.") && (
        <Field id={`canonical-${domain.id}`} label={t("domains.canonical")}>
          <select id={`canonical-${domain.id}`} className={selectClass} value={canonical} onChange={(e) => setCanonical(e.target.value as Canonical)}>
            {(["", "www", "bare"] as const).map((c) => (
              <option key={c} value={c}>{t(`domains.canonicals.${c || "both"}`, { name: domain.name })}</option>
            ))}
          </select>
        </Field>
      )}
      <div className="flex gap-2">
        <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
        <Button type="button" variant="secondary" onClick={() => onDone()}>{t("common.cancel")}</Button>
      </div>
    </form>
  );
}

/** One box for every kind of domain (as cPanel's Create a New Domain): the name itself tells a subdomain from a domain. */
function AddDomain({ accountId, domains, onStarted }: { accountId: string; domains: Domain[]; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const parents = domains.filter((d) => d.kind === "primary" || d.kind === "addon");
  const [free, setFree] = useState(false); // a name below one of the provider's domains (ADR-0261)
  const offered = useQuery({ queryKey: ["offered-domains"], queryFn: () => unwrap(api.GET("/offered-domains")), retry: false });
  const addFree = useMutation({
    mutationFn: (domain: string) => unwrap(api.POST("/accounts/{id}/domains", { params: { path: { id: accountId } }, body: { kind: "addon", name: domain } })),
    onSuccess: onStarted,
  });
  const [typed, setTyped] = useState("");
  const [same, setSame] = useState(false);
  const [sameAs, setSameAs] = useState("");
  const [docroot, setDocroot] = useState("");
  const at = placeDomain(typed, parents);
  const kind: Kind = same ? "alias" : at.parent ? "sub" : "addon";
  const name = kind === "sub" ? at.label : at.name;
  const shown = parents.find((d) => d.id === sameAs) ?? parents[0];
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/domains", {
      params: { path: { id: accountId } },
      body: { kind, name, parent_id: kind === "alias" ? shown?.id : kind === "sub" ? at.parent?.id : undefined, docroot: kind === "alias" ? undefined : docroot },
    })),
    onSuccess: (d) => {
      setTyped("");
      setDocroot("");
      onStarted(d);
    },
  });
  const needsProof = add.error instanceof ApiError && add.error.code === "verification_required";
  const proof = useQuery({
    queryKey: ["domain-verification", accountId, name],
    queryFn: () => unwrap(api.GET("/accounts/{id}/domain-verification", { params: { path: { id: accountId }, query: { name } } })),
    enabled: needsProof,
    retry: false,
  });

  return (
    <Card className="space-y-4">
      <CardTitle id="add-domain" className="scroll-mt-24">{t("domains.add")}</CardTitle>
      {free ? <div className="space-y-3">
        <p className="text-sm text-slate-500">{t("offered.kindHelp")}</p>
        <FreeName key={addFree.data?.name} action={t("domains.add")} busy={addFree.isPending} onChoose={addFree.mutate} />
        <ErrorAlert error={addFree.error} />
        {addFree.data && <Alert kind="info">{t("offered.added", { name: addFree.data.name })}</Alert>}
      </div> : <form onSubmit={(e: FormEvent) => { e.preventDefault(); add.mutate(); }} className="space-y-4">
        <div className="max-w-lg">
          <Field id="dom-name" label={t("domains.name")}>
            <Input id="dom-name" required autoComplete="off" autoCapitalize="none" spellCheck={false} aria-describedby="dom-what" value={typed} onChange={(e) => { setTyped(e.target.value); add.reset(); }}
              placeholder={t("domains.addPlaceholder", { name: parents[0]?.name ?? "example.com" })} />
          </Field>
          <p id="dom-what" className="mt-1 text-sm text-slate-500" aria-live="polite">
            {!at.name ? t("domains.addHint") : t(`domains.will.${kind}`, { name: at.name, parent: (kind === "alias" ? shown : at.parent)?.display_name })}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <label className="flex items-center gap-2"><input type="checkbox" checked={same} onChange={(e) => { setSame(e.target.checked); add.reset(); }} />{t("domains.sameAs")}</label>
          {parents.length > 1 && same ? (
            <select aria-label={t("domains.parentAlias")} className="max-w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={shown?.id ?? ""} onChange={(e) => setSameAs(e.target.value)}>
              {parents.map((d) => <option key={d.id} value={d.id}>{d.display_name}</option>)}
            </select>
          ) : <strong>{shown?.display_name}</strong>}
        </div>
        {!same && <details>
          <summary className="cursor-pointer text-sm font-medium">{t("common.moreOptions")}</summary>
          <div className="mt-3 max-w-lg">
            <Field id="dom-docroot" label={t("domains.docroot")}>
              <Input id="dom-docroot" value={docroot} onChange={(e) => setDocroot(e.target.value)}
                placeholder={at.name ? `domains/${at.name.replace(/^\*\./, "_wildcard.")}` : "domains/…"} />
              <p className="text-xs text-slate-500">{t("domains.docrootHint")} {t("domains.wildcardHint")}</p>
            </Field>
          </div>
        </details>}
        {needsProof && proof.data ? (
          <Alert kind="info">
            <p className="mb-2">{t("domains.verify.intro", { name: proof.data.name })}</p>
            <dl className="grid gap-1 text-sm sm:grid-cols-[auto_1fr] sm:gap-x-4">
              <dt className="text-slate-500">{t("domains.verify.type")}</dt><dd><code>TXT</code></dd>
              <dt className="text-slate-500">{t("domains.verify.record")}</dt><dd><code className="break-all">{proof.data.record}</code></dd>
              <dt className="text-slate-500">{t("domains.verify.value")}</dt><dd><code className="break-all">{proof.data.value}</code></dd>
            </dl>
            <p className="mt-2">{t("domains.verify.retry")}</p>
          </Alert>
        ) : <ErrorAlert error={add.error} />}
        <Button type="submit" disabled={add.isPending || parents.length === 0}>
          {needsProof ? t("domains.verify.check") : t("domains.add")}
        </Button>
      </form>}
      {!!offered.data?.items.length && <button type="button" className="text-sm font-medium text-brand hover:underline" onClick={() => setFree(!free)}>{t(free ? "domains.ownName" : "domains.noName")}</button>}
    </Card>
  );
}

function Redirects({ domains, redirects, onStarted }: { domains: Domain[]; redirects: Redirect[]; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const [domainId, setDomainId] = useState("");
  const [from, setFrom] = useState("/");
  const [target, setTarget] = useState("");
  const [code, setCode] = useState<301 | 302 | 307 | 308>(301);
  const [keepPath, setKeepPath] = useState(false);
  const domain = domains.find((d) => d.id === domainId) ?? domains[0];
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/domains/{id}/redirects", {
      params: { path: { id: domain!.id } }, body: { path: from, target, code, keep_path: keepPath },
    })),
    onSuccess: (r) => {
      setFrom("/");
      setTarget("");
      onStarted(r);
    },
  });
  const remove = useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/redirects/{id}", { params: { path: { id } } })),
    onSuccess: onStarted,
  });
  return (
    <Card>
      <CardTitle id="redirects" className="scroll-mt-24">{t("domains.redirects.title")}</CardTitle>
      <ErrorAlert error={remove.error} />
      {redirects.length === 0 ? <p className="mb-4 text-sm text-slate-500">{t("domains.redirects.empty")}</p> : (
        <ul className="mb-4 divide-y divide-slate-100 text-sm dark:divide-slate-800">
          {redirects.map((r) => (
            <li key={r.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
              <span className="break-all">
                <code>{r.domain}{r.path === "/" ? "" : r.path}{r.keep_path ? "/*" : ""}</code>
                {" → "}<code>{r.target}{r.keep_path ? "*" : ""}</code>
                <span className="ml-2 text-xs text-slate-500">{t(`domains.redirects.codes.${r.code}`)}</span>
              </span>
              <Button variant="ghost" disabled={remove.isPending} onClick={() => remove.mutate(r.id)}>{t("common.delete")}</Button>
            </li>
          ))}
        </ul>
      )}
      <form onSubmit={(e) => { e.preventDefault(); add.mutate(); }} className="space-y-4">
        <div className="grid gap-4 md:grid-cols-4">
          <Field id="rd-domain" label={t("domains.redirects.domain")}>
            <select id="rd-domain" className={selectClass} value={domain?.id ?? ""} onChange={(e) => setDomainId(e.target.value)}>
              {domains.map((d) => <option key={d.id} value={d.id}>{d.display_name}</option>)}
            </select>
          </Field>
          <Field id="rd-path" label={t("domains.redirects.path")}>
            <Input id="rd-path" required value={from} onChange={(e) => setFrom(e.target.value)} />
          </Field>
          <Field id="rd-target" label={t("domains.redirects.target")}>
            <Input id="rd-target" required type="url" placeholder="https://example.com/" value={target} onChange={(e) => setTarget(e.target.value)} />
          </Field>
          <Field id="rd-code" label={t("domains.redirects.type")}>
            <select id="rd-code" className={selectClass} value={code} onChange={(e) => setCode(Number(e.target.value) as typeof code)}>
              {([301, 302, 307, 308] as const).map((c) => <option key={c} value={c}>{t(`domains.redirects.codes.${c}`)}</option>)}
            </select>
          </Field>
        </div>
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={keepPath} onChange={(e) => setKeepPath(e.target.checked)} /> {t("domains.redirects.keepPath")}
        </label>
        <ErrorAlert error={add.error} />
        <Button type="submit" disabled={add.isPending || !domain}>{t("domains.redirects.add")}</Button>
      </form>
    </Card>
  );
}
