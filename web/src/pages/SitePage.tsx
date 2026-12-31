import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowDown, ArrowUp, Eye, EyeOff, ExternalLink, Trash2 } from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { api, ApiError, getCsrfToken, unwrap, type Problem } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { Tabs } from "../components/Tabs";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";
import { PricesCard } from "./BillingPage";

type Site = components["schemas"]["ProviderSite"];
type Content = components["schemas"]["SiteContent"];
type Section = components["schemas"]["SiteSection"];
type Item = components["schemas"]["SiteItem"];
type Incident = components["schemas"]["SiteIncident"];
type IncidentInput = components["schemas"]["SiteIncidentInput"];

const TYPES = ["hero", "domains", "plans", "features", "stats", "logins", "testimonials", "faq", "compare", "text", "banner", "contact"] as const;
const WITH_ITEMS: Section["type"][] = ["features", "stats", "logins", "testimonials", "faq", "compare", "contact"];
const WITH_ICONS: Section["type"][] = ["features", "logins", "contact"];
const WITH_IMAGE: Section["type"][] = ["hero", "text", "features", "contact"];
const area = "w-full rounded-xl border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const select = "h-10 w-full rounded-xl border border-slate-300 bg-white px-3 text-sm dark:border-slate-700 dark:bg-slate-900";
const siteKey = ["provider-site"];

const newSection = (type: Section["type"], title: string): Section => ({ type, hidden: false, title, text: "", button: "", button_url: "", button2: "", button2_url: "", image: "", featured: "", items: [] });

const move = <T,>(l: T[], i: number, by: number): T[] => {
  const out = [...l];
  const [x] = out.splice(i, 1);
  out.splice(i + by, 0, x!);
  return out;
};

async function upload<T>(url: string, type: string, body: File): Promise<T> {
  const r = await fetch(url, { method: "POST", credentials: "same-origin", headers: { "Content-Type": type, "X-CSRF-Token": getCsrfToken() }, body });
  if (!r.ok) throw new ApiError(r.status, (await r.json().catch(() => undefined)) as Problem | undefined);
  return (await r.json()) as T;
}

/** The provider's public home page (ADR-0247): theme, sections, prices, pages and the status page, beside a live preview of the draft. */
export function SitePage() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: siteKey, queryFn: () => unwrap(api.GET("/site")), retry: false });
  const [c, setC] = useState<Content>();
  const [shown, setShown] = useState(0); // the preview loads again when it changes
  const [page, setPage] = useState("");
  const [place, setPlace] = useState("");
  const dirty = useRef(false);
  const fromServer = (s: Site) => { qc.setQueryData(siteKey, s); setShown((n) => n + 1); };
  const save = useMutation({ mutationFn: (body: Content) => unwrap(api.PUT("/site", { body })), onSuccess: fromServer, onError: () => { dirty.current = true; } });
  const publish = useMutation({
    mutationFn: async () => { if (dirty.current && c) { dirty.current = false; await save.mutateAsync(c); } return unwrap(api.POST("/site/publish")); },
    onSuccess: fromServer,
  });
  const revert = useMutation({ mutationFn: () => unwrap(api.POST("/site/revert")), onSuccess: (s) => { dirty.current = false; setC(s.draft); fromServer(s); } });
  useEffect(() => { if (q.data && !c) setC(q.data.draft); }, [q.data, c]);
  const change = (next: Content) => { dirty.current = true; setC(next); };
  // The draft saves itself shortly after the last change.
  const saveNow = save.mutate;
  useEffect(() => {
    if (!c || !dirty.current) return;
    const timer = setTimeout(() => { dirty.current = false; saveNow(c); }, 700);
    return () => clearTimeout(timer);
  }, [c, saveNow]);
  if (!q.data || !c) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  const s = q.data;
  const set = (patch: Partial<Content>) => change({ ...c, ...patch });
  const live = s.enabled && s.published_at !== "";
  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="max-w-2xl space-y-1">
          <h1 className="text-2xl font-bold">{t("site.title")}</h1>
          <p className="text-sm text-slate-500">{t("site.intro")}</p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <span role="status" className="text-sm text-slate-500">
            {save.isPending ? t("site.saving") : save.isError ? t("site.notSaved") : s.changed || !live ? t(live ? "site.unpublished" : "site.notLive") : t("site.live")}
          </span>
          {live && s.url && <a href={s.url} target="_blank" rel="noreferrer" className="inline-flex h-10 items-center gap-1.5 rounded-xl px-3 text-sm font-medium text-blue-700 hover:underline dark:text-blue-400"><ExternalLink className="size-4" />{t("site.open")}</a>}
          {s.changed && s.published_at && <Button variant="secondary" disabled={revert.isPending} onClick={() => { if (confirm(t("site.revertAsk"))) revert.mutate(); }}>{t("site.revert")}</Button>}
          <Button disabled={publish.isPending || (live && !s.changed && !dirty.current)} onClick={() => publish.mutate()}>{t("site.publish")}</Button>
        </div>
      </div>
      <ErrorAlert error={save.error ?? publish.error ?? revert.error} />
      <div className="grid gap-6 xl:grid-cols-2">
        <div className="min-w-0">
          <Tabs tabs={[
            { id: "sections", label: t("site.tabs.sections"), content: <Sections c={c} images={s.images} set={set} show={(p) => { setPage(""); setPlace(p); }} /> },
            { id: "themes", label: t("site.tabs.themes"), content: <Themes c={c} set={set} shown={shown} /> },
            { id: "prices", label: t("site.tabs.prices"), content: <><p className="text-sm text-slate-500">{t("site.pricesHelp")}</p><PricesCard /></> },
            { id: "pages", label: t("site.tabs.pages"), content: <Pages c={c} set={set} show={(p) => { setPage(p); setPlace(""); }} /> },
            { id: "status", label: t("site.tabs.status"), content: <Incidents changed={() => { setPage("status"); setShown((n) => n + 1); }} /> },
            { id: "options", label: t("site.tabs.options"), content: <><Where s={s} done={fromServer} /><General c={c} set={set} /></> },
          ]} />
        </div>
        <div className="min-w-0">
          <div className="space-y-2 xl:sticky xl:top-20">
            <div className="flex items-center justify-between gap-3">
              <h2 className="text-sm font-semibold">{t("site.preview")}</h2>
              <select aria-label={t("site.previewPage")} className={cn(select, "w-auto")} value={page} onChange={(e) => { setPage(e.target.value); setPlace(""); }}>
                <option value="">{t("site.home")}</option>
                {c.pages.filter((p) => p.slug).map((p, i) => <option key={i} value={`p/${p.slug}`}>{p.title}</option>)}
                <option value="status">{t("site.tabs.status")}</option>
              </select>
            </div>
            <Preview key={`${shown}-${page}-${place}`} title={t("site.preview")} src={`/api/v1/site/preview?page=${encodeURIComponent(page)}${place ? `#${place}` : ""}`} width={1180} className="h-[70vh]" />
          </div>
        </div>
      </div>
    </div>
  );
}

