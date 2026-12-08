import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import en from "../locales/en.json";
import { flatten } from "../lib/languages";

type Lang = components["schemas"]["Language"];

const english = flatten(en);
const englishKeys = Object.keys(english).sort();
const PAGE = 60;

function save(name: string, data: unknown) {
  const url = URL.createObjectURL(new Blob([JSON.stringify(data, null, 2)], { type: "application/json" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  URL.revokeObjectURL(url);
}

/** The language manager: add a language, switch it on, edit the strings, export and import (ADM-UI-02, ADR-0091). */
export function LanguagesCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const list = useQuery({ queryKey: ["server-languages"], queryFn: () => unwrap(api.GET("/server/languages")), retry: false });
  const [editing, setEditing] = useState<string>();
  const [code, setCode] = useState("");
  const [name, setName] = useState("");
  const [note, setNote] = useState("");
  const file = useRef<HTMLInputElement>(null);
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ["server-languages"] });
    void qc.invalidateQueries({ queryKey: ["languages"] });
  };
  const put = useMutation({
    mutationFn: (l: Lang) => unwrap(api.PUT("/server/languages/{code}", { params: { path: { code: l.code } }, body: { name: l.name, enabled: l.enabled, strings: l.strings } })),
    onSuccess: refresh,
  });
  const toggle = useMutation({
    mutationFn: async (v: { code: string; enabled: boolean }) => {
      const l = await unwrap(api.GET("/server/languages/{code}", { params: { path: { code: v.code } } }));
      return put.mutateAsync({ ...l, enabled: v.enabled });
    },
  });
  const del = useMutation({
    mutationFn: (c: string) => unwrap(api.DELETE("/server/languages/{code}", { params: { path: { code: c } } })),
    onSuccess: () => { setEditing(undefined); refresh(); },
  });
  const exp = useMutation({
    mutationFn: (c: string) => unwrap(api.GET("/server/languages/{code}", { params: { path: { code: c } } })),
    onSuccess: (l) => save(`xcp-${l.code}.json`, l),
  });
  const imp = useMutation({
    mutationFn: async (f: File) => {
      const l = JSON.parse(await f.text()) as Lang;
      return put.mutateAsync(l);
    },
    onSuccess: (l) => setNote(t("languages.imported", { name: l.name })),
  });
  const add = useMutation({
    mutationFn: () => put.mutateAsync({ code: code.trim(), name: name.trim(), enabled: false, strings: {} }),
    onSuccess: (l) => { setCode(""); setName(""); setEditing(l.code); },
  });
  return (
    <Card className="space-y-3">
      <CardTitle id="languages" className="scroll-mt-24">{t("languages.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("languages.help")}</p>
      {list.isPending && <Spinner />}
      <ErrorAlert error={list.error} />
      {list.data && list.data.items.length === 0 && <p className="text-sm text-slate-500">{t("languages.none")}</p>}
      {list.data && list.data.items.length > 0 && (
        <ul className="divide-y divide-slate-200 dark:divide-slate-800">
          {list.data.items.map((l) => (
            <li key={l.code} className="flex flex-wrap items-center gap-3 py-2 text-sm">
              <span className="font-mono">{l.code}</span>
              <span className="font-medium">{l.name}</span>
              <span className="text-slate-500">{t("languages.keys", { done: l.keys, total: englishKeys.length })}</span>
              <label className="ml-auto flex items-center gap-1">
                <input type="checkbox" checked={l.enabled} disabled={toggle.isPending} onChange={(e) => toggle.mutate({ code: l.code, enabled: e.target.checked })} />
                {t("languages.enabled")}
              </label>
              <Button variant="secondary" onClick={() => setEditing(editing === l.code ? undefined : l.code)}>{t("languages.edit")}</Button>
              <Button variant="secondary" disabled={exp.isPending} onClick={() => exp.mutate(l.code)}>{t("languages.export")}</Button>
              <Button variant="secondary" disabled={del.isPending} onClick={() => { if (window.confirm(t("languages.confirmDelete", { name: l.name }))) del.mutate(l.code); }}>{t("languages.delete")}</Button>
            </li>
          ))}
        </ul>
      )}
      {editing && <Editor key={editing} code={editing} save={(l) => put.mutateAsync(l)} />}
      <div className="flex flex-wrap items-end gap-3">
        <Field id="lang-code" label={t("languages.code")}><Input id="lang-code" value={code} placeholder="de" className="w-28" onChange={(e) => setCode(e.target.value)} /></Field>
        <Field id="lang-name" label={t("languages.name")}><Input id="lang-name" value={name} placeholder="Deutsch" onChange={(e) => setName(e.target.value)} /></Field>
        <Button disabled={add.isPending || !code.trim() || !name.trim()} onClick={() => add.mutate()}>{t("languages.add")}</Button>
        <Button variant="secondary" onClick={() => file.current?.click()}>{t("languages.import")}</Button>
        <Button variant="secondary" onClick={() => save("xcp-en.json", { code: "xx", name: "New language", enabled: false, strings: english })}>{t("languages.template")}</Button>
        <input ref={file} type="file" accept="application/json,.json" className="hidden"
          onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ""; if (f) imp.mutate(f); }} />
      </div>
      <ErrorAlert error={add.error ?? imp.error ?? put.error ?? toggle.error ?? del.error ?? exp.error} />
      {note && <Alert kind="success">{note}</Alert>}
    </Card>
  );
}

