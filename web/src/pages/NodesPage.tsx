import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

type Node = components["schemas"]["Node"];
type Bundle = components["schemas"]["NodeBundle"];
const empty = { name: "", address: "", public_ip: "", outbound: false, group: "", max_accounts: 0 };

/** Nodes: other servers that accounts may live on (multi-node, stage 1, ADR-0119). */
export function NodesPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["nodes"], queryFn: () => unwrap(api.GET("/server/nodes")), retry: false, refetchInterval: 30_000 });
  const [f, setF] = useState(empty);
  const [editing, setEditing] = useState("");
  const [bundle, setBundle] = useState<{ node: string; b: Bundle }>();
  const refresh = () => { void qc.invalidateQueries({ queryKey: ["nodes"] }); };
  const save = useMutation({
    mutationFn: async () => {
      if (editing) return { node: await unwrap(api.PUT("/server/nodes/{id}", { params: { path: { id: editing } }, body: f })), bundle: undefined };
      return unwrap(api.POST("/server/nodes", { body: f }));
    },
    onSuccess: (r) => { setF(empty); setEditing(""); if (r.bundle) setBundle({ node: r.node.name, b: r.bundle }); refresh(); },
  });
  const reissue = useMutation({ mutationFn: (n: Node) => unwrap(api.POST("/server/nodes/{id}/bundle", { params: { path: { id: n.id } } })).then((b) => ({ node: n.name, b })), onSuccess: (r) => setBundle(r) });
  const check = useMutation({ mutationFn: (id: string) => unwrap(api.POST("/server/nodes/{id}/check", { params: { path: { id } } })), onSuccess: refresh });
  const remove = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/server/nodes/{id}", { params: { path: { id } } })), onSuccess: refresh });
  const sync = useMutation({ mutationFn: () => unwrap(api.POST("/server/nodes/sync-config")) });
  const set = (k: keyof typeof empty) => (e: React.ChangeEvent<HTMLInputElement>) => setF({ ...f, [k]: e.target.value });
  const download = () => {
    if (!bundle) return;
    const blob = new Blob([JSON.stringify(bundle.b, null, 2)], { type: "application/json" });
    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = "node-bundle.json";
    a.click();
    URL.revokeObjectURL(a.href);
  };
  const tone = (s: string) => (s === "online" ? "bg-green-100 text-green-800 dark:bg-green-900/40 dark:text-green-300" : s === "pending" ? "bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-400" : "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-300");
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("nodes.title")}</h1>
      <p className="text-sm text-slate-500">{t("nodes.intro")}</p>
      <Alert kind="info">{t("nodes.limits")}</Alert>
      <Card className="space-y-2">
        <CardTitle>{t("nodes.syncTitle")}</CardTitle>
        <p className="text-sm text-slate-500">{t("nodes.syncHelp")}</p>
        <ErrorAlert error={sync.error} />
        {sync.data?.items.map((n) => (
          <Alert key={n.node} kind={n.ok ? "info" : "error"}>{n.node}: {n.ok ? n.pushed.join(", ") : n.detail}</Alert>
        ))}
        {sync.data && sync.data.items.length === 0 && <Alert kind="info">{t("nodes.syncNone")}</Alert>}
        <div><Button variant="secondary" disabled={sync.isPending} onClick={() => sync.mutate()}>{t("nodes.syncNow")}</Button></div>
      </Card>
      {bundle && (
        <Card className="space-y-2">
          <CardTitle>{t("nodes.bundleTitle", { name: bundle.node })}</CardTitle>
          <p className="text-sm text-slate-500">{t("nodes.bundleHelp")}</p>
          <pre className="max-h-48 overflow-auto rounded-xl bg-slate-100 p-2 text-xs dark:bg-slate-800">{bundle.b.command}</pre>
          <div className="flex gap-2"><Button type="button" onClick={download}>{t("nodes.download")}</Button><Button type="button" variant="ghost" onClick={() => setBundle(undefined)}>{t("nodes.bundleDone")}</Button></div>
        </Card>
      )}
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : q.data.items.length === 0 ? <p className="text-sm text-slate-500">{t("nodes.none")}</p> : (
        <div className="space-y-3">
          {q.data.items.map((n) => (
            <Card key={n.id} className="space-y-1 text-sm">
              <div className="flex flex-wrap items-center gap-3">
                <span className="font-semibold">{n.name}</span>
                <span className={`rounded px-2 py-0.5 text-xs ${tone(n.status)}`}>{t(`nodes.status.${n.status}`)}</span>
                <span className="font-mono text-slate-500">{n.address}</span>
                {n.outbound && <span className="rounded-full bg-slate-100 px-2 py-0.5 text-xs text-slate-600 dark:bg-slate-800 dark:text-slate-400">{t("nodes.outboundTag")}</span>}
                {n.group && <span className="rounded-full bg-slate-100 px-2 py-0.5 text-xs text-slate-600 dark:bg-slate-800 dark:text-slate-400">{t("nodes.groupTag", { group: n.group })}</span>}
                <span className="ml-auto text-slate-500">{t("nodes.accounts", { count: n.accounts })}{n.max_accounts ? ` / ${n.max_accounts}` : ""}</span>
              </div>
              <div className="text-xs text-slate-500">{n.hostname && `${n.hostname} · `}{n.version && `${n.version} · `}{t("nodes.publicIp")}: {n.public_ip || "-"}</div>
              {n.detail && <div className="text-xs text-red-700 dark:text-red-400">{n.detail}</div>}
              <div className="flex flex-wrap gap-2 pt-1">
                <Button type="button" variant="secondary" disabled={check.isPending} onClick={() => check.mutate(n.id)}>{t("nodes.check")}</Button>
                <Button type="button" variant="secondary" onClick={() => { setEditing(n.id); setF({ name: n.name, address: n.address, public_ip: n.public_ip, outbound: n.outbound, group: n.group ?? "", max_accounts: n.max_accounts ?? 0 }); }}>{t("common.edit")}</Button>
                <Button type="button" variant="secondary" disabled={reissue.isPending} onClick={() => { if (window.confirm(t("nodes.confirmReissue", { name: n.name }))) reissue.mutate(n); }}>{t("nodes.reissue")}</Button>
                <Button type="button" variant="ghost" disabled={n.accounts > 0} onClick={() => { if (window.confirm(t("nodes.confirmDelete", { name: n.name }))) remove.mutate(n.id); }}>{t("common.delete")}</Button>
              </div>
            </Card>
          ))}
        </div>
      )}
      {(check.isError || remove.isError || reissue.isError) && <ErrorAlert error={check.error ?? remove.error ?? reissue.error} />}
      <Card className="space-y-3">
        <CardTitle>{editing ? t("nodes.edit") : t("nodes.add")}</CardTitle>
        <form className="grid gap-3 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
          <Field id="nd-name" label={t("nodes.name")}><Input id="nd-name" value={f.name} maxLength={60} onChange={set("name")} /></Field>
          <Field id="nd-addr" label={t("nodes.address")}><Input id="nd-addr" value={f.address} placeholder="node1.example.com" onChange={set("address")} /></Field>
          <Field id="nd-ip" label={t("nodes.publicIp")}><Input id="nd-ip" value={f.public_ip} placeholder="203.0.113.20" onChange={set("public_ip")} /><p className="mt-1 text-xs text-slate-500">{t("nodes.publicIpHelp")}</p></Field>
          <Field id="nd-group" label={t("nodes.group")}><Input id="nd-group" value={f.group} maxLength={40} placeholder="eu-web" onChange={set("group")} /><p className="mt-1 text-xs text-slate-500">{t("nodes.groupHelp")}</p></Field>
          <Field id="nd-max" label={t("nodes.maxAccounts")}><Input id="nd-max" type="number" min={0} max={100000} value={f.max_accounts} onChange={(e) => setF({ ...f, max_accounts: Number(e.target.value) || 0 })} /><p className="mt-1 text-xs text-slate-500">{t("nodes.maxAccountsHelp")}</p></Field>
          {!editing && (
            <label className="flex items-start gap-2 text-sm sm:col-span-2"><input type="checkbox" className="mt-1" checked={f.outbound} onChange={(e) => setF({ ...f, outbound: e.target.checked })} /><span>{t("nodes.outbound")}<span className="block text-xs text-slate-500">{t("nodes.outboundHelp")}</span></span></label>
          )}
          <div className="flex items-end gap-2">
            <Button type="submit" disabled={save.isPending || !f.name || !f.address}>{editing ? t("common.save") : t("nodes.addButton")}</Button>
            {editing && <Button type="button" variant="ghost" onClick={() => { setEditing(""); setF(empty); }}>{t("common.cancel")}</Button>}
          </div>
        </form>
        <ErrorAlert error={save.error} />
      </Card>
    </div>
  );
}
