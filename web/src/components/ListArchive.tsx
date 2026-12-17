import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, ChevronLeft, ChevronRight, Mail } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { components } from "../api/schema";
import { ErrorAlert } from "./ErrorAlert";
import { Button, Spinner } from "./ui";

type Page = components["schemas"]["ArchivePage"];
type Post = components["schemas"]["ArchiveMessage"];

const PAGE = 25;

/** A mailing list's archive: the posts, newest first, and one post's text (ADR-0158). Used by the list's owner and by the public page. */
export function ListArchive({ queryKey, loadPage, loadPost }: {
  queryKey: string;
  loadPage: (offset: number, limit: number) => Promise<Page>;
  loadPost: (key: string) => Promise<Post>;
}) {
  const { t, i18n } = useTranslation();
  const [offset, setOffset] = useState(0);
  const [key, setKey] = useState("");
  const page = useQuery({ queryKey: ["archive", queryKey, offset], queryFn: () => loadPage(offset, PAGE), retry: false });
  const post = useQuery({ queryKey: ["archive-post", queryKey, key], queryFn: () => loadPost(key), enabled: key !== "", retry: false });
  const date = (s: string) => new Date(s).toLocaleString(i18n.language, { dateStyle: "medium", timeStyle: "short" });

  if (key) {
    return (
      <div className="space-y-3">
        <Button type="button" variant="ghost" onClick={() => setKey("")}><ArrowLeft className="h-4 w-4" />{t("lists.back")}</Button>
        {post.isPending ? <Spinner /> : post.isError ? <ErrorAlert error={post.error} /> : post.data && (
          <article className="space-y-2">
            <h3 className="text-lg font-semibold">{post.data.subject || t("lists.noSubject")}</h3>
            <p className="text-sm text-slate-500">{post.data.from} · {date(post.data.date)}</p>
            {post.data.text
              ? <pre className="max-h-[60vh] overflow-auto whitespace-pre-wrap break-words rounded-xl bg-slate-50 p-4 font-sans text-sm dark:bg-slate-800/60">{post.data.text}</pre>
              : <p className="text-sm text-slate-500">{t("lists.noText")}</p>}
            {post.data.truncated && <p className="text-xs text-slate-500">{t("lists.truncated")}</p>}
          </article>
        )}
      </div>
    );
  }
  if (page.isPending) return <Spinner />;
  if (page.isError) return <ErrorAlert error={page.error} />;
  const d = page.data;
  return (
    <div className="space-y-2">
      <p className="text-xs text-slate-500">{t("lists.archiveTotal", { count: d.total })}</p>
      {d.items.length === 0 ? <p className="text-sm text-slate-500">{t("lists.archiveEmpty")}</p> : (
        <ul className="divide-y divide-slate-100 overflow-hidden rounded-xl border border-slate-200 dark:divide-slate-800 dark:border-slate-700">
          {d.items.map((m) => (
            <li key={m.key}>
              <button type="button" onClick={() => setKey(m.key)} className="flex w-full items-start gap-3 px-3 py-2.5 text-left hover:bg-sky-50/60 dark:hover:bg-slate-800/60">
                <Mail className="mt-0.5 h-4 w-4 shrink-0 text-sky-500" />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-medium">{m.subject || t("lists.noSubject")}</span>
                  <span className="block truncate text-xs text-slate-500">{m.from}</span>
                </span>
                <span className="shrink-0 text-xs text-slate-400">{date(m.date)}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
      {d.total > PAGE && (
        <div className="flex items-center justify-between">
          <Button type="button" variant="secondary" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - PAGE))}><ChevronLeft className="h-4 w-4" />{t("lists.newer")}</Button>
          <span className="text-xs text-slate-500">{offset + 1}–{Math.min(offset + PAGE, d.total)}</span>
          <Button type="button" variant="secondary" disabled={offset + PAGE >= d.total} onClick={() => setOffset(offset + PAGE)}>{t("lists.older")}<ChevronRight className="h-4 w-4" /></Button>
        </div>
      )}
    </div>
  );
}
