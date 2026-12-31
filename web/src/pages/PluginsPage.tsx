import { Link } from "@tanstack/react-router";
import { Download, Puzzle } from "lucide-react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, getCsrfToken, unwrap, type Problem } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { Tabs } from "../components/Tabs";
import { ToolIcon } from "../components/ToolIcon";
import { Alert, Button, Card, CardTitle, Spinner } from "../components/ui";
import { ConnectTab } from "./ConnectTab";

type Plugin = components["schemas"]["Plugin"];

const GUIDES = "https://github.com/siyamex/XCP/blob/main/docs/guides";
const linkClass = "font-medium text-blue-700 hover:underline dark:text-blue-400";

/** Plugins, modules for billing systems, and how to write one (ADR-0246). A reseller has no plugins to install, only the modules. */
export function MarketplacePage() {
  const { t } = useTranslation();
  const isAdmin = useMe().data?.role === "admin";
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("market.title")}</h1>
      <p className="text-sm text-slate-500">{t(isAdmin ? "market.intro" : "market.introReseller")}</p>
      <Tabs tabs={[
        isAdmin && { id: "browse", label: t("tabs.browsePlugins"), content: <Browse /> },
        isAdmin && { id: "installed", label: t("tabs.installedPlugins"), cards: ["upload"], content: <Installed /> },
        { id: "connect", label: t("tabs.connect"), content: <ConnectTab /> },
        { id: "modules", label: t("tabs.billingModules"), content: <><ModuleCard id="whmcs" name="WHMCS" /><ModuleCard id="fossbilling" name="FOSSBilling" /><ApiCard /></> },
        { id: "develop", label: t("tabs.develop"), content: <Develop /> },
      ]} />
    </div>
  );
}

function usePluginActions() {
  const qc = useQueryClient();
  const refresh = () => { for (const k of ["plugins", "my-plugins", "plugin-catalog"]) void qc.invalidateQueries({ queryKey: [k] }); };
  const toggle = useMutation({
    mutationFn: (v: { id: string; enabled: boolean }) => unwrap(api.PUT("/server/plugins/{id}", { params: { path: { id: v.id } }, body: { enabled: v.enabled } })),
    onSuccess: refresh,
  });
  return { refresh, toggle };
}

/** The plugins that come with the panel. */
function Browse() {
  const { t } = useTranslation();
  const { refresh, toggle } = usePluginActions();
  const q = useQuery({ queryKey: ["plugin-catalog"], queryFn: () => unwrap(api.GET("/server/plugin-catalog")), retry: false });
  const install = useMutation({ mutationFn: (id: string) => unwrap(api.POST("/server/plugin-catalog/{id}/install", { params: { path: { id } } })), onSuccess: refresh });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  return (
    <>
      <ErrorAlert error={install.error ?? toggle.error} />
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
        {q.data.items.map((p) => (
          <Card key={p.id} className="flex flex-col gap-3 p-5">
            <div className="flex items-center gap-3">
              <ToolIcon icon={Puzzle} color="violet" />
              <div><h2 className="font-semibold">{p.name}</h2><p className="text-xs text-slate-500">{t("market.by", { version: p.version, author: p.author })}</p></div>
            </div>
            <p className="flex-1 text-sm text-slate-600 dark:text-slate-400">{p.description}</p>
            <div className="flex flex-wrap items-center gap-2">
              {!p.installed && <Button disabled={install.isPending} onClick={() => install.mutate(p.id)}>{t("market.install")}</Button>}
              {p.update && <Button disabled={install.isPending} onClick={() => install.mutate(p.id)}>{t("market.update", { version: p.version })}</Button>}
              {p.installed && (p.enabled
                ? <span className="text-sm text-emerald-700 dark:text-emerald-400">{t("market.inMenu")}</span>
                : <><Button disabled={toggle.isPending} onClick={() => toggle.mutate({ id: p.id, enabled: true })}>{t("plugins.switchOn")}</Button><span className="text-xs text-slate-500">{t("market.offYet")}</span></>)}
            </div>
          </Card>
        ))}
      </div>
      <p className="text-sm text-slate-500">{t("market.more")}</p>
    </>
  );
}

/** A billing system's module: download it, and how to connect it to this panel. */
function ModuleCard({ id, name }: { id: "whmcs" | "fossbilling"; name: string }) {
  const { t } = useTranslation();
  const values = { host: window.location.hostname, port: window.location.port || "443" };
  return (
    <Card className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <CardTitle className="mb-0">{name}</CardTitle>
        <a href={`/api/v1/integrations/${id}/download`} download className="inline-flex items-center gap-2 rounded-full bg-brand px-4 py-2 text-sm font-medium text-brand-foreground hover:brightness-110"><Download className="h-4 w-4" />{t("market.download")}</a>
      </div>
      <p className="text-sm text-slate-500">{t(`market.${id}.what`)}</p>
      <ol className="list-decimal space-y-1.5 pl-5 text-sm">
        <li>{t(`market.${id}.copy`)}</li>
        <li>{t("market.token")} <Link to="/account/security" hash="tokens" className={linkClass}>{t("market.tokenLink")}</Link></li>
        <li>{t(`market.${id}.server`, values)}</li>
        <li>{t(`market.${id}.plan`)}</li>
      </ol>
    </Card>
  );
}

