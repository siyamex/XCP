import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { cn } from "../lib/cn";
import { fmtDateTime } from "../lib/format";

/** ClamAV's state under the antivirus switch (ADM-MAIL-06). */
export function AntivirusStatus() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["mail-antivirus"], queryFn: () => unwrap(api.GET("/server/mail/antivirus")), retry: false, refetchInterval: 20_000 });
  const a = q.data;
  if (!a) return null;
  if (!a.installed) return <p className="text-xs text-amber-700 dark:text-amber-400">{t("antivirus.notInstalled")}</p>;
  const dot = (ok: boolean) => <span className={cn("inline-block h-2 w-2 rounded-full", ok ? "bg-emerald-500" : "bg-slate-400")} />;
  return (
    <div className="space-y-1 text-xs text-slate-600 dark:text-slate-400">
      {a.memory_mb > 0 && a.memory_mb < 1900 && <p className="text-amber-700 dark:text-amber-400">{t("antivirus.lowMemory", { mb: a.memory_mb })}</p>}
      {a.enabled && (
        <>
          <p className="flex flex-wrap items-center gap-x-4 gap-y-1">
            <span className="flex items-center gap-1.5">{dot(a.running)} {t(a.running ? "antivirus.scanning" : "antivirus.starting")}</span>
            <span className="flex items-center gap-1.5">{dot(a.updater)} {t("antivirus.updater")}</span>
          </p>
          <p>{a.version > 0
            ? t("antivirus.signatures", { version: a.version, count: a.signatures, date: a.updated_at ? fmtDateTime(a.updated_at) : "-" })
            : t("antivirus.downloading")}</p>
        </>
      )}
    </div>
  );
}
