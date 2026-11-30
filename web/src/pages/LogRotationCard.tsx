import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

type Rotation = components["schemas"]["LogRotation"];
type Rotate = components["schemas"]["LogRotate"];
type Kind = "web" | "ftp" | "mail";

const selectCls = "w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** How the sites', FTP and mail logs rotate, and the journal's limits (ADM-WEB-08). */
export function LogRotationCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["log-rotation"], queryFn: () => unwrap(api.GET("/server/logs/rotation")) });
  return (
    <Card className="space-y-4">
      <CardTitle id="logs" className="scroll-mt-24">{t("logRotation.title")}</CardTitle>
      <ErrorAlert error={q.error} />
      {q.isLoading && <Spinner />}
      {q.data && <LogRotationForm initial={q.data} />}
    </Card>
  );
}

function LogRotationForm({ initial }: { initial: Rotation }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [r, setR] = useState<Rotation>(initial);
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/server/logs/rotation", { body: r })),
    onSuccess: (d) => { qc.setQueryData(["log-rotation"], d); setR(d); },
  });
  const set = (patch: Partial<Rotation>) => { save.reset(); setR({ ...r, ...patch }); };
  const setKind = (k: Kind, patch: Partial<Rotate>) => set({ [k]: { ...r[k], ...patch } });
  const dirty = JSON.stringify(r) !== JSON.stringify(initial);
  return (
    <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
      <div className="overflow-x-auto">
        <table className="w-full min-w-[36rem] text-left text-sm">
          <thead className="text-slate-500">
            <tr>{["log", "frequency", "keep", "maxSize", "compress"].map((h) => <th key={h} className="pb-2 pr-3 font-medium">{t(`logRotation.${h}`)}</th>)}</tr>
          </thead>
          <tbody>
            {(["web", "ftp", "mail"] as const).map((k) => (
              <tr key={k} className="border-t border-slate-100 dark:border-slate-800">
                <td className="py-2 pr-3">
                  <div className="font-medium">{t(`logRotation.kinds.${k}`)}</div>
                  <div className="text-xs text-slate-500">{t(`logRotation.paths.${k}`)}</div>
                </td>
                <td className="py-2 pr-3">
                  <select aria-label={`${t(`logRotation.kinds.${k}`)}: ${t("logRotation.frequency")}`} className={selectCls} value={r[k].frequency}
                    onChange={(e) => setKind(k, { frequency: e.target.value as Rotate["frequency"] })}>
                    {(["daily", "weekly", "monthly"] as const).map((f) => <option key={f} value={f}>{t(`logRotation.${f}`)}</option>)}
                  </select>
                </td>
                <td className="py-2 pr-3">
                  <Input aria-label={`${t(`logRotation.kinds.${k}`)}: ${t("logRotation.keep")}`} type="number" min={1} max={365} value={r[k].keep}
                    onChange={(e) => setKind(k, { keep: Number(e.target.value) })} />
                </td>
                <td className="py-2 pr-3">
                  <Input aria-label={`${t(`logRotation.kinds.${k}`)}: ${t("logRotation.maxSize")}`} type="number" min={0} max={100000} value={r[k].max_size_mb}
                    onChange={(e) => setKind(k, { max_size_mb: Number(e.target.value) })} />
                </td>
                <td className="py-2">
                  <input type="checkbox" aria-label={`${t(`logRotation.kinds.${k}`)}: ${t("logRotation.compress")}`} checked={r[k].compress}
                    onChange={(e) => setKind(k, { compress: e.target.checked })} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="text-xs text-slate-500">{t("logRotation.help")}</p>
      <section className="space-y-2">
        <h3 className="text-sm font-semibold">{t("logRotation.journal")}</h3>
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <Field id="journal-max" label={t("logRotation.journalMax")}>
            <Input id="journal-max" type="number" min={0} max={100000} value={r.journal_max_mb} onChange={(e) => set({ journal_max_mb: Number(e.target.value) })} />
          </Field>
          <Field id="journal-days" label={t("logRotation.journalDays")}>
            <Input id="journal-days" type="number" min={0} max={3650} value={r.journal_days} onChange={(e) => set({ journal_days: Number(e.target.value) })} />
          </Field>
        </div>
        <p className="text-xs text-slate-500">{t("logRotation.journalHelp")}</p>
      </section>
      {save.isSuccess && <Alert kind="success">{t("logRotation.saved")}</Alert>}
      <ErrorAlert error={save.error} />
      <div className="flex gap-2">
        <Button type="submit" disabled={save.isPending || !dirty}>{t("common.save")}</Button>
        <Button type="button" variant="ghost" disabled={!dirty} onClick={() => setR(initial)}>{t("common.cancel")}</Button>
      </div>
    </form>
  );
}
