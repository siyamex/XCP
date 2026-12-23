import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { Card, CardTitle, Spinner } from "../components/ui";
import { useFeature } from "../auth";

/** Calendars and contacts of the mailboxes, over CalDAV and CardDAV (USR-MAIL-13, ADR-0111). */
/** Only when the package has the feature, so a customer without it is not refused in the page. */
export function CalendarCard(props: { accountId: string }) {
  return useFeature("calendar") ? <CalendarCardInner {...props} /> : null;
}

function CalendarCardInner({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["calendar", accountId], queryFn: () => unwrap(api.GET("/accounts/{id}/calendar", { params: { path: { id: accountId } } })), retry: false });
  const [copied, setCopied] = useState("");
  if (q.isPending) return <Card><Spinner /></Card>;
  if (!q.data) return null; // the package does not have the feature
  return (
    <Card className="space-y-3">
      <CardTitle id="calendar" className="scroll-mt-24">{t("calendar.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("calendar.help")}</p>
      {q.data.mailboxes.length === 0 && <p className="text-sm text-slate-500">{t("calendar.none")}</p>}
      <ul className="space-y-2">
        {q.data.mailboxes.map((m) => {
          const url = `${window.location.origin}${m.path}`;
          return (
            <li key={m.address} className="flex flex-wrap items-center gap-2 text-sm">
              <span className="font-mono">{m.address}</span>
              <span className="break-all font-mono text-xs text-slate-500">{url}</span>
              <button type="button" className="text-xs underline" onClick={() => { void navigator.clipboard?.writeText(url).then(() => setCopied(m.address)); }}>
                {copied === m.address ? t("calendar.copied") : t("calendar.copy")}
              </button>
            </li>
          );
        })}
      </ul>
      <details className="text-sm text-slate-500">
        <summary className="cursor-pointer">{t("calendar.howTitle")}</summary>
        <ul className="mt-2 list-disc space-y-1 pl-5">
          <li>{t("calendar.howApple")}</li>
          <li>{t("calendar.howAndroid")}</li>
          <li>{t("calendar.howThunderbird")}</li>
          <li>{t("calendar.howOther")}</li>
        </ul>
      </details>
    </Card>
  );
}
