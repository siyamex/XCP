import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { useMe } from "../auth";
import { Button, Card, CardTitle, Field, Input } from "./ui";
import { ErrorAlert } from "./ErrorAlert";

const useMyAccounts = (enabled: boolean) =>
  useQuery({ queryKey: ["my-accounts"], queryFn: () => unwrap(api.GET("/me/accounts")), enabled, retry: false, staleTime: 60_000 });

/** In the top bar: which of the customer's hosting accounts this session works on (ADR-0207). Shown only with more than one. */
export function AccountSwitcher() {
  const { t } = useTranslation();
  const { data: me } = useMe();
  const q = useMyAccounts(me?.role === "user" && !me.sub_user);
  const go = useMutation({
    mutationFn: (id: string) => unwrap(api.POST("/me/accounts/{id}/switch", { params: { path: { id } } })),
    onSuccess: () => window.location.assign("/"), // every page's data belongs to the account: start fresh
  });
  const items = q.data?.items ?? [];
  if (items.length < 2) return null;
  return (
    <select aria-label={t("linked.switch")} className="max-w-[12rem] truncate rounded-full border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900"
      value={items.find((a) => a.current)?.id} disabled={go.isPending} onChange={(e) => go.mutate(e.target.value)}>
      {items.map((a) => <option key={a.id} value={a.id}>{a.domain || a.username}</option>)}
    </select>
  );
}

/** On the Security page: link another hosting account with its own login, or unlink one. */
export function LinkedAccountsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useMyAccounts(true);
  const [f, setF] = useState({ username: "", password: "" });
  const done = () => void qc.invalidateQueries({ queryKey: ["my-accounts"] });
  const link = useMutation({ mutationFn: () => unwrap(api.POST("/me/accounts", { body: f })), onSuccess: () => { setF({ username: "", password: "" }); done(); } });
  const unlink = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/me/accounts/{id}", { params: { path: { id } } })), onSuccess: done });
  return (
    <Card className="space-y-3">
      <CardTitle>{t("linked.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("linked.help")}</p>
      <ul className="divide-y divide-slate-100 text-sm dark:divide-slate-800">
        {(q.data?.items ?? []).map((a) => (
          <li key={a.id} className="flex items-center justify-between gap-2 py-2">
            <span><span className="font-medium">{a.domain || a.username}</span> <span className="text-slate-500">({a.username}){a.own && ` · ${t("linked.own")}`}{a.current && ` · ${t("linked.current")}`}</span></span>
            {!a.own && <Button variant="ghost" disabled={unlink.isPending} onClick={() => window.confirm(t("linked.confirmUnlink", { name: a.username })) && unlink.mutate(a.id)}>{t("linked.unlink")}</Button>}
          </li>
        ))}
      </ul>
      <ErrorAlert error={link.error ?? unlink.error} />
      <form className="grid gap-3 sm:grid-cols-3 sm:items-end" onSubmit={(e) => { e.preventDefault(); link.mutate(); }}>
        <Field id="la-user" label={t("linked.username")}><Input id="la-user" autoComplete="off" required maxLength={64} value={f.username} onChange={(e) => setF({ ...f, username: e.target.value })} /></Field>
        <Field id="la-pw" label={t("linked.password")}><Input id="la-pw" type="password" autoComplete="off" required value={f.password} onChange={(e) => setF({ ...f, password: e.target.value })} /></Field>
        <Button type="submit" disabled={link.isPending}>{t("linked.link")}</Button>
      </form>
    </Card>
  );
}
