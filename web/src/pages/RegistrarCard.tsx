import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

/** The registrars XCP speaks to itself (ADR-0177, ADR-0264). user and secret are what each calls them: registrar.words.<...>. */
export const REGISTRARS = [
  { id: "namecheap", name: "Namecheap", site: "https://www.namecheap.com/support/api/intro/", user: "apiUser", secret: "apiKey", sandbox: true },
  { id: "namecom", name: "Name.com", site: "https://www.name.com/account/settings/api", user: "username", secret: "apiToken", sandbox: true },
  { id: "openprovider", name: "Openprovider", site: "https://docs.openprovider.com/", user: "username", secret: "password", sandbox: false },
  { id: "porkbun", name: "Porkbun", site: "https://porkbun.com/account/api", user: "apiKey", secret: "secretKey", sandbox: false },
  { id: "spaceship", name: "Spaceship", site: "https://www.spaceship.com/application/api-manager/", user: "apiKey", secret: "apiSecret", sandbox: false },
] as const;

type Form = { kind: string; url: string; nameservers: string[]; api_user: string; username: string; client_ip: string; api_key: string; sandbox: boolean };

/** Where paid domains are registered. start: the registrar picked in the marketplace. */
export function RegistrarCard({ start, onSaved }: { start?: string; onSaved?: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["billing-settings"], queryFn: () => unwrap(api.GET("/billing/settings")), retry: false });
  const [edit, setEdit] = useState<Form>();
  const now = q.data?.registrar;
  const blank = (kind: string): Form => ({ kind, url: "", nameservers: now?.nameservers ?? [], api_user: "", username: "", client_ip: "", api_key: "", sandbox: false });
  const saved = (): Form => ({ kind: now?.kind ?? "", url: now?.url ?? "", nameservers: now?.nameservers ?? [], api_user: now?.api_user ?? "", username: now?.username ?? "", client_ip: now?.client_ip ?? "", api_key: "", sandbox: now?.sandbox ?? false });
  const g = edit ?? (start !== undefined && start !== now?.kind ? blank(start) : saved());
  const set = (x: Partial<Form>) => setEdit({ ...g, ...x });
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/billing/settings", { body: { site_url: q.data?.site_url || window.location.origin, registrar: g } })),
    onSuccess: async () => { await qc.invalidateQueries({ queryKey: ["billing-settings"] }); setEdit(undefined); onSaved?.(); },
  });
  if (!q.data) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  const reg = REGISTRARS.find((r) => r.id === g.kind);
  const keep = now?.key_set && now.kind === g.kind ? t("billing.keep") : "";
  return (
    <Card className="space-y-4">
      <CardTitle id="registrar" className="scroll-mt-24">{t("registrar.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("registrar.help")}</p>
      <form className="grid gap-3 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
        <Field id="rg-kind" label={t("registrar.kind")}>
          <select id="rg-kind" className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900" value={g.kind} onChange={(e) => setEdit(e.target.value === now?.kind ? saved() : blank(e.target.value))}>
            <option value="">{t("registrar.byHand")}</option>
            {REGISTRARS.map((r) => <option key={r.id} value={r.id}>{r.name}</option>)}
            <option value="bridge">{t("registrar.bridge")}</option>
          </select>
        </Field>
        {g.kind !== "" && <Field id="rg-ns" label={t("registrar.nameservers")}><Input id="rg-ns" placeholder="ns1.example.com, ns2.example.com" defaultValue={g.nameservers.join(", ")} onChange={(e) => set({ nameservers: e.target.value.split(/[\s,]+/).filter(Boolean) })} /></Field>}
        {reg && <p className="text-sm text-slate-500 sm:col-span-2">{t(`registrar.how.${reg.id}`)} <a href={reg.site} target="_blank" rel="noreferrer" className="font-medium text-brand hover:underline">{t("registrar.getKey", { name: reg.name })}</a></p>}
        {reg && <>
          <Field id="rg-user" label={t(`registrar.words.${reg.user}`)}><Input id="rg-user" required autoComplete="off" value={g.api_user} onChange={(e) => set({ api_user: e.target.value })} /></Field>
          {reg.id === "namecheap" && <>
            <Field id="rg-name" label={t("registrar.username")}><Input id="rg-name" autoComplete="off" placeholder={g.api_user} value={g.username} onChange={(e) => set({ username: e.target.value })} /></Field>
            <Field id="rg-ip" label={t("registrar.clientIP")}><Input id="rg-ip" required autoComplete="off" placeholder="203.0.113.5" value={g.client_ip} onChange={(e) => set({ client_ip: e.target.value })} /></Field>
          </>}
          <Field id="rg-key" label={t(`registrar.words.${reg.secret}`)}><Input id="rg-key" type="password" autoComplete="new-password" placeholder={keep} value={g.api_key} onChange={(e) => set({ api_key: e.target.value })} /></Field>
          {reg.sandbox && <label className="flex items-center gap-2 text-sm sm:col-span-2"><input type="checkbox" checked={g.sandbox} onChange={(e) => set({ sandbox: e.target.checked })} />{t("registrar.sandbox")}</label>}
        </>}
        {g.kind === "bridge" && <>
          <Field id="rg-url" label={t("gateways.url")}><Input id="rg-url" required autoComplete="off" placeholder="https://registrar-bridge.example.com/xcp" value={g.url} onChange={(e) => set({ url: e.target.value })} /></Field>
          <Field id="rg-secret" label={t("gateways.secret")}><Input id="rg-secret" type="password" autoComplete="new-password" placeholder={keep} value={g.api_key} onChange={(e) => set({ api_key: e.target.value })} /></Field>
        </>}
        <div className="space-y-3 sm:col-span-2">
          <ErrorAlert error={save.error} />
          {save.isSuccess && !edit && <Alert kind="success">{t("common.saved")}</Alert>}
          <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
        </div>
      </form>
    </Card>
  );
}
