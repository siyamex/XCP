import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, getCsrfToken, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Button, Card, CardTitle, Field, Input } from "../components/ui";

/** Sends one chunk; on a refused offset it returns where the upload really is. */
async function putChunk(id: string, offset: number, chunk: Blob): Promise<number> {
  const res = await fetch(`/api/v1/imports/uploads/${id}?offset=${offset}`, {
    method: "PUT", credentials: "same-origin", body: chunk,
    headers: { "Content-Type": "application/octet-stream", "X-CSRF-Token": getCsrfToken() },
  });
  if (res.ok) return ((await res.json()) as { size: number }).size;
  const p = (await res.json().catch(() => ({}))) as { detail?: string };
  const at = /has (\d+) bytes/.exec(p.detail ?? "");
  if (res.status === 409 && at) return Number(at[1]);
  throw new Error(p.detail ?? res.statusText);
}

/** The file name at the end of an address. */
function baseName(url: string) {
  return (url.split("?")[0] ?? "").split("/").pop() ?? "";
}

/** Uploads a backup from the browser or downloads one from an address (ADM-MIG-06). */
export function ImportUploadCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [file, setFile] = useState<File>();
  const [name, setName] = useState("");
  const [progress, setProgress] = useState<number>();
  const [error, setError] = useState<Error>();
  const [busy, setBusy] = useState(false);
  const refresh = () => void qc.invalidateQueries({ queryKey: ["import-files"] });

  const upload = async () => {
    if (!file) return;
    setBusy(true);
    setError(undefined);
    try {
      const start = await unwrap(api.POST("/imports/uploads"));
      const size = start.chunk_max;
      let offset = 0;
      let tries = 0;
      while (offset < file.size) {
        try {
          offset = await putChunk(start.id, offset, file.slice(offset, offset + size));
          tries = 0;
        } catch (e) {
          if (++tries > 3) throw e;
        }
        setProgress(Math.round((offset / file.size) * 100));
      }
      await unwrap(api.POST("/imports/uploads/{id}/finish", { params: { path: { id: start.id } }, body: { name: name || file.name } }));
      setFile(undefined);
      setName("");
      refresh();
    } catch (e) {
      setError(e as Error);
    } finally {
      setBusy(false);
      setProgress(undefined);
    }
  };

  const [url, setUrl] = useState("");
  const [urlName, setUrlName] = useState("");
  const [jobId, setJobId] = useState<string>();
  const fetchIt = useMutation({
    mutationFn: () => unwrap(api.POST("/imports/fetch", { body: { url, name: urlName || baseName(url) } })),
    onSuccess: (r) => { setJobId(r.job_id); setUrl(""); setUrlName(""); },
  });

  return (
    <Card className="space-y-4">
      <CardTitle id="upload" className="scroll-mt-24">{t("imports.add")}</CardTitle>
      <form className="grid items-end gap-3 sm:grid-cols-3" onSubmit={(e) => { e.preventDefault(); void upload(); }}>
        <Field id="up-file" label={t("imports.uploadFile")}>
          <input id="up-file" type="file" accept=".gz,.tgz,.zst" className="text-sm"
            onChange={(e) => { const f = e.target.files?.[0]; setFile(f); setName(f?.name ?? ""); }} />
        </Field>
        <Field id="up-name" label={t("imports.saveAs")}><Input id="up-name" value={name} onChange={(e) => setName(e.target.value)} /></Field>
        <div><Button type="submit" disabled={!file || busy}>{t("imports.upload")}</Button></div>
      </form>
      {progress !== undefined && (
        <div className="h-2 w-full rounded bg-slate-200 dark:bg-slate-800"><div className="h-2 rounded bg-blue-600" style={{ width: `${progress}%` }} /></div>
      )}
      <ErrorAlert error={error} />
      <form className="grid items-end gap-3 sm:grid-cols-3" onSubmit={(e) => { e.preventDefault(); fetchIt.mutate(); }}>
        <Field id="up-url" label={t("imports.fromUrl")}><Input id="up-url" required placeholder="https://old-server/cpmove-user.tar.gz" value={url} onChange={(e) => setUrl(e.target.value)} /></Field>
        <Field id="up-url-name" label={t("imports.saveAs")}><Input id="up-url-name" placeholder={baseName(url)} value={urlName} onChange={(e) => setUrlName(e.target.value)} /></Field>
        <div><Button type="submit" variant="secondary" disabled={fetchIt.isPending}>{t("imports.download")}</Button></div>
      </form>
      <ErrorAlert error={fetchIt.error} />
      <JobNotice jobId={jobId} onDone={refresh} />
    </Card>
  );
}
