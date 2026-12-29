import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Button, Card, CardTitle, Input, Spinner } from "../components/ui";

/** When each scheduled job runs, in UTC; the admin can move or stop one (ADR-0232). */
export function SchedulesCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["schedules"], queryFn: () => unwrap(api.GET("/server/schedules")), retry: false });
  const set = useMutation({
    mutationFn: (v: { kind: string; spec: string }) => unwrap(api.PUT("/server/schedules/{kind}", { params: { path: { kind: v.kind } }, body: { spec: v.spec } })),
    onSuccess: (r) => qc.setQueryData(["schedules"], r),
  });
  return (
    <Card className="space-y-3 overflow-x-auto">
      <CardTitle>{t("schedules.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("schedules.help")}</p>
      <ErrorAlert error={q.error ?? set.error} />
      {q.isPending ? <Spinner /> : q.data && (
        <table className="w-full text-left text-sm">
          <thead className="text-slate-500"><tr><th className="py-2 font-medium">{t("schedules.job")}</th><th className="py-2 font-medium">{t("schedules.runs")}</th><th /></tr></thead>
          <tbody>
            {q.data.items.map((x) => (
              <tr key={x.kind + x.spec} className="border-t border-slate-100 dark:border-slate-800">
                <td className="py-2 font-mono text-xs">{x.kind}</td>
                <td className="py-2">
                  <Input aria-label={t("schedules.runs")} className="w-44 font-mono" maxLength={100} defaultValue={x.spec}
                    onKeyDown={(e) => e.key === "Enter" && set.mutate({ kind: x.kind, spec: e.currentTarget.value.trim() })}
                    onBlur={(e) => e.target.value.trim() !== x.spec && set.mutate({ kind: x.kind, spec: e.target.value.trim() })} />
                  {x.spec !== x.default && <span className="ml-2 text-xs text-slate-500">{t("schedules.default", { spec: x.default })}</span>}
                </td>
                <td className="py-2 text-right">
                  {x.spec !== x.default && <Button variant="ghost" disabled={set.isPending} onClick={() => set.mutate({ kind: x.kind, spec: "" })}>{t("schedules.reset")}</Button>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Card>
  );
}
