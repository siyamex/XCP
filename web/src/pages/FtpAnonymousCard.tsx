import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Card, CardTitle } from "../components/ui";

/** Anonymous FTP of an account, read only from public_ftp on its dedicated addresses (USR-FTP-04, ADR-0197); admins also see the server's switch. */
export function FtpAnonymousCard({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["ftp-anonymous", accountId];
  const q = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/accounts/{id}/ftp/anonymous", { params: { path: { id: accountId } } })), retry: false });
  const server = useQuery({ queryKey: ["ftp-anonymous-server"], queryFn: () => unwrap(api.GET("/server/ftp-anonymous")), retry: false });
  const set = useMutation({
    mutationFn: (enabled: boolean) => unwrap(api.PUT("/accounts/{id}/ftp/anonymous", { params: { path: { id: accountId } }, body: { enabled } })),
    onSuccess: (v) => qc.setQueryData(key, v),
  });
  const allow = useMutation({
    mutationFn: (allowed: boolean) => unwrap(api.PUT("/server/ftp-anonymous", { body: { allowed } })),
    onSuccess: () => { void qc.invalidateQueries({ queryKey: ["ftp-anonymous-server"] }); void qc.invalidateQueries({ queryKey: key }); },
  });
  if (q.isError || !q.data) return null;
  const a = q.data;
  return (
    <Card className="space-y-3">
      <CardTitle>{t("ftp.anonymous.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("ftp.anonymous.hint", { folder: a.folder })}</p>
      {server.data && (
        <label className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={server.data.allowed} disabled={allow.isPending} onChange={(e) => allow.mutate(e.target.checked)} />
          {t("ftp.anonymous.serverAllowed", { count: server.data.accounts })}
        </label>
      )}
      {!a.allowed && <p className="text-sm text-slate-500">{t("ftp.anonymous.notAllowed")}</p>}
      {a.allowed && a.addresses.length === 0 && <p className="text-sm text-slate-500">{t("ftp.anonymous.noAddress")}</p>}
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={a.enabled} disabled={set.isPending || (!a.enabled && (!a.allowed || a.addresses.length === 0))} onChange={(e) => set.mutate(e.target.checked)} />
        {t("ftp.anonymous.enabled")}
      </label>
      {a.enabled && a.allowed && a.addresses.length > 0 && (
        <p className="text-sm">{t("ftp.anonymous.where")} {a.addresses.map((ip) => <code key={ip} className="mr-2">ftp://{ip.includes(":") ? `[${ip}]` : ip}/</code>)}</p>
      )}
      <ErrorAlert error={set.error ?? allow.error} />
    </Card>
  );
}
