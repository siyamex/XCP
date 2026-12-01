import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import i18n from "../i18n";
import { setDateFormat, type DateFormat } from "./format";
import { setTheme, type Theme } from "./theme";

export type Prefs = components["schemas"]["Preferences"];

/** Applies preferences to the page: dates, theme and language. */
export function applyPrefs(p: Prefs) {
  setDateFormat(p.date_format as DateFormat);
  setTheme(p.theme as Theme);
  if (i18n.language !== p.language) void i18n.changeLanguage(p.language);
}

/** The login's preferences, applied once loaded (USR-DASH-06). */
export function usePrefs(enabled = true) {
  const q = useQuery({ queryKey: ["preferences"], queryFn: () => unwrap(api.GET("/me/preferences")), enabled, staleTime: Infinity, retry: false });
  useEffect(() => { if (q.data) applyPrefs(q.data.preferences); }, [q.data]);
  return q;
}

/** Saves preferences and applies them. */
export function useSavePrefs() {
  const qc = useQueryClient();
  return async (p: Prefs) => {
    const r = await unwrap(api.PUT("/me/preferences", { body: p }));
    qc.setQueryData(["preferences"], r);
    applyPrefs(r.preferences);
    return r;
  };
}
