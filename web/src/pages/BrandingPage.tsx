import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { useBranding } from "../branding";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

type Settings = components["schemas"]["BrandingSettings"];

type TextKey = "product_name" | "color" | "footer" | "login_message" | "custom_css";

const textArea = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** White-label branding for admins and resellers (ADM-UI-01). */
export function BrandingPage() {
  const { t } = useTranslation();
  const me = useMe();
  const isAdmin = me.data?.role === "admin";
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["branding-settings"], queryFn: () => unwrap(api.GET("/branding/settings")) });
  const [s, setS] = useState<Settings>();
  useEffect(() => { if (q.data) setS(q.data); }, [q.data]);
  const applied = () => {
    void qc.invalidateQueries({ queryKey: ["branding"] });
  };
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/branding/settings", { body: { product_name: s!.product_name, color: s!.color, footer: s!.footer, login_message: s!.login_message, custom_css: s!.custom_css, links: (s!.links ?? []).filter((l) => l.label.trim() && l.url.trim()), help_url: s!.help_url ?? "", panel_host: isAdmin ? undefined : (s!.panel_host ?? "") } })),
    onSuccess: (r) => { qc.setQueryData(["branding-settings"], r); applied(); },
  });
  if (!s) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  const set = (k: TextKey, v: string) => setS({ ...s, [k]: v });
  const links = s.links ?? [];
  const setLink = (i: number, patch: Partial<{ label: string; url: string }>) => setS({ ...s, links: links.map((l, j) => (j === i ? { ...l, ...patch } : l)) });
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("branding.title")}</h1>
      <p className="text-sm text-slate-500">{isAdmin ? t("branding.helpAdmin") : t("branding.helpReseller")}</p>
      <Card>
        <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="space-y-4">
          <div className="grid gap-3 sm:grid-cols-2">
            <Field id="b-name" label={t("branding.productName")}><Input id="b-name" maxLength={40} placeholder="XCP" value={s.product_name} onChange={(e) => set("product_name", e.target.value)} /></Field>
            <Field id="b-color" label={t("branding.color")}>
              <div className="flex gap-2">
                <input type="color" aria-label={t("branding.color")} value={s.color || "#2563eb"} onChange={(e) => set("color", e.target.value)} className="h-10 w-14 rounded-xl border border-slate-300 dark:border-slate-700" />
                <Input id="b-color" value={s.color} placeholder="#2563eb" onChange={(e) => set("color", e.target.value)} />
                {s.color && <Button type="button" variant="ghost" onClick={() => set("color", "")}>{t("branding.reset")}</Button>}
              </div>
            </Field>
          </div>
          <Field id="b-footer" label={t("branding.footer")}><Input id="b-footer" maxLength={200} value={s.footer} onChange={(e) => set("footer", e.target.value)} /></Field>
          {isAdmin && (
            <Field id="b-login" label={t("branding.loginMessage")}>
              <textarea id="b-login" rows={3} maxLength={500} value={s.login_message} onChange={(e) => set("login_message", e.target.value)} className={textArea} />
            </Field>
          )}
          {!isAdmin && (
            <Field id="b-host" label={t("branding.panelHost")}>
              <Input id="b-host" placeholder="panel.example.com" value={s.panel_host ?? ""} onChange={(e) => setS({ ...s, panel_host: e.target.value })} />
              <p className="mt-1 text-xs text-slate-500">{t("branding.panelHostHelp")}</p>
              {s.panel_host && s.panel_host_status && (
                <p className={`mt-1 text-xs ${s.panel_host_status === "ok" ? "text-green-700 dark:text-green-400" : s.panel_host_status === "failed" ? "text-red-700 dark:text-red-400" : "text-slate-500"}`}>
                  {t(`branding.panelHostStatus.${s.panel_host_status}`)}{s.panel_host_detail ? `: ${s.panel_host_detail}` : ""}
                </p>
              )}
            </Field>
          )}
          <Field id="b-help" label={t("branding.helpUrl")}>
            <Input id="b-help" placeholder="https://docs.example.com/panel" maxLength={300} value={s.help_url ?? ""} onChange={(e) => setS({ ...s, help_url: e.target.value })} />
            <p className="mt-1 text-xs text-slate-500">{t("branding.helpUrlHelp")}</p>
          </Field>
          <fieldset className="space-y-2">
            <legend className="text-sm font-semibold">{t("branding.links")}</legend>
            <p className="text-sm text-slate-500">{t(isAdmin ? "branding.linksHelpAdmin" : "branding.linksHelpReseller")}</p>
            {links.map((l, i) => (
              <div key={i} className="grid gap-2 sm:grid-cols-[1fr_2fr_auto]">
                <Input aria-label={t("branding.linkName")} placeholder={t("branding.linkName")} maxLength={40} value={l.label} onChange={(e) => setLink(i, { label: e.target.value })} />
                <Input aria-label={t("branding.linkUrl")} placeholder="https://billing.example.com" maxLength={300} value={l.url} onChange={(e) => setLink(i, { url: e.target.value })} />
                <Button type="button" variant="ghost" onClick={() => setS({ ...s, links: links.filter((_, j) => j !== i) })}>{t("common.delete")}</Button>
              </div>
            ))}
            <Button type="button" variant="secondary" disabled={links.length >= 8} onClick={() => setS({ ...s, links: [...links, { label: "", url: "" }] })}>{t("branding.addLink")}</Button>
          </fieldset>
          <Field id="b-css" label={t("branding.css")}>
            <textarea id="b-css" rows={6} spellCheck={false} value={s.custom_css} onChange={(e) => set("custom_css", e.target.value)} className={textArea + " font-mono text-xs"} placeholder={".my-class { ... }"} />
          </Field>
          <p className="text-xs text-slate-500">{t("branding.cssHelp")}</p>
          <ErrorAlert error={save.error} />
          {save.isSuccess && <Alert kind="success">{t("common.saved")}</Alert>}
          <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
        </form>
      </Card>
      <div className="grid gap-6 sm:grid-cols-2">
        <ImageCard which="logo" has={!!s.has_logo} onDone={(r) => { qc.setQueryData(["branding-settings"], r); applied(); }} />
        <ImageCard which="favicon" has={!!s.has_favicon} onDone={(r) => { qc.setQueryData(["branding-settings"], r); applied(); }} />
      </div>
    </div>
  );
}

