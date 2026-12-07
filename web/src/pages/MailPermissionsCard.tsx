import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Button, Card, CardTitle } from "../components/ui";

const selectClass = "rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Give the mail files the owner and modes Dovecot expects (ADM-MAIL-10, ADR-0086). */
export function MailPermissionsCard() {
  const { t } = useTranslation();
  const [account, setAccount] = useState("");
  const [jobId, setJobId] = useState<string>();
  const accounts = useQuery({ queryKey: ["accounts", "", "", ""], queryFn: () => unwrap(api.GET("/accounts", { params: { query: {} } })) });
  const run = useMutation({
    mutationFn: () => unwrap(api.POST("/server/mail/repair-permissions", { body: { account_id: account } })),
    onSuccess: (r) => setJobId(r.job_id),
  });
  return (
    <Card className="space-y-3">
      <CardTitle id="mail-permissions" className="scroll-mt-24">{t("mailPermissions.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("mailPermissions.help")}</p>
      <div className="flex flex-wrap items-center gap-2">
        <select className={selectClass} value={account} onChange={(e) => setAccount(e.target.value)} aria-label={t("mailPermissions.account")}>
          <option value="">{t("mailPermissions.all")}</option>
          {accounts.data?.items.map((a) => <option key={a.id} value={a.id}>{a.username}</option>)}
        </select>
        <Button type="button" variant="secondary" disabled={run.isPending} onClick={() => window.confirm(t(account ? "mailPermissions.confirmOne" : "mailPermissions.confirmAll")) && run.mutate()}>{t("mailPermissions.run")}</Button>
      </div>
      <ErrorAlert error={run.error} />
      <JobNotice jobId={jobId} onDone={() => undefined} />
    </Card>
  );
}