/** A page in a frame as wide as a computer's window, made smaller to fit. */
function Preview({ title, src, width, className, still }: { title: string; src: string; width: number; className?: string; still?: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  const [scale, setScale] = useState(0);
  const [height, setHeight] = useState(0);
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    const o = new ResizeObserver(() => { setScale(Math.min(1, el.clientWidth / width)); setHeight(el.clientHeight); });
    o.observe(el);
    return () => o.disconnect();
  }, [width]);
  return (
    <div ref={box} className={cn("overflow-hidden rounded-2xl border border-slate-200 bg-white dark:border-slate-800", className)}>
      {scale > 0 && <iframe title={title} src={src} loading="lazy" tabIndex={still ? -1 : undefined} aria-hidden={still} width={Math.max(width, (box.current?.clientWidth ?? 0) / scale)} height={height / scale}
        className={cn("origin-top-left border-0 rtl:origin-top-right", still && "pointer-events-none")} ref={(f) => { if (f) f.style.transform = `scale(${scale})`; }} />}
    </div>
  );
}

const useThemes = () => useQuery({ queryKey: ["site-themes"], queryFn: () => unwrap(api.GET("/site/themes")), retry: false });

function Themes({ c, set, shown }: { c: Content; set: (p: Partial<Content>) => void; shown: number }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const admin = useMe().data?.role === "admin";
  const q = useThemes();
  const file = useRef<HTMLInputElement>(null);
  const done = () => { if (file.current) file.current.value = ""; void qc.invalidateQueries({ queryKey: ["site-themes"] }); };
  const add = useMutation({ mutationFn: (f: File) => upload<components["schemas"]["SiteTheme"]>("/api/v1/site/themes", "application/zip", f), onSettled: done });
  const remove = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/site/themes/{id}", { params: { path: { id } } })), onSuccess: done });
  if (!q.data) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  const now = q.data.items.find((x) => x.id === c.theme);
  return (
    <>
      <ul className="grid gap-4 sm:grid-cols-2">
        {q.data.items.map((x) => (
          <li key={x.id} className={cn("overflow-hidden rounded-2xl border bg-white dark:bg-slate-900", x.id === c.theme ? "border-brand ring-2 ring-brand" : "border-slate-200 dark:border-slate-800")}>
            <Preview still key={`${x.id}-${x.version}-${shown}`} title={x.name} src={`/api/v1/site/preview?theme=${x.id}`} width={1180} className="h-52 rounded-none border-0 border-b" />
            <div className="space-y-2 p-4">
              <h3 className="font-semibold">{x.name}{x.custom && <span className="ms-2 text-xs font-normal text-slate-500">{t("site.ownTheme", { version: x.version })}</span>}</h3>
              <p className="text-sm text-slate-500">{x.description}</p>
              <div className="flex flex-wrap items-center gap-2">
                <Button variant={x.id === c.theme ? "secondary" : "primary"} disabled={x.id === c.theme} onClick={() => set({ theme: x.id, primary: "", accent: "" })}>{t(x.id === c.theme ? "site.chosen" : "site.choose")}</Button>
                <a className="text-sm text-blue-700 hover:underline dark:text-blue-400" href={`/api/v1/site/themes/${x.id}/download`} download>{t("site.download")}</a>
                {admin && x.custom && <Button variant="ghost" onClick={() => { if (confirm(t("site.deleteThemeAsk", { name: x.name }))) remove.mutate(x.id); }}>{t("common.delete")}</Button>}
              </div>
            </div>
          </li>
        ))}
      </ul>
      <ErrorAlert error={remove.error} />
      <Card className="space-y-3">
        <CardTitle>{t("site.colours")}</CardTitle>
        <div className="grid gap-3 sm:grid-cols-2">
          <Colour id="s-primary" label={t("site.primary")} value={c.primary} fallback={now?.primary ?? "#2563eb"} set={(v) => set({ primary: v })} />
          <Colour id="s-accent" label={t("site.accent")} value={c.accent} fallback={now?.accent ?? "#2563eb"} set={(v) => set({ accent: v })} />
        </div>
        <Field id="s-css" label={t("site.css")}>
          <textarea id="s-css" rows={5} spellCheck={false} maxLength={20000} className={area + " font-mono text-xs"} value={c.css} onChange={(e) => set({ css: e.target.value })} />
        </Field>
      </Card>
      <Card className="space-y-3">
        <CardTitle>{t("site.ownThemes")}</CardTitle>
        <p className="text-sm text-slate-500">{t(admin ? "site.ownThemesHelp" : "site.ownThemesReseller")} <a className="text-blue-700 hover:underline dark:text-blue-400" target="_blank" rel="noreferrer" href="https://github.com/siyamex/XCP/blob/main/docs/guides/themes.md">{t("site.guide")}</a></p>
        {admin && <input ref={file} type="file" accept=".zip,application/zip" aria-label={t("site.themeFile")} className="text-sm" onChange={(e) => { const f = e.target.files?.[0]; if (f) add.mutate(f); }} />}
        {add.isPending && <Spinner />}
        <ErrorAlert error={add.error} />
        {add.data && <Alert kind="success">{t("site.themeAdded", { name: add.data.name })}</Alert>}
      </Card>
    </>
  );
}

