import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

/** The MariaDB upgrade wizard (ADM-DB-05): the versions, a dump first, then the upgrade. */
export function MariaDBUpgradeCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [confirm, setConfirm] = useState("");
  const q = useQuery({
    queryKey: ["mysql-upgrade"],
    queryFn: () => unwrap(api.GET("/server/mysql/upgrade")),
    retry: false,
    refetchInterval: (query) => (query.state.data?.running ? 3000 : false),
  });
  const start = useMutation({
    mutationFn: () => unwrap(api.POST("/server/mysql/upgrade", { body: { confirm } })),
    onSuccess: () => { setConfirm(""); void qc.invalidateQueries({ queryKey: ["mysql-upgrade"] }); },
  });
  const p = q.data;
  const last = p?.last;
  return (
    <Card className="space-y-4">
      <CardTitle id="upgrade" className="scroll-mt-24">{t("dbUpgrade.title")}</CardTitle>
      {q.isPending ? <Spinner /> : !p ? <ErrorAlert error={q.error} /> : (
        <>
          <dl className="grid gap-x-6 gap-y-1 text-sm sm:grid-cols-2">
            <dt className="text-slate-500">{t("dbUpgrade.installed")}</dt><dd data-testid="upgrade-installed">{p.installed}</dd>
            <dt className="text-slate-500">{t("dbUpgrade.candidate")}</dt><dd>{p.candidate || t("dbUpgrade.none")}</dd>
            <dt className="text-slate-500">{t("dbUpgrade.data")}</dt><dd>{p.data_mb} MB</dd>
            <dt className="text-slate-500">{t("dbUpgrade.free")}</dt><dd>{p.free_mb} MB</dd>
          </dl>
          <p className="text-sm text-slate-500">{p.available ? t("dbUpgrade.available") : t("dbUpgrade.current")}</p>
          {!p.ready && <Alert kind="info">{p.reason}</Alert>}
          {p.running && <Alert kind="info">{t("dbUpgrade.running", { pct: last?.progress ?? 0 })}</Alert>}
          {last && !p.running && (
            <Alert kind={last.status === "succeeded" ? "success" : "error"}>
              {t(`dbUpgrade.last.${last.status === "succeeded" ? "ok" : "failed"}`)}
              {last.error ? `: ${last.error}` : ""}
              {last.result && typeof last.result.backup === "string" ? ` ${t("dbUpgrade.dumpAt", { dir: p.backup_dir, name: last.result.backup })}` : ""}
            </Alert>
          )}
          <Alert kind="info">{t("dbUpgrade.warning")}</Alert>
          <form className="flex flex-wrap items-end gap-3" onSubmit={(e) => { e.preventDefault(); start.mutate(); }}>
            <Field id="up-confirm" label={t("dbUpgrade.confirm")}>
              <Input id="up-confirm" autoComplete="off" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
            </Field>
            <Button type="submit" disabled={confirm !== "upgrade" || !p.ready || p.running || start.isPending}>{t("dbUpgrade.start")}</Button>
          </form>
          {start.isError && <ErrorAlert error={start.error} />}
          {p.dumps.length > 0 && (
            <div className="text-sm">
              <div className="font-medium">{t("dbUpgrade.dumps", { dir: p.backup_dir })}</div>
              <ul className="mt-1 text-slate-500">
                {p.dumps.map((d) => <li key={d.name}>{d.name} · {(d.bytes / 1048576).toFixed(1)} MB</li>)}
              </ul>
            </div>
          )}
        </>
      )}
    </Card>
  );
}
