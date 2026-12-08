import { api, unwrap } from "../api/client";
import i18n from "../i18n";

const STORE = "xcp.lang";

/** Turns {"a.b": "x"} into {a: {b: "x"}}, the shape i18next keeps resources in. A key that is both
 *  a text and a prefix of another keeps the longer one's branch; the translator's file is flat. */
export function unflatten(flat: Record<string, string>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const [key, text] of Object.entries(flat)) {
    const parts = key.split(".");
    let node = out;
    for (let i = 0; i < parts.length - 1; i++) {
      const p = parts[i] ?? "";
      if (p === "__proto__" || p === "constructor" || p === "prototype") break;
      const next = node[p];
      if (typeof next !== "object" || next === null) node[p] = {};
      node = node[p] as Record<string, unknown>;
    }
    const last = parts[parts.length - 1] ?? "";
    if (last !== "__proto__" && last !== "constructor" && last !== "prototype" && typeof node[last] !== "object") node[last] = text;
  }
  return out;
}

/** The reverse: every text of a nested resource by its dotted key (the translator's template). */
export function flatten(obj: unknown, prefix = "", out: Record<string, string> = {}): Record<string, string> {
  if (typeof obj === "string") {
    out[prefix] = obj;
  } else if (obj && typeof obj === "object") {
    for (const [k, v] of Object.entries(obj)) flatten(v, prefix ? `${prefix}.${k}` : k, out);
  }
  return out;
}

export function savedLanguage(): string {
  try {
    return localStorage.getItem(STORE) ?? "en";
  } catch {
    return "en";
  }
}

/** Switches the pages to a language the admin switched on ("en" is built in). A language that
 *  has gone away falls back to English. */
export async function setLanguage(code: string): Promise<void> {
  if (code !== "en" && !i18n.hasResourceBundle(code, "translation")) {
    try {
      const r = await unwrap(api.GET("/languages/{code}/strings", { params: { path: { code } } }));
      i18n.addResourceBundle(code, "translation", unflatten(r.strings), true, true);
    } catch {
      code = "en";
    }
  }
  await i18n.changeLanguage(code);
  document.documentElement.lang = code;
  try {
    localStorage.setItem(STORE, code);
  } catch {
    // the choice is not kept; the page still works
  }
}

/** Applies the language the visitor chose last time, if it is still there. */
export async function initLanguage(): Promise<void> {
  const code = savedLanguage();
  if (code !== "en") await setLanguage(code);
}