function Colour({ id, label, value, fallback, set }: { id: string; label: string; value: string; fallback: string; set: (v: string) => void }) {
  const { t } = useTranslation();
  return (
    <Field id={id} label={label}>
      <div className="flex items-center gap-2">
        <input id={id} type="color" value={value || fallback} onChange={(e) => set(e.target.value)} className="h-10 w-16 rounded-xl border border-slate-300 dark:border-slate-700" />
        <span className="font-mono text-sm">{value || fallback}</span>
        {value && <Button type="button" variant="ghost" onClick={() => set("")}>{t("site.themeColour")}</Button>}
      </div>
    </Field>
  );
}

function Sections({ c, images, set, show }: { c: Content; images: Site["images"]; set: (p: Partial<Content>) => void; show: (place: string) => void }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState<number>();
  const [type, setType] = useState<Section["type"]>("features");
  const l = c.sections;
  const put = (i: number, patch: Partial<Section>) => set({ sections: l.map((x, j) => (j === i ? { ...x, ...patch } : x)) });
  // The place the server gives a section: its type, and a number from the second one on.
  const place = (i: number) => {
    const n = l.slice(0, i + 1).filter((x) => x.type === l[i]!.type && !x.hidden).length;
    return n > 1 ? `${l[i]!.type}-${n}` : l[i]!.type;
  };
  const swap = (i: number, by: number) => { set({ sections: move(l, i, by) }); if (open === i) setOpen(i + by); };
  return (
    <>
      <p className="text-sm text-slate-500">{t("site.sectionsHelp")}</p>
      <ol className="space-y-3">
        {l.map((x, i) => {
          const name = t(`site.types.${x.type}`);
          return (
            <li key={i} className="rounded-2xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-slate-900">
              <div className="flex items-center gap-1 p-2 ps-4">
                <button type="button" className={cn("min-w-0 flex-1 py-2 text-start", x.hidden && "opacity-60")} aria-expanded={open === i} onClick={() => { setOpen(open === i ? undefined : i); if (!x.hidden) show(place(i)); }}>
                  <span className="block text-sm font-semibold">{name}{x.hidden && ` (${t("site.hidden")})`}</span>
                  <span className="block truncate text-sm text-slate-500">{x.title}</span>
                </button>
                <IconButton label={t("site.up", { name })} disabled={i === 0} onClick={() => swap(i, -1)}><ArrowUp className="size-4" /></IconButton>
                <IconButton label={t("site.down", { name })} disabled={i === l.length - 1} onClick={() => swap(i, 1)}><ArrowDown className="size-4" /></IconButton>
                <IconButton label={t(x.hidden ? "site.show" : "site.hide", { name })} onClick={() => put(i, { hidden: !x.hidden })}>{x.hidden ? <EyeOff className="size-4" /> : <Eye className="size-4" />}</IconButton>
                <IconButton label={t("site.remove", { name })} onClick={() => { if (confirm(t("site.removeAsk", { name }))) { set({ sections: l.filter((_, j) => j !== i) }); setOpen(undefined); } }}><Trash2 className="size-4" /></IconButton>
              </div>
              {open === i && <div className="space-y-3 border-t border-slate-200 p-4 dark:border-slate-800"><SectionForm x={x} id={`s${i}`} images={images} put={(p) => put(i, p)} /></div>}
            </li>
          );
        })}
      </ol>
      <div className="flex flex-wrap items-end gap-2">
        <Field id="s-new" label={t("site.addSection")}>
          <select id="s-new" className={select} value={type} onChange={(e) => setType(e.target.value as Section["type"])}>
            {TYPES.map((k) => <option key={k} value={k}>{t(`site.types.${k}`)}</option>)}
          </select>
        </Field>
        <Button variant="secondary" disabled={l.length >= 24} onClick={() => { set({ sections: [...l, newSection(type, t(`site.types.${type}`))] }); setOpen(l.length); }}>{t("site.add")}</Button>
      </div>
    </>
  );
}

