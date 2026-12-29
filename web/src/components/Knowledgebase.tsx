import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "./ErrorAlert";
import { Button, Card, CardTitle, Field, Input, Spinner } from "./ui";

type Article = components["schemas"]["KBArticle"];
type ArticleInput = components["schemas"]["KBArticleInput"];

const areaClass = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** q, settled for a moment, so a search is not sent on every key. */
function useSettled(q: string, ms = 300) {
  const [v, setV] = useState(q);
  useEffect(() => { const id = setTimeout(() => setV(q), ms); return () => clearTimeout(id); }, [q, ms]);
  return v;
}

/** Articles grouped by category, each opened in place. */
function ArticleList({ items, read, onEdit }: { items: Article[]; read: (id: string) => Promise<Article>; onEdit?: (a: Article) => void }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState<Article>();
  const [failed, setFailed] = useState<unknown>();
  const groups = [...new Set(items.map((a) => a.category))];
  if (items.length === 0) return <p className="text-sm text-slate-500">{t("kb.none")}</p>;
  return (
    <div className="space-y-3 text-sm">
      <ErrorAlert error={failed} />
      {groups.map((g) => (
        <div key={g} className="space-y-1">
          {g && <div className="text-xs font-semibold uppercase text-slate-500">{g}</div>}
          <ul className="space-y-1">
            {items.filter((a) => a.category === g).map((a) => (
              <li key={a.id}>
                <div className="flex flex-wrap items-center gap-2">
                  <button type="button" className="text-left font-medium text-blue-700 hover:underline dark:text-blue-400" aria-expanded={open?.id === a.id}
                    onClick={() => (open?.id === a.id ? setOpen(undefined) : read(a.id).then(setOpen, setFailed))}>{a.title}</button>
                  {!a.published && <span className="rounded-full bg-slate-200 px-1.5 text-xs dark:bg-slate-700">{t("kb.draft")}</span>}
                  {a.public && onEdit && <span className="rounded-full bg-emerald-100 px-1.5 text-xs text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-200">{t("kb.public")}</span>}
                  {onEdit && a.mine && <Button variant="ghost" onClick={() => read(a.id).then(onEdit, setFailed)}>{t("kb.edit")}</Button>}
                </div>
                {open?.id === a.id && <div className="mt-1 whitespace-pre-wrap rounded-xl bg-slate-50 p-3 dark:bg-slate-800/50">{open.body}</div>}
              </li>
            ))}
          </ul>
        </div>
      ))}
    </div>
  );
}

/** Writes or changes one article of the caller's side. */
function ArticleEditor({ start, admin, onDone }: { start?: Article; admin: boolean; onDone: () => void }) {
  const { t } = useTranslation();
  const [f, setF] = useState<ArticleInput>({ category: start?.category ?? "", title: start?.title ?? "", body: start?.body ?? "", published: start?.published ?? true, public: start?.public ?? false, position: start?.position ?? 0 });
  const save = useMutation({
    mutationFn: () => unwrap(start ? api.PUT("/kb/{id}", { params: { path: { id: start.id } }, body: f }) : api.POST("/kb", { body: f })),
    onSuccess: onDone,
  });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/kb/{id}", { params: { path: { id: start!.id } } })), onSuccess: onDone });
  return (
    <form className="space-y-2 rounded-xl border border-slate-200 p-3 dark:border-slate-700" onSubmit={(e) => { e.preventDefault(); save.mutate(); }}>
      <div className="grid gap-2 sm:grid-cols-3">
        <Field id="kb-title" label={t("kb.titleField")}><Input id="kb-title" maxLength={200} value={f.title} onChange={(e) => setF({ ...f, title: e.target.value })} /></Field>
        <Field id="kb-cat" label={t("kb.category")}><Input id="kb-cat" maxLength={60} value={f.category} onChange={(e) => setF({ ...f, category: e.target.value })} /></Field>
        <Field id="kb-pos" label={t("kb.position")}><Input id="kb-pos" inputMode="numeric" value={f.position ?? 0} onChange={(e) => setF({ ...f, position: Math.max(0, parseInt(e.target.value || "0", 10) || 0) })} /></Field>
      </div>
      <label htmlFor="kb-body" className="block text-sm font-medium">{t("kb.body")}</label>
      <textarea id="kb-body" rows={8} maxLength={20000} className={areaClass} value={f.body} onChange={(e) => setF({ ...f, body: e.target.value })} />
      <div className="flex flex-wrap gap-4 text-sm">
        <label className="flex items-center gap-2"><input type="checkbox" checked={!!f.published} onChange={(e) => setF({ ...f, published: e.target.checked })} />{t("kb.published")}</label>
        {admin && <label className="flex items-center gap-2"><input type="checkbox" checked={!!f.public} onChange={(e) => setF({ ...f, public: e.target.checked })} />{t("kb.publicField")}</label>}
      </div>
      <ErrorAlert error={save.error ?? remove.error} />
      <div className="flex gap-2">
        <Button type="submit" disabled={save.isPending || !f.title.trim() || !f.body.trim()}>{t("kb.save")}</Button>
        <Button type="button" variant="ghost" onClick={onDone}>{t("kb.cancel")}</Button>
        {start && <Button type="button" variant="ghost" disabled={remove.isPending} onClick={() => window.confirm(t("kb.confirmDelete")) && remove.mutate()}>{t("kb.delete")}</Button>}
      </div>
    </form>
  );
}

