import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";

type Filters = components["schemas"]["MailFilters"];
type Rule = Filters["rules"][number];
type Cond = Rule["conditions"][number];
type Mailbox = { id: string; address: string };
const ALL = "*"; // the account's rules for every mailbox (ADR-0252)

const sel = "rounded-xl border border-slate-200 bg-white px-2 py-1.5 text-sm dark:border-slate-700 dark:bg-slate-900";
const FIELDS: Cond["field"][] = ["from", "to", "subject", "header", "body", "size"];
const TEXT_OPS: Cond["op"][] = ["contains", "not_contains", "is", "not_is", "matches"];
const ACTIONS: Rule["action"][] = ["move", "copy", "read", "delete", "keep"];

const opsFor = (f: Cond["field"]): Cond["op"][] => (f === "size" ? ["over", "under"] : f === "body" ? ["contains", "not_contains"] : TEXT_OPS);
const newCond = (): Cond => ({ field: "from", header: "", op: "contains", value: "" });
const newRule = (): Rule => ({ name: "", any: false, conditions: [newCond()], action: "move", folder: "", stop: true });

/** A mailbox's own filters: rules made here, or a Sieve script written by hand (USR-MAIL-07). */
export function FiltersCard({ accountId, mailboxes, onStarted }: { accountId: string; mailboxes: Mailbox[]; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const [id, setId] = useState("");
  const all = id === ALL;
  const box = mailboxes.find((m) => m.id === id) ?? mailboxes[0];
  const q = useQuery({
    queryKey: ["mailbox-filters", all ? accountId : box?.id],
    queryFn: () => all
      ? unwrap(api.GET("/accounts/{id}/mail/filters", { params: { path: { id: accountId } } }))
      : unwrap(api.GET("/mailboxes/{id}/filters", { params: { path: { id: box!.id } } })),
    enabled: !!box,
    retry: false,
  });
  if (!box) return null;
  return (
    <Card>
      <CardTitle id="filters" className="scroll-mt-24">{t("email.filters.title")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("email.filters.hint")}</p>
      <Field id="fl-box" label={t("email.spam.mailbox")}>
        <select id="fl-box" className={sel} value={all ? ALL : box.id} onChange={(e) => setId(e.target.value)}>
          <option value={ALL}>{t("email.filters.allBoxes")}</option>
          {mailboxes.map((m) => <option key={m.id} value={m.id}>{m.address}</option>)}
        </select>
      </Field>
      {all && <p className="mt-2 text-sm text-slate-500">{t("email.filters.allHint")}</p>}
      <ErrorAlert error={q.error} />
      {q.isPending && <Spinner />}
      {q.data && <FiltersForm key={all ? ALL : box.id} target={all ? { account: accountId } : { mailbox: box.id }} initial={q.data} onStarted={onStarted} />}
    </Card>
  );
}

function FiltersForm({ target, initial, onStarted }: { target: { account: string } | { mailbox: string }; initial: Filters; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const [mode, setMode] = useState<"rules" | "raw">(initial.raw ? "raw" : "rules");
  const [rules, setRules] = useState<Rule[]>(initial.rules);
  const [raw, setRaw] = useState(initial.raw);
  const save = useMutation({
    mutationFn: () => {
      const body = mode === "raw" ? { rules: [], raw } : { rules, raw: "" };
      return "account" in target
        ? unwrap(api.PUT("/accounts/{id}/mail/filters", { params: { path: { id: target.account } }, body }))
        : unwrap(api.PUT("/mailboxes/{id}/filters", { params: { path: { id: target.mailbox } }, body }));
    },
    onSuccess: onStarted,
  });
  const setRule = (i: number, r: Partial<Rule>) => setRules(rules.map((x, j) => (j === i ? { ...x, ...r } : x)));
  const setCond = (i: number, k: number, c: Partial<Cond>) =>
    setRule(i, { conditions: rules[i]!.conditions.map((x, j) => (j === k ? { ...x, ...c } : x)) });
  const move = (i: number, d: number) => {
    const n = [...rules];
    [n[i], n[i + d]] = [n[i + d]!, n[i]!];
    setRules(n);
  };
  return (
    <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="mt-4 space-y-4">
      {"mailbox" in target && <div className="flex gap-1" role="radiogroup" aria-label={t("email.filters.mode")}>
        {(["rules", "raw"] as const).map((m) => (
          <button key={m} type="button" role="radio" aria-checked={mode === m} onClick={() => setMode(m)}
            className={cn("rounded-xl border px-3 py-1.5 text-sm", mode === m ? "border-sky-600 bg-sky-600 text-white" : "border-slate-300 dark:border-slate-700")}>
            {t(`email.filters.${m}`)}
          </button>
        ))}
      </div>}
      {mode === "raw" ? (
        <div className="space-y-2">
          <textarea aria-label={t("email.filters.raw")} rows={14} spellCheck={false} value={raw} onChange={(e) => setRaw(e.target.value)}
            placeholder={'require ["fileinto", "mailbox"];\nif header :contains "subject" "invoice" {\n  fileinto :create "Invoices";\n}'}
            className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 font-mono text-xs dark:border-slate-700 dark:bg-slate-900" />
          <p className="text-xs text-slate-500">{t("email.filters.rawHint")}</p>
        </div>
      ) : (
        <div className="space-y-3">
          {rules.length === 0 && <p className="text-sm text-slate-500">{t("email.filters.none")}</p>}
          {rules.map((r, i) => (
            <div key={i} className="space-y-2 rounded-xl border border-slate-200 p-3 dark:border-slate-800">
              <div className="flex flex-wrap items-center gap-2">
                <div className="w-64 max-w-full"><Input aria-label={t("email.filters.name")} placeholder={t("email.filters.name")} value={r.name} onChange={(e) => setRule(i, { name: e.target.value })} /></div>
                <span className="text-sm">{t("email.filters.when")}</span>
                <select aria-label={t("email.filters.match")} className={sel} value={r.any ? "any" : "all"} onChange={(e) => setRule(i, { any: e.target.value === "any" })}>
                  <option value="all">{t("email.filters.all")}</option>
                  <option value="any">{t("email.filters.any")}</option>
                </select>
                <span className="ml-auto flex gap-1">
                  <Button type="button" variant="ghost" disabled={i === 0} aria-label={t("email.filters.up")} onClick={() => move(i, -1)}>↑</Button>
                  <Button type="button" variant="ghost" disabled={i === rules.length - 1} aria-label={t("email.filters.down")} onClick={() => move(i, 1)}>↓</Button>
                  <Button type="button" variant="ghost" onClick={() => setRules(rules.filter((_, j) => j !== i))}>{t("email.filters.remove")}</Button>
                </span>
              </div>
              {r.conditions.map((c, k) => (
                <div key={k} className="flex flex-wrap items-center gap-2 pl-2">
                  <select aria-label={t("email.filters.field")} className={sel} value={c.field}
                    onChange={(e) => { const f = e.target.value as Cond["field"]; setCond(i, k, { field: f, op: opsFor(f).includes(c.op) ? c.op : opsFor(f)[0]! }); }}>
                    {FIELDS.map((f) => <option key={f} value={f}>{t(`email.filters.fields.${f}`)}</option>)}
                  </select>
                  {c.field === "header" && <div className="w-36"><Input aria-label={t("email.filters.header")} placeholder="List-Id" value={c.header} onChange={(e) => setCond(i, k, { header: e.target.value })} /></div>}
                  <select aria-label={t("email.filters.op")} className={sel} value={c.op} onChange={(e) => setCond(i, k, { op: e.target.value as Cond["op"] })}>
                    {opsFor(c.field).map((o) => <option key={o} value={o}>{t(`email.filters.ops.${o}`)}</option>)}
                  </select>
                  <div className="w-64 max-w-full"><Input aria-label={t("email.filters.value")} inputMode={c.field === "size" ? "numeric" : undefined}
                    placeholder={c.field === "size" ? "KB" : ""} value={c.value} onChange={(e) => setCond(i, k, { value: e.target.value })} /></div>
                  {r.conditions.length > 1 && <Button type="button" variant="ghost" aria-label={t("email.filters.removeCond")} onClick={() => setRule(i, { conditions: r.conditions.filter((_, j) => j !== k) })}>×</Button>}
                </div>
              ))}
              <div className="pl-2">
                <Button type="button" variant="ghost" disabled={r.conditions.length >= 10} onClick={() => setRule(i, { conditions: [...r.conditions, newCond()] })}>{t("email.filters.addCond")}</Button>
              </div>
              <div className="flex flex-wrap items-center gap-2 pl-2">
                <span className="text-sm">{t("email.filters.then")}</span>
                <select aria-label={t("email.filters.action")} className={sel} value={r.action}
                  onChange={(e) => { const a = e.target.value as Rule["action"]; setRule(i, { action: a, folder: a === "move" || a === "copy" ? r.folder : "" }); }}>
                  {ACTIONS.map((a) => <option key={a} value={a}>{t(`email.filters.actions.${a}`)}</option>)}
                </select>
                {(r.action === "move" || r.action === "copy") && (
                  <div className="w-56 max-w-full"><Input aria-label={t("email.filters.folder")} placeholder={t("email.filters.folderHint")} value={r.folder} onChange={(e) => setRule(i, { folder: e.target.value })} /></div>
                )}
                <label className="flex items-center gap-1 text-sm"><input type="checkbox" checked={r.stop} onChange={(e) => setRule(i, { stop: e.target.checked })} />{t("email.filters.stop")}</label>
              </div>
            </div>
          ))}
          <Button type="button" variant="secondary" disabled={rules.length >= ("account" in target ? 20 : 50)} onClick={() => setRules([...rules, newRule()])}>{t("email.filters.add")}</Button>
        </div>
      )}
      <ErrorAlert error={save.error} />
      {save.isSuccess && <Alert kind="success">{t("email.filters.saved")}</Alert>}
      <Button type="submit" disabled={save.isPending}>{t("common.save")}</Button>
    </form>
  );
}
