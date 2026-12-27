import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

type Domain = components["schemas"]["Domain"];
type Settings = components["schemas"]["WebSettings"];

const ERROR_CODES = ["400", "401", "403", "404", "500", "502", "503"] as const;
const areaClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 font-mono text-sm dark:border-slate-700 dark:bg-slate-900";
const selectClass = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

const lines = (s: string) => s.split(/[\s,]+/).filter(Boolean);

/** Per-domain web settings: error pages, hotlink protection, IP blocker, compression, caching, file lists, HSTS (USR-WEB-04, 05, 06, 08, 09; USR-SSL-05). */
export function WebSettingsCard({ domains, onStarted }: { domains: Domain[]; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const own = domains.filter((d) => d.kind !== "alias");
  const [domainId, setDomainId] = useState("");
  const domain = own.find((d) => d.id === domainId) ?? own[0];
  const q = useQuery({
    queryKey: ["web-settings", domain?.id],
    queryFn: () => unwrap(api.GET("/domains/{id}/web", { params: { path: { id: domain!.id } } })),
    enabled: !!domain,
    retry: false,
  });
  if (!domain) return null;
  return (
    <Card>
      <CardTitle id="web" className="scroll-mt-24">{t("domains.web.title")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("domains.web.hint")}</p>
      <Field id="ws-domain" label={t("domains.web.domain")}>
        <select id="ws-domain" className={selectClass} value={domain.id} onChange={(e) => setDomainId(e.target.value)}>
          {own.map((d) => <option key={d.id} value={d.id}>{d.display_name || d.name}</option>)}
        </select>
      </Field>
      {q.isPending && <Spinner />}
      {q.isError && <ErrorAlert error={q.error} />}
      {q.data && <WebForm key={domain.id} domainId={domain.id} initial={q.data} onStarted={onStarted} />}
    </Card>
  );
}

function WebForm({ domainId, initial, onStarted }: { domainId: string; initial: Settings; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const [pages, setPages] = useState<Record<string, string>>(Object.fromEntries(ERROR_CODES.map((c) => [c, initial.error_pages[c] ?? ""])));
  const [hot, setHot] = useState(initial.hotlink.enabled);
  const [hotHosts, setHotHosts] = useState(initial.hotlink.hosts.join(", "));
  const [hotExts, setHotExts] = useState(initial.hotlink.extensions.join(", "));
  const [hotEmpty, setHotEmpty] = useState(initial.hotlink.allow_empty);
  const [blocked, setBlocked] = useState(initial.blocked.join("\n"));
  const [compress, setCompress] = useState(initial.compress);
  const [microcache, setMicrocache] = useState(initial.microcache ?? false);
  const [cache, setCache] = useState(initial.cache_rules.map((r) => `${r.extensions.join(",")} ${r.days}`).join("\n"));
  const [mimes, setMimes] = useState((initial.mime_types ?? []).map((r) => `${r.extensions.join(",")} ${r.type}`).join("\n"));
  const [handlers, setHandlers] = useState((initial.handlers ?? []).map((r) => `${r.extensions.join(",")} ${r.handler}`).join("\n"));
  const [indexes, setIndexes] = useState((initial.indexes ?? []).join("\n"));
  const [hsts, setHsts] = useState(initial.hsts ?? { enabled: false, max_age_days: 180, subdomains: false, preload: false });
  const save = useMutation({
    mutationFn: () => {
      const cache_rules = cache.split("\n").map((l) => l.trim()).filter(Boolean).map((l) => {
        const parts = l.split(/\s+/);
        return { extensions: lines(parts[0] ?? ""), days: Number(parts[1] ?? 0) };
      });
      const rules = (text: string) => text.split("\n").map((l) => l.trim()).filter(Boolean).map((l) => {
        const parts = l.split(/\s+/);
        return { extensions: lines(parts[0] ?? ""), value: parts[1] ?? "" };
      });
      const mime_types = rules(mimes).map((r) => ({ extensions: r.extensions, type: r.value }));
      const handler_rules = rules(handlers).map((r) => ({ extensions: r.extensions, handler: r.value as "php" | "static" | "download" }));
      const error_pages = Object.fromEntries(Object.entries(pages).filter(([, v]) => v.trim() !== ""));
      return unwrap(api.PUT("/domains/{id}/web", {
        params: { path: { id: domainId } },
        body: {
          error_pages, blocked: lines(blocked), compress, microcache, cache_rules, mime_types, handlers: handler_rules, protected_dirs: [], indexes: lines(indexes), hsts,
          hotlink: { enabled: hot, hosts: lines(hotHosts), extensions: lines(hotExts), allow_empty: hotEmpty },
        },
      }));
    },
    onSuccess: onStarted,
  });
  return (
    <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="mt-4 space-y-5">
      <fieldset className="space-y-2">
        <legend className="text-sm font-semibold">{t("domains.web.errorPages")}</legend>
        <p className="text-sm text-slate-500">{t("domains.web.errorPagesHint")}</p>
        <div className="grid gap-3 md:grid-cols-2">
          {ERROR_CODES.map((c) => (
            <Field key={c} id={`ws-e-${c}`} label={c}>
              <Input id={`ws-e-${c}`} placeholder={`/errors/${c}.html`} value={pages[c] ?? ""} onChange={(e) => setPages({ ...pages, [c]: e.target.value })} />
            </Field>
          ))}
        </div>
      </fieldset>
      <fieldset className="space-y-2">
        <legend className="text-sm font-semibold">{t("domains.web.hotlink")}</legend>
        <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={hot} onChange={(e) => setHot(e.target.checked)} />{t("domains.web.hotlinkOn")}</label>
        <div className="grid gap-3 md:grid-cols-2">
          <Field id="ws-hexts" label={t("domains.web.hotlinkTypes")}><Input id="ws-hexts" placeholder="jpg, png, gif, mp4" value={hotExts} onChange={(e) => setHotExts(e.target.value)} /></Field>
          <Field id="ws-hhosts" label={t("domains.web.hotlinkSites")}><Input id="ws-hhosts" placeholder="partner.example" value={hotHosts} onChange={(e) => setHotHosts(e.target.value)} /></Field>
        </div>
        <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={hotEmpty} onChange={(e) => setHotEmpty(e.target.checked)} />{t("domains.web.hotlinkEmpty")}</label>
      </fieldset>
      <Field id="ws-blocked" label={t("domains.web.blocked")}>
        <textarea id="ws-blocked" rows={3} className={areaClass} placeholder="203.0.113.7&#10;198.51.100.0/24" value={blocked} onChange={(e) => setBlocked(e.target.value)} />
      </Field>
      <fieldset className="space-y-2">
        <legend className="text-sm font-semibold">{t("domains.web.speed")}</legend>
        <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={compress} onChange={(e) => setCompress(e.target.checked)} />{t("domains.web.compress")}</label>
        <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={microcache} onChange={(e) => setMicrocache(e.target.checked)} />{t("domains.web.microcache")}</label>
        <Field id="ws-cache" label={t("domains.web.cache")}>
          <textarea id="ws-cache" rows={3} className={areaClass} placeholder="css,js 30&#10;jpg,png,gif 90" value={cache} onChange={(e) => setCache(e.target.value)} />
        </Field>
      </fieldset>
      <fieldset className="space-y-2">
        <legend className="text-sm font-semibold">{t("domains.web.types")}</legend>
        <p className="text-sm text-slate-500">{t("domains.web.typesHint")}</p>
        <Field id="ws-mimes" label={t("domains.web.mimeTypes")}>
          <textarea id="ws-mimes" rows={2} className={areaClass} placeholder="wasm application/wasm&#10;webmanifest application/manifest+json" value={mimes} onChange={(e) => setMimes(e.target.value)} />
        </Field>
        <Field id="ws-handlers" label={t("domains.web.handlers")}>
          <textarea id="ws-handlers" rows={2} className={areaClass} placeholder="html,htm php&#10;pdf download&#10;inc static" value={handlers} onChange={(e) => setHandlers(e.target.value)} />
        </Field>
      </fieldset>
      <Field id="ws-indexes" label={t("domains.web.indexes")}>
        <textarea id="ws-indexes" rows={2} className={areaClass} placeholder="/downloads" value={indexes} onChange={(e) => setIndexes(e.target.value)} />
      </Field>
      <fieldset className="space-y-2">
        <legend className="text-sm font-semibold">{t("domains.web.hsts")}</legend>
        <p className="text-sm text-slate-500">{t("domains.web.hstsHint")}</p>
        <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={hsts.enabled} onChange={(e) => setHsts({ ...hsts, enabled: e.target.checked })} />{t("domains.web.hstsOn")}</label>
        {hsts.enabled && (
          <div className="flex flex-wrap items-end gap-4">
            <Field id="ws-hsts-days" label={t("domains.web.hstsDays")}>
              <Input id="ws-hsts-days" type="number" min={1} max={730} value={String(hsts.max_age_days || 180)} onChange={(e) => setHsts({ ...hsts, max_age_days: Number(e.target.value) })} />
            </Field>
            <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={hsts.subdomains} onChange={(e) => setHsts({ ...hsts, subdomains: e.target.checked })} />{t("domains.web.hstsSub")}</label>
            <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={hsts.preload} onChange={(e) => setHsts({ ...hsts, preload: e.target.checked })} />{t("domains.web.hstsPreload")}</label>
          </div>
        )}
      </fieldset>
      {save.isError && <ErrorAlert error={save.error} />}
      {save.isSuccess && <Alert kind="success">{t("domains.web.saved")}</Alert>}
      <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
    </form>
  );
}
