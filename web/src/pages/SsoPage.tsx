import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

type View = components["schemas"]["SSOSettings"];

/** Single sign-on of admins through an OpenID Connect provider (ADM-SEC-13, ADR-0109). */
export function SsoPage() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["sso"], queryFn: () => unwrap(api.GET("/server/sso")), retry: false });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("sso.title")}</h1>
      <p className="text-sm text-slate-500">{t("sso.intro")}</p>
      <Form key={JSON.stringify([q.data.issuer, q.data.client_id, q.data.enabled, q.data.label, q.data.redirect_uri])} v={q.data} />
    </div>
  );
}

function Form({ v }: { v: View }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const suggested = `${window.location.origin}${v.callback_path}`;
  const [f, setF] = useState({
    enabled: v.enabled, issuer: v.issuer, client_id: v.client_id, client_secret: "", label: v.label || "", redirect_uri: v.redirect_uri || suggested,
    domains: v.allowed_domains.join(", "), unverified: v.allow_unverified_email,
  });
  const body = () => ({
    enabled: f.enabled, issuer: f.issuer, client_id: f.client_id, client_secret: f.client_secret, label: f.label, redirect_uri: f.redirect_uri,
    allowed_domains: f.domains.split(/[\s,]+/).filter(Boolean), allow_unverified_email: f.unverified,
  });
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/server/sso", { body: body() })),
    onSuccess: () => { setF({ ...f, client_secret: "" }); void qc.invalidateQueries({ queryKey: ["sso"] }); void qc.invalidateQueries({ queryKey: ["sso-public"] }); },
  });
  const test = useMutation({ mutationFn: () => unwrap(api.POST("/server/sso/test", { body: { issuer: f.issuer } })) });
  const set = (k: keyof typeof f) => (e: React.ChangeEvent<HTMLInputElement>) => setF({ ...f, [k]: e.target.value });
  return (
    <Card className="space-y-3">
      <CardTitle id="oidc" className="scroll-mt-24">{t("sso.provider")}</CardTitle>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field id="sso-issuer" label={t("sso.issuer")}><Input id="sso-issuer" value={f.issuer} placeholder="https://accounts.google.com" onChange={set("issuer")} /></Field>
        <Field id="sso-label" label={t("sso.label")}><Input id="sso-label" value={f.label} placeholder="Google" maxLength={40} onChange={set("label")} /></Field>
        <Field id="sso-id" label={t("sso.clientId")}><Input id="sso-id" autoComplete="off" value={f.client_id} onChange={set("client_id")} /></Field>
        <Field id="sso-secret" label={t("sso.clientSecret")}>
          <Input id="sso-secret" type="password" autoComplete="new-password" value={f.client_secret} placeholder={v.secret_set ? t("sso.keep") : ""} onChange={set("client_secret")} />
        </Field>
        <Field id="sso-redirect" label={t("sso.redirect")}><Input id="sso-redirect" value={f.redirect_uri} onChange={set("redirect_uri")} /></Field>
        <Field id="sso-domains" label={t("sso.domains")}><Input id="sso-domains" value={f.domains} placeholder="example.com" onChange={set("domains")} /></Field>
      </div>
      <p className="text-xs text-slate-500">{t("sso.redirectHelp", { path: v.callback_path })}</p>
      <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={f.unverified} onChange={(e) => setF({ ...f, unverified: e.target.checked })} />{t("sso.unverified")}</label>
      {f.unverified && <Alert kind="error">{t("sso.unverifiedWarn")}</Alert>}
      <label className="flex items-center gap-2 text-sm font-medium"><input type="checkbox" checked={f.enabled} onChange={(e) => setF({ ...f, enabled: e.target.checked })} />{t("sso.enable")}</label>
      <p className="text-xs text-slate-500">{t("sso.match")}</p>
      <ErrorAlert error={save.error ?? test.error} />
      {save.isSuccess && <Alert kind="success">{t("common.saved")}</Alert>}
      {test.data && (
        <Alert kind={test.data.ok ? "success" : "error"}>
          {test.data.detail}{test.data.ok ? ` (${t("sso.keys", { n: test.data.keys })})` : ""}
        </Alert>
      )}
      <div className="flex gap-2">
        <Button variant="secondary" disabled={test.isPending || !f.issuer} onClick={() => test.mutate()}>{t("sso.test")}</Button>
        <Button disabled={save.isPending} onClick={() => save.mutate()}>{t("common.save")}</Button>
      </div>
    </Card>
  );
}