/** The help articles of the signed-in reader, searched; the answering side writes its own here (ADR-0226). */
export function HelpArticles({ writer, admin }: { writer: boolean; admin: boolean }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [q, setQ] = useState("");
  const [editing, setEditing] = useState<Article | "new">();
  const query = useSettled(q);
  const list = useQuery({ queryKey: ["kb", query], queryFn: () => unwrap(api.GET("/kb", { params: { query: query.trim() ? { q: query.trim() } : {} } })), retry: false });
  const read = (id: string) => unwrap(api.GET("/kb/{id}", { params: { path: { id } } }));
  const done = () => { setEditing(undefined); void qc.invalidateQueries({ queryKey: ["kb"] }); };
  if (!writer && list.data?.items.length === 0 && !query) return null;
  return (
    <Card className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <CardTitle>{t("kb.title")}</CardTitle>
        <div className="flex gap-2">
          <Input aria-label={t("kb.search")} placeholder={t("kb.search")} className="max-w-xs" value={q} onChange={(e) => setQ(e.target.value)} />
          {writer && !editing && <Button variant="secondary" onClick={() => setEditing("new")}>{t("kb.new")}</Button>}
        </div>
      </div>
      {editing && <ArticleEditor key={editing === "new" ? "new" : editing.id} start={editing === "new" ? undefined : editing} admin={admin} onDone={done} />}
      {list.isPending ? <Spinner /> : !list.data ? <ErrorAlert error={list.error} /> : <ArticleList items={list.data.items} read={read} onEdit={writer ? setEditing : undefined} />}
    </Card>
  );
}

/** Articles that may answer a ticket being written: those matching its subject. */
export function SuggestedArticles({ subject }: { subject: string }) {
  const { t } = useTranslation();
  const query = useSettled(subject.trim(), 500);
  const list = useQuery({ queryKey: ["kb", "suggest", query], enabled: query.length >= 4, queryFn: () => unwrap(api.GET("/kb", { params: { query: { q: query } } })), retry: false });
  const items = (list.data?.items ?? []).filter((a) => a.published).slice(0, 5);
  if (query.length < 4 || items.length === 0) return null;
  return (
    <div className="space-y-1 rounded-xl bg-blue-50 p-3 text-sm dark:bg-blue-900/20">
      <div className="font-medium">{t("kb.maybe")}</div>
      <ArticleList items={items} read={(id) => unwrap(api.GET("/kb/{id}", { params: { path: { id } } }))} />
    </div>
  );
}

/** The admins' public articles on the store page, for visitors. */
export function PublicHelp() {
  const { t } = useTranslation();
  const [q, setQ] = useState("");
  const query = useSettled(q);
  const list = useQuery({ queryKey: ["store-kb", query], queryFn: () => unwrap(api.GET("/store/kb", { params: { query: query.trim() ? { q: query.trim() } : {} } })), retry: false });
  if (!list.data || (list.data.items.length === 0 && !query)) return null;
  return (
    <Card className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <CardTitle>{t("kb.title")}</CardTitle>
        <Input aria-label={t("kb.search")} placeholder={t("kb.search")} className="max-w-xs" value={q} onChange={(e) => setQ(e.target.value)} />
      </div>
      <ArticleList items={list.data.items} read={(id) => unwrap(api.GET("/store/kb/{id}", { params: { path: { id } } }))} />
    </Card>
  );
}
