import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { Archive, ExternalLink } from "lucide-react";
import { ErrorAlert } from "../components/ErrorAlert";
import { ListArchive } from "../components/ListArchive";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { useFeature } from "../auth";

type MailingList = components["schemas"]["MailingList"];

const selectCls = "w-full rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** Mailing lists on the account's domains, run by Mailman (USR-MAIL-14, ADR-0117). */
/** Only when the package has the feature, so a customer without it is not refused in the page. */
export function ListsCard(props: { accountId: string }) {
  return useFeature("mailing_lists") ? <ListsCardInner {...props} /> : null;
}

function ListsCardInner({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["lists", accountId], queryFn: () => unwrap(api.GET("/accounts/{id}/lists", { params: { path: { id: accountId } } })), retry: false });
  const [f, setF] = useState({ name: "", domain: "", owner: "", description: "" });
  const [open, setOpen] = useState("");
  const refresh = () => { void qc.invalidateQueries({ queryKey: ["lists", accountId] }); };
  const create = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/lists", { params: { path: { id: accountId } }, body: { name: f.name, domain: f.domain || q.data?.domains[0] || "", owner: f.owner, description: f.description } })),
    onSuccess: () => { setF({ name: "", domain: f.domain, owner: f.owner, description: "" }); refresh(); },
  });
  if (q.isPending) return <Card><Spinner /></Card>;
  if (!q.data) return null; // the package does not have the feature
  const d = q.data;
  return (
    <Card className="space-y-3">
      <CardTitle id="lists" className="scroll-mt-24">{t("lists.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("lists.help")}</p>
      {!d.available ? <Alert kind="info">{t("lists.unavailable")}</Alert> : (
        <>
          {d.lists.length === 0 && <p className="text-sm text-slate-500">{t("lists.none")}</p>}
          <ul className="space-y-2">
            {d.lists.map((l) => (
              <li key={l.id} className="rounded-xl border border-slate-200 p-3 dark:border-slate-700">
                <div className="flex flex-wrap items-center gap-3">
                  <span className="font-mono text-sm font-semibold">{l.address}</span>
                  <span className="text-xs text-slate-500">{t("lists.members", { count: l.members })}</span>
                  <Button type="button" variant="secondary" className="ml-auto" onClick={() => setOpen(open === l.id ? "" : l.id)}>{open === l.id ? t("lists.close") : t("lists.manage")}</Button>
                </div>
                {l.description && <p className="mt-1 text-sm text-slate-500">{l.description}</p>}
                {open === l.id && <ListDetail accountId={accountId} list={l} onChange={refresh} />}
              </li>
            ))}
          </ul>
          {d.lists.length < d.max && d.domains.length > 0 && (
            <form className="grid gap-3 sm:grid-cols-2" onSubmit={(e) => { e.preventDefault(); create.mutate(); }}>
              <Field id="ml-name" label={t("lists.name")}><Input id="ml-name" value={f.name} maxLength={40} placeholder="news" onChange={(e) => setF({ ...f, name: e.target.value })} /></Field>
              <Field id="ml-domain" label={t("lists.domain")}>
                <select id="ml-domain" className={selectCls} value={f.domain || d.domains[0]} onChange={(e) => setF({ ...f, domain: e.target.value })}>
                  {d.domains.map((x) => <option key={x} value={x}>{x}</option>)}
                </select>
              </Field>
              <Field id="ml-owner" label={t("lists.owner")}><Input id="ml-owner" type="email" value={f.owner} onChange={(e) => setF({ ...f, owner: e.target.value })} /></Field>
              <Field id="ml-desc" label={t("lists.description")}><Input id="ml-desc" value={f.description} maxLength={200} onChange={(e) => setF({ ...f, description: e.target.value })} /></Field>
              <div><Button type="submit" disabled={!f.name || !f.owner || create.isPending}>{t("lists.create")}</Button></div>
            </form>
          )}
          {create.isError && <ErrorAlert error={create.error} />}
        </>
      )}
    </Card>
  );
}

function ListDetail({ accountId, list, onChange }: { accountId: string; list: MailingList; onChange: () => void }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const path = { id: accountId, list: list.id };
  const members = useQuery({ queryKey: ["list-members", list.id], queryFn: () => unwrap(api.GET("/accounts/{id}/lists/{list}/members", { params: { path } })), retry: false });
  const [email, setEmail] = useState("");
  const [name, setName] = useState("");
  const done = () => { void qc.invalidateQueries({ queryKey: ["list-members", list.id] }); onChange(); };
  const save = useMutation({ mutationFn: (body: { subscription?: "open" | "confirm" | "moderate" | "confirm_then_moderate"; posting?: "members" | "anyone" | "moderated"; archive?: "never" | "private" | "public" }) => unwrap(api.PUT("/accounts/{id}/lists/{list}", { params: { path }, body })), onSuccess: done });
  const [showArchive, setShowArchive] = useState(false);
  const add = useMutation({ mutationFn: () => unwrap(api.POST("/accounts/{id}/lists/{list}/members", { params: { path }, body: { email, name } })), onSuccess: () => { setEmail(""); setName(""); done(); } });
  const remove = useMutation({ mutationFn: (addr: string) => unwrap(api.DELETE("/accounts/{id}/lists/{list}/members", { params: { path, query: { email: addr } } })), onSuccess: done });
  const del = useMutation({ mutationFn: () => unwrap(api.DELETE("/accounts/{id}/lists/{list}", { params: { path } })), onSuccess: onChange });
  return (
    <div className="mt-3 space-y-3 text-sm">
      <div className="grid gap-3 sm:grid-cols-3">
        <Field id={`sub-${list.id}`} label={t("lists.subscription")}>
          <select id={`sub-${list.id}`} className={selectCls} value={list.subscription} onChange={(e) => save.mutate({ subscription: e.target.value as "open" })}>
            {(["open", "confirm", "moderate", "confirm_then_moderate"] as const).map((p) => <option key={p} value={p}>{t(`lists.policies.${p}`)}</option>)}
          </select>
        </Field>
        <Field id={`post-${list.id}`} label={t("lists.posting")}>
          <select id={`post-${list.id}`} className={selectCls} value={list.posting} onChange={(e) => save.mutate({ posting: e.target.value as "members" })}>
            {(["members", "anyone", "moderated"] as const).map((p) => <option key={p} value={p}>{t(`lists.postings.${p}`)}</option>)}
          </select>
        </Field>
        <Field id={`arc-${list.id}`} label={t("lists.archive")}>
          <select id={`arc-${list.id}`} className={selectCls} value={list.archive} onChange={(e) => save.mutate({ archive: e.target.value as "never" })}>
            {(["never", "private", "public"] as const).map((p) => <option key={p} value={p}>{t(`lists.archives.${p}`)}</option>)}
          </select>
        </Field>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <Button type="button" variant="secondary" onClick={() => setShowArchive(!showArchive)}><Archive className="h-4 w-4 text-emerald-500" />{showArchive ? t("lists.hideArchive") : t("lists.showArchive")}</Button>
        {list.archive === "public" && (
          <a href={`/archives/${encodeURIComponent(list.address)}`} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-sm text-sky-700 hover:underline dark:text-sky-400">
            <ExternalLink className="h-4 w-4" />{t("lists.publicLink")}
          </a>
        )}
      </div>
      {showArchive && (
        <ListArchive queryKey={`own-${list.id}`}
          loadPage={(offset, limit) => unwrap(api.GET("/accounts/{id}/lists/{list}/archive", { params: { path, query: { offset, limit } } }))}
          loadPost={(key) => unwrap(api.GET("/accounts/{id}/lists/{list}/archive/{key}", { params: { path: { ...path, key } } }))} />
      )}
      <p className="text-xs text-slate-500">{t("lists.owners")}: {list.owners.join(", ") || "-"}</p>
      <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
        <Field id={`em-${list.id}`} label={t("lists.memberEmail")}><Input id={`em-${list.id}`} type="email" value={email} onChange={(e) => setEmail(e.target.value)} /></Field>
        <Field id={`nm-${list.id}`} label={t("lists.memberName")}><Input id={`nm-${list.id}`} value={name} maxLength={80} onChange={(e) => setName(e.target.value)} /></Field>
        <Button type="submit" disabled={!email || add.isPending}>{t("lists.subscribe")}</Button>
      </form>
      {members.isPending ? <Spinner /> : members.data && (
        <ul className="max-h-60 overflow-y-auto">
          {members.data.items.map((m) => (
            <li key={m.email} className="flex items-center gap-2 py-0.5">
              <span className="font-mono">{m.email}</span>{m.display_name && <span className="text-slate-500">{m.display_name}</span>}
              <button type="button" className="ml-auto text-xs underline" onClick={() => remove.mutate(m.email)}>{t("lists.unsubscribe")}</button>
            </li>
          ))}
          {members.data.total > members.data.items.length && <li className="text-xs text-slate-500">{t("lists.moreMembers", { count: members.data.total - members.data.items.length })}</li>}
        </ul>
      )}
      {(save.isError || add.isError || remove.isError || del.isError) && <ErrorAlert error={save.error ?? add.error ?? remove.error ?? del.error} />}
      <Button type="button" variant="ghost" onClick={() => { if (window.confirm(t("lists.confirmDelete", { address: list.address }))) del.mutate(); }}>{t("lists.delete")}</Button>
    </div>
  );
}
