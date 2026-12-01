/**
 * Dates as the signed-in login prefers them (USR-DASH-06): "auto" follows
 * the browser; "iso" is 2026-11-30 14:05; "eu" 30/11/2026 14:05; "us"
 * 11/30/2026, 2:05 PM.
 */
export type DateFormat = "auto" | "iso" | "eu" | "us";

const locales: Record<DateFormat, string | undefined> = { auto: undefined, iso: "sv-SE", eu: "en-GB", us: "en-US" };

let current: DateFormat = "auto";

/** Sets the format for every date shown from now on. */
export function setDateFormat(f: DateFormat) {
  current = locales[f] !== undefined || f === "auto" ? f : "auto";
}

export function getDateFormat(): DateFormat {
  return current;
}

function toDate(v: string | number | Date): Date {
  return v instanceof Date ? v : new Date(v);
}

/** A date and time. */
export function fmtDateTime(v: string | number | Date): string {
  const d = toDate(v);
  if (current === "iso") return d.toLocaleString("sv-SE", { year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" });
  return d.toLocaleString(locales[current]);
}

/** A date. */
export function fmtDate(v: string | number | Date): string {
  return toDate(v).toLocaleDateString(locales[current]);
}
