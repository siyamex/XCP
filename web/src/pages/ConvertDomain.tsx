import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Field, Input } from "../components/ui";

const selectClass = "rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Makes an account of its own of an addon domain (ADM-ACC-17, ADR-0096). */
export function ConvertDomain({ domainId, name, onDone }: { domainId: string; name: string; onDone: () => void }) {
  const { t } = useTranslation();
  const pk = useQuery({ queryKey: ["packages", "for-convert"], queryFn: () => unwrap(api.GET("/packages", { params: { query: {} } })), retry: false });
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [email, setEmail] = useState("");
  const [pkg, setPkg] = useState("");
  const [remove, setRemove] = useState(false);
  const packages = pk.data?.items ?? [];
  const run = useMutation({
    mutationFn: () => unwrap(api.POST("/domains/{id}/convert", {
      params: { path: { id: domainId } },
      body: { username, password, email: email || undefined, package_id: pkg || packages[0]?.id || "", remove_originals: remove },
    })),
  });
  if (run.data) {
    return (
      <Alert kind="success">
        {t("convert.started", { name, user: run.data.username })}
        <Button variant="ghost" onClick={onDone}>{t("common.close")}</Button>
      </Alert>
    );
  }
  return (
    <form onSubmit={(e) => { e.preventDefault(); if (window.confirm(t("convert.confirm", { name }))) run.mutate(); }} className="min-w-72 space-y-2">
      <p className="text-xs text-slate-500">{t("convert.help", { name })}</p>
      <ErrorAlert error={run.error} />
      <Field id={`cv-user-${domainId}`} label={t("convert.username")}><Input id={`cv-user-${domainId}`} required value={username} onChange={(e) => setUsername(e.target.value)} /></Field>
      <Field id={`cv-pw-${domainId}`} label={t("convert.password")}><Input id={`cv-pw-${domainId}`} type="password" required autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} /></Field>
      <Field id={`cv-mail-${domainId}`} label={t("convert.email")}><Input id={`cv-mail-${domainId}`} type="email" value={email} onChange={(e) => setEmail(e.target.value)} /></Field>
      <Field id={`cv-pkg-${domainId}`} label={t("convert.package")}>
        <select id={`cv-pkg-${domainId}`} className={selectClass} value={pkg || packages[0]?.id || ""} onChange={(e) => setPkg(e.target.value)}>
          {packages.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
        </select>
      </Field>
      <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={remove} onChange={(e) => setRemove(e.target.checked)} />{t("convert.removeOriginals")}</label>
      <div className="flex gap-2">
        <Button type="submit" disabled={run.isPending || packages.length === 0}>{t("convert.submit")}</Button>
        <Button type="button" variant="secondary" onClick={onDone}>{t("common.cancel")}</Button>
      </div>
    </form>
  );
}
