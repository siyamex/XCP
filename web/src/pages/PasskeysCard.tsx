import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap } from "../api/client";
import { Alert, Button, Card, CardTitle, Field, Input } from "../components/ui";
import { ErrorAlert } from "../components/ErrorAlert";
import { createPasskey, isCancel, passkeysSupported } from "../lib/webauthn";
import { fmtDate, fmtDateTime } from "../lib/format";

/** The login's passkeys (ADR-0048): add, list, remove. */
export function PasskeysCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["passkeys"], queryFn: () => unwrap(api.GET("/me/passkeys")) });
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [needPassword, setNeedPassword] = useState<null | (() => void)>(null);
  const [codes, setCodes] = useState<string[]>([]);
  const [cancelled, setCancelled] = useState(false);
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["passkeys"] });
    void qc.invalidateQueries({ queryKey: ["me"] });
  };
  // Adding and removing need the password confirmed in the last minutes;
  // when the server says so, ask for it and try again.
  const guarded = async <T,>(run: () => Promise<T>, again: () => void): Promise<T | undefined> => {
    try {
      return await run();
    } catch (e) {
      if (e instanceof ApiError && e.code === "reauth_required") {
        setNeedPassword(() => again);
        return undefined;
      }
      throw e;
    }
  };
  const add = useMutation({
    mutationFn: async () => {
      setCancelled(false);
      const opts = await guarded(() => unwrap(api.POST("/me/passkeys/begin", { body: { name } })), () => add.mutate());
      if (!opts) return undefined;
      let credential;
      try {
        credential = await createPasskey(opts.publicKey);
      } catch (e) {
        if (isCancel(e)) { setCancelled(true); return undefined; }
        throw e;
      }
      return unwrap(api.POST("/me/passkeys/finish", { body: { ceremony: opts.ceremony, credential } }));
    },
    onSuccess: (r) => {
      if (!r) return;
      setName("");
      setCodes(r.recovery_codes ?? []);
      refresh();
    },
  });
  const remove = useMutation({
    mutationFn: (id: string) => guarded(() => unwrap(api.DELETE("/me/passkeys/{id}", { params: { path: { id } } })), () => remove.mutate(id)),
    onSuccess: refresh,
  });
  const reauth = useMutation({
    mutationFn: () => unwrap(api.POST("/me/reauth", { body: { password } })),
    onSuccess: () => { setPassword(""); const again = needPassword; setNeedPassword(null); again?.(); },
  });

  return (
    <Card className="space-y-3">
      <CardTitle id="passkeys" className="scroll-mt-24">{t("passkeys.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("passkeys.help")}</p>
      {!passkeysSupported() && <Alert kind="info">{t("passkeys.unsupported")}</Alert>}
      {q.data && q.data.items.length > 0 && (
        <ul className="divide-y divide-slate-100 text-sm dark:divide-slate-800">
          {q.data.items.map((p) => (
            <li key={p.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
              <div>
                <div className="font-medium">{p.name}</div>
                <div className="text-xs text-slate-500">
                  {p.host} · {t("passkeys.added", { when: fmtDate(p.created_at) })}
                  {p.last_used_at && ` · ${t("passkeys.used", { when: fmtDateTime(p.last_used_at) })}`}
                </div>
              </div>
              <Button variant="ghost" disabled={remove.isPending} onClick={() => window.confirm(t("passkeys.confirmRemove", { name: p.name })) && remove.mutate(p.id)}>{t("common.delete")}</Button>
            </li>
          ))}
        </ul>
      )}
      {codes.length > 0 && (
        <div className="space-y-2">
          <Alert kind="info">{t("passkeys.recoveryCodes")}</Alert>
          <pre className="rounded-xl bg-slate-100 p-3 font-mono text-sm dark:bg-slate-800">{codes.join("\n")}</pre>
          <Button variant="ghost" onClick={() => setCodes([])}>{t("passkeys.savedCodes")}</Button>
        </div>
      )}
      {needPassword ? (
        <form onSubmit={(e) => { e.preventDefault(); reauth.mutate(); }} className="flex flex-wrap items-end gap-2">
          <Field id="pk-pw" label={t("passkeys.confirmPassword")}>
            <Input id="pk-pw" type="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
          </Field>
          <Button type="submit" disabled={reauth.isPending}>{t("passkeys.continue")}</Button>
          <Button type="button" variant="ghost" onClick={() => setNeedPassword(null)}>{t("common.cancel")}</Button>
        </form>
      ) : (
        passkeysSupported() && (
          <form onSubmit={(e) => { e.preventDefault(); add.mutate(); }} className="flex flex-wrap items-end gap-2">
            <Field id="pk-name" label={t("passkeys.name")}>
              <Input id="pk-name" required maxLength={64} placeholder={t("passkeys.namePlaceholder")} value={name} onChange={(e) => setName(e.target.value)} />
            </Field>
            <Button type="submit" disabled={add.isPending}>{t("passkeys.add")}</Button>
          </form>
        )
      )}
      {cancelled && <Alert kind="info">{t("passkeys.cancelled")}</Alert>}
      <ErrorAlert error={add.error ?? remove.error ?? reauth.error} />
    </Card>
  );
}
