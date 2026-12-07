import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, Input } from "../components/ui";
import { usePackages } from "./PackagesPage";

type Action = "suspend" | "unsuspend" | "change_package" | "message";

const sel = "rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Suspend, unsuspend, change the package of, or write to the picked accounts (RSL-ACC-07, ADR-0078). */
export function BulkAccountsBar({ ids, onDone }: { ids: string[]; onDone: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const packages = usePackages();
  const [action, setAction] = useState<Action>("suspend");
  const [reason, setReason] = useState("");
  const [pkg, setPkg] = useState("");
  const [subject, setSubject] = useState("");
  const [body, setBody] = useState("");
  const packageId = pkg || packages.data?.items[0]?.id || "";

  const bulk = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/bulk", {
      body: { action: action as Exclude<Action, "message">, account_ids: ids, reason: action === "suspend" ? reason.trim() : undefined, package_id: action === "change_package" ? packageId : undefined },
    })),
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: ["accounts"] });
      if (r.failed === 0) onDone();
    },
  });
  const message = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/message", { body: { account_ids: ids, subject: subject.trim(), body } })),
    onSuccess: (r) => {
      if (r.skipped === 0) onDone();
    },
  });
  const failed = bulk.data?.items.filter((x) => !x.ok) ?? [];
  const busy = bulk.isPending || message.isPending;
  const run = () => {
    if (action === "message") message.mutate();
    else if (window.confirm(t(`accounts.bulk.confirm.${action}`, { count: ids.length }))) bulk.mutate();
  };
  return (
    <Card className="space-y-3">
      <form onSubmit={(e) => { e.preventDefault(); run(); }} className="flex flex-wrap items-end gap-2">
        <span className="py-2 text-sm font-medium">{t("accounts.move.picked", { count: ids.length })}</span>
        <label className="text-sm">{t("accounts.bulk.action")}{" "}
          <select className={sel} value={action} onChange={(e) => setAction(e.target.value as Action)}>
            {(["suspend", "unsuspend", "change_package", "message"] as const).map((a) => <option key={a} value={a}>{t(`accounts.bulk.actions.${a}`)}</option>)}
          </select>
        </label>
        {action === "suspend" && <Input className="max-w-xs" aria-label={t("accounts.suspendReason")} placeholder={t("accounts.suspendReason")} maxLength={500} value={reason} onChange={(e) => setReason(e.target.value)} />}
        {action === "change_package" && (
          <label className="text-sm">{t("accounts.package")}{" "}
            <select className={sel} value={packageId} onChange={(e) => setPkg(e.target.value)}>
              {packages.data?.items.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>
          </label>
        )}
        {action !== "message" && <Button type="submit" disabled={busy || (action === "change_package" && !packageId)}>{t("accounts.bulk.go")}</Button>}
        <Button type="button" variant="ghost" onClick={onDone}>{t("common.cancel")}</Button>
      </form>
      {action === "message" && (
        <form onSubmit={(e) => { e.preventDefault(); run(); }} className="max-w-2xl space-y-2">
          <Input aria-label={t("accounts.bulk.subject")} placeholder={t("accounts.bulk.subject")} maxLength={200} required value={subject} onChange={(e) => setSubject(e.target.value)} />
          <textarea aria-label={t("accounts.bulk.body")} placeholder={t("accounts.bulk.body")} rows={5} maxLength={8000} required value={body} onChange={(e) => setBody(e.target.value)}
            className="w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" />
          <p className="text-xs text-slate-500">{t("accounts.bulk.variables")}</p>
          <Button type="submit" disabled={busy || !subject.trim() || !body.trim()}>{t("accounts.bulk.send")}</Button>
        </form>
      )}
      <ErrorAlert error={bulk.error ?? message.error} />
      {bulk.data && (failed.length === 0
        ? <Alert kind="success">{t("accounts.bulk.done", { count: bulk.data.items.length })}</Alert>
        : <Alert>{t("accounts.bulk.someFailed", { failed: failed.length, count: bulk.data.items.length })}<ul className="mt-1 list-disc pl-5">{failed.map((x) => <li key={x.account_id}>{x.username || x.account_id}: {x.error}</li>)}</ul></Alert>)}
      {message.data && <Alert kind={message.data.skipped ? "info" : "success"}>{t("accounts.bulk.queued", { count: message.data.recipients, skipped: message.data.skipped })}</Alert>}
    </Card>
  );
}
