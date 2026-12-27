import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice, useJob } from "../components/JobNotice";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";

type App = components["schemas"]["WebApp"];
type Overview = components["schemas"]["AppsOverview"];
type Kind = App["kind"];
const entryLabel = { node: "apps.entryNode", python: "apps.entryPython", ruby: "apps.entryRuby", container: "apps.entryContainer" } as const;

const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

const stateStyle: Record<string, string> = {
  active: "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-200",
  failed: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
  activating: "bg-amber-100 text-amber-800 dark:bg-amber-900/40 dark:text-amber-200",
};

/** "KEY=value" lines to a map, and back. */
export function parseEnv(text: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of text.split("\n")) {
    const l = line.trim();
    if (!l || l.startsWith("#")) continue;
    const i = l.indexOf("=");
    if (i > 0) out[l.slice(0, i).trim()] = l.slice(i + 1);
  }
  return out;
}

function envText(env: Record<string, string>) {
  return Object.keys(env).sort().map((k) => `${k}=${env[k]}`).join("\n");
}

/** Node.js, Python, Ruby and container apps (USR-APP-03, 04, 05, 08; ADR-0059, ADR-0194, ADR-0201). */
export function AppsPage() {
  const { t } = useTranslation();
  const me = useMe();
  if (me.isPending) return <Spinner />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("apps.title")}</h1>
      {me.data?.account_id ? <AppsPanel accountId={me.data.account_id} /> : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

export function AppsPanel({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["apps", accountId];
  const [jobId, setJobId] = useState<string>();
  const q = useQuery({
    queryKey: key, retry: false,
    queryFn: () => unwrap(api.GET("/accounts/{id}/apps", { params: { path: { id: accountId } } })),
    refetchInterval: (s) => (s.state.data?.apps.some((a) => a.state === "activating") ? 2000 : false),
  });
  const refresh = () => void qc.invalidateQueries({ queryKey: key });
  const started = (r: { job_id?: string }) => { setJobId(r.job_id); refresh(); };
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const o = q.data;
  return (
    <>
      <p className="text-sm text-slate-600 dark:text-slate-400">
        {t("apps.intro")} {t("apps.runtimes", { node: o.node || t("apps.missing"), python: o.python || t("apps.missing"), ruby: o.ruby || t("apps.missing"), podman: o.podman || t("apps.missing") })}
      </p>
      {o.settings !== "ok" && <Alert kind="info">{o.settings}</Alert>}
      <JobNotice jobId={jobId} onDone={refresh} />
      <CreateCard accountId={accountId} o={o} onStarted={started} />
      {o.apps.length === 0 ? <p className="text-sm text-slate-500">{t("apps.none")}</p>
        : o.apps.map((a) => <AppCard key={a.id} app={a} onStarted={started} onChanged={refresh} />)}
    </>
  );
}

function CreateCard({ accountId, o, onStarted }: { accountId: string; o: Overview; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const [form, setForm] = useState({ domain_id: "", kind: "node" as Kind, mode: "wsgi" as "wsgi" | "asgi", port: "80", root: "", entry: "" });
  const domain = o.domains.find((d) => d.id === form.domain_id) ?? o.domains[0];
  const root = form.root || (domain ? `apps/${domain.name}` : "");
  const entry = form.entry || { node: "server.js", python: "app:app", ruby: "config.ru", container: "docker.io/library/nginx:stable" }[form.kind];
  const mode = { python: form.mode, container: form.port, node: "", ruby: "" }[form.kind];
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/apps", {
      params: { path: { id: accountId } },
      body: { domain_id: domain?.id ?? "", kind: form.kind, mode, root, entry },
    })),
    onSuccess: (r) => { setForm({ ...form, domain_id: "", root: "", entry: "" }); onStarted(r); },
  });
  if (o.domains.length === 0 || o.apps.length >= o.max_apps) return null;
  return (
    <Card className="space-y-3">
      <CardTitle id="add" className="scroll-mt-24">{t("apps.add")}</CardTitle>
      <p className="text-sm text-slate-500">{t("apps.addHelp")}{form.kind === "ruby" && <> {t("apps.rubyHelp")}</>}{form.kind === "container" && <> {t("apps.containerHelp")}</>}</p>
      <form className="grid gap-3 sm:grid-cols-2 lg:grid-cols-5" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
        <Field id="ap-domain" label={t("apps.domain")}>
          <select id="ap-domain" className={selectClass} value={domain?.id} onChange={(e) => setForm({ ...form, domain_id: e.target.value, root: "" })}>
            {o.domains.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
          </select>
        </Field>
        <Field id="ap-kind" label={t("apps.kind")}>
          <select id="ap-kind" className={selectClass} value={form.kind} onChange={(e) => setForm({ ...form, kind: e.target.value as Kind, entry: "" })}>
            <option value="node">Node.js</option>
            <option value="python">Python</option>
            <option value="ruby">Ruby (Rack)</option>
            {o.podman && <option value="container">{t("apps.container")}</option>}
          </select>
        </Field>
        {form.kind === "container" && (
          <Field id="ap-port" label={t("apps.containerPort")}><Input id="ap-port" inputMode="numeric" value={form.port} onChange={(e) => setForm({ ...form, port: e.target.value })} /></Field>
        )}
        {form.kind === "python" && (
          <Field id="ap-mode" label={t("apps.mode")}>
            <select id="ap-mode" className={selectClass} value={form.mode} onChange={(e) => setForm({ ...form, mode: e.target.value as "wsgi" | "asgi" })}>
              <option value="wsgi">{t("apps.wsgi")}</option>
              <option value="asgi">{t("apps.asgi")}</option>
            </select>
          </Field>
        )}
        <Field id="ap-root" label={t("apps.root")}><Input id="ap-root" value={root} onChange={(e) => setForm({ ...form, root: e.target.value })} /></Field>
        <Field id="ap-entry" label={t(entryLabel[form.kind])}>
          <Input id="ap-entry" value={entry} onChange={(e) => setForm({ ...form, entry: e.target.value })} />
        </Field>
        <div className="flex items-end"><Button type="submit" disabled={add.isPending}>{t("apps.create")}</Button></div>
      </form>
      <ErrorAlert error={add.error} />
    </Card>
  );
}

