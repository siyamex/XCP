import { useMutation } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Spinner } from "../components/ui";
import { fmtDateTime, setDateFormat, getDateFormat, type DateFormat } from "../lib/format";
import { usePrefs, useSavePrefs, type Prefs } from "../lib/prefs";

const selectCls = "w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";
const languageNames: Record<string, string> = { en: "English" };

/** Language, date format and theme (USR-DASH-06). */
export function PreferencesCard() {
  const { t } = useTranslation();
  const q = usePrefs();
  const save = useSavePrefs();
  const [p, setP] = useState<Prefs>();
  useEffect(() => { if (q.data) setP(q.data.preferences); }, [q.data]);
  const m = useMutation({ mutationFn: (v: Prefs) => save(v) });
  if (!p) return q.isPending ? <Spinner /> : <ErrorAlert error={q.error} />;
  const sample = (f: DateFormat) => {
    const was = getDateFormat();
    setDateFormat(f);
    const s = fmtDateTime(new Date(2026, 10, 30, 14, 5));
    setDateFormat(was);
    return s;
  };
  return (
    <Card className="space-y-3">
      <CardTitle id="preferences" className="scroll-mt-24">{t("prefs.title")}</CardTitle>
      <form className="grid gap-4 sm:grid-cols-3" onSubmit={(e) => { e.preventDefault(); m.mutate(p); }}>
        <Field id="pf-lang" label={t("prefs.language")}>
          <select id="pf-lang" className={selectCls} value={p.language} onChange={(e) => { m.reset(); setP({ ...p, language: e.target.value }); }}>
            {(q.data?.languages ?? ["en"]).map((l) => <option key={l} value={l}>{languageNames[l] ?? l}</option>)}
          </select>
        </Field>
        <Field id="pf-date" label={t("prefs.dateFormat")}>
          <select id="pf-date" className={selectCls} value={p.date_format} onChange={(e) => { m.reset(); setP({ ...p, date_format: e.target.value as Prefs["date_format"] }); }}>
            {(["auto", "iso", "eu", "us"] as const).map((f) => <option key={f} value={f}>{t(`prefs.formats.${f}`)}: {sample(f)}</option>)}
          </select>
        </Field>
        <Field id="pf-theme" label={t("prefs.theme")}>
          <select id="pf-theme" className={selectCls} value={p.theme} onChange={(e) => { m.reset(); setP({ ...p, theme: e.target.value as Prefs["theme"] }); }}>
            {(["system", "light", "dark"] as const).map((th) => <option key={th} value={th}>{t(`topbar.theme.${th}`)}</option>)}
          </select>
        </Field>
        <div className="sm:col-span-3 flex items-center gap-3">
          <Button type="submit" disabled={m.isPending}>{t("common.save")}</Button>
          {m.isSuccess && <Alert kind="success">{t("common.saved")}</Alert>}
        </div>
      </form>
      <ErrorAlert error={m.error} />
    </Card>
  );
}
