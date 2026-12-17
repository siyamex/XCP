import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, getCsrfToken, unwrap, type Problem } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Spinner } from "../components/ui";

type Plugin = components["schemas"]["Plugin"];

/** The plugin manager (ADM-DEV-03, ADR-0115): install a bundle, switch plugins on and off, update, uninstall. */
export function PluginsPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const file = useRef<HTMLInputElement>(null);
  const q = useQuery({ queryKey: ["plugins"], queryFn: () => unwrap(api.GET("/server/plugins")), retry: false });
  const refresh = () => { void qc.invalidateQueries({ queryKey: ["plugins"] }); void qc.invalidateQueries({ queryKey: ["my-plugins"] }); };
  const install = useMutation({
    mutationFn: async (f: File) => {
      const r = await fetch("/api/v1/server/plugins", { method: "POST", credentials: "same-origin", headers: { "Content-Type": "application/gzip", "X-CSRF-Token": getCsrfToken() }, body: f });
      if (!r.ok) throw new ApiError(r.status, (await r.json().catch(() => undefined)) as Problem | undefined);
      return (await r.json()) as components["schemas"]["PluginInstall"];
    },
    onSuccess: () => { if (file.current) file.current.value = ""; refresh(); },
  });
  const toggle = useMutation({
    mutationFn: (v: { id: string; enabled: boolean }) => unwrap(api.PUT("/server/plugins/{id}", { params: { path: { id: v.id } }, body: { enabled: v.enabled } })),
    onSuccess: refresh,
  });
  const remove = useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE("/server/plugins/{id}", { params: { path: { id } } })),
    onSuccess: refresh,
  });
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("plugins.title")}</h1>
      <p className="text-sm text-slate-500">{t("plugins.intro")}</p>
      <Card className="space-y-3">
        <CardTitle>{t("plugins.install")}</CardTitle>
        <p className="text-sm text-slate-500">{t("plugins.installHelp")}</p>
        <div className="flex flex-wrap items-center gap-3">
          <input ref={file} type="file" accept=".tar.gz,.tgz,application/gzip" aria-label={t("plugins.file")} className="text-sm"
            onChange={(e) => { const f = e.target.files?.[0]; if (f) install.mutate(f); }} />
          {install.isPending && <Spinner />}
        </div>
        {install.isError && <ErrorAlert error={install.error} />}
        {install.data && <Alert kind="success">{t(install.data.action === "updated" ? "plugins.updated" : "plugins.installed", { name: install.data.plugin.name, version: install.data.plugin.version, previous: install.data.previous })}</Alert>}
      </Card>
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
      {(toggle.isError || remove.isError) && <ErrorAlert error={toggle.error ?? remove.error} />}
    </div>
  );
}
