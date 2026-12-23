import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDateTime } from "../lib/format";
import { useFeature } from "../auth";

type User = components["schemas"]["WebdiskUser"];

/** WebDAV logins to a folder of the home, to open it like a disk (USR-FILE-07, ADR-0110). */
/** Only when the package has the feature, so a customer without it is not refused in the page. */
export function WebDiskCard(props: { accountId: string }) {
  return useFeature("webdisk") ? <WebDiskCardInner {...props} /> : null;
}

function WebDiskCardInner({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const path = { params: { path: { id: accountId } } };
  const q = useQuery({ queryKey: ["webdisk", accountId], queryFn: () => unwrap(api.GET("/accounts/{id}/webdisk", path)), retry: false });
  const [f, setF] = useState({ name: "", password: "", folder: "", readOnly: false });
  const refresh = () => void qc.invalidateQueries({ queryKey: ["webdisk", accountId] });
  const create = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/webdisk", { ...path, body: { name: f.name, password: f.password, folder: f.folder, read_only: f.readOnly } })),
    onSuccess: () => { setF({ name: "", password: "", folder: "", readOnly: false }); refresh(); },
  });
  if (q.isPending) return <Card><Spinner /></Card>;
  if (!q.data) return null; // the package does not have the feature
  const address = (login: string) => `${window.location.origin}/dav/${login}/`;
  return (
    <Card className="space-y-3">
      <CardTitle id="webdisk" className="scroll-mt-24">{t("webdisk.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("webdisk.help")}</p>
      {q.data.users.length === 0 && <p className="text-sm text-slate-500">{t("webdisk.none")}</p>}
      <ul className="space-y-2">{q.data.users.map((u) => <Row key={u.id} accountId={accountId} u={u} address={address(u.login)} onChange={refresh} />)}</ul>
      {q.data.users.length < q.data.max && (
        <form className="grid gap-3 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
          <Field id="wd-name" label={t("webdisk.name")}><Input id="wd-name" value={f.name} placeholder="docs" onChange={(e) => setF({ ...f, name: e.target.value })} /></Field>
          <Field id="wd-folder" label={t("webdisk.folder")}><Input id="wd-folder" value={f.folder} placeholder="documents" onChange={(e) => setF({ ...f, folder: e.target.value })} /></Field>
          <Field id="wd-pass" label={t("webdisk.password")}><Input id="wd-pass" type="password" autoComplete="new-password" value={f.password} onChange={(e) => setF({ ...f, password: e.target.value })} /></Field>
          <label className="flex items-center gap-2 self-end text-sm"><input type="checkbox" checked={f.readOnly} onChange={(e) => setF({ ...f, readOnly: e.target.checked })} />{t("webdisk.readOnly")}</label>
          <div className="sm:col-span-2"><Button type="submit" disabled={create.isPending || !f.name || !f.password}>{t("webdisk.add")}</Button></div>
        </form>
      )}
      <ErrorAlert error={create.error} />
      <details className="text-sm text-slate-500">
        <summary className="cursor-pointer">{t("webdisk.howTitle")}</summary>
        <ul className="mt-2 list-disc space-y-1 pl-5">
          <li>{t("webdisk.howWindows")}</li>
          <li>{t("webdisk.howMac")}</li>
          <li>{t("webdisk.howLinux")}</li>
          <li>{t("webdisk.howOther")}</li>
        </ul>
      </details>
    </Card>
  );
}

function Row({ accountId, u, address, onChange }: { accountId: string; u: User; address: string; onChange: () => void }) {
  const { t } = useTranslation();
  const p = { params: { path: { id: accountId, uid: u.id } } };
  const update = useMutation({ mutationFn: (body: components["schemas"]["WebdiskInput"]) => unwrap(api.PUT("/accounts/{id}/webdisk/{uid}", { ...p, body })), onSuccess: onChange });
  const del = useMutation({ mutationFn: () => unwrap(api.DELETE("/accounts/{id}/webdisk/{uid}", p)), onSuccess: onChange });
  const [copied, setCopied] = useState(false);
  return (
    <li className="space-y-1 rounded-xl border border-slate-200 p-3 dark:border-slate-800">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-mono text-sm">{u.login}</span>
        <span className="rounded-full bg-slate-200 px-2 py-0.5 text-xs dark:bg-slate-800">/{u.folder}</span>
        {u.read_only && <span className="rounded-full bg-sky-100 px-2 py-0.5 text-xs text-sky-800 dark:bg-sky-900/40 dark:text-sky-200">{t("webdisk.readOnlyBadge")}</span>}
        {!u.enabled && <span className="rounded-full bg-amber-100 px-2 py-0.5 text-xs text-amber-800 dark:bg-amber-900/40 dark:text-amber-200">{t("webdisk.off")}</span>}
        <span className="ml-auto flex flex-wrap gap-2">
          <Button variant="ghost" disabled={update.isPending} onClick={() => update.mutate({ read_only: !u.read_only })}>{u.read_only ? t("webdisk.allowWrite") : t("webdisk.makeReadOnly")}</Button>
          <Button variant="ghost" disabled={update.isPending} onClick={() => update.mutate({ enabled: !u.enabled })}>{u.enabled ? t("webdisk.switchOff") : t("webdisk.switchOn")}</Button>
          <Button variant="ghost" disabled={update.isPending} onClick={() => { const pw = window.prompt(t("webdisk.newPassword")); if (pw) update.mutate({ password: pw }); }}>{t("webdisk.changePassword")}</Button>
          <Button variant="danger" disabled={del.isPending} onClick={() => window.confirm(t("webdisk.confirmDelete", { name: u.login })) && del.mutate()}>{t("common.delete")}</Button>
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-2 text-xs text-slate-500">
        <span className="break-all font-mono">{address}</span>
        <button type="button" className="underline" onClick={() => { void navigator.clipboard?.writeText(address).then(() => setCopied(true)); }}>{copied ? t("webdisk.copied") : t("webdisk.copy")}</button>
        <span>· {u.last_used_at ? t("webdisk.lastUsed", { when: fmtDateTime(u.last_used_at) }) : t("webdisk.neverUsed")}</span>
      </div>
      <ErrorAlert error={update.error ?? del.error} />
    </li>
  );
}
