import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

type Srv = components["schemas"]["DBServer"];
const empty = { name: "", host: "", port: "3306", admin_user: "", password: "", ca: "", client_host: "" };

/** External MariaDB servers an account's databases may live on (ADM-DB-06, ADR-0118). */
export function DbServersPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["db-servers"], queryFn: () => unwrap(api.GET("/server/db-servers")), retry: false });
  const [f, setF] = useState(empty);
  const [editing, setEditing] = useState("");
  const refresh = () => { void qc.invalidateQueries({ queryKey: ["db-servers"] }); };
  const body = () => ({ name: f.name, host: f.host, port: Number(f.port), admin_user: f.admin_user, password: f.password, ca: f.ca, client_host: f.client_host });
  const save = useMutation({
    mutationFn: () => (editing ? unwrap(api.PUT("/server/db-servers/{id}", { params: { path: { id: editing } }, body: body() })) : unwrap(api.POST("/server/db-servers", { body: body() }))),
    onSuccess: () => { setF(empty); setEditing(""); refresh(); },
  });
  const test = useMutation({ mutationFn: () => unwrap(api.POST("/server/db-servers/test", { body: body() })) });
  const makeDefault = useMutation({ mutationFn: (id: string) => unwrap(api.PUT("/server/db-default", { body: { id } })), onSuccess: refresh });
  const remove = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/server/db-servers/{id}", { params: { path: { id } } })), onSuccess: refresh });
  const set = (k: keyof typeof empty) => (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => setF({ ...f, [k]: e.target.value });
  const edit = (s: Srv) => { setEditing(s.id); setF({ name: s.name, host: s.host, port: String(s.port), admin_user: s.admin_user, password: "", ca: s.ca, client_host: s.client_host }); };
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("dbServers.title")}</h1>
      <p className="text-sm text-slate-500">{t("dbServers.intro")}</p>
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : (
        <div className="space-y-3">
          <Card className="text-sm">
            <div className="font-semibold">{t("dbServers.local")}</div>
            <div className="text-slate-500">{q.data.items.some((s) => s.default) ? t("dbServers.localOthers") : t("dbServers.localDefault")}</div>
            {q.data.items.some((s) => s.default) && <Button type="button" variant="secondary" className="mt-2" onClick={() => makeDefault.mutate("")}>{t("dbServers.makeLocalDefault")}</Button>}
          </Card>
          {q.data.items.map((s) => (
            <Card key={s.id} className="space-y-1 text-sm">
              <div className="flex flex-wrap items-center gap-3">
                <span className="font-semibold">{s.name}</span>
                {s.default && <span className="rounded-full bg-green-100 px-2 py-0.5 text-xs text-green-800 dark:bg-green-900/40 dark:text-green-300">{t("dbServers.default")}</span>}
                <span className="font-mono text-slate-500">{s.host}:{s.port}</span>
                <span className="ml-auto text-slate-500">{t("dbServers.accounts", { count: s.accounts })}</span>
              </div>
              <div className="text-xs text-slate-500">{t("dbServers.adminUser")}: {s.admin_user} · {t("dbServers.clientHost")}: {s.client_host}</div>
              <div className="flex flex-wrap gap-2 pt-1">
                {!s.default && <Button type="button" variant="secondary" onClick={() => makeDefault.mutate(s.id)}>{t("dbServers.makeDefault")}</Button>}
                <Button type="button" variant="secondary" onClick={() => edit(s)}>{t("common.edit")}</Button>
                <Button type="button" variant="ghost" disabled={s.accounts > 0} onClick={() => { if (window.confirm(t("dbServers.confirmDelete", { name: s.name }))) remove.mutate(s.id); }}>{t("common.delete")}</Button>
              </div>
            </Card>
          ))}
        </div>
      )}
      {(makeDefault.isError || remove.isError) && <ErrorAlert error={makeDefault.error ?? remove.error} />}
      <Card className="space-y-3">
        <CardTitle>{editing ? t("dbServers.edit") : t("dbServers.add")}</CardTitle>
        <form className="grid gap-3 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
          <Field id="dbs-name" label={t("dbServers.name")}><Input id="dbs-name" value={f.name} maxLength={60} onChange={set("name")} /></Field>
          <Field id="dbs-host" label={t("dbServers.host")}><Input id="dbs-host" value={f.host} placeholder="db.example.com" onChange={set("host")} /></Field>
          <Field id="dbs-port" label={t("dbServers.port")}><Input id="dbs-port" type="number" value={f.port} onChange={set("port")} /></Field>
          <Field id="dbs-user" label={t("dbServers.adminUser")}><Input id="dbs-user" autoComplete="off" value={f.admin_user} onChange={set("admin_user")} /></Field>
          <Field id="dbs-pass" label={editing ? t("dbServers.passwordKeep") : t("dbServers.password")}><Input id="dbs-pass" type="password" autoComplete="new-password" value={f.password} onChange={set("password")} /></Field>
          <Field id="dbs-client" label={t("dbServers.clientHost")}>
            <Input id="dbs-client" value={f.client_host} placeholder="203.0.113.5" onChange={set("client_host")} />
            <p className="mt-1 text-xs text-slate-500">{t("dbServers.clientHostHelp")}</p>
          </Field>
          <div className="sm:col-span-2">
            <Field id="dbs-ca" label={t("dbServers.ca")}>
              <textarea id="dbs-ca" rows={4} className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 font-mono text-xs dark:border-slate-700 dark:bg-slate-900" value={f.ca} onChange={set("ca")} />
              <p className="mt-1 text-xs text-slate-500">{t("dbServers.caHelp")}</p>
            </Field>
          </div>
          <div className="flex flex-wrap gap-2 sm:col-span-2">
            <Button type="submit" disabled={save.isPending || !f.name || !f.host || !f.admin_user || !f.client_host || (!editing && !f.password)}>{editing ? t("common.save") : t("dbServers.addButton")}</Button>
            <Button type="button" variant="secondary" disabled={test.isPending || !f.host || !f.password} onClick={() => test.mutate()}>{t("dbServers.test")}</Button>
            {editing && <Button type="button" variant="ghost" onClick={() => { setEditing(""); setF(empty); }}>{t("common.cancel")}</Button>}
          </div>
        </form>
        {test.data && <Alert kind={test.data.ok ? "success" : "error"}>{test.data.ok ? t("dbServers.testOk", { version: test.data.version }) : test.data.detail}</Alert>}
        {(save.isError || test.isError) && <ErrorAlert error={save.error ?? test.error} />}
      </Card>
    </div>
  );
}
