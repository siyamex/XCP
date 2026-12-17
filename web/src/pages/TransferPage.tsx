import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Button, Card, CardTitle, Field, Input } from "../components/ui";
import { fmtDateTime } from "../lib/format";
import { generatePassword } from "../lib/password";

type Source = components["schemas"]["TransferSource"];
type TestResult = { fingerprint: string; pinned: boolean; panel: string; accounts: { user: string; domain: string; plan: string }[] };

const selectClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Transfers from other servers over SSH (ADM-MIG-04, ADR-0063). */
export function TransferPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const sources = useQuery({ queryKey: ["transfer-sources"], queryFn: () => unwrap(api.GET("/transfers/sources")) });
  const transfers = useQuery({
    queryKey: ["transfers"], queryFn: () => unwrap(api.GET("/transfers")),
    refetchInterval: (q) => (q.state.data?.items.some((x) => x.status === "running") ? 3000 : false),
  });
  const [form, setForm] = useState({ name: "", host: "", port: "22", username: "root", password: "" });
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/transfers/sources", { body: { ...form, port: Number(form.port) || 22 } })),
    onSuccess: () => { setForm({ name: "", host: "", port: "22", username: "root", password: "" }); void qc.invalidateQueries({ queryKey: ["transfer-sources"] }); },
  });
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("transfers.title")}</h1>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("transfers.intro")}</p>
      <Card className="space-y-3">
        <CardTitle id="add" className="scroll-mt-24">{t("transfers.add")}</CardTitle>
        <form className="grid items-end gap-3 sm:grid-cols-3 lg:grid-cols-6" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
          <Field id="ts-name" label={t("transfers.name")}><Input id="ts-name" required value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></Field>
          <Field id="ts-host" label={t("transfers.host")}><Input id="ts-host" required value={form.host} onChange={(e) => setForm({ ...form, host: e.target.value })} /></Field>
          <Field id="ts-port" label={t("transfers.port")}><Input id="ts-port" value={form.port} onChange={(e) => setForm({ ...form, port: e.target.value })} /></Field>
          <Field id="ts-user" label={t("transfers.user")}><Input id="ts-user" value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} /></Field>
          <Field id="ts-pw" label={t("transfers.password")}><Input id="ts-pw" type="password" autoComplete="off" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} /></Field>
          <div><Button type="submit" disabled={add.isPending}>{t("transfers.addButton")}</Button></div>
        </form>
        <ErrorAlert error={add.error} />
      </Card>
      {sources.data?.items.map((s) => <SourceCard key={s.id} source={s} />)}
      <Card className="space-y-3">
        <CardTitle id="transfers" className="scroll-mt-24">{t("transfers.done")}</CardTitle>
        {transfers.data?.items.length === 0 && <p className="text-sm text-slate-500">{t("transfers.none")}</p>}
        {transfers.data?.items.map((x) => (
          <details key={x.id} className="rounded-xl border border-slate-200 p-3 dark:border-slate-800">
            <summary className="cursor-pointer text-sm">
              <span className="font-medium">{x.source}: {x.remote_user} → {x.username}</span> · {fmtDateTime(x.created_at)} ·{" "}
              <span className={x.status === "failed" ? "text-red-700 dark:text-red-400" : x.status === "ok" ? "text-emerald-700 dark:text-emerald-400" : ""}>{t(`imports.statuses.${x.status}`)}</span>
              {x.import_id && <> · <a className="text-blue-700 hover:underline dark:text-blue-400" href="/imports#imports">{t("transfers.seeImport")}</a></>}
            </summary>
            <pre className="mt-2 max-h-60 overflow-auto rounded-xl bg-slate-950 p-3 font-mono text-xs text-slate-100">{x.log.join("\n")}</pre>
          </details>
        ))}
      </Card>
    </div>
  );
}

