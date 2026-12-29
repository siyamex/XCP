import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { lazy, Suspense, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { JobNotice } from "../components/JobNotice";
import { Tabs } from "../components/Tabs";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import type { TerminalEnd } from "../components/WebTerminal";

const WebTerminal = lazy(() => import("../components/WebTerminal"));

/** SSH keys and connection details (USR-ADV-02). */
export function SshPage() {
  const { t } = useTranslation();
  const me = useMe();
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("ssh.title")}</h1>
      {me.data?.account_id ? <AccountSsh accountId={me.data.account_id} /> : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

export function AccountSsh({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const path = { params: { path: { id: accountId } } };
  const key = ["ssh", accountId];
  const q = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/accounts/{id}/ssh-keys", path)), retry: false });
  const [jobId, setJobId] = useState<string>();
  const refresh = () => void qc.invalidateQueries({ queryKey: key });
  const started = (r: { job_id?: string }) => { setJobId(r.job_id); refresh(); };
  const [form, setForm] = useState({ name: "", public_key: "" });
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/ssh-keys", { ...path, body: form })),
    onSuccess: (r) => { setForm({ name: "", public_key: "" }); started(r); },
  });
  const [gen, setGen] = useState({ name: "", passphrase: "" });
  const [privateKey, setPrivateKey] = useState("");
  const generate = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/ssh-keys/generate", { ...path, body: gen })),
    onSuccess: (r) => { setPrivateKey(r.private_key); setGen({ name: "", passphrase: "" }); started(r); },
  });
  const remove = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/ssh-keys/{id}", { params: { path: { id } } })), onSuccess: started });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const o = q.data;
  const download = () => {
    const url = URL.createObjectURL(new Blob([privateKey], { type: "application/x-pem-file" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = "id_ed25519";
    a.click();
    URL.revokeObjectURL(url);
  };
  return (
    <div className="space-y-6">
      <JobNotice jobId={jobId} onDone={refresh} />
      {o.shell === "none" && <Alert kind="info">{t("ssh.noShell")}</Alert>}
      <Tabs tabs={[
        o.shell !== "none" && { id: "terminal", label: t("tabs.terminal"), content: <><TerminalCard accountId={accountId} /></> },
        { id: "connect", label: t("tabs.sshConnect"), content: <>
      <Card>
        <CardTitle>{t("ssh.connect")}</CardTitle>
        <pre className="overflow-x-auto rounded-xl bg-slate-100 p-3 text-sm dark:bg-slate-800">{`ssh -p ${o.port} ${o.username}@${o.host}\nsftp -P ${o.port} ${o.username}@${o.host}`}</pre>
        <p className="mt-2 text-sm text-slate-500">{t("ssh.connectHelp", { shell: t(`ssh.shells.${o.shell}`) })}</p>
      </Card>
        </> },
        { id: "keys", label: t("tabs.sshKeys"), content: <>
      <Card className="overflow-x-auto p-0">
        <div className="px-4 pt-4"><CardTitle id="keys" className="scroll-mt-24">{t("ssh.keys")}</CardTitle></div>
        <table className="w-full text-left text-sm">
          <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
            <tr>{["ssh.name", "ssh.type", "ssh.fingerprint", ""].map((k, i) => <th key={i} className="px-4 py-2 font-medium">{k && t(k)}</th>)}</tr>
          </thead>
          <tbody>
            {o.keys.map((k) => (
              <tr key={k.id} className="border-t border-slate-100 dark:border-slate-800">
                <td className="px-4 py-2 font-medium">{k.name}</td>
                <td className="px-4 py-2">{k.type}</td>
                <td className="break-all px-4 py-2 font-mono text-xs">{k.fingerprint}</td>
                <td className="px-4 py-2 text-right">
                  <Button variant="ghost" disabled={remove.isPending} onClick={() => window.confirm(t("ssh.confirmDelete", { name: k.name })) && remove.mutate(k.id)}>{t("common.delete")}</Button>
                </td>
              </tr>
            ))}
            {o.keys.length === 0 && <tr><td colSpan={4} className="px-4 py-6 text-center text-slate-500">{t("ssh.none")}</td></tr>}
          </tbody>
        </table>
        <form onSubmit={(e) => { e.preventDefault(); add.mutate(); }} className="space-y-2 border-t border-slate-100 p-4 dark:border-slate-800">
          <Field id="ssh-name" label={t("ssh.name")}><Input id="ssh-name" required maxLength={64} value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></Field>
          <Field id="ssh-key" label={t("ssh.publicKey")}>
            <textarea id="ssh-key" rows={3} required value={form.public_key} onChange={(e) => setForm({ ...form, public_key: e.target.value })} placeholder="ssh-ed25519 AAAA... me@laptop"
              className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 font-mono text-xs dark:border-slate-700 dark:bg-slate-900" />
          </Field>
          <ErrorAlert error={add.error ?? remove.error} />
          <Button type="submit" variant="secondary" disabled={add.isPending || o.keys.length >= o.max}>{t("ssh.add")}</Button>
        </form>
      </Card>
      <Card className="space-y-3">
        <CardTitle>{t("ssh.generate")}</CardTitle>
        <p className="text-sm text-slate-500">{t("ssh.generateHelp")}</p>
        <form onSubmit={(e) => { e.preventDefault(); generate.mutate(); }} className="flex flex-wrap items-end gap-2">
          <Field id="gen-name" label={t("ssh.name")}><Input id="gen-name" required maxLength={64} value={gen.name} onChange={(e) => setGen({ ...gen, name: e.target.value })} /></Field>
          <Field id="gen-pass" label={t("ssh.passphrase")}><Input id="gen-pass" type="password" autoComplete="new-password" value={gen.passphrase} onChange={(e) => setGen({ ...gen, passphrase: e.target.value })} /></Field>
          <Button type="submit" variant="secondary" disabled={generate.isPending || o.keys.length >= o.max}>{t("ssh.generateRun")}</Button>
        </form>
        <ErrorAlert error={generate.error} />
        {privateKey && (
          <div className="space-y-2">
            <Alert kind="info">{t("ssh.privateOnce")}</Alert>
            <textarea readOnly rows={8} value={privateKey} className="w-full rounded-xl border border-slate-200 bg-white px-3 py-2 font-mono text-xs dark:border-slate-700 dark:bg-slate-900" />
            <div className="flex gap-2">
              <Button type="button" onClick={download}>{t("ssh.download")}</Button>
              <Button type="button" variant="ghost" onClick={() => setPrivateKey("")}>{t("ssh.hide")}</Button>
            </div>
          </div>
        )}
      </Card>
        </> },
      ]} />
    </div>
  );
}

/** The web terminal (USR-ADV-03): the same shell as SSH, in the browser. */
function TerminalCard({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [end, setEnd] = useState<TerminalEnd>();
  return (
    <Card className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <CardTitle id="terminal" className="scroll-mt-24">{t("ssh.terminal")}</CardTitle>
        <Button type="button" variant={open ? "ghost" : "primary"} onClick={() => { setEnd(undefined); setOpen(!open); }}>
          {open ? t("ssh.terminalClose") : t("ssh.terminalOpen")}
        </Button>
      </div>
      <p className="text-sm text-slate-500">{t("ssh.terminalHelp")}</p>
      {end && <Alert kind={end === "exited" ? "info" : "error"}>{t(`ssh.terminalEnd.${end}`)}</Alert>}
      {open && (
        <Suspense fallback={<Spinner />}>
          <WebTerminal accountId={accountId} onEnd={(why) => { setOpen(false); setEnd(why); }} />
        </Suspense>
      )}
    </Card>
  );
}
