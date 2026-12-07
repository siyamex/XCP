import { useQueryClient, useMutation } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle } from "../components/ui";

type Bundle = components["schemas"]["PackageBundle"];
type Result = components["schemas"]["PackageImportResult"];

/** Packages and their feature lists as a file, to move or keep (ADM-PKG-04, ADR-0074). */
export function PackageTransferCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [text, setText] = useState("");
  const [overwrite, setOverwrite] = useState(false);
  const [result, setResult] = useState<Result>();
  const [bad, setBad] = useState(false);
  const file = useRef<HTMLInputElement>(null);
  const download = useMutation({
    mutationFn: () => unwrap(api.GET("/packages/export")),
    onSuccess: (doc) => {
      const url = URL.createObjectURL(new Blob([JSON.stringify(doc, null, 2)], { type: "application/json" }));
      const a = document.createElement("a");
      a.href = url;
      a.download = "xcp-packages.json";
      a.click();
      URL.revokeObjectURL(url);
    },
  });
  const run = useMutation({
    mutationFn: (dry: boolean) => {
      let body: Bundle;
      try {
        body = JSON.parse(text) as Bundle;
      } catch {
        setBad(true);
        return Promise.reject(new Error(t("packageTransfer.notJson")));
      }
      setBad(false);
      return unwrap(api.POST("/packages/import", { params: { query: { dry_run: dry, overwrite } }, body }));
    },
    onSuccess: (r) => {
      setResult(r);
      if (r.applied) {
        setText("");
        void qc.invalidateQueries({ queryKey: ["packages"] });
        void qc.invalidateQueries({ queryKey: ["feature-lists"] });
      }
    },
  });
  const onFile = async (f?: File) => {
    if (f) {
      setText(await f.text());
      setResult(undefined);
    }
  };
  return (
    <Card id="package-transfer" className="space-y-3">
      <CardTitle>{t("packageTransfer.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("packageTransfer.help")}</p>
      <div className="flex flex-wrap gap-2">
        <Button disabled={download.isPending} onClick={() => download.mutate()}>{t("packageTransfer.export")}</Button>
        <input ref={file} type="file" accept="application/json,.json" className="hidden" onChange={(e) => void onFile(e.target.files?.[0])} />
        <Button variant="secondary" onClick={() => file.current?.click()}>{t("packageTransfer.choose")}</Button>
      </div>
      <ErrorAlert error={download.error} />
      <textarea
        className="h-32 w-full rounded-md border border-slate-300 bg-white p-2 font-mono text-xs dark:border-slate-700 dark:bg-slate-900"
        value={text} onChange={(e) => { setText(e.target.value); setResult(undefined); }} placeholder={t("packageTransfer.placeholder")}
        aria-label={t("packageTransfer.title")} aria-invalid={bad}
      />
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={overwrite} onChange={(e) => setOverwrite(e.target.checked)} />
        {t("packageTransfer.overwrite")}
      </label>
      <div className="flex gap-2">
        <Button variant="secondary" disabled={!text.trim() || run.isPending} onClick={() => run.mutate(true)}>{t("packageTransfer.check")}</Button>
        <Button disabled={!text.trim() || run.isPending} onClick={() => run.mutate(false)}>{t("packageTransfer.import")}</Button>
      </div>
      <ErrorAlert error={run.error} />
      {result && (
        <>
          <Alert kind={result.errors > 0 ? "error" : result.applied ? "success" : "info"}>
            {result.errors > 0 ? t("packageTransfer.errors", { count: result.errors }) : result.applied ? t("packageTransfer.done") : t("packageTransfer.dryOk")}
          </Alert>
          <ul className="space-y-1 text-sm">
            {result.rows.map((r, i) => (
              <li key={i} className={r.action === "error" ? "text-red-600 dark:text-red-400" : ""}>
                <span className="font-medium">{t(`packageTransfer.kinds.${r.kind}`)} {r.name}</span>: {t(`packageTransfer.actions.${r.action}`)}{r.error && ` — ${r.error}`}
              </li>
            ))}
          </ul>
        </>
      )}
    </Card>
  );
}