function IconButton({ label, ...p }: { label: string; disabled?: boolean; onClick: () => void; children: ReactNode }) {
  return <button type="button" aria-label={label} title={label} {...p} className="grid size-10 shrink-0 place-items-center rounded-lg text-slate-500 hover:bg-slate-100 disabled:opacity-30 dark:hover:bg-slate-800" />;
}

function SectionForm({ x, id, images, put }: { x: Section; id: string; images: Site["images"]; put: (p: Partial<Section>) => void }) {
  const { t } = useTranslation();
  const icons = useThemes().data?.icons ?? [];
  const prices = useQuery({ queryKey: ["billing-prices"], queryFn: () => unwrap(api.GET("/billing/prices")), retry: false, enabled: x.type === "plans" });
  const item = (i: number, patch: Partial<Item>) => put({ items: x.items.map((y, j) => (j === i ? { ...y, ...patch } : y)) });
  const icon = WITH_ICONS.includes(x.type);
  return (
    <>
      <Field id={`${id}-title`} label={t("site.heading")}><Input id={`${id}-title`} maxLength={160} value={x.title} onChange={(e) => put({ title: e.target.value })} /></Field>
      <Field id={`${id}-text`} label={t("site.text")}>
        <textarea id={`${id}-text`} rows={x.type === "text" ? 8 : 3} maxLength={5000} className={area} value={x.text} onChange={(e) => put({ text: e.target.value })} />
        <p className="mt-1 text-xs text-slate-500">{t("site.markup")}</p>
      </Field>
      {x.type === "plans" && (
        <Field id={`${id}-featured`} label={t("site.featured")}>
          <select id={`${id}-featured`} className={select} value={x.featured} onChange={(e) => put({ featured: e.target.value })}>
            <option value="">{t("site.none")}</option>
            {(prices.data?.items ?? []).filter((p) => p.for_sale).map((p) => <option key={p.package_id} value={p.package_id}>{p.name}</option>)}
          </select>
          {prices.data && !prices.data.items.some((p) => p.for_sale) && <p className="mt-1 text-sm text-amber-700 dark:text-amber-400">{t("site.noPrices")}</p>}
        </Field>
      )}
      {x.type === "domains" && <p className="text-sm text-slate-500">{t("site.domainsHelp")}</p>}
      {x.type === "logins" && <p className="text-sm text-slate-500">{t("site.loginsHelp")}</p>}
      {WITH_IMAGE.includes(x.type) && <ImagePicker id={`${id}-image`} value={x.image} images={images} set={(v) => put({ image: v })} />}
      {([["button", "button_url"], ["button2", "button2_url"]] as const).map(([k, u], n) => (
        <div key={k} className="grid gap-3 sm:grid-cols-2">
          <Field id={`${id}-${k}`} label={t(n ? "site.button2" : "site.button")}><Input id={`${id}-${k}`} maxLength={60} value={x[k]} onChange={(e) => put({ [k]: e.target.value })} /></Field>
          <Field id={`${id}-${u}`} label={t("site.goesTo")}><Input id={`${id}-${u}`} list="site-places" value={x[u]} placeholder="/store" onChange={(e) => put({ [u]: e.target.value })} /></Field>
        </div>
      ))}
      <datalist id="site-places">{["/store", "/login", "/status", "#plans", "#domains", "#contact"].map((v) => <option key={v} value={v} />)}</datalist>
      {WITH_ITEMS.includes(x.type) && (
        <fieldset className="space-y-3">
          <legend className="mb-2 text-sm font-semibold">{t(`site.itemsOf.${x.type}`)}</legend>
          {x.items.map((it, i) => (
            <div key={i} className="space-y-2 rounded-xl bg-slate-50 p-3 dark:bg-slate-800/50">
              <div className="flex gap-2">
                {icon && <select aria-label={t("site.icon")} className={cn(select, "w-32")} value={it.icon} onChange={(e) => item(i, { icon: e.target.value })}><option value="">{t("site.icon")}</option>{icons.map((k) => <option key={k} value={k}>{k}</option>)}</select>}
                <Input aria-label={t(`site.itemTitle.${x.type}`)} placeholder={t(`site.itemTitle.${x.type}`)} maxLength={200} value={it.title} onChange={(e) => item(i, { title: e.target.value })} />
                <IconButton label={t("site.up", { name: it.title })} disabled={i === 0} onClick={() => put({ items: move(x.items, i, -1) })}><ArrowUp className="size-4" /></IconButton>
                <IconButton label={t("site.remove", { name: it.title })} onClick={() => put({ items: x.items.filter((_, j) => j !== i) })}><Trash2 className="size-4" /></IconButton>
              </div>
              <textarea aria-label={t(`site.itemText.${x.type}`)} placeholder={t(`site.itemText.${x.type}`)} rows={2} maxLength={2000} className={area} value={it.text} onChange={(e) => item(i, { text: e.target.value })} />
              {icon && <Input aria-label={t("site.goesTo")} placeholder={t("site.linkHint")} value={it.url} onChange={(e) => item(i, { url: e.target.value })} />}
            </div>
          ))}
          <Button type="button" variant="secondary" disabled={x.items.length >= 24} onClick={() => put({ items: [...x.items, { icon: icon ? "check" : "", title: "", text: "", url: "" }] })}>{t("site.addItem")}</Button>
        </fieldset>
      )}
    </>
  );
}