function AppCard({ app, onStarted, onChanged }: { app: App; onStarted: (r: { job_id?: string }) => void; onChanged: () => void }) {
  const { t } = useTranslation();
  const path = { params: { path: { id: app.id } } };
  const [editing, setEditing] = useState(false);
  const [showLogs, setShowLogs] = useState(false);
  const run = useMutation({ mutationFn: (on: boolean) => unwrap(on ? api.POST("/apps/{id}/start", path) : api.POST("/apps/{id}/stop", path)), onSuccess: onStarted });
  const restart = useMutation({ mutationFn: () => unwrap(api.POST("/apps/{id}/restart", path)), onSuccess: onChanged });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/apps/{id}", path)), onSuccess: onStarted });
  const install = useMutation({ mutationFn: () => unwrap(api.POST("/apps/{id}/install", path)) });
  const installJob = useJob(install.data?.job_id, onChanged);
  const installing = !!installJob && installJob.status !== "succeeded" && installJob.status !== "failed";
  const output = installJob?.status === "succeeded" ? String((installJob.result as { output?: string } | undefined)?.output ?? "") : installJob?.status === "failed" ? installJob.error ?? "" : "";
  return (
    <Card className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <CardTitle>{app.domain}</CardTitle>
          <p className="text-sm text-slate-500">
            {{ node: "Node.js", python: `Python (${app.mode.toUpperCase()})`, ruby: "Ruby", container: t("apps.containerOf", { port: app.mode }) }[app.kind]} · ~/{app.root} · {app.entry} · {t("apps.port", { port: app.port })}
          </p>
        </div>
        <span className={cn("rounded-full px-2 py-0.5 text-xs font-medium", stateStyle[app.state] ?? "bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300")}>
          {app.enabled ? (app.state || t("apps.unknown")) : t("apps.stopped")}
        </span>
      </div>
      <div className="flex flex-wrap gap-2">
        <Button variant="secondary" disabled={run.isPending} onClick={() => run.mutate(!app.enabled)}>{app.enabled ? t("apps.stop") : t("apps.start")}</Button>
        {app.enabled && <Button variant="ghost" disabled={restart.isPending} onClick={() => restart.mutate()}>{t("apps.restart")}</Button>}
        <Button variant="ghost" disabled={install.isPending || installing} onClick={() => install.mutate()}>{t({ node: "apps.installNode", python: "apps.installPython", ruby: "apps.installRuby", container: "apps.installContainer" }[app.kind])}</Button>
        <Button variant="ghost" onClick={() => setShowLogs(!showLogs)}>{showLogs ? t("apps.hideLogs") : t("apps.logs")}</Button>
        <Button variant="ghost" onClick={() => setEditing(!editing)}>{editing ? t("common.cancel") : t("apps.settings")}</Button>
        <Button variant="ghost" disabled={remove.isPending} onClick={() => window.confirm(t("apps.confirmDelete", { domain: app.domain })) && remove.mutate()}>{t("common.delete")}</Button>
      </div>
      <ErrorAlert error={run.error ?? restart.error ?? remove.error ?? install.error} />
      {installing && <p className="text-sm text-slate-500">{t("apps.installing")}</p>}
      {output && <pre className={cn("max-h-64 overflow-auto rounded p-3 font-mono text-xs", installJob?.status === "failed" ? "bg-red-950 text-red-100" : "bg-slate-950 text-slate-100")}>{output}</pre>}
      {editing && <EditForm app={app} onSaved={(r) => { setEditing(false); onStarted(r); }} />}
      {showLogs && <Logs id={app.id} />}
    </Card>
  );
}

