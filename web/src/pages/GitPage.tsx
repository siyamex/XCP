import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { fmtDateTime } from "../lib/format";

type Repo = components["schemas"]["GitRepo"];

const statusStyle: Record<string, string> = {
  ok: "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-200",
  failed: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
  running: "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200",
  cloning: "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200",
  "": "bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300",
};

/** Git repositories with deploys (USR-APP-06). */
export function GitPage() {
  const { t } = useTranslation();
  const me = useMe();
  if (me.isPending) return <Spinner />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("git.title")}</h1>
      {me.data?.account_id ? <GitPanel accountId={me.data.account_id} /> : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

export function GitPanel({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["git", accountId];
  const list = useQuery({
    queryKey: key, retry: false,
    queryFn: () => unwrap(api.GET("/accounts/{id}/git", { params: { path: { id: accountId } } })),
    refetchInterval: (q) => (q.state.data?.items.some((r) => r.status === "running" || r.status === "cloning") ? 2000 : false),
  });
  const [form, setForm] = useState({ name: "", remote: "", branch: "main" });
  const [shown, setShown] = useState<Repo>();
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/git", { params: { path: { id: accountId } }, body: form })),
    onSuccess: (r) => { setShown(r); setForm({ name: "", remote: "", branch: "main" }); void qc.invalidateQueries({ queryKey: key }); },
  });
  return (
    <>
      <Card className="space-y-3">
        <CardTitle id="add" className="scroll-mt-24">{t("git.add")}</CardTitle>
        <p className="text-sm text-slate-500">{t("git.help")}</p>
        <form className="grid gap-3 sm:grid-cols-4" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
          <Field id="g-name" label={t("git.name")}><Input id="g-name" required value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="site" /></Field>
          <Field id="g-remote" label={t("git.remote")}><Input id="g-remote" value={form.remote} onChange={(e) => setForm({ ...form, remote: e.target.value })} placeholder="git@github.com:you/site.git" /></Field>
          <Field id="g-branch" label={t("git.branch")}><Input id="g-branch" required value={form.branch} onChange={(e) => setForm({ ...form, branch: e.target.value })} /></Field>
          <div className="flex items-end"><Button type="submit" disabled={add.isPending}>{t("git.create")}</Button></div>
        </form>
        <ErrorAlert error={add.error} />
        {shown?.secret && <SecretNotice repo={shown} onClose={() => setShown(undefined)} />}
      </Card>
      {list.isPending ? <Spinner /> : !list.data ? <ErrorAlert error={list.error} /> : list.data.items.length === 0
        ? <p className="text-sm text-slate-500">{t("git.none")}</p>
        : list.data.items.map((r) => <RepoCard key={r.id} repo={r} accountId={accountId} onSecret={setShown} />)}
      <Card className="space-y-2">
        <CardTitle>{t("git.configTitle")}</CardTitle>
        <p className="text-sm text-slate-500">{t("git.configHelp")}</p>
        <pre className="rounded-xl bg-slate-950 p-3 font-mono text-xs text-slate-100">{"# .xcp.yml\ndeploy:\n  - composer install --no-dev --no-interaction\n  - rsync -a --delete --exclude .git ./public/ ~/public_html/"}</pre>
      </Card>
    </>
  );
}

function webhookURL(path: string) {
  return `${location.origin}${path}`;
}

function SecretNotice({ repo, onClose }: { repo: Repo; onClose: () => void }) {
  const { t } = useTranslation();
  return (
    <Alert kind="success">
      <p className="font-medium">{t("git.secretOnce")}</p>
      <dl className="mt-2 grid gap-1 text-xs">
        <div><dt className="inline font-medium">{t("git.webhook")}: </dt><dd className="inline break-all font-mono">{webhookURL(repo.webhook)}</dd></div>
        <div><dt className="inline font-medium">{t("git.secret")}: </dt><dd className="inline break-all font-mono">{repo.secret}</dd></div>
      </dl>
      <Button variant="ghost" onClick={onClose}>{t("common.continue")}</Button>
    </Alert>
  );
}

function RepoCard({ repo, accountId, onSecret }: { repo: Repo; accountId: string; onSecret: (r: Repo) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const refresh = () => void qc.invalidateQueries({ queryKey: ["git", accountId] });
  const [jobId, setJobId] = useState<string>();
  const deploy = useMutation({
    mutationFn: () => unwrap(api.POST("/git/{id}/deploy", { params: { path: { id: repo.id } } })),
    onSuccess: (r) => { setJobId(r.job_id || undefined); refresh(); },
  });
  const job = useQuery({
    queryKey: ["job", jobId], enabled: !!jobId,
    queryFn: () => unwrap(api.GET("/jobs/{id}", { params: { path: { id: jobId! } } })),
    refetchInterval: (q) => (q.state.data && ["succeeded", "failed"].includes(q.state.data.status) ? false : 1500),
  });
  const secret = useMutation({ mutationFn: () => unwrap(api.POST("/git/{id}/secret", { params: { path: { id: repo.id } } })), onSuccess: onSecret });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/git/{id}", { params: { path: { id: repo.id } } })), onSuccess: refresh });
  const output = (job.data?.result as { output?: string } | null)?.output;
  return (
    <Card className="space-y-3">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <CardTitle>{repo.name}</CardTitle>
          <p className="text-xs text-slate-500"><span className="font-mono">{repo.path}</span> · {repo.remote || t("git.local")} · {repo.branch}</p>
        </div>
        <span className={cn("rounded-full px-2 py-0.5 text-xs", statusStyle[repo.status] ?? statusStyle[""])}>{t(`git.status.${repo.status || "none"}`)}</span>
      </div>
      {repo.detail && <p className="text-sm">{repo.detail}{repo.deployed_at && <span className="text-slate-500"> · {fmtDateTime(repo.deployed_at)}</span>}</p>}
      {repo.remote && (
        <div className="space-y-1">
          <p className="text-xs font-medium">{t("git.deployKey")}</p>
          <p className="break-all rounded-xl bg-slate-100 p-2 font-mono text-[11px] dark:bg-slate-800">{repo.deploy_key}</p>
          <p className="text-xs text-slate-500">{t("git.deployKeyHelp")} {t("git.webhookHelp")} <span className="break-all font-mono">{webhookURL(repo.webhook)}</span></p>
        </div>
      )}
      <div className="flex flex-wrap gap-2">
        <Button disabled={deploy.isPending || repo.status === "running" || repo.status === "cloning"} onClick={() => deploy.mutate()}>{t("git.deploy")}</Button>
        <Button variant="secondary" disabled={secret.isPending} onClick={() => secret.mutate()}>{t("git.newSecret")}</Button>
        <Button variant="ghost" disabled={remove.isPending} onClick={() => { if (window.confirm(t("git.confirmRemove", { name: repo.name }))) remove.mutate(); }}>{t("common.delete")}</Button>
      </div>
      <ErrorAlert error={deploy.error ?? secret.error ?? remove.error} />
      {output !== undefined && <pre className="max-h-80 overflow-auto rounded-xl bg-slate-950 p-3 font-mono text-xs text-slate-100">{output || t("devtools.noOutput")}</pre>}
    </Card>
  );
}