function Editor({ code, save: doSave }: { code: string; save: (l: Lang) => Promise<Lang> }) {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["server-language", code], queryFn: () => unwrap(api.GET("/server/languages/{code}", { params: { path: { code } } })), retry: false, gcTime: 0 });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  return <EditorForm initial={q.data} save={doSave} label={t("languages.editing", { name: q.data.name })} />;
}

function EditorForm({ initial, save: doSave, label }: { initial: Lang; save: (l: Lang) => Promise<Lang>; label: string }) {
  const { t } = useTranslation();
  const [name, setName] = useState(initial.name);
  const [strings, setStrings] = useState<Record<string, string>>(initial.strings);
  const [filter, setFilter] = useState("");
  const [todo, setTodo] = useState(false);
  const [shown, setShown] = useState(PAGE);
  const [saved, setSaved] = useState(false);
  const rows = useMemo(() => {
    const f = filter.trim().toLowerCase();
    return englishKeys.filter((k) => (!todo || !strings[k]) && (!f || k.toLowerCase().includes(f) || (english[k] ?? "").toLowerCase().includes(f) || (strings[k] ?? "").toLowerCase().includes(f)));
  }, [filter, todo, strings]);
  const run = useMutation({
    mutationFn: () => {
      const clean = Object.fromEntries(Object.entries(strings).filter(([, v]) => v.trim() !== ""));
      return doSave({ ...initial, name, strings: clean });
    },
    onSuccess: () => setSaved(true),
  });
  const done = englishKeys.filter((k) => strings[k]).length;
  return (
    <div className="space-y-3 rounded-md border border-slate-200 p-3 dark:border-slate-800">
      <h3 className="font-semibold">{label} <span className="text-sm font-normal text-slate-500">{t("languages.progress", { done, total: englishKeys.length })}</span></h3>
      <div className="flex flex-wrap items-end gap-3">
        <Field id="lang-edit-name" label={t("languages.name")}><Input id="lang-edit-name" value={name} onChange={(e) => { setName(e.target.value); setSaved(false); }} /></Field>
        <Field id="lang-filter" label={t("languages.filter")}><Input id="lang-filter" value={filter} onChange={(e) => { setFilter(e.target.value); setShown(PAGE); }} /></Field>
        <label className="flex items-center gap-1 pb-2 text-sm"><input type="checkbox" checked={todo} onChange={(e) => { setTodo(e.target.checked); setShown(PAGE); }} />{t("languages.untranslated")}</label>
      </div>
      <div className="max-h-96 space-y-2 overflow-y-auto">
        {rows.slice(0, shown).map((k) => (
          <div key={k} className="grid gap-1 md:grid-cols-2">
            <div className="text-sm"><div className="font-mono text-xs text-slate-500">{k}</div>{english[k]}</div>
            <textarea aria-label={k} rows={(english[k] ?? "").length > 80 ? 3 : 1} maxLength={4000} value={strings[k] ?? ""}
              className="w-full rounded-md border border-slate-300 bg-white px-2 py-1 text-sm dark:border-slate-700 dark:bg-slate-900"
              onChange={(e) => { setStrings({ ...strings, [k]: e.target.value }); setSaved(false); }} />
          </div>
        ))}
        {rows.length > shown && <Button variant="secondary" onClick={() => setShown(shown + PAGE)}>{t("languages.more", { n: rows.length - shown })}</Button>}
        {rows.length === 0 && <p className="text-sm text-slate-500">{t("languages.noMatch")}</p>}
      </div>
      <div className="flex items-center gap-3">
        <Button disabled={run.isPending} onClick={() => run.mutate()}>{t("languages.save")}</Button>
        {saved && <span className="text-sm text-green-700 dark:text-green-400">{t("languages.saved")}</span>}
      </div>
      <ErrorAlert error={run.error} />
    </div>
  );
}
