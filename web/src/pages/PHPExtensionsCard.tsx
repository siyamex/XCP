import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Spinner } from "../components/ui";
import { useFeature } from "../auth";

/** PHP extensions the account turns on or off, from the admin's list (USR-WEB-03, ADR-0100). */
/** Only when the package has the feature, so a customer without it is not refused in the page. */
export function PHPExtensionsCard(props: { accountId: string; onStarted: (r: { job_id?: string }) => void }) {
  return useFeature("php_extensions") ? <PHPExtensionsCardInner {...props} /> : null;
}

function PHPExtensionsCardInner({ accountId, onStarted }: { accountId: string; onStarted: (r: { job_id?: string }) => void }) {
  const path = { params: { path: { id: accountId } } };
  const q = useQuery({ queryKey: ["php-extensions", accountId], queryFn: () => unwrap(api.GET("/accounts/{id}/php-extensions", path)), retry: false });
  if (q.isPending) return <Spinner />;
  if (!q.data) return null; // the package does not have the feature
  if (q.data.extensions.length === 0) return null;
  return <Form key={JSON.stringify(q.data.extensions.map((e) => [e.name, e.on]))} data={q.data} path={path} onStarted={onStarted} />;
}

type Data = { extensions: { name: string; versions: string[]; default_on: boolean; on: boolean }[] };

function Form({ data, path, onStarted }: { data: Data; path: { params: { path: { id: string } } }; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const [on, setOn] = useState<Record<string, boolean>>(Object.fromEntries(data.extensions.map((e) => [e.name, e.on])));
  const save = useMutation({
    mutationFn: () => {
      const enable = data.extensions.filter((e) => on[e.name] && !e.default_on).map((e) => e.name);
      const disable = data.extensions.filter((e) => !on[e.name] && e.default_on).map((e) => e.name);
      return unwrap(api.PUT("/accounts/{id}/php-extensions", { ...path, body: { enable, disable } }));
    },
    onSuccess: onStarted,
  });
  return (
    <Card className="space-y-3">
      <CardTitle id="php-extensions" className="scroll-mt-24">{t("phpExt.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("phpExt.help")}</p>
      <div className="grid gap-2 sm:grid-cols-2 md:grid-cols-3">
        {data.extensions.map((e) => (
          <label key={e.name} className="flex items-center gap-2 text-sm">
            <input type="checkbox" checked={!!on[e.name]} onChange={(ev) => setOn({ ...on, [e.name]: ev.target.checked })} />
            <span className="font-mono">{e.name}</span>
            <span className="text-xs text-slate-500">PHP {e.versions.join(", ")}{e.default_on ? "" : ` · ${t("phpExt.off")}`}</span>
          </label>
        ))}
      </div>
      <ErrorAlert error={save.error} />
      {save.isSuccess && <Alert kind="success">{t("common.saved")}</Alert>}
      <Button disabled={save.isPending} onClick={() => save.mutate()}>{t("common.save")}</Button>
    </Card>
  );
}