function EditForm({ app, onSaved }: { app: App; onSaved: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const [form, setForm] = useState({ mode: app.mode, root: app.root, entry: app.entry, env: envText(app.env) });
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/apps/{id}", {
      params: { path: { id: app.id } },
      body: { mode: form.mode, root: form.root, entry: form.entry, env: parseEnv(form.env) },
    })),
    onSuccess: onSaved,
  });
  return (
    <form className="space-y-3 rounded-xl bg-slate-50 p-3 dark:bg-slate-900/50" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
      <div className="grid gap-3 sm:grid-cols-3">
        {app.kind === "python" && (
          <Field id={`m-${app.id}`} label={t("apps.mode")}>
            <select id={`m-${app.id}`} className={selectClass} value={form.mode} onChange={(e) => setForm({ ...form, mode: e.target.value })}>
              <option value="wsgi">{t("apps.wsgi")}</option>
              <option value="asgi">{t("apps.asgi")}</option>
            </select>
          </Field>
        )}
        {app.kind === "container" && (
          <Field id={`p-${app.id}`} label={t("apps.containerPort")}><Input id={`p-${app.id}`} inputMode="numeric" value={form.mode} onChange={(e) => setForm({ ...form, mode: e.target.value })} /></Field>
        )}
        <Field id={`r-${app.id}`} label={t("apps.root")}><Input id={`r-${app.id}`} value={form.root} onChange={(e) => setForm({ ...form, root: e.target.value })} /></Field>
        <Field id={`e-${app.id}`} label={t(entryLabel[app.kind])}>
          <Input id={`e-${app.id}`} value={form.entry} onChange={(e) => setForm({ ...form, entry: e.target.value })} />
        </Field>
      </div>
      <Field id={`v-${app.id}`} label={t("apps.env")}>
        <textarea id={`v-${app.id}`} rows={5} className={cn(selectClass, "font-mono")} placeholder="API_KEY=..." value={form.env} onChange={(e) => setForm({ ...form, env: e.target.value })} />
      </Field>
      <p className="text-xs text-slate-500">{t("apps.envHelp")}</p>
      <ErrorAlert error={save.error} />
      <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
    </form>
  );
}

function Logs({ id }: { id: string }) {
  const { t } = useTranslation();
  const q = useQuery({
    queryKey: ["app-logs", id], refetchInterval: 5000,
    queryFn: () => unwrap(api.GET("/apps/{id}/logs", { params: { path: { id }, query: { lines: 200 } } })),
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  return <pre className="max-h-96 overflow-auto rounded-xl bg-slate-950 p-3 font-mono text-xs text-slate-100">{q.data.text || t("apps.noLogs")}</pre>;
}