function ImagePicker({ id, value, images, set }: { id: string; value: string; images: Site["images"]; set: (v: string) => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const refresh = () => qc.invalidateQueries({ queryKey: siteKey });
  const add = useMutation({ mutationFn: (f: File) => upload<Site["images"][number]>(`/api/v1/site/images?name=${encodeURIComponent(f.name)}`, "application/octet-stream", f), onSuccess: async (i) => { await refresh(); set(i.id); } });
  const remove = useMutation({ mutationFn: (x: string) => unwrap(api.DELETE("/site/images/{id}", { params: { path: { id: x } } })), onSuccess: () => { set(""); void refresh(); } });
  return (
    <Field id={id} label={t("site.image")}>
      <div className="flex flex-wrap items-center gap-2">
        {value && <img src={`/site-assets/img/${value}`} alt="" className="h-14 rounded-lg border border-slate-200 dark:border-slate-700" />}
        <select id={id} className={cn(select, "w-auto max-w-56")} value={value} onChange={(e) => set(e.target.value)}>
          <option value="">{t("site.none")}</option>
          {images.map((i) => <option key={i.id} value={i.id}>{i.name || i.id}</option>)}
        </select>
        <input type="file" accept="image/png,image/jpeg,image/webp,image/gif" aria-label={t("site.uploadImage")} className="max-w-60 text-sm" onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ""; if (f) add.mutate(f); }} />
        {value && <Button type="button" variant="ghost" onClick={() => { if (confirm(t("site.deleteImageAsk"))) remove.mutate(value); }}>{t("site.deleteImage")}</Button>}
      </div>
      <ErrorAlert error={add.error ?? remove.error} />
    </Field>
  );
}

