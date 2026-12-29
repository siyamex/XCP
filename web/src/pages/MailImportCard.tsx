import { useMutation } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle } from "../components/ui";

type Result = components["schemas"]["MailImport"];

const template = "type,address,password,quota_mb,to,reject\nmailbox,anna@example.com,,500,,\nmailbox,bob@example.com,a long first password,,,\nforwarder,sales@example.com,,,anna@example.com;bob@example.com,\nforwarder,old@example.com,,,,This address is not used any more\n";

/** Quote a value for a CSV file. */
const cell = (v: string) => (/[",\n]/.test(v) ? `"${v.replace(/"/g, '""')}"` : v);

/** Many mailboxes and forwarders from a CSV text, checked first and made together (USR-MAIL-15, ADR-0072). */
export function MailImportCard({ accountId, onStarted }: { accountId: string; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const [text, setText] = useState("");
  const [update, setUpdate] = useState(false);
  const [result, setResult] = useState<Result>();
  const file = useRef<HTMLInputElement>(null);
  const run = useMutation({
    mutationFn: (dry: boolean) => unwrap(api.POST("/accounts/{id}/mail/import", { params: { path: { id: accountId } }, body: { csv: text, dry_run: dry, update } })),
    onSuccess: (r) => {
      setResult(r);
      if (r.applied) {
        setText("");
        onStarted(r);
      }
    },
  });
  const load = async (f: File | undefined) => {
    if (!f) return;
    setText(await f.text());
    setResult(undefined);
    run.reset();
  };
  const saveTemplate = () => download("mail-import-template.csv", template);
  const made = (result?.rows ?? []).filter((r) => r.password);
  const savePasswords = () => download("new-mailbox-passwords.csv", `address,password\n${made.map((r) => `${cell(r.address)},${cell(r.password ?? "")}`).join("\n")}\n`);
  return (
    <Card className="space-y-4">
      <CardTitle id="import" className="scroll-mt-24">{t("email.import.title")}</CardTitle>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("email.import.intro")}</p>
      <div className="flex flex-wrap gap-2">
        <input ref={file} type="file" accept=".csv,.txt,text/csv,text/plain" className="hidden" onChange={(e) => void load(e.target.files?.[0])} />
        <Button type="button" variant="secondary" onClick={() => file.current?.click()}>{t("email.import.choose")}</Button>
        <Button type="button" variant="ghost" onClick={saveTemplate}>{t("email.import.template")}</Button>
      </div>
      <textarea
        aria-label={t("email.import.title")}
        className="h-40 w-full rounded-xl border border-slate-200 bg-white px-3 py-2 font-mono text-xs dark:border-slate-700 dark:bg-slate-900"
        value={text} placeholder={template} spellCheck={false}
        onChange={(e) => { setText(e.target.value); setResult(undefined); }}
      />
      <label className="flex items-start gap-2 text-sm">
        <input type="checkbox" className="mt-1" checked={update} onChange={(e) => { setUpdate(e.target.checked); setResult(undefined); }} />
        <span>{t("email.import.update")}</span>
      </label>
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="secondary" disabled={run.isPending || !text.trim()} onClick={() => run.mutate(true)}>{t("email.import.check")}</Button>
        <Button type="button" disabled={run.isPending || !text.trim() || (result?.errors ?? 0) > 0} onClick={() => run.mutate(false)}>{t("email.import.apply")}</Button>
      </div>
      <ErrorAlert error={run.error} />
      {result && <Report result={result} />}
      {result?.applied && made.length > 0 && (
        <Alert kind="success">
          <div className="space-y-2">
            <p className="font-semibold">{t("email.import.madePasswords", { count: made.length })}</p>
            <p className="text-sm">{t("email.import.once")}</p>
            <table className="text-sm">
              <tbody>{made.map((r) => <tr key={r.address}><td className="pr-4 font-mono">{r.address}</td><td className="font-mono">{r.password}</td></tr>)}</tbody>
            </table>
            <Button type="button" variant="secondary" onClick={savePasswords}>{t("email.import.savePasswords")}</Button>
          </div>
        </Alert>
      )}
    </Card>
  );
}

function Report({ result }: { result: Result }) {
  const { t } = useTranslation();
  const bad = result.errors > 0;
  return (
    <div className="space-y-2">
      <Alert kind={result.applied ? "success" : bad ? "error" : "info"}>
        {result.applied ? t("email.import.done", { mailboxes: result.mailboxes, forwarders: result.forwarders })
          : bad ? t("email.import.errors", { count: result.errors })
            : t("email.import.ready", { mailboxes: result.mailboxes, forwarders: result.forwarders })}
        {!bad && result.updated > 0 && ` ${t(result.applied ? "email.import.updatedCount" : "email.import.willUpdate", { count: result.updated })}`}
      </Alert>
      <div className="max-h-72 overflow-auto">
        <table className="w-full text-left text-sm">
          <thead className="text-xs uppercase text-slate-500">
            <tr><th className="py-1 pr-3">{t("email.import.line")}</th><th className="py-1 pr-3">{t("email.import.type")}</th><th className="py-1 pr-3">{t("email.import.address")}</th><th className="py-1">{t("email.import.result")}</th></tr>
          </thead>
          <tbody>
            {result.rows.map((r) => (
              <tr key={r.line} className="border-t border-slate-200 dark:border-slate-800">
                <td className="py-1 pr-3 text-slate-500">{r.line}</td>
                <td className="py-1 pr-3">{t(`email.import.types.${r.type === "forwarder" ? "forwarder" : "mailbox"}`)}</td>
                <td className="break-all py-1 pr-3 font-mono text-xs">{r.address}</td>
                <td className={r.status === "error" ? "py-1 text-red-700 dark:text-red-400" : "py-1 text-emerald-700 dark:text-emerald-400"}>
                  {r.status === "error" ? r.error : r.status === "created" ? t("email.import.created") : r.status === "updated" ? t("email.import.updated") : r.update ? t("email.import.okUpdate") : t("email.import.ok")}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

/** Hand a text to the browser as a file. */
function download(name: string, content: string) {
  const url = URL.createObjectURL(new Blob([content], { type: "text/csv;charset=utf-8" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.click();
  URL.revokeObjectURL(url);
}
