import { Link } from "@tanstack/react-router";
import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { errorKey } from "../auth";
import { BrandFooter, BrandMark } from "../branding";
import { Alert, Button, Card, Field, Input } from "../components/ui";

/** Self-service password reset (ADR-0205): without a token, ask for the link; with the link's token, choose the new password. */
export function ResetPasswordPage() {
  const { t } = useTranslation();
  const token = new URLSearchParams(window.location.search).get("token") ?? "";
  const [value, setValue] = useState("");
  const [again, setAgain] = useState("");
  const [error, setError] = useState("");
  const [done, setDone] = useState(false);
  const [busy, setBusy] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (token && value !== again) { setError("passwords_differ"); return; }
    setBusy(true);
    setError("");
    try {
      if (token) await unwrap(api.POST("/auth/password-reset/confirm", { body: { token, password: value } }));
      else await unwrap(api.POST("/auth/password-reset", { body: { login: value } }));
      setDone(true);
      setValue("");
      setAgain("");
    } catch (err) {
      setError(errorKey(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="flex min-h-screen flex-col items-center justify-center p-4">
      <Card className="w-full max-w-sm space-y-4">
        <h1 className="text-2xl"><BrandMark className="h-10 max-w-full object-contain" /></h1>
        <h2 className="font-semibold">{t(token ? "reset.chooseTitle" : "reset.title")}</h2>
        {error && <Alert>{t(`errors.${error}`, { defaultValue: t("errors.unknown") })}</Alert>}
        {done ? (
          <Alert kind="success">{t(token ? "reset.changed" : "reset.sent")}</Alert>
        ) : (
          <form onSubmit={submit} className="space-y-4">
            <p className="text-sm text-slate-500">{t(token ? "reset.chooseHelp" : "reset.help")}</p>
            {token ? (
              <>
                <Field id="rp-new" label={t("reset.newPassword")}><Input id="rp-new" type="password" autoComplete="new-password" autoFocus required value={value} onChange={(e) => setValue(e.target.value)} /></Field>
                <Field id="rp-again" label={t("reset.again")}><Input id="rp-again" type="password" autoComplete="new-password" required value={again} onChange={(e) => setAgain(e.target.value)} /></Field>
              </>
            ) : (
              <Field id="rp-login" label={t("reset.login")}><Input id="rp-login" autoComplete="username" autoFocus required maxLength={254} value={value} onChange={(e) => setValue(e.target.value)} /></Field>
            )}
            <Button type="submit" className="w-full" disabled={busy}>{t(token ? "reset.save" : "reset.send")}</Button>
          </form>
        )}
        <Link to="/login" className="block text-center text-sm text-slate-500 hover:underline">{t("reset.backToLogin")}</Link>
      </Card>
      <BrandFooter />
    </div>
  );
}
