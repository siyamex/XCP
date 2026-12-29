import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

/** The account's own Redis (USR-DB-09, ADR-0065). */
export function RedisPage() {
  const { t } = useTranslation();
  const me = useMe();
  if (me.isPending) return <Spinner />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("redis.title")}</h1>
      {me.data?.account_id ? <RedisPanel accountId={me.data.account_id} /> : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

export function RedisPanel({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["redis", accountId];
  const path = { params: { path: { id: accountId } } };
  const q = useQuery({ queryKey: key, retry: false, queryFn: () => unwrap(api.GET("/accounts/{id}/redis", path)) });
  const [memory, setMemory] = useState<string>();
  const [engine, setEngine] = useState<"redis" | "memcached">();
  const [jobId, setJobId] = useState<string>();
  const set = useMutation({
    mutationFn: (enabled: boolean) => unwrap(api.PUT("/accounts/{id}/redis", { ...path, body: { enabled, memory_mb: Number(memory ?? q.data?.memory_mb ?? 64), engine: engine ?? q.data?.engine } })),
    onSuccess: (r) => setJobId(r.job_id),
  });
  const flush = useMutation({ mutationFn: () => unwrap(api.POST("/accounts/{id}/redis/flush", path)), onSuccess: () => void qc.invalidateQueries({ queryKey: key }) });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const r = q.data;
  const name = r.engine === "memcached" ? "Memcached" : "Redis";
  const snippet = r.engine === "memcached"
    ? `# ${t("redis.socket")}\n${r.socket}\n\n# PHP (memcached extension)\n$m = new Memcached();\n$m->addServer('${r.socket}', 0);`
    : `# ${t("redis.socket")}\n${r.socket}\n\n# WordPress (Redis Object Cache) in wp-config.php\ndefine('WP_REDIS_SCHEME', 'unix');\ndefine('WP_REDIS_PATH', '${r.socket}');`;
  return (
    <>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("redis.intro")}</p>
      <JobNotice jobId={jobId} onDone={() => void qc.invalidateQueries({ queryKey: key })} />
      <Card className="space-y-4">
        <CardTitle id="redis" className="scroll-mt-24">{r.enabled ? t("redis.on", { name, state: r.active || "…" }) : t("redis.off")}</CardTitle>
        {r.enabled && r.active === "active" && (
          <p className="text-sm text-slate-500">{t("redis.usage", { used: (r.used_bytes / (1 << 20)).toFixed(1), max: r.memory_mb, keys: r.keys })}</p>
        )}
        <form className="flex flex-wrap items-end gap-3" onSubmit={(e) => { e.preventDefault(); set.mutate(true); }}>
          <Field id="rd-engine" label={t("redis.engine")}>
            <select id="rd-engine" className="rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={engine ?? r.engine} onChange={(e) => setEngine(e.target.value as "redis" | "memcached")}>
              <option value="redis">Redis</option>
              <option value="memcached">Memcached</option>
            </select>
          </Field>
          <Field id="rd-mem" label={t("redis.memory", { max: r.max_mb })}>
            <Input id="rd-mem" type="number" min={8} max={r.max_mb} value={memory ?? String(r.memory_mb)} onChange={(e) => setMemory(e.target.value)} />
          </Field>
          <Button type="submit" disabled={set.isPending}>{r.enabled ? t("common.save") : t("redis.turnOn")}</Button>
          {r.enabled && <Button type="button" variant="secondary" disabled={set.isPending} onClick={() => set.mutate(false)}>{t("redis.turnOff")}</Button>}
          {r.enabled && <Button type="button" variant="ghost" disabled={flush.isPending} onClick={() => window.confirm(t("redis.confirmFlush")) && flush.mutate()}>{t("redis.flush")}</Button>}
        </form>
        <ErrorAlert error={set.error ?? flush.error} />
        <div className="space-y-2">
          <p className="text-sm font-medium">{t("redis.connect")}</p>
          <pre className="overflow-x-auto rounded-xl bg-slate-950 p-3 font-mono text-xs text-slate-100">{snippet}</pre>
        </div>
      </Card>
    </>
  );
}