function Pages({ c, set, show }: { c: Content; set: (p: Partial<Content>) => void; show: (page: string) => void }) {
  const { t } = useTranslation();
  const [title, setTitle] = useState("");
  const [open, setOpen] = useState<number>();
  const put = (i: number, patch: Partial<Content["pages"][number]>) => set({ pages: c.pages.map((x, j) => (j === i ? { ...x, ...patch } : x)) });
  const slug = title.toLowerCase().normalize("NFKD").replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 60);
  const add = () => {
    let s = slug || `page-${c.pages.length + 1}`;
    while (c.pages.some((p) => p.slug === s)) s += "-2";
    set({ pages: [...c.pages, { slug: s, title, text: "", menu: false, hidden: false }] });
    setOpen(c.pages.length); setTitle("");
  };
  return (
    <>
      <Card className="space-y-3">
        <CardTitle>{t("site.pages")}</CardTitle>
        <p className="text-sm text-slate-500">{t("site.pagesHelp")}</p>
        {c.pages.map((p, i) => (
          <div key={i} className="rounded-xl border border-slate-200 dark:border-slate-800">
            <div className="flex items-center gap-2 p-2 ps-4">
              <button type="button" className="min-w-0 flex-1 py-2 text-start" aria-expanded={open === i} onClick={() => { setOpen(open === i ? undefined : i); show(`p/${p.slug}`); }}>
                <span className="block text-sm font-semibold">{p.title}{p.hidden && ` (${t("site.hidden")})`}</span><span className="block text-sm text-slate-500">/p/{p.slug}</span>
              </button>
              <IconButton label={t("site.remove", { name: p.title })} onClick={() => { if (confirm(t("site.removeAsk", { name: p.title }))) { set({ pages: c.pages.filter((_, j) => j !== i) }); setOpen(undefined); show(""); } }}><Trash2 className="size-4" /></IconButton>
            </div>
            {open === i && (
              <div className="space-y-3 border-t border-slate-200 p-4 dark:border-slate-800">
                <Field id={`p${i}-title`} label={t("site.pageTitle")}><Input id={`p${i}-title`} maxLength={120} value={p.title} onChange={(e) => put(i, { title: e.target.value })} /></Field>
                <Field id={`p${i}-text`} label={t("site.text")}>
                  <textarea id={`p${i}-text`} rows={14} maxLength={60000} className={area} value={p.text} onChange={(e) => put(i, { text: e.target.value })} />
                  <p className="mt-1 text-xs text-slate-500">{t("site.markup")}</p>
                </Field>
                <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={p.menu} onChange={(e) => put(i, { menu: e.target.checked })} />{t("site.inMenu")}</label>
                <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={p.hidden} onChange={(e) => put(i, { hidden: e.target.checked })} />{t("site.pageHidden")}</label>
              </div>
            )}
          </div>
        ))}
        <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); add(); }}>
          <Field id="p-new" label={t("site.newPage")}><Input id="p-new" required maxLength={120} placeholder={t("site.newPageHint")} value={title} onChange={(e) => setTitle(e.target.value)} /></Field>
          <Button type="submit" variant="secondary" disabled={c.pages.length >= 30}>{t("site.add")}</Button>
        </form>
      </Card>
      <Card><MenuLinks key={c.links.length} links={c.links} save={(links) => set({ links })} /></Card>
    </>
  );
}

/** Menu entries are kept here until both parts are typed: half of one cannot be saved. */
function MenuLinks({ links, save }: { links: Content["links"]; save: (l: Content["links"]) => void }) {
  const { t } = useTranslation();
  const [n, setN] = useState({ label: "", url: "" });
  return (
    <div className="space-y-3">
      <CardTitle>{t("site.menu")}</CardTitle>
      <p className="text-sm text-slate-500">{t("site.menuHelp")}</p>
      <ul className="space-y-1">
        {links.map((l, i) => (
          <li key={i} className="flex items-center gap-2 text-sm">
            <span className="min-w-0 flex-1 truncate"><strong>{l.label}</strong> <span className="text-slate-500">{l.url}</span></span>
            <IconButton label={t("site.up", { name: l.label })} disabled={i === 0} onClick={() => save(move(links, i, -1))}><ArrowUp className="size-4" /></IconButton>
            <IconButton label={t("site.remove", { name: l.label })} onClick={() => save(links.filter((_, j) => j !== i))}><Trash2 className="size-4" /></IconButton>
          </li>
        ))}
      </ul>
      <form className="grid items-end gap-2 sm:grid-cols-[1fr_1.5fr_auto]" onSubmit={(e) => { e.preventDefault(); save([...links, n]); }}>
        <Field id="m-label" label={t("site.linkName")}><Input id="m-label" required maxLength={40} value={n.label} onChange={(e) => setN({ ...n, label: e.target.value })} /></Field>
        <Field id="m-url" label={t("site.goesTo")}><Input id="m-url" required value={n.url} placeholder="#plans" onChange={(e) => setN({ ...n, url: e.target.value })} /></Field>
        <Button type="submit" variant="secondary" disabled={links.length >= 10}>{t("site.add")}</Button>
      </form>
    </div>
  );
}

