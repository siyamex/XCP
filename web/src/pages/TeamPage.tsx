import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { useMe } from "../auth";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

type Team = components["schemas"]["Team"];
type Member = components["schemas"]["TeamMember"];
type Area = Team["areas"][number];

/** The account's sub-users (USR-DASH-07, ADR-0069). */
export function TeamPage() {
  const { t } = useTranslation();
  const me = useMe();
  if (me.isPending) return <Spinner />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("team.title")}</h1>
      {me.data?.sub_user ? <Alert kind="info">{t("team.ownerOnly")}</Alert>
        : me.data?.account_id ? <TeamPanel accountId={me.data.account_id} /> : <Alert kind="info">{t("domains.noAccount")}</Alert>}
    </div>
  );
}

function TeamPanel({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["team", accountId];
  const q = useQuery({ queryKey: key, retry: false, queryFn: () => unwrap(api.GET("/accounts/{id}/team", { params: { path: { id: accountId } } })) });
  const refresh = () => void qc.invalidateQueries({ queryKey: key });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  return (
    <>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("team.intro")}</p>
      <AddMember accountId={accountId} team={q.data} onDone={refresh} />
      <Card className="space-y-3">
        <CardTitle id="members" className="scroll-mt-24">{t("team.members", { count: q.data.items.length, max: q.data.max })}</CardTitle>
        {q.data.items.length === 0 && <p className="text-sm text-slate-500">{t("team.none")}</p>}
        <div className="divide-y divide-slate-200 dark:divide-slate-800">
          {q.data.items.map((m) => <MemberRow key={m.id} m={m} areas={q.data.areas} onDone={refresh} />)}
        </div>
      </Card>
    </>
  );
}

/** The areas as checkboxes; the ones that reach the account's code or data say so. */
function AreaPicker({ areas, value, onChange }: { areas: Area[]; value: string[]; onChange: (v: string[]) => void }) {
  const { t } = useTranslation();
  const toggle = (name: string) => onChange(value.includes(name) ? value.filter((x) => x !== name) : [...value, name]);
  const full = areas.filter((a) => a.full && value.includes(a.name));
  return (
    <div className="space-y-2">
      <div className="grid gap-2 sm:grid-cols-2">
        {areas.map((a) => (
          <label key={a.name} className="flex cursor-pointer items-start gap-2 rounded-xl border border-slate-200 p-2 text-sm dark:border-slate-800">
            <input type="checkbox" className="mt-1" checked={value.includes(a.name)} onChange={() => toggle(a.name)} />
            <span>
              <span className="font-medium">{t(`team.areas.${a.name}.name`)}</span>
              {a.full && <span className="ml-2 rounded-full bg-amber-100 px-1.5 py-0.5 text-xs font-semibold text-amber-800 dark:bg-amber-900/40 dark:text-amber-300">{t("team.full")}</span>}
              <span className="block text-xs text-slate-500">{t(`team.areas.${a.name}.hint`)}</span>
            </span>
          </label>
        ))}
      </div>
      {full.length > 0 && <Alert kind="info">{t("team.fullWarning", { areas: full.map((a) => t(`team.areas.${a.name}.name`)).join(", ") })}</Alert>}
    </div>
  );
}

function AddMember({ accountId, team, onDone }: { accountId: string; team: Team; onDone: () => void }) {
  const { t } = useTranslation();
  const me = useMe();
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [email, setEmail] = useState("");
  const [perms, setPerms] = useState<string[]>([]);
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/team", { params: { path: { id: accountId } }, body: { name: name.trim().toLowerCase(), password, email: email.trim(), permissions: perms } })),
    onSuccess: () => { setName(""); setPassword(""); setEmail(""); setPerms([]); onDone(); },
  });
  const account = me.data?.username ?? "";
  return (
    <Card className="space-y-4">
      <CardTitle id="add" className="scroll-mt-24">{t("team.add")}</CardTitle>
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
        <div className="grid gap-3 sm:grid-cols-3">
          <Field id="tm-name" label={t("team.name")}>
            <Input id="tm-name" value={name} onChange={(e) => setName(e.target.value)} maxLength={12} autoComplete="off" required />
          </Field>
          <Field id="tm-pw" label={t("team.password")}>
            <Input id="tm-pw" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" required />
          </Field>
          <Field id="tm-email" label={t("team.email")}>
            <Input id="tm-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} autoComplete="off" />
          </Field>
        </div>
        {name && <p className="text-sm text-slate-500">{t("team.signsInAs", { username: `${account}.${name.trim().toLowerCase()}` })}</p>}
        <div className="space-y-2">
          <p className="text-sm font-medium">{t("team.areasTitle")}</p>
          <AreaPicker areas={team.areas} value={perms} onChange={setPerms} />
        </div>
        <Button type="submit" disabled={add.isPending || perms.length === 0 || team.items.length >= team.max}>{t("team.addButton")}</Button>
        <ErrorAlert error={add.error} />
      </form>
    </Card>
  );
}

