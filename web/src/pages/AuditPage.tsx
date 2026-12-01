import { useInfiniteQuery, useMutation } from "@tanstack/react-query";
import { Fragment, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { fmtDateTime } from "../lib/format";

type Filter = { action: string; actor: string; result: "" | "ok" | "denied" | "error" };

/** The audit log (ADM-DEV-04): who did what, newest first, with filters and the chain check. */
export function AuditPage() {
  const { t } = useTranslation();
  const [draft, setDraft] = useState<Filter>({ action: "", actor: "", result: "" });
  const [filter, setFilter] = useState<Filter>(draft);
  const [open, setOpen] = useState<number>();
  const q = useInfiniteQuery({
    queryKey: ["audit", filter],
    initialPageParam: 0,
    queryFn: ({ pageParam }) => unwrap(api.GET("/audit", { params: { query: {
      action: filter.action || undefined, actor: filter.actor || undefined, result: filter.result || undefined,
      before: pageParam || undefined, limit: 100,
    } } })),
    getNextPageParam: (last) => (last.items.length === 100 ? last.items[last.items.length - 1]!.id : undefined),
  });
  const verify = useMutation({ mutationFn: () => unwrap(api.GET("/audit/verify")) });
  const items = q.data?.pages.flatMap((p) => p.items) ?? [];
  const sel = "rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h1 className="text-2xl font-bold">{t("audit.title")}</h1>
        <Button variant="secondary" disabled={verify.isPending} onClick={() => verify.mutate()}>{t("audit.verify")}</Button>
      </div>
      {verify.data && (verify.data.ok
        ? <Alert kind="success">{t("audit.chainOK", { count: verify.data.entries })}</Alert>
        : <Alert>{t("audit.chainBroken", { error: verify.data.error })}</Alert>)}
      <ErrorAlert error={verify.error} />
      <form onSubmit={(e) => { e.preventDefault(); setFilter(draft); }} className="flex flex-wrap items-end gap-2">
        <Input aria-label={t("audit.action")} placeholder={t("audit.actionHint")} className="max-w-xs" value={draft.action} onChange={(e) => setDraft({ ...draft, action: e.target.value })} />
        <Input aria-label={t("audit.actor")} placeholder={t("audit.actor")} className="max-w-[12rem]" value={draft.actor} onChange={(e) => setDraft({ ...draft, actor: e.target.value })} />
        <select aria-label={t("audit.result")} className={sel} value={draft.result} onChange={(e) => setDraft({ ...draft, result: e.target.value as Filter["result"] })}>
          <option value="">{t("audit.anyResult")}</option>
          {(["ok", "denied", "error"] as const).map((r) => <option key={r} value={r}>{r}</option>)}
        </select>
        <Button type="submit">{t("audit.filter")}</Button>
      </form>
      <ErrorAlert error={q.error} />
      {q.isPending ? <Spinner /> : (
        <Card className="overflow-x-auto p-0">
          <table className="w-full text-left text-sm">
            <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
              <tr>{["audit.when", "audit.actor", "audit.action", "audit.account", "audit.result", "IP"].map((k) => <th key={k} className="px-3 py-2 font-medium">{k.includes(".") ? t(k) : k}</th>)}</tr>
            </thead>
            <tbody>
              {items.map((e) => (
                <Fragment key={e.id}>
                  <tr className="cursor-pointer border-t border-slate-100 hover:bg-slate-50 dark:border-slate-800 dark:hover:bg-slate-900" onClick={() => setOpen(open === e.id ? undefined : e.id)}>
                    <td className="whitespace-nowrap px-3 py-1.5 text-xs">{fmtDateTime(e.at)}</td>
                    <td className="px-3 py-1.5">{e.actor || <span className="text-slate-500">{t("audit.system")}</span>}{e.impersonator && <span className="text-xs text-amber-600"> ({t("audit.via", { name: e.impersonator })})</span>}</td>
                    <td className="px-3 py-1.5 font-mono text-xs">{e.action}</td>
                    <td className="px-3 py-1.5">{e.account}</td>
                    <td className={cn("px-3 py-1.5 text-xs", e.result !== "ok" && "font-medium text-red-600 dark:text-red-400")}>{e.result}</td>
                    <td className="px-3 py-1.5 font-mono text-xs">{e.ip}</td>
                  </tr>
                  {open === e.id && (
                    <tr className="bg-slate-50 dark:bg-slate-900/50">
                      <td colSpan={6} className="px-3 py-2">
                        <pre className="whitespace-pre-wrap break-all font-mono text-xs">{JSON.stringify({ id: e.id, role: e.role, target: `${e.target_type} ${e.target_id}`.trim(), ...e.details }, null, 2)}</pre>
                      </td>
                    </tr>
                  )}
                </Fragment>
              ))}
              {items.length === 0 && <tr><td colSpan={6} className="px-3 py-6 text-center text-slate-500">{t("audit.none")}</td></tr>}
            </tbody>
          </table>
          {q.hasNextPage && <div className="p-3"><Button variant="ghost" disabled={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>{t("audit.more")}</Button></div>}
        </Card>
      )}
    </div>
  );
}
