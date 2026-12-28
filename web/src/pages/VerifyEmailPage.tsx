import { Link } from "@tanstack/react-router";
import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { errorKey } from "../auth";
import { BrandFooter, BrandMark } from "../branding";
import { Alert, Button, Card } from "../components/ui";

/** Opens an email check link (ADR-0206). It waits for a press: mail scanners that open links must not use the token up. */
export function VerifyEmailPage() {
  const { t } = useTranslation();
  const token = new URLSearchParams(window.location.search).get("token") ?? "";
  const confirm = useMutation({ mutationFn: () => unwrap(api.POST("/auth/email/confirm", { body: { token } })) });
  return (
    <div className="flex min-h-screen flex-col items-center justify-center p-4">
      <Card className="w-full max-w-sm space-y-4">
        <h1 className="text-2xl"><BrandMark className="h-10 max-w-full object-contain" /></h1>
        <h2 className="font-semibold">{t("myEmail.confirmTitle")}</h2>
        {confirm.isSuccess ? <Alert kind="success">{t("myEmail.confirmed")}</Alert> : (
          <>
            {confirm.error && <Alert>{t(`errors.${errorKey(confirm.error)}`, { defaultValue: t("errors.unknown") })}</Alert>}
            <Button className="w-full" disabled={!token || confirm.isPending} onClick={() => confirm.mutate()}>{t("myEmail.confirm")}</Button>
          </>
        )}
        <Link to="/login" className="block text-center text-sm text-slate-500 hover:underline">{t("reset.backToLogin")}</Link>
      </Card>
      <BrandFooter />
    </div>
  );
}
