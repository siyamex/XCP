import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Spinner } from "../components/ui";
import { fmtDate } from "../lib/format";
import { money } from "./BillingPage";

/** The customer's own plan: when it is paid until, a renew button, and the receipts (ADR-0138). */
export function MyPlanPage() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["my-billing"], queryFn: () => unwrap(api.GET("/me/billing")), retry: false });
  const qc = useQueryClient();
  const flip = useMutation({
    mutationFn: (stop: boolean) => unwrap(stop ? api.POST("/me/billing/cancel") : api.POST("/me/billing/resume")),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["my-billing"] }),
  });
  const plans = useQuery({ queryKey: ["store-plans"], queryFn: () => unwrap(api.GET("/store/plans")), retry: false });
  const setPlan = useMutation({
    mutationFn: (id: string) => unwrap(api.PUT("/me/billing/plan", { body: { package_id: id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ["my-billing"] }),
  });
  const renew = useMutation({
    mutationFn: () => unwrap(api.POST("/me/billing/renew")),
    onSuccess: (r) => { window.location.href = r.checkout_url ?? `/store?order=${r.id}`; },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const { subscription: s, receipts } = q.data;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("myPlan.title")}</h1>
      {!s && receipts.length === 0 && <Alert kind="info">{t("myPlan.none")}</Alert>}
      {s && (
        <Card className="space-y-3">
          <CardTitle>{s.package}</CardTitle>
          <p className="text-sm">{t("myPlan.price", { price: money(s.amount_minor, s.currency), cycle: t(`billing.cycles.${s.cycle}`).toLowerCase() })}</p>
          <p className="text-sm">{t("myPlan.paidUntil", { date: fmtDate(s.paid_until) })}</p>
          {s.state === "suspended" && <Alert kind="error">{t("myPlan.suspended")}</Alert>}
          {s.cancelled && <Alert kind="info">{t("myPlan.ends", { date: fmtDate(s.paid_until) })}</Alert>}
          <ErrorAlert error={renew.error ?? flip.error} />
          <div className="flex flex-wrap gap-2">
            <Button disabled={renew.isPending} onClick={() => renew.mutate()}>{t("myPlan.renew")}</Button>
            {s.state === "active" && (s.cancelled
              ? <Button variant="secondary" disabled={flip.isPending} onClick={() => flip.mutate(false)}>{t("myPlan.keep")}</Button>
              : <Button variant="ghost" disabled={flip.isPending} onClick={() => window.confirm(t("myPlan.confirmCancel", { date: fmtDate(s.paid_until) })) && flip.mutate(true)}>{t("myPlan.cancel")}</Button>)}
          </div>
          <PlanChoice current={s.package_id} next={s.next_package_id} plans={plans.data?.items ?? []} busy={setPlan.isPending} error={setPlan.error} onPick={(id) => setPlan.mutate(id)} />
        </Card>
      )}
      {receipts.length > 0 && (
        <Card className="overflow-x-auto p-0">
          <div className="px-4 pt-4"><CardTitle>{t("myPlan.receipts")}</CardTitle></div>
          <table className="w-full text-left text-sm">
            <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
              <tr>{["myPlan.no", "billing.when", "billing.package", "myPlan.amount", ""].map((k) => <th key={k} className="px-4 py-3 font-medium">{k && t(k)}</th>)}</tr>
            </thead>
            <tbody>
              {receipts.map((x) => (
                <tr key={x.order_id} className="border-t border-slate-100 dark:border-slate-800">
                  <td className="px-4 py-3">{x.number}</td>
                  <td className="px-4 py-3">{fmtDate(x.date)}</td>
                  <td className="px-4 py-3">{x.package}{x.kind === "renewal" && <span className="text-xs text-slate-500"> ({t("billing.renewal")})</span>}</td>
                  <td className="px-4 py-3">{money(x.amount_minor, x.currency)}{x.refunded && <span className="text-xs text-slate-500"> · {t("billing.refunded")}</span>}</td>
                  <td className="px-4 py-3 text-right"><a className="text-blue-700 hover:underline dark:text-blue-400" href={`/store?order=${x.order_id}`}>{t("myPlan.open")}</a></td>
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      )}
    </div>
  );
}

type Plan = { package_id: string; name: string; price_minor: number; currency: string; cycle: string };

/** Moving to another package happens at the next renewal, which is then charged at that package's price. */
function PlanChoice({ current, next, plans, busy, error, onPick }: { current: string; next: string; plans: Plan[]; busy: boolean; error: unknown; onPick: (id: string) => void }) {
  const { t } = useTranslation();
  const [pick, setPick] = useState("");
  const options = plans.filter((p) => p.cycle !== "once" && p.package_id !== current);
  const queued = plans.find((p) => p.package_id === next);
  if (options.length === 0 && !queued) return null;
  const label = (p: Plan) => `${p.name}: ${money(p.price_minor, p.currency)} ${t(`billing.cycles.${p.cycle}`).toLowerCase()}`;
  return (
    <div className="space-y-2 border-t border-slate-200 pt-3 dark:border-slate-800">
      <div className="text-sm font-medium">{t("myPlan.changeTitle")}</div>
      <p className="text-xs text-slate-500">{t("myPlan.changeHelp")}</p>
      {queued && (
        <Alert kind="info">
          {t("myPlan.queued", { plan: label(queued) })}{" "}
          <button type="button" className="underline" disabled={busy} onClick={() => onPick("")}>{t("myPlan.undo")}</button>
        </Alert>
      )}
      <ErrorAlert error={error} />
      <div className="flex flex-wrap items-center gap-2">
        <select aria-label={t("myPlan.changeTitle")} className="rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={pick} onChange={(e) => setPick(e.target.value)}>
          <option value="">{t("myPlan.choose")}</option>
          {options.map((p) => <option key={p.package_id} value={p.package_id}>{label(p)}</option>)}
        </select>
        <Button variant="secondary" disabled={busy || !pick} onClick={() => { onPick(pick); setPick(""); }}>{t("myPlan.change")}</Button>
      </div>
    </div>
  );
}
