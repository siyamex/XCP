import { useMutation } from "@tanstack/react-query";
import { lazy, Suspense, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import type { TerminalEnd } from "../components/WebTerminal";

const WebTerminal = lazy(() => import("../components/WebTerminal"));

/** The server's root terminal (ADM-SRV-10): password and a second factor every time. */
export function RootTerminalPage() {
  const { t } = useTranslation();
  const [form, setForm] = useState({ password: "", code: "" });
  const [open, setOpen] = useState(false);
  const [end, setEnd] = useState<TerminalEnd>();
  const unlock = useMutation({
    mutationFn: () => unwrap(api.POST("/server/terminal/unlock", { body: form })),
    onSuccess: () => { setForm({ password: "", code: "" }); setEnd(undefined); setOpen(true); },
  });
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("rootTerminal.title")}</h1>
      <Alert kind="info">{t("rootTerminal.warning")}</Alert>
      {open ? (
        <Card className="space-y-3">
          <div className="flex items-center justify-between">
            <CardTitle>root@{location.hostname}</CardTitle>
            <Button variant="ghost" onClick={() => setOpen(false)}>{t("ssh.terminalClose")}</Button>
          </div>
          <Suspense fallback={<Spinner />}>
            <WebTerminal url="/api/v1/server/terminal" onEnd={(why) => { setOpen(false); setEnd(why); }} />
          </Suspense>
        </Card>
      ) : (
        <Card className="space-y-3">
          <CardTitle>{t("rootTerminal.unlock")}</CardTitle>
          <p className="text-sm text-slate-500">{t("rootTerminal.unlockHelp")}</p>
          {end && <Alert kind={end === "exited" ? "info" : "error"}>{t(`ssh.terminalEnd.${end}`)}</Alert>}
          <form className="flex flex-wrap items-end gap-3" onSubmit={(e) => { e.preventDefault(); unlock.mutate(); }}>
            <Field id="rt-pw" label={t("rootTerminal.password")}>
              <Input id="rt-pw" type="password" autoComplete="current-password" required value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} />
            </Field>
            <Field id="rt-code" label={t("rootTerminal.code")}>
              <Input id="rt-code" inputMode="numeric" autoComplete="one-time-code" required value={form.code} onChange={(e) => setForm({ ...form, code: e.target.value })} />
            </Field>
            <Button type="submit" disabled={unlock.isPending}>{t("rootTerminal.open")}</Button>
          </form>
          <ErrorAlert error={unlock.error} />
        </Card>
      )}
    </div>
  );
}
