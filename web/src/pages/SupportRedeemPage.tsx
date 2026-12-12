import { useQueryClient } from "@tanstack/react-query";
import { useNavigate, useParams } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, setCsrfToken, unwrap } from "../api/client";
import { Alert, Card, Spinner } from "../components/ui";

/** Opens a support link: the helper is signed in with the token in the address (ADM-SUP-02, ADR-0101). */
export function SupportRedeemPage() {
  const { t } = useTranslation();
  const { token } = useParams({ strict: false }) as { token: string };
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [failed, setFailed] = useState(false);
  const once = useRef(false);
  useEffect(() => {
    if (once.current) return; // a link works once: do not spend it twice in development
    once.current = true;
    unwrap(api.POST("/auth/support", { body: { token } }))
      .then(async (r) => {
        setCsrfToken(r.csrf_token);
        await qc.invalidateQueries({ queryKey: ["me"] });
        await navigate({ to: "/" });
      })
      .catch(() => setFailed(true));
  }, [token, qc, navigate]);
  return (
    <div className="mx-auto max-w-md p-6">
      <Card className="space-y-3 text-center">
        {failed ? <Alert kind="error">{t("support.invalid")}</Alert> : <><Spinner /><p className="text-sm text-slate-500">{t("support.opening")}</p></>}
      </Card>
    </div>
  );
}