function MemberRow({ m, areas, onDone }: { m: Member; areas: Area[]; onDone: () => void }) {
  const { t } = useTranslation();
  const [editing, setEditing] = useState(false);
  const [perms, setPerms] = useState<string[]>(m.permissions);
  const update = useMutation({
    mutationFn: (body: { permissions?: string[]; password?: string; active?: boolean; reset_2fa?: boolean }) =>
      unwrap(api.PUT("/team/{id}", { params: { path: { id: m.id } }, body })),
    onSuccess: () => { setEditing(false); onDone(); },
  });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/team/{id}", { params: { path: { id: m.id } } })), onSuccess: onDone });
  const busy = update.isPending || remove.isPending;
  const newPassword = () => {
    const pw = window.prompt(t("team.promptPassword", { username: m.username }));
    if (pw) update.mutate({ password: pw });
  };
  return (
    <div className="space-y-3 py-3">
      <div className="flex flex-wrap items-center gap-3">
        <span className="font-mono text-sm font-semibold">{m.username}</span>
        <span className={`rounded px-2 py-0.5 text-xs font-semibold ${m.active ? "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-300" : "bg-slate-200 text-slate-700 dark:bg-slate-700 dark:text-slate-200"}`}>
          {m.active ? t("team.active") : t("team.off")}
        </span>
        {m.must_change_password && <span className="text-xs text-slate-500">{t("team.mustChange")}</span>}
        {m.totp && <span className="text-xs text-slate-500">{t("team.has2fa")}</span>}
        <span className="text-xs text-slate-500">{m.last_login_at ? t("team.lastSignIn", { at: new Date(m.last_login_at).toLocaleString() }) : t("team.neverSignedIn")}</span>
      </div>
      {!editing ? (
        <div className="flex flex-wrap gap-1">
          {m.permissions.map((p) => <span key={p} className="rounded-full bg-slate-100 px-2 py-0.5 text-xs dark:bg-slate-800">{t(`team.areas.${p}.name`)}</span>)}
        </div>
      ) : (
        <div className="space-y-2">
          <AreaPicker areas={areas} value={perms} onChange={setPerms} />
          <div className="flex gap-2">
            <Button disabled={busy || perms.length === 0} onClick={() => update.mutate({ permissions: perms })}>{t("common.save")}</Button>
            <Button variant="ghost" onClick={() => { setEditing(false); setPerms(m.permissions); }}>{t("common.cancel")}</Button>
          </div>
        </div>
      )}
      <div className="flex flex-wrap gap-2">
        {!editing && <Button variant="secondary" disabled={busy} onClick={() => setEditing(true)}>{t("team.editAreas")}</Button>}
        <Button variant="secondary" disabled={busy} onClick={newPassword}>{t("team.newPassword")}</Button>
        {m.totp && <Button variant="secondary" disabled={busy} onClick={() => window.confirm(t("team.confirmReset2fa", { username: m.username })) && update.mutate({ reset_2fa: true })}>{t("team.reset2fa")}</Button>}
        <Button variant="secondary" disabled={busy} onClick={() => update.mutate({ active: !m.active })}>{m.active ? t("team.switchOff") : t("team.switchOn")}</Button>
        <Button variant="ghost" disabled={busy} onClick={() => window.confirm(t("team.confirmRemove", { username: m.username })) && remove.mutate()}>{t("team.remove")}</Button>
      </div>
      <ErrorAlert error={update.error ?? remove.error} />
    </div>
  );
}