/** Where visitors see the page: on or off, and a website on this server. */
function Where({ s, done }: { s: Site; done: (s: Site) => void }) {
  const { t } = useTranslation();
  const me = useMe().data;
  const [account, setAccount] = useState("");
  const [domain, setDomain] = useState(s.domain_id);
  const accounts = useQuery({ queryKey: ["accounts", "for-site"], queryFn: () => unwrap(api.GET("/accounts")), retry: false });
  const domains = useQuery({ queryKey: ["domains", account], enabled: !!account, queryFn: () => unwrap(api.GET("/accounts/{id}/domains", { params: { path: { id: account } } })) });
  const save = useMutation({ mutationFn: (b: { enabled: boolean; domain_id: string }) => unwrap(api.PUT("/site/options", { body: b })), onSuccess: (r) => { done(r); setAccount(""); setDomain(r.domain_id); } });
  return (
    <Card className="space-y-4">
      <CardTitle>{t("site.where")}</CardTitle>
      {!s.published_at ? <Alert kind="info">{t("site.publishFirst")}</Alert> : (
        <>
          <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={s.enabled} disabled={save.isPending} onChange={(e) => save.mutate({ enabled: e.target.checked, domain_id: s.domain_id })} />{t("site.enabled")}</label>
          <p className="text-sm">{s.url ? <>{t("site.shownAt")} <a className="text-blue-700 hover:underline dark:text-blue-400" href={s.url} target="_blank" rel="noreferrer">{s.url}</a></> : t("site.nowhere")}</p>
          <p className="text-sm text-slate-500">{t(me?.role === "admin" ? "site.domainHelp" : "site.domainHelpReseller")}</p>
          <div className="flex flex-wrap items-end gap-2">
            <Field id="w-account" label={t("site.account")}>
              <select id="w-account" className={select} value={account} onChange={(e) => { setAccount(e.target.value); setDomain(""); }}>
                <option value="">{t("site.none")}</option>
                {(accounts.data?.items ?? []).map((a) => <option key={a.id} value={a.id}>{a.username}</option>)}
              </select>
            </Field>
            {account && <Field id="w-domain" label={t("site.domain")}>
              <select id="w-domain" className={select} value={domain} onChange={(e) => setDomain(e.target.value)}>
                <option value="">{t("site.none")}</option>
                {(domains.data?.items ?? []).filter((d) => d.kind !== "alias" && !d.name.startsWith("*.")).map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
              </select>
            </Field>}
            {account && <Button disabled={!domain || save.isPending} onClick={() => { if (confirm(t("site.domainAsk"))) save.mutate({ enabled: s.enabled, domain_id: domain }); }}>{t("site.useDomain")}</Button>}
            {!account && s.domain_id && <Button variant="secondary" disabled={save.isPending} onClick={() => save.mutate({ enabled: s.enabled, domain_id: "" })}>{t("site.dropDomain", { name: s.domain })}</Button>}
          </div>
          <ErrorAlert error={save.error} />
        </>
      )}
    </Card>
  );
}

function General({ c, set }: { c: Content; set: (p: Partial<Content>) => void }) {
  const { t } = useTranslation();
  const words = useThemes().data?.words ?? {};
  const one = (k: "title" | "description" | "notice" | "footer", n: number) => (
    <Field id={`g-${k}`} label={t(`site.${k}Label`)}>
      <Input id={`g-${k}`} maxLength={n} value={c[k]} onChange={(e) => set({ [k]: e.target.value })} />
    </Field>
  );
  return (
    <>
      <Card className="space-y-3">
        <CardTitle>{t("site.general")}</CardTitle>
        <p className="text-sm text-slate-500">{t("site.generalHelp")}</p>
        {one("title", 120)}{one("description", 300)}{one("notice", 200)}{one("footer", 300)}
        <LangField value={c.lang} set={(lang) => set({ lang })} />
      </Card>
      <Card>
        <details className="space-y-3">
          <summary className="cursor-pointer font-semibold">{t("site.words")}</summary>
          <p className="text-sm text-slate-500">{t("site.wordsHelp")}</p>
          <div className="grid gap-2 sm:grid-cols-2">
            {Object.entries(words).map(([k, v]) => <Input key={k} aria-label={v} placeholder={v} maxLength={80} value={c.words[k] ?? ""} onChange={(e) => set({ words: { ...c.words, [k]: e.target.value } })} />)}
          </div>
        </details>
      </Card>
    </>
  );
}

/** Saved once it is a whole code: "p" on the way to "pt" is not one. */
function LangField({ value, set }: { value: string; set: (v: string) => void }) {
  const { t } = useTranslation();
  const [v, setV] = useState(value);
  return (
    <Field id="g-lang" label={t("site.lang")}>
      <Input id="g-lang" className="max-w-28" maxLength={7} value={v} onChange={(e) => { setV(e.target.value); if (/^[a-z]{2,3}(-[A-Za-z]{2,4})?$/.test(e.target.value)) set(e.target.value); }} />
    </Field>
  );
}

const STATUSES = ["scheduled", "investigating", "identified", "monitoring", "resolved"] as const;
const IMPACTS = ["minor", "major", "critical"] as const;

function Incidents({ changed }: { changed: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["site-incidents"], queryFn: () => unwrap(api.GET("/site/incidents")), retry: false });
  const [edit, setEdit] = useState<Incident | "new">();
  const remove = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/site/incidents/{id}", { params: { path: { id } } })), onSuccess: () => { void qc.invalidateQueries({ queryKey: ["site-incidents"] }); changed(); } });
  if (!q.data) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  return (
    <Card className="space-y-4">
      <CardTitle>{t("site.incidents")}</CardTitle>
      <p className="text-sm text-slate-500">{t("site.incidentsHelp")}</p>
      {q.data.items.length === 0 && <p className="text-sm">{t("site.noIncidents")}</p>}
      <ul className="divide-y divide-slate-200 dark:divide-slate-800">
        {q.data.items.map((i) => (
          <li key={i.id} className="flex flex-wrap items-center gap-2 py-3">
            <div className="min-w-0 flex-1"><p className="font-medium">{i.title}</p><p className="text-sm text-slate-500">{t(`site.statuses.${i.status}`)} · {new Date(i.starts_at).toLocaleString()}</p></div>
            <Button variant="secondary" onClick={() => setEdit(i)}>{t("site.update")}</Button>
            <Button variant="ghost" onClick={() => { if (confirm(t("site.removeAsk", { name: i.title }))) remove.mutate(i.id); }}>{t("common.delete")}</Button>
          </li>
        ))}
      </ul>
      <ErrorAlert error={remove.error} />
      {edit ? <IncidentForm key={edit === "new" ? "new" : edit.id} at={edit === "new" ? undefined : edit} close={() => setEdit(undefined)} saved={(items) => { qc.setQueryData(["site-incidents"], { items }); setEdit(undefined); changed(); }} />
        : <Button onClick={() => setEdit("new")}>{t("site.newIncident")}</Button>}
    </Card>
  );
}

