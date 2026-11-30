import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";

type View = components["schemas"]["MySQLView"];
type Preset = View["preset"];

const selectCls = "w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const mb = new Set(["innodb_buffer_pool_size", "innodb_log_file_size", "max_allowed_packet", "tmp_table_size", "max_heap_table_size"]);

/** MariaDB server settings: a preset and the admin's values (ADM-DB-01). */
export function MariaDBSettingsCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["mysql-settings"], queryFn: () => unwrap(api.GET("/server/mysql/settings")), retry: false });
  return (
    <Card className="space-y-4">
      <CardTitle id="tuning" className="scroll-mt-24">{t("mariadb.title")}</CardTitle>
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : <MariaDBForm view={q.data} />}
    </Card>
  );
}

function MariaDBForm({ view }: { view: View }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [preset, setPreset] = useState<Preset>(view.preset);
  const [custom, setCustom] = useState<Record<string, string>>(Object.fromEntries(Object.entries(view.custom).map(([k, v]) => [k, String(v)])));
  const save = useMutation({
    mutationFn: () => {
      const values: Record<string, number> = {};
      for (const [k, v] of Object.entries(custom)) if (v.trim() !== "") values[k] = Number(v);
      return unwrap(api.PUT("/server/mysql/settings", { body: { preset, custom: values } }));
    },
    onSuccess: (d) => qc.setQueryData(["mysql-settings"], d),
  });
  const base = view.presets[preset] ?? {};
  const unit = (k: string) => (mb.has(k) ? " MB" : "");
  return (
    <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); if (window.confirm(t("mariadb.confirm"))) save.mutate(); }}>
      <div className="grid gap-4 sm:grid-cols-2">
        <Field id="db-preset" label={t("mariadb.preset")}>
          <select id="db-preset" className={selectCls} value={preset} onChange={(e) => { save.reset(); setPreset(e.target.value as Preset); }}>
            {(["", "small", "medium", "large"] as const).map((p) => (
              <option key={p} value={p}>{t(`mariadb.presets.${p || "none"}`)}{p && p === view.recommended ? ` (${t("mariadb.recommended")})` : ""}</option>
            ))}
          </select>
        </Field>
        <p className="self-end text-sm text-slate-500">{view.memory_mb > 0 && t("mariadb.memory", { gb: (view.memory_mb / 1024).toFixed(1) })}</p>
      </div>
      <div className="overflow-x-auto">
        <table className="w-full min-w-[36rem] text-left text-sm">
          <thead className="text-slate-500">
            <tr>{["setting", "fromPreset", "yours", "running"].map((h) => <th key={h} className="pb-2 pr-3 font-medium">{t(`mariadb.${h}`)}</th>)}</tr>
          </thead>
          <tbody>
            {view.keys.map((k) => {
              const own = custom[k] ?? "";
              const willBe = own !== "" ? Number(own) : base[k];
              const differs = willBe !== undefined && view.running[k] !== undefined && willBe !== view.running[k];
              return (
                <tr key={k} className="border-t border-slate-100 dark:border-slate-800">
                  <td className="py-1.5 pr-3">
                    <div className="font-mono text-xs">{k}</div>
                    <div className="text-xs text-slate-500">{t(`mariadb.keys.${k}`, "")}</div>
                  </td>
                  <td className="py-1.5 pr-3 tabular-nums text-slate-500">{base[k] !== undefined ? `${base[k]}${unit(k)}` : "-"}</td>
                  <td className="w-36 py-1.5 pr-3">
                    <Input aria-label={k} type="number" inputMode="numeric" value={own} placeholder={base[k] !== undefined ? String(base[k]) : t("mariadb.default")}
                      onChange={(e) => { save.reset(); setCustom({ ...custom, [k]: e.target.value }); }} />
                  </td>
                  <td className={cn("py-1.5 tabular-nums", differs && "text-amber-700 dark:text-amber-400")}>
                    {view.running[k] !== undefined ? `${view.running[k]}${unit(k)}` : "-"}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      <p className="text-xs text-slate-500">{t("mariadb.help")}</p>
      {save.isSuccess && <Alert kind="success">{t("mariadb.saved")}</Alert>}
      <ErrorAlert error={save.error} />
      <Button type="submit" disabled={save.isPending}>{save.isPending ? t("mariadb.restarting") : t("mariadb.apply")}</Button>
    </form>
  );
}
