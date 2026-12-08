import { useQuery } from "@tanstack/react-query";
import { Languages } from "lucide-react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { setLanguage } from "../lib/languages";

/** A picker for the languages the admin switched on; nothing is shown while there are none (ADM-UI-02). */
export function LanguagePicker() {
  const { t, i18n } = useTranslation();
  const q = useQuery({ queryKey: ["languages"], queryFn: () => unwrap(api.GET("/languages")), retry: false, staleTime: 60_000 });
  const items = q.data?.items ?? [];
  if (items.length === 0) return null;
  return (
    <label className="flex items-center gap-1 text-slate-600 dark:text-slate-300">
      <Languages className="h-4 w-4" aria-hidden />
      <span className="sr-only">{t("languages.pick")}</span>
      <select className="rounded-md border border-slate-300 bg-white px-2 py-1 text-sm dark:border-slate-700 dark:bg-slate-900"
        value={items.some((l) => l.code === i18n.language) ? i18n.language : "en"}
        onChange={(e) => void setLanguage(e.target.value)}>
        <option value="en">English</option>
        {items.map((l) => <option key={l.code} value={l.code}>{l.name}</option>)}
      </select>
    </label>
  );
}