function IncidentForm({ at, close, saved }: { at?: Incident; close: () => void; saved: (l: Incident[]) => void }) {
  const { t } = useTranslation();
  const [f, setF] = useState<Required<Omit<IncidentInput, "starts_at">>>({ title: at?.title ?? "", kind: at?.kind ?? "incident", impact: at?.impact ?? "minor", status: at?.status ?? "investigating", affects: at?.affects ?? "", body: "" });
  const [start, setStart] = useState("");
  const save = useMutation({
    mutationFn: () => {
      const body = { ...f, starts_at: start ? new Date(start).toISOString() : null };
      return at ? unwrap(api.PUT("/site/incidents/{id}", { params: { path: { id: at.id } }, body })) : unwrap(api.POST("/site/incidents", { body }));
    },
    onSuccess: (r) => saved(r.items),
  });
  const pick = <K extends "kind" | "impact" | "status">(k: K, all: readonly IncidentInput[K][], words: string) => (
    <Field id={`i-${k}`} label={t(`site.${k}Label`)}>
      <select id={`i-${k}`} className={select} value={f[k]} onChange={(e) => setF({ ...f, [k]: e.target.value, ...(k === "kind" && !at ? { status: e.target.value === "maintenance" ? "scheduled" : "investigating" } : {}) })}>
        {all.map((v) => <option key={v} value={v}>{t(`site.${words}.${v}`)}</option>)}
      </select>
    </Field>
  );
  return (
    <form className="space-y-3 rounded-xl bg-slate-50 p-4 dark:bg-slate-800/50" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
      <Field id="i-title" label={t("site.incidentTitle")}><Input id="i-title" required maxLength={160} value={f.title} onChange={(e) => setF({ ...f, title: e.target.value })} /></Field>
      <div className="grid gap-3 sm:grid-cols-3">{pick("kind", ["incident", "maintenance"], "kinds")}{pick("impact", IMPACTS, "impacts")}{pick("status", STATUSES, "statuses")}</div>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field id="i-affects" label={t("site.affects")}><Input id="i-affects" maxLength={160} value={f.affects} onChange={(e) => setF({ ...f, affects: e.target.value })} /></Field>
        <Field id="i-start" label={t("site.starts")}><Input id="i-start" type="datetime-local" value={start} onChange={(e) => setStart(e.target.value)} /></Field>
      </div>
      <Field id="i-body" label={t("site.updateText")}><textarea id="i-body" rows={3} maxLength={5000} className={area} value={f.body} onChange={(e) => setF({ ...f, body: e.target.value })} /></Field>
      <ErrorAlert error={save.error} />
      <div className="flex gap-2"><Button type="submit" disabled={save.isPending}>{t("common.save")}</Button><Button type="button" variant="ghost" onClick={close}>{t("common.cancel")}</Button></div>
    </form>
  );
}
