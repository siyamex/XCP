import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDateTime } from "../lib/format";
import { SupportLinksCard } from "./SupportLinksCard";

type Member = components["schemas"]["StaffMember"];

/** Staff logins: admins that may use only some areas of the admin's panel (ADM-RSL-07, ADR-0089). */
export function StaffPage() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["staff"], queryFn: () => unwrap(api.GET("/staff")), retry: false });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("staff.title")}</h1>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("staff.intro")}</p>
      <Card>
        <CardTitle>{t("staff.areasTitle")}</CardTitle>
        <ul className="space-y-1 text-sm">{q.data.areas.map((a) => <li key={a}><b>{t(`staff.areas.${a}`)}</b>: {t(`staff.areaHelp.${a}`)}</li>)}</ul>
      </Card>
      <AddStaff areas={q.data.areas} />
      {q.data.items.length === 0 ? <p className="text-sm text-slate-500">{t("staff.none")}</p> : q.data.items.map((m) => <StaffCard key={m.id} m={m} areas={q.data.areas} />)}
      <SupportLinksCard />
    </div>
  );
}

function AreaPicker({ areas, value, onChange }: { areas: string[]; value: string[]; onChange: (v: string[]) => void }) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-wrap gap-4">
      {areas.map((a) => (
        <label key={a} className="flex items-center gap-2 text-sm">
          <input type="checkbox" checked={value.includes(a)} onChange={(e) => onChange(e.target.checked ? [...value, a] : value.filter((x) => x !== a))} />
          {t(`staff.areas.${a}`)}
        </label>
      ))}
    </div>
  );
}

function AddStaff({ areas }: { areas: string[] }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [f, setF] = useState({ username: "", password: "", email: "" });
  const [picked, setPicked] = useState<string[]>([]);
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/staff", { body: { ...f, email: f.email || undefined, areas: picked } })),
    onSuccess: () => { setF({ username: "", password: "", email: "" }); setPicked([]); void qc.invalidateQueries({ queryKey: ["staff"] }); },
  });
  return (
    <Card id="staff-add" className="space-y-3">
      <CardTitle>{t("staff.add")}</CardTitle>
      <form onSubmit={(e) => { e.preventDefault(); add.mutate(); }} className="space-y-3">
        <div className="grid gap-3 sm:grid-cols-3">
          <Field id="st-user" label={t("staff.username")}><Input id="st-user" required autoComplete="off" value={f.username} onChange={(e) => setF({ ...f, username: e.target.value })} /></Field>
          <Field id="st-pw" label={t("staff.password")}><Input id="st-pw" type="password" required autoComplete="new-password" minLength={10} value={f.password} onChange={(e) => setF({ ...f, password: e.target.value })} /></Field>
          <Field id="st-email" label={t("staff.email")}><Input id="st-email" type="email" value={f.email} onChange={(e) => setF({ ...f, email: e.target.value })} /></Field>
        </div>
        <AreaPicker areas={areas} value={picked} onChange={setPicked} />
        <p className="text-xs text-slate-500">{t("staff.mustChange")}</p>
        <ErrorAlert error={add.error} />
        <Button type="submit" disabled={add.isPending || picked.length === 0}>{t("staff.add")}</Button>
      </form>
    </Card>
  );
}

function StaffCard({ m, areas }: { m: Member; areas: string[] }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const [picked, setPicked] = useState<string[]>(m.areas);
  const [password, setPassword] = useState("");
  const done = () => void qc.invalidateQueries({ queryKey: ["staff"] });
  const change = useMutation({
    mutationFn: (body: components["schemas"]["StaffChange"]) => unwrap(api.PUT("/staff/{id}", { params: { path: { id: m.id } }, body })),
    onSuccess: () => { setPassword(""); done(); },
  });
  const remove = useMutation({ mutationFn: () => unwrap(api.DELETE("/staff/{id}", { params: { path: { id: m.id } } })), onSuccess: done });
  const same = picked.length === m.areas.length && picked.every((a) => (m.areas as string[]).includes(a));
  return (
    <Card className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-lg font-semibold">{m.username} {!m.active && <span className="ml-2 rounded-full bg-amber-100 px-1.5 text-xs text-amber-800 dark:bg-amber-900/40 dark:text-amber-200">{t("staff.inactive")}</span>}</h2>
        <span className="text-xs text-slate-500">{m.last_login_at ? t("staff.lastLogin", { when: fmtDateTime(m.last_login_at) }) : t("staff.neverSignedIn")}{m.totp ? ` · ${t("staff.twoFactor")}` : ""}</span>
      </div>
      <AreaPicker areas={areas} value={picked} onChange={setPicked} />
      <div className="flex flex-wrap items-end gap-2">
        <Button type="button" variant="secondary" disabled={change.isPending || same || picked.length === 0} onClick={() => change.mutate({ areas: picked as Member["areas"] })}>{t("staff.saveAreas")}</Button>
        <Input aria-label={t("staff.newPassword")} type="password" placeholder={t("staff.newPassword")} autoComplete="new-password" className="max-w-xs" value={password} onChange={(e) => setPassword(e.target.value)} />
        <Button type="button" variant="secondary" disabled={change.isPending || password.length < 10} onClick={() => change.mutate({ password })}>{t("staff.setPassword")}</Button>
        {m.totp && <Button type="button" variant="secondary" disabled={change.isPending} onClick={() => window.confirm(t("staff.confirmReset")) && change.mutate({ reset_2fa: true })}>{t("staff.reset2fa")}</Button>}
        <Button type="button" variant="secondary" disabled={change.isPending} onClick={() => change.mutate({ active: !m.active })}>{m.active ? t("staff.deactivate") : t("staff.activate")}</Button>
        <Button type="button" variant="danger" disabled={remove.isPending} onClick={() => window.confirm(t("staff.confirmDelete", { name: m.username })) && remove.mutate()}>{t("common.delete")}</Button>
      </div>
      <ErrorAlert error={change.error ?? remove.error} />
      {change.isSuccess && <Alert kind="success">{t("common.saved")}</Alert>}
    </Card>
  );
}