function ImageCard({ which, has, onDone }: { which: "logo" | "favicon"; has: boolean; onDone: (s: Settings) => void }) {
  const { t } = useTranslation();
  const b = useBranding().data;
  const path = { params: { path: { image: which } } };
  const upload = useMutation({
    mutationFn: async (f: File) => {
      const buf = new Uint8Array(await f.arrayBuffer());
      let bin = "";
      for (let i = 0; i < buf.length; i += 0x8000) bin += String.fromCharCode(...buf.subarray(i, i + 0x8000));
      return unwrap(api.PUT("/branding/settings/{image}", { ...path, body: { data: btoa(bin) } }));
    },
    onSuccess: onDone,
  });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/branding/settings/{image}", path)), onSuccess: onDone });
  const current = which === "logo" ? b?.logo_url : b?.favicon_url;
  return (
    <Card className="space-y-3">
      <CardTitle>{t(`branding.${which}`)}</CardTitle>
      <p className="text-xs text-slate-500">{t(`branding.${which}Help`)}</p>
      {current && <img src={current} alt="" className={which === "logo" ? "h-10 max-w-full object-contain" : "h-8 w-8 object-contain"} />}
      <input type="file" accept="image/png,image/jpeg" aria-label={t(`branding.${which}`)} disabled={upload.isPending}
        onChange={(e) => { const f = e.target.files?.[0]; if (f) upload.mutate(f); e.target.value = ""; }} className="block text-sm" />
      <ErrorAlert error={upload.error ?? remove.error} />
      {has && <Button variant="ghost" disabled={remove.isPending} onClick={() => remove.mutate()}>{t("branding.remove")}</Button>}
    </Card>
  );
}
