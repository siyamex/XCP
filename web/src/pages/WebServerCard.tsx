import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

type Web = components["schemas"]["ServerWebSettings"];
type NumKey = "timeout" | "keep_alive_timeout" | "max_keep_alive_requests" | "max_request_workers" | "max_children" | "idle_timeout" | "max_requests" | "terminate_timeout";

const referrers = ["", "no-referrer", "no-referrer-when-downgrade", "origin", "origin-when-cross-origin", "same-origin", "strict-origin", "strict-origin-when-cross-origin"];
const selectCls = "w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Global web server settings and PHP-FPM pool defaults (ADM-WEB-02, ADM-WEB-06). */
export function WebServerCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["server-web"], queryFn: () => unwrap(api.GET("/server/web")) });
  return (
    <Card className="space-y-4">
      <CardTitle id="webserver" className="scroll-mt-24">{t("webServer.title")}</CardTitle>
      <ErrorAlert error={q.error} />
      {q.isLoading && <Spinner />}
      {q.data && <WebServerForm initial={q.data} />}
    </Card>
  );
}

function WebServerForm({ initial }: { initial: Web }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [w, setW] = useState<Web>(initial);
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/server/web", { body: w })),
    onSuccess: (d) => { qc.setQueryData(["server-web"], d); setW(d); },
  });
  const set = (patch: Partial<Web>) => { save.reset(); setW({ ...w, ...patch }); };
  const num = (k: NumKey, min: number, max: number) => (
    <Field id={`web-${k}`} label={t(`webServer.${k}`)}>
      <Input id={`web-${k}`} type="number" min={min} max={max} inputMode="numeric" value={w[k]}
        onChange={(e) => set({ [k]: Number(e.target.value) } as Partial<Web>)} />
    </Field>
  );
  const check = (k: "keep_alive" | "http2" | "compression" | "nosniff" | "hide_version") => (
    <label className="flex items-center gap-2 text-sm">
      <input type="checkbox" checked={w[k]} onChange={(e) => set({ [k]: e.target.checked } as Partial<Web>)} />
      {t(`webServer.${k}`)}
    </label>
  );
  const dirty = JSON.stringify(w) !== JSON.stringify(initial);
  return (
    <form className="space-y-5" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
      <section className="space-y-3">
        <h3 className="text-sm font-semibold">{t("webServer.apache")}</h3>
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          {num("timeout", 10, 3600)}
          {num("max_request_workers", 25, 4000)}
          {num("keep_alive_timeout", 1, 300)}
          {num("max_keep_alive_requests", 0, 100000)}
        </div>
        <div className="flex flex-wrap gap-x-6 gap-y-2">
          {check("keep_alive")}{check("http2")}{check("compression")}{check("hide_version")}
        </div>
        <p className="text-xs text-slate-500">{t("webServer.http3")}</p>
      </section>
      <section className="space-y-3">
        <h3 className="text-sm font-semibold">{t("webServer.headers")}</h3>
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <Field id="web-frame" label="X-Frame-Options">
            <select id="web-frame" className={selectCls} value={w.frame_options} onChange={(e) => set({ frame_options: e.target.value as Web["frame_options"] })}>
              <option value="">{t("webServer.notSet")}</option>
              <option value="SAMEORIGIN">SAMEORIGIN</option>
              <option value="DENY">DENY</option>
            </select>
          </Field>
          <Field id="web-referrer" label="Referrer-Policy">
            <select id="web-referrer" className={selectCls} value={w.referrer_policy} onChange={(e) => set({ referrer_policy: e.target.value as Web["referrer_policy"] })}>
              {referrers.map((r) => <option key={r} value={r}>{r || t("webServer.notSet")}</option>)}
            </select>
          </Field>
        </div>
        {check("nosniff")}
        <p className="text-xs text-slate-500">{t("webServer.headersHelp")}</p>
      </section>
      <section className="space-y-3">
        <h3 className="text-sm font-semibold">{t("webServer.pools")}</h3>
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <Field id="web-pm" label={t("webServer.pm")}>
            <select id="web-pm" className={selectCls} value={w.pm} onChange={(e) => set({ pm: e.target.value as Web["pm"] })}>
              {(["ondemand", "dynamic", "static"] as const).map((p) => <option key={p} value={p}>{t(`webServer.pm_${p}`)}</option>)}
            </select>
          </Field>
          {num("max_children", 0, 200)}
          {w.pm === "ondemand" && num("idle_timeout", 1, 3600)}
          {num("max_requests", 1, 100000)}
          {num("terminate_timeout", 0, 3600)}
        </div>
        <p className="text-xs text-slate-500">{t("webServer.poolsHelp")}</p>
      </section>
      {save.isSuccess && <Alert kind="success">{t("webServer.saved")}</Alert>}
      <ErrorAlert error={save.error} />
      <div className="flex gap-2">
        <Button type="submit" disabled={save.isPending || !dirty}>{t("common.save")}</Button>
        <Button type="button" variant="ghost" disabled={!dirty} onClick={() => setW(initial)}>{t("common.cancel")}</Button>
      </div>
    </form>
  );
}