/** For any other billing system or script: the panel's own API. */
function ApiCard() {
  const { t } = useTranslation();
  const isAdmin = useMe().data?.role === "admin";
  return (
    <Card className="space-y-3">
      <CardTitle>{t("market.api.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t(isAdmin ? "market.api.help" : "market.api.helpReseller")}</p>
      <pre className="overflow-x-auto rounded-xl bg-slate-100 p-3 text-xs dark:bg-slate-800">{`curl -H "Authorization: Bearer <token>" ${window.location.origin}/api/v1/accounts`}</pre>
      <p className="flex flex-wrap gap-4 text-sm">
        <Link to="/account/security" hash="tokens" className={linkClass}>{t("market.tokenLink")}</Link>
        <Link to="/api-docs" className={linkClass}>{t("market.api.docs")}</Link>
        <Link to="/webhooks" className={linkClass}>{t("market.api.webhooks")}</Link>
      </p>
    </Card>
  );
}

function Develop() {
  const { t } = useTranslation();
  return (
    <>
      {(["plugin", "module"] as const).map((k) => (
        <Card key={k} className="space-y-3">
          <CardTitle>{t(`market.develop.${k}`)}</CardTitle>
          <p className="text-sm text-slate-600 dark:text-slate-400">{t(`market.develop.${k}Help`)}</p>
          <a className={linkClass + " text-sm"} href={`${GUIDES}/${k}s.md`} target="_blank" rel="noreferrer">{t(`market.develop.${k}Guide`)}</a>
        </Card>
      ))}
      <Card className="space-y-3">
        <CardTitle>{t("market.develop.share")}</CardTitle>
        <p className="text-sm text-slate-600 dark:text-slate-400">{t("market.develop.shareHelp")}</p>
        <a className={linkClass + " text-sm"} href="https://github.com/siyamex/XCP/blob/main/CONTRIBUTING.md" target="_blank" rel="noreferrer">{t("market.develop.shareGuide")}</a>
      </Card>
    </>
  );
}

/** The plugin manager (ADM-DEV-03, ADR-0115): install a bundle, switch plugins on and off, update, uninstall. */
function Installed() {
  const { t } = useTranslation();
  const { refresh, toggle } = usePluginActions();
  const file = useRef<HTMLInputElement>(null);
  const q = useQuery({ queryKey: ["plugins"], queryFn: () => unwrap(api.GET("/server/plugins")), retry: false });
  const install = useMutation({
    mutationFn: async (f: File) => {
      const r = await fetch("/api/v1/server/plugins", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/gzip", "X-CSRF-Token": getCsrfToken() }, body: f });
      if (!r.ok) throw new ApiError(r.status, (await r.json().catch(() => undefined)) as Problem | undefined);
      return (await r.json()) as components["schemas"]["PluginInstall"];
    },
    onSuccess: () => { if (file.current) file.current.value = ""; refresh(); },
  });
  const remove = useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/server/plugins/{id}", { params: { path: { id } } })),
    onSuccess: refresh,
  });
  return (
    <div className="space-y-6">
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : q.data.items.length === 0 ? (
        <p className="text-sm text-slate-500">{t("plugins.none")}</p>
      ) : (
        <div className="space-y-3">
          {q.data.items.map((p: Plugin) => (
            <Card key={p.id} className="space-y-2">
              <div className="flex flex-wrap items-center gap-3">
                <div className="font-semibold">{p.name} <span className="font-normal text-slate-500">{p.version}</span></div>
                <span className={p.enabled ? "rounded-full bg-green-100 px-2 py-0.5 text-xs text-green-800 dark:bg-green-900/40 dark:text-green-300" : "rounded-full bg-slate-100 px-2 py-0.5 text-xs text-slate-600 dark:bg-slate-800 dark:text-slate-400"}>{t(p.enabled ? "plugins.on" : "plugins.off")}</span>
                <div className="ml-auto flex gap-2">
                  <Button variant="secondary" disabled={toggle.isPending} onClick={() => toggle.mutate({ id: p.id, enabled: !p.enabled })}>{t(p.enabled ? "plugins.switchOff" : "plugins.switchOn")}</Button>
                  <Button variant="ghost" disabled={remove.isPending} onClick={() => { if (window.confirm(t("plugins.confirmRemove", { name: p.name }))) remove.mutate(p.id); }}>{t("plugins.uninstall")}</Button>
                </div>
              </div>
              {p.description && <p className="text-sm text-slate-600 dark:text-slate-400">{p.description}</p>}
              <p className="text-xs text-slate-500">
                {p.author ? `${p.author} · ` : ""}{t("plugins.pages")}: {p.entries.map((e) => `${e.label} (${e.roles.join("/")})`).join(", ")}
              </p>
            </Card>
          ))}
        </div>
      )}
      <Card className="space-y-3">
        <CardTitle id="upload" className="scroll-mt-24">{t("plugins.install")}</CardTitle>
        <p className="text-sm text-slate-500">{t("plugins.installHelp")}</p>
        <div className="flex flex-wrap items-center gap-3">
          <input ref={file} type="file" accept=".tar.gz,.tgz,application/gzip" aria-label={t("plugins.file")} className="text-sm"
            onChange={(e) => { const f = e.target.files?.[0]; if (f) install.mutate(f); }} />
          {install.isPending && <Spinner />}
        </div>
        {install.isError && <ErrorAlert error={install.error} />}
        {install.data && <Alert kind="success">{t(install.data.action === "updated" ? "plugins.updated" : "plugins.installed", { name: install.data.plugin.name, version: install.data.plugin.version, previous: install.data.previous })}</Alert>}
      </Card>
      {(toggle.isError || remove.isError) && <ErrorAlert error={toggle.error ?? remove.error} />}
    </div>
  );
}
