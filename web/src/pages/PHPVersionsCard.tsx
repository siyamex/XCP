import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Spinner } from "../components/ui";

const supportClass = { ok: "text-green-700 dark:text-green-400", ending: "text-amber-700 dark:text-amber-400", ended: "text-red-700 dark:text-red-400", unknown: "text-slate-500" };

/** Install, remove and choose the default of the server's PHP versions (ADR-0248). */
export function PHPVersionsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["server-php"], queryFn: () => unwrap(api.GET("/server/php")), retry: false,
    refetchInterval: (query) => (query.state.data?.running ? 3000 : false),
  });
  const o = q.data;
  const installed = o?.items.filter((v) => v.installed).map((v) => v.version).join();
  // The version lists of other pages and the card below follow what is installed.
  useEffect(() => void qc.invalidateQueries({ queryKey: ["php-versions"] }), [installed, qc]);
  const act = useMutation({
    mutationFn: async (a: { do: "install" | "remove" | "default"; version: string }) => {
      const path = { params: { path: { version: a.version } } };
      if (a.do === "install") await unwrap(api.POST("/server/php/{version}", path));
      else if (a.do === "remove") await unwrap(api.DELETE("/server/php/{version}", path));
      else await unwrap(api.PUT("/server/settings", { body: { values: { "php.default_version": a.version } } }));
    },
    onSettled: () => {
      for (const k of ["server-php", "server-settings", "php-versions"]) void qc.invalidateQueries({ queryKey: [k] });
    },
  });
  const last = o?.last;
  const busy = act.isPending || !!o?.running;
  return (
    <Card>
      <CardTitle id="php-versions" className="scroll-mt-24">{t("phpVersions.title")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("phpVersions.help")}</p>
      {q.isPending ? <Spinner /> : !o ? <ErrorAlert error={q.error} /> : (
        <div className="space-y-3">
          <Alert kind="info">{t(o.installable ? "phpVersions.source" : "phpVersions.unsupported")}</Alert>
          {last && (o.running
            ? <Alert kind="info">{t(`phpVersions.running.${last.action}`, { version: last.version })}</Alert>
            : last.status === "succeeded"
              ? <Alert kind="success">{t(`phpVersions.done.${last.action}`, { version: last.version })}</Alert>
              : <Alert>{t(`phpVersions.failed.${last.action}`, { version: last.version })}{last.error && <pre className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap text-xs">{last.error}</pre>}</Alert>)}
          <ErrorAlert error={act.error} />
          <ul className="divide-y divide-slate-100 dark:divide-slate-800">
            {[...o.items].reverse().map((v) => (
              <li key={v.version} className="flex flex-wrap items-center gap-x-4 gap-y-2 py-2.5">
                <div className="min-w-0 flex-1">
                  <span className="font-medium">PHP {v.version}</span>
                  {v.installed && <span className="ml-2 text-xs text-slate-500">{t(v.default ? "phpVersions.isDefault" : "phpVersions.installed")}</span>}
                  <p className="text-xs text-slate-500">
                    <span className={supportClass[v.support]}>{t(`phpVersions.support.${v.support}`)}</span>
                    {v.accounts + v.domains > 0 && <> · {t("phpVersions.users", { accounts: v.accounts, domains: v.domains })}</>}
                  </p>
                </div>
                {v.installed && !v.default && (
                  <>
                    <Button variant="secondary" disabled={busy} onClick={() => window.confirm(t("phpVersions.confirmDefault", { version: v.version })) && act.mutate({ do: "default", version: v.version })}>{t("phpVersions.makeDefault")}</Button>
                    {o.installable && v.accounts + v.domains === 0 && <Button variant="ghost" disabled={busy} onClick={() => window.confirm(t("phpVersions.confirmRemove", { version: v.version })) && act.mutate({ do: "remove", version: v.version })}>{t("phpVersions.remove")}</Button>}
                  </>
                )}
                {!v.installed && <Button variant="secondary" disabled={busy} onClick={() => act.mutate({ do: "install", version: v.version })}>{t("phpVersions.install")}</Button>}
              </li>
            ))}
          </ul>
        </div>
      )}
    </Card>
  );
}