function SourceCard({ source }: { source: Source }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const refresh = () => void qc.invalidateQueries({ queryKey: ["transfer-sources"] });
  const path = { params: { path: { id: source.id } } };
  const test = useMutation({ mutationFn: () => unwrap(api.POST("/transfers/sources/{id}/test", path)) as Promise<TestResult>, onSuccess: refresh });
  const forget = useMutation({ mutationFn: () => unwrap(api.POST("/transfers/sources/{id}/forget-host-key", path)), onSuccess: refresh });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/transfers/sources/{id}", path)), onSuccess: refresh });
  const packages = useQuery({ queryKey: ["packages"], queryFn: () => unwrap(api.GET("/packages")) });
  const [chosen, setChosen] = useState<Record<string, string>>({}); // user -> new name
  const [pkg, setPkg] = useState("");
  const [password, setPassword] = useState(generatePassword());
  const start = useMutation({
    mutationFn: () => unwrap(api.POST("/transfers", { body: {
      source_id: source.id, package_id: pkg || packages.data?.items[0]?.id || "", password,
      accounts: Object.entries(chosen).map(([user, username]) => ({ user, username: username === user ? "" : username })),
    } })),
    onSuccess: () => { setChosen({}); void qc.invalidateQueries({ queryKey: ["transfers"] }); },
  });
  const r = test.data;
  return (
    <Card className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <CardTitle>{source.name}</CardTitle>
          <p className="text-sm text-slate-500">{source.username}@{source.host}:{source.port}{source.fingerprint ? ` · ${source.fingerprint}` : ` · ${t("transfers.notTested")}`}</p>
        </div>
        <div className="flex gap-2">
          <Button variant="secondary" disabled={test.isPending} onClick={() => test.mutate()}>{t("transfers.test")}</Button>
          {source.fingerprint && <Button variant="ghost" onClick={() => window.confirm(t("transfers.confirmForget")) && forget.mutate()}>{t("transfers.forget")}</Button>}
          <Button variant="ghost" onClick={() => window.confirm(t("transfers.confirmDelete", { name: source.name })) && remove.mutate()}>{t("common.delete")}</Button>
        </div>
      </div>
      <Field id={`pk-${source.id}`} label={t("transfers.publicKey")}>
        <textarea id={`pk-${source.id}`} readOnly rows={2} className={`${selectClass} font-mono text-xs`} value={source.public_key} />
      </Field>
      <ErrorAlert error={test.error ?? forget.error ?? remove.error} />
      {r && (
        <div className="space-y-3">
          {r.pinned && <p className="rounded-xl bg-amber-50 p-3 text-sm text-amber-900 dark:bg-amber-950/40 dark:text-amber-200">{t("transfers.pinned", { fp: r.fingerprint })}</p>}
          <table className="w-full text-left text-sm">
            <thead className="text-slate-500"><tr><th className="py-1" /><th>{t("transfers.account")}</th><th>{t("transfers.domain")}</th><th>{t("transfers.newName")}</th></tr></thead>
            <tbody>
              {r.accounts.map((a) => (
                <tr key={a.user} className="border-t border-slate-100 dark:border-slate-800">
                  <td className="py-1"><input type="checkbox" aria-label={a.user} checked={a.user in chosen}
                    onChange={(e) => { const c = { ...chosen }; if (e.target.checked) c[a.user] = a.user; else delete c[a.user]; setChosen(c); }} /></td>
                  <td className="font-mono">{a.user}</td>
                  <td>{a.domain}</td>
                  <td>{a.user in chosen && <Input aria-label={t("transfers.newName")} value={chosen[a.user]} onChange={(e) => setChosen({ ...chosen, [a.user]: e.target.value })} />}</td>
                </tr>
              ))}
            </tbody>
          </table>
          <form className="grid items-end gap-3 sm:grid-cols-3" onSubmit={(e) => { e.preventDefault(); start.mutate(); }}>
            <Field id={`tp-${source.id}`} label={t("imports.package")}>
              <select id={`tp-${source.id}`} className={selectClass} value={pkg || packages.data?.items[0]?.id} onChange={(e) => setPkg(e.target.value)}>
                {packages.data?.items.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
              </select>
            </Field>
            <Field id={`tw-${source.id}`} label={t("imports.password")}><Input id={`tw-${source.id}`} required value={password} onChange={(e) => setPassword(e.target.value)} /></Field>
            <div><Button type="submit" disabled={start.isPending || Object.keys(chosen).length === 0}>{t("transfers.start", { count: Object.keys(chosen).length })}</Button></div>
          </form>
          <ErrorAlert error={start.error} />
        </div>
      )}
    </Card>
  );
}
