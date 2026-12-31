import { useMutation } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "./ErrorAlert";
import { Button, Field, Input } from "./ui";

/** Search of a free name below the provider's own domains (ADR-0261). onChoose gets the whole name, such as myshop.example.com. */
export function FreeName({ start = "", action, busy, onChoose }: { start?: string; action: string; busy?: boolean; onChoose: (domain: string) => void }) {
  const { t } = useTranslation();
  const [name, setName] = useState(start);
  const search = useMutation({ mutationFn: (n: string) => unwrap(api.GET("/store/subdomains", { params: { query: { name: n } } })) });
  const { mutate } = search;
  useEffect(() => { if (start) mutate(start); }, [start, mutate]);
  return (
    <div className="space-y-3">
      <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); mutate(name); }}>
        <div className="w-full max-w-sm"><Field id="free-name" label={t("offered.wish")}><Input id="free-name" required autoCapitalize="none" autoComplete="off" spellCheck={false} placeholder="myshop" value={name} onChange={(e) => setName(e.target.value)} /></Field></div>
        <Button type="submit" variant="secondary" disabled={search.isPending}>{t("store.search")}</Button>
      </form>
      <ErrorAlert error={search.error} />
      {search.data && <ul className="divide-y divide-slate-100 dark:divide-slate-800" aria-live="polite">
        {search.data.items.map((x) => (
          <li key={x.domain} className="flex min-h-12 flex-wrap items-center justify-between gap-2 py-2">
            <span><strong className="break-all">{x.domain}</strong> <span className={x.available ? "text-sm text-emerald-700 dark:text-emerald-300" : "text-sm text-slate-500"}>{t(x.available ? "offered.free" : "offered.taken")}</span></span>
            {x.available && <Button type="button" disabled={busy} onClick={() => onChoose(x.domain)}>{action}</Button>}
          </li>
        ))}
      </ul>}
    </div>
  );
}
