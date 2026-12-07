import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Input } from "../components/ui";
import { fmtDateTime } from "../lib/format";

const dot: Record<string, string> = { ok: "bg-green-500", warning: "bg-amber-500", error: "bg-red-500", info: "bg-sky-500" };

/** How mail to an address is routed, step by step (ADM-MAIL-09, ADR-0085). */
export function MailTraceCard() {
  const { t } = useTranslation();
  const [address, setAddress] = useState("");
  const run = useMutation({ mutationFn: () => unwrap(api.GET("/server/mail/trace", { params: { query: { address: address.trim() } } })) });
  const r = run.data;
  return (
    <Card className="space-y-4">
      <CardTitle id="mail-trace" className="scroll-mt-24">{t("mailTrace.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("mailTrace.help")}</p>
      <form onSubmit={(e) => { e.preventDefault(); run.mutate(); }} className="flex max-w-xl gap-2">
        <Input aria-label={t("mailTrace.address")} placeholder="name@example.com" required maxLength={254} value={address} onChange={(e) => setAddress(e.target.value)} />
        <Button type="submit" disabled={run.isPending}>{t("mailTrace.trace")}</Button>
      </form>
      <ErrorAlert error={run.error} />
      {r && (
        <>
          <Alert kind={r.outcome === "rejected" ? "error" : r.outcome === "external" ? "info" : "success"}>{t(`mailTrace.outcomes.${r.outcome}`, { address: r.address })}</Alert>
          <ol className="space-y-1.5 text-sm">
            {r.steps.map((s, i) => (
              <li key={i} className="flex items-start gap-2" style={{ paddingLeft: `${s.depth * 1.5}rem` }}>
                <span className={`mt-1.5 h-2 w-2 shrink-0 rounded-full ${dot[s.status] ?? "bg-slate-400"}`} aria-label={t(`mailTrace.status.${s.status}`)} />
                <span>{s.detail}</span>
              </li>
            ))}
          </ol>
          <h3 className="pt-1 font-semibold">{t("mailTrace.recent")}</h3>
          {r.recent.length === 0 ? <p className="text-sm text-slate-500">{t("mailTrace.noRecent")}</p> : (
            <ul className="space-y-1 text-sm">
              {r.recent.map((d, i) => (
                <li key={i}><span className="text-slate-500">{fmtDateTime(d.at)}</span> {d.sender || "—"} → {d.recipient} <b>{d.status}</b>{d.detail && <span className="text-slate-500"> — {d.detail}</span>}</li>
              ))}
            </ul>
          )}
        </>
      )}
    </Card>
  );
}
