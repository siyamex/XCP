import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useParams } from "@tanstack/react-router";
import { useEffect, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { useMe } from "../auth";
import type { components } from "../api/schema";
import { Tabs } from "../components/Tabs";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { ErrorAlert } from "../components/ErrorAlert";
import { bytes } from "./UsagePage";
import { PackageTransferCard } from "./PackageTransferCard";

type Limits = components["schemas"]["Limits"];
type NumericLimit = Exclude<keyof Limits, "shell" | "php_versions" | "dedicated_ip" | "auto_app" | "server_group">;

const groups: Record<string, NumericLimit[]> = {
  storage: ["disk_mb", "inodes", "bandwidth_mb"],
  domains: ["addon_domains", "subdomains", "aliases"],
  email: ["mailboxes", "mailbox_mb", "forwarders", "mail_per_hour"],
  databases: ["databases", "db_users", "ftp_accounts", "cron_jobs"],
  resources: ["cpu_percent", "memory_mb", "processes", "io_mbps", "php_workers"],
};

/** What nearly every package sets; the rest is under "More limits". */
const mainLimits: NumericLimit[] = ["disk_mb", "bandwidth_mb", "addon_domains", "mailboxes", "databases"];

export function usePackages() {
  return useQuery({ queryKey: ["packages"], queryFn: () => unwrap(api.GET("/packages")) });
}

export function useFeatureLists() {
  return useQuery({ queryKey: ["feature-lists"], queryFn: () => unwrap(api.GET("/feature-lists")) });
}

/** Formats a limit in MB as MB/GB/TB; null is unlimited. */
function size(mb: number | null | undefined, unlimited: string) {
  if (mb == null) return unlimited;
  if (mb >= 1024 * 1024) return `${+(mb / 1024 / 1024).toFixed(1)} TB`;
  if (mb >= 1024) return `${+(mb / 1024).toFixed(1)} GB`;
  return `${mb} MB`;
}

export function PackagesPage() {
  const { t } = useTranslation();
  const packages = usePackages();
  const lists = useFeatureLists();
  const unl = t("common.unlimited");
  const count = (n: number | null | undefined) => (n == null ? unl : String(n));
  const listName = (id: string) => lists.data?.items.find((l) => l.id === id)?.name ?? "";

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between">
        <h1 className="text-2xl font-bold">{t("packages.title")}</h1>
        <Link to="/packages/$packageId" params={{ packageId: "new" }}>
          <Button>{t("packages.new")}</Button>
        </Link>
      </div>
      <Tabs tabs={[
        { id: "packages", label: t("tabs.packages"), content: <>
      <ErrorAlert error={packages.error} />
      {packages.isPending ? (
        <Spinner />
      ) : (
        <Card className="overflow-x-auto p-0">
          <table className="w-full text-left text-sm">
            <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
              <tr>
                {["packages.name", "packages.columns.disk", "packages.columns.traffic", "packages.columns.domains",
                  "packages.columns.mailboxes", "packages.columns.databases", "packages.featureList"].map((k) => (
                  <th key={k} className="px-4 py-3 font-medium">{t(k)}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {packages.data?.items.map((p) => (
                <tr key={p.id} className="border-t border-slate-100 dark:border-slate-800">
                  <td className="px-4 py-3">
                    <Link to="/packages/$packageId" params={{ packageId: p.id }} className="font-medium text-brand hover:underline">
                      {p.name}
                    </Link>
                  </td>
                  <td className="px-4 py-3">{size(p.limits.disk_mb, unl)}</td>
                  <td className="px-4 py-3">{size(p.limits.bandwidth_mb, unl)}</td>
                  <td className="px-4 py-3">{count(p.limits.addon_domains)}</td>
                  <td className="px-4 py-3">{count(p.limits.mailboxes)}</td>
                  <td className="px-4 py-3">{count(p.limits.databases)}</td>
                  <td className="px-4 py-3">{listName(p.feature_list_id)}</td>
                </tr>
              ))}
              {packages.data?.items.length === 0 && (
                <tr><td colSpan={7} className="px-4 py-6 text-center text-slate-500">{t("packages.empty")}</td></tr>
              )}
            </tbody>
          </table>
        </Card>
      )}
        </> },
        { id: "transfer", label: t("tabs.packagesMove"), content: <><PackageTransferCard /></> },
        { id: "starter", label: t("tabs.starterFiles"), content: <><SkeletonCard /></> },
      ]} />
    </div>
  );
}

/** The files every new account's home starts with (ADM-ACC-15). */
function SkeletonCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["skeleton"], queryFn: () => unwrap(api.GET("/skeleton")) });
  const done = () => void qc.invalidateQueries({ queryKey: ["skeleton"] });
  const upload = useMutation({
    mutationFn: async (f: File) => {
      const buf = new Uint8Array(await f.arrayBuffer());
      let bin = "";
      for (let i = 0; i < buf.length; i += 0x8000) bin += String.fromCharCode(...buf.subarray(i, i + 0x8000));
      return unwrap(api.PUT("/skeleton", { body: { data: btoa(bin) } }));
    },
    onSuccess: done,
  });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/skeleton")), onSuccess: done });
  const v = q.data;
  const files = v?.entries.filter((e) => !e.dir) ?? [];
  return (
    <Card className="space-y-3">
      <CardTitle>{t("skeleton.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("skeleton.help")}</p>
      <ErrorAlert error={q.error ?? upload.error ?? remove.error} />
      {v && (v.files === 0 && !v.own
        ? <p className="text-sm">{t("skeleton.none")}</p>
        : (
          <div className="space-y-2 text-sm">
            <p>{v.inherited ? t("skeleton.inherited", { count: v.files }) : t("skeleton.own", { count: v.files, size: bytes(v.bytes) })}</p>
            <ul className="max-h-48 overflow-y-auto rounded-xl border border-slate-100 p-2 font-mono text-xs dark:border-slate-800">
              {files.slice(0, 200).map((e) => <li key={e.path}>{e.path}{e.exec && " *"}</li>)}
              {files.length > 200 && <li>…</li>}
            </ul>
          </div>
        ))}
      <div className="flex flex-wrap items-center gap-2">
        <label className="cursor-pointer rounded-xl border border-slate-200 px-3 py-2 text-sm font-medium hover:bg-slate-50 dark:border-slate-700 dark:hover:bg-slate-900">
          {v?.own ? t("skeleton.replace") : t("skeleton.upload")}
          <input type="file" accept=".zip,.tar,.tar.gz,.tgz" className="sr-only" disabled={upload.isPending}
            onChange={(e) => { const f = e.target.files?.[0]; if (f) upload.mutate(f); e.target.value = ""; }} />
        </label>
        {v?.own && <Button variant="secondary" disabled={remove.isPending} onClick={() => remove.mutate()}>{t("skeleton.remove")}</Button>}
      </div>
    </Card>
  );
}

export function PackageEditPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const { packageId = "new" } = useParams({ strict: false }) as { packageId?: string };
  const isNew = packageId === "new";
  const lists = useFeatureLists();
  const existing = useQuery({
    queryKey: ["packages", packageId],
    queryFn: () => unwrap(api.GET("/packages/{id}", { params: { path: { id: packageId } } })),
    enabled: !isNew,
  });

  const [name, setName] = useState("");
  const [featureListId, setFeatureListId] = useState("");
  const [nums, setNums] = useState<Partial<Record<NumericLimit, string>>>({});
  const [shell, setShell] = useState<"none" | "jailed" | "full">("none");
  const [php, setPhp] = useState("");
  const [dedicatedIp, setDedicatedIp] = useState(false);
  const [autoApp, setAutoApp] = useState("");
  const [serverGroup, setServerGroup] = useState("");
  const isAdmin = useMe().data?.role === "admin";
  const catalog = useQuery({ queryKey: ["app-catalog"], queryFn: () => unwrap(api.GET("/app-catalog")) });

  useEffect(() => {
    const p = existing.data;
    if (!p) return;
    setName(p.name);
    setFeatureListId(p.feature_list_id);
    const n: Partial<Record<NumericLimit, string>> = {};
    for (const keys of Object.values(groups)) for (const k of keys) n[k] = p.limits[k] == null ? "" : String(p.limits[k]);
    setNums(n);
    setShell(p.limits.shell ?? "none");
    setPhp((p.limits.php_versions ?? []).join(", "));
    setDedicatedIp(!!p.limits.dedicated_ip);
    setAutoApp(p.limits.auto_app ?? "");
    setServerGroup(p.limits.server_group ?? "");
  }, [existing.data]);

  useEffect(() => {
    if (isNew && !featureListId && lists.data?.items[0]) setFeatureListId(lists.data.items[0].id);
  }, [isNew, featureListId, lists.data]);

  const body = () => {
    const limits: Limits = { shell, dedicated_ip: dedicatedIp, auto_app: autoApp, server_group: serverGroup.trim(), php_versions: php.split(/[\s,]+/).filter(Boolean) };
    for (const keys of Object.values(groups)) {
      for (const k of keys) {
        const v = nums[k]?.trim();
        limits[k] = v ? Number(v) : null;
      }
    }
    return { name, feature_list_id: featureListId, limits };
  };

  const save = useMutation({
    mutationFn: () =>
      isNew
        ? unwrap(api.POST("/packages", { body: body() }))
        : unwrap(api.PUT("/packages/{id}", { params: { path: { id: packageId } }, body: body() })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["packages"] });
      await navigate({ to: "/packages" });
    },
  });
  const remove = useMutation({
    mutationFn: () => unwrap(api.DELETE("/packages/{id}", { params: { path: { id: packageId } } })),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["packages"] });
      await navigate({ to: "/packages" });
    },
  });

  if (!isNew && existing.isPending) return <Spinner />;

  function submit(e: FormEvent) {
    e.preventDefault();
    save.mutate();
  }

  const limit = (k: NumericLimit) => (
    <Field key={k} id={k} label={t(`packages.limits.${k}`)}>
      <Input id={k} type="number" min={0} inputMode="numeric" placeholder={k === "php_workers" ? t("packages.serverDefault") : t("common.unlimited")}
        value={nums[k] ?? ""} onChange={(e) => setNums({ ...nums, [k]: e.target.value })} />
    </Field>
  );

  return (
    <form onSubmit={submit} className="space-y-6">
      <div className="flex items-center justify-between">
        <h1 className="text-2xl font-bold">{t(isNew ? "packages.new" : "packages.edit")}</h1>
        <Link to="/packages"><Button type="button" variant="secondary">{t("common.back")}</Button></Link>
      </div>
      <ErrorAlert error={existing.error ?? save.error ?? remove.error} />
      <Card className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
        <Field id="name" label={t("packages.name")}>
          <Input id="name" required maxLength={64} value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
        {mainLimits.map(limit)}
        <p className="text-sm text-slate-500 sm:col-span-2 lg:col-span-3">{t("packages.unlimitedHint")}</p>
      </Card>
      <details open={!isNew} className="space-y-6">
      <summary className="cursor-pointer text-sm font-medium">{t("packages.moreLimits")}</summary>
      <Card>
        <Field id="fl" label={t("packages.featureList")}>
          <select id="fl" value={featureListId} onChange={(e) => setFeatureListId(e.target.value)}
            className="w-full max-w-sm rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900">
            {lists.data?.items.map((l) => <option key={l.id} value={l.id}>{l.name}</option>)}
          </select>
          <p className="text-xs text-slate-500">{t("packages.featureListHint")}</p>
        </Field>
      </Card>
      {Object.entries(groups).map(([group, keys]) => (
        <Card key={group}>
          <CardTitle>{t(`packages.groups.${group}`)}</CardTitle>
          <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            {keys.filter((k) => !mainLimits.includes(k)).map(limit)}
          </div>
        </Card>
      ))}
      <Card>
        <CardTitle>{t("packages.groups.access")}</CardTitle>
        <div className="grid gap-4 md:grid-cols-2">
          <Field id="shell" label={t("packages.limits.shell")}>
            <select id="shell" value={shell} onChange={(e) => setShell(e.target.value as typeof shell)}
              className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900">
              {(["none", "jailed", "full"] as const).map((s) => <option key={s} value={s}>{t(`packages.shell.${s}`)}</option>)}
            </select>
          </Field>
          <Field id="php" label={t("packages.limits.php_versions")}>
            <Input id="php" placeholder="8.2, 8.3" value={php} onChange={(e) => setPhp(e.target.value)} />
            <p className="text-xs text-slate-500">{t("packages.limits.php_versions_hint")}</p>
          </Field>
          <label className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={dedicatedIp} onChange={(e) => setDedicatedIp(e.target.checked)} />
            {t("packages.limits.dedicated_ip")}
          </label>
          <Field id="auto_app" label={t("packages.limits.auto_app")}>
            <select id="auto_app" value={autoApp} onChange={(e) => setAutoApp(e.target.value)}
              className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900">
              <option value="">{t("packages.autoAppNone")}</option>
              {catalog.data?.items.filter((r) => r.auto_install).map((r) => <option key={r.id} value={r.id}>{r.name}</option>)}
            </select>
            <p className="text-xs text-slate-500">{t("packages.limits.auto_app_hint")}</p>
          </Field>
          {isAdmin && <Field id="server_group" label={t("packages.limits.server_group")}>
            <Input id="server_group" value={serverGroup} maxLength={40} placeholder="eu-web" onChange={(e) => setServerGroup(e.target.value)} />
            <p className="text-xs text-slate-500">{t("packages.limits.server_group_hint")}</p>
          </Field>}
        </div>
      </Card>
      </details>
      <div className="flex gap-2">
        <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
        {!isNew && (
          <Button type="button" variant="danger" disabled={remove.isPending}
            onClick={() => window.confirm(t("common.confirmDelete", { name })) && remove.mutate()}>
            {t("common.delete")}
          </Button>
        )}
      </div>
      {save.isSuccess && <Alert kind="success">{t("common.saved")}</Alert>}
    </form>
  );
}
