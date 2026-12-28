import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, Navigate, useNavigate } from "@tanstack/react-router";
import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, setCsrfToken, unwrap } from "../api/client";
import { errorKey, useMe } from "../auth";
import { BrandFooter, BrandMark, useBranding } from "../branding";
import { LanguagePicker } from "../components/LanguagePicker";
import { Alert, Button, Card, Field, Input } from "../components/ui";
import { getPasskey, isCancel, passkeysSupported } from "../lib/webauthn";

export function LoginPage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const me = useMe();
  const [step, setStep] = useState<"password" | "mfa">("password");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [methods, setMethods] = useState<string[]>([]);
  const sso = useQuery({ queryKey: ["sso-public"], queryFn: () => unwrap(api.GET("/auth/oidc")), retry: false, staleTime: 60_000 });
  const saml = useQuery({ queryKey: ["saml-public"], queryFn: () => unwrap(api.GET("/auth/saml")), retry: false, staleTime: 60_000 });
  const ssoError = new URLSearchParams(window.location.search).get("sso_error");

  if (me.data) return <Navigate to="/" />;

  async function finish() {
    await qc.invalidateQueries({ queryKey: ["me"] });
    await navigate({ to: "/" });
  }

  async function onPassword(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      const res = await unwrap(api.POST("/auth/login", { body: { username, password } }));
      setCsrfToken(res.csrf_token);
      setPassword("");
      if (res.mfa_required) { setMethods(res.mfa_methods ?? []); setStep("mfa"); }
      else await finish();
    } catch (err) {
      setError(errorKey(err));
    } finally {
      setBusy(false);
    }
  }

  async function onCode(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await unwrap(api.POST("/auth/2fa/verify", { body: { code } }));
      await finish();
    } catch (err) {
      setError(errorKey(err));
      setCode("");
    } finally {
      setBusy(false);
    }
  }

  // A passkey: alone (passwordless) or as the second factor (ADR-0048).
  async function onPasskey(mfa: boolean) {
    setBusy(true);
    setError("");
    try {
      const opts = mfa ? await unwrap(api.POST("/auth/2fa/passkey/begin")) : await unwrap(api.POST("/auth/passkey/begin"));
      const credential = await getPasskey(opts.publicKey);
      if (mfa) {
        await unwrap(api.POST("/auth/2fa/passkey/finish", { body: { ceremony: opts.ceremony, credential } }));
      } else {
        const res = await unwrap(api.POST("/auth/passkey/finish", { body: { ceremony: opts.ceremony, credential } }));
        setCsrfToken(res.csrf_token);
      }
      await finish();
    } catch (err) {
      setError(isCancel(err) ? "passkey_cancelled" : errorKey(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="flex min-h-screen flex-col items-center justify-center p-4">
      <Card className="w-full max-w-sm">
        <h1 className="text-2xl"><BrandMark className="h-10 max-w-full object-contain" /></h1>
        <p className="mb-6 text-sm text-slate-500">{t("login.subtitle")}</p>
        <LoginMessage />
        {ssoError && (
          <div className="mb-4">
            <Alert>{t(`login.ssoErrors.${ssoError}`, { defaultValue: t("login.ssoErrors.failed") })}</Alert>
          </div>
        )}
        {error && (
          <div className="mb-4">
            <Alert>{t(`errors.${error}`, { defaultValue: t("errors.unknown") })}</Alert>
          </div>
        )}
        {step === "password" ? (
          <form onSubmit={onPassword} className="space-y-4">
            <Field id="username" label={t("login.username")}>
              <Input id="username" autoComplete="username" autoFocus required
                value={username} onChange={(e) => setUsername(e.target.value)} />
            </Field>
            <Field id="password" label={t("login.password")}>
              <Input id="password" type="password" autoComplete="current-password" required
                value={password} onChange={(e) => setPassword(e.target.value)} />
            </Field>
            <Button type="submit" className="w-full" disabled={busy}>{t("login.submit")}</Button>
            <Link to="/reset-password" className="block text-center text-sm text-slate-500 hover:underline">{t("login.forgot")}</Link>
            {passkeysSupported() && (
              <Button type="button" variant="secondary" className="w-full" disabled={busy} onClick={() => void onPasskey(false)}>{t("login.passkey")}</Button>
            )}
            {saml.data?.enabled && (
              <a href="/api/v1/auth/saml/start" className="inline-flex w-full items-center justify-center gap-2 rounded-xl border border-slate-200 bg-white px-4 py-2 text-sm font-medium text-slate-900 transition hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-100 dark:hover:bg-slate-800">
                {t("login.sso", { label: saml.data.label })}
              </a>
            )}
            {sso.data?.enabled && (
              <a href="/api/v1/auth/oidc/start" className="inline-flex w-full items-center justify-center gap-2 rounded-xl border border-slate-200 bg-white px-4 py-2 text-sm font-medium text-slate-900 transition hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-100 dark:hover:bg-slate-800">
                {t("login.sso", { label: sso.data.label })}
              </a>
            )}
          </form>
        ) : (
          <form onSubmit={onCode} className="space-y-4">
            <h2 className="font-semibold">{t("login.mfaTitle")}</h2>
            <p className="text-sm text-slate-500">{t("login.mfaHelp")}</p>
            <Field id="code" label={t("login.code")}>
              <Input id="code" autoComplete="one-time-code" inputMode="text" autoFocus required
                value={code} onChange={(e) => setCode(e.target.value)} />
            </Field>
            <Button type="submit" className="w-full" disabled={busy}>{t("login.verify")}</Button>
            {methods.includes("passkey") && passkeysSupported() && (
              <Button type="button" variant="secondary" className="w-full" disabled={busy} onClick={() => void onPasskey(true)}>{t("login.usePasskey")}</Button>
            )}
            <Button type="button" variant="ghost" className="w-full"
              onClick={() => { setStep("password"); setError(""); }}>
              {t("login.back")}
            </Button>
          </form>
        )}
      </Card>
      <div className="flex justify-center pb-2"><LanguagePicker /></div>
      <BrandFooter />
    </div>
  );
}

/** The admin's message on the login page (ADM-UI-01). */
function LoginMessage() {
  const b = useBranding().data;
  if (!b?.login_message) return null;
  return <p className="mb-6 whitespace-pre-line rounded-xl bg-slate-50 p-3 text-sm text-slate-700 dark:bg-slate-800 dark:text-slate-300">{b.login_message}</p>;
}
