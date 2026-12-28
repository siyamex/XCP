import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "./ErrorAlert";
import { fmtDate } from "../lib/format";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "./ui";

/** A domain's name servers at the registrar, read and changed there (ADR-0211). mine: the customer's own route, else the admin's. */
export function NameserversEditor({ domain, mine }: { domain: string; mine: boolean }) {
  const { t } = useTranslation();
  const path = { params: { path: { domain } } };
  const q = useQuery({
    queryKey: ["nameservers", domain],
    queryFn: () => unwrap(mine ? api.GET("/me/billing/domains/{domain}/nameservers", path) : api.GET("/billing/domain-registrations/{domain}/nameservers", path)),
    retry: false,
  });
  const [text, setText] = useState<string>();
  const save = useMutation({
    mutationFn: (nameservers: string[]) => unwrap(mine
      ? api.PUT("/me/billing/domains/{domain}/nameservers", { ...path, body: { nameservers } })
      : api.PUT("/billing/domain-registrations/{domain}/nameservers", { ...path, body: { nameservers } })),
    onSuccess: () => { setText(undefined); void q.refetch(); },
  });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const value = text ?? q.data.nameservers.join("\n");
  return (
    <form className="space-y-2" onSubmit={(e) => { e.preventDefault(); save.mutate(value.split(/[\s,]+/).filter(Boolean)); }}>
      <label htmlFor={`ns-${domain}`} className="block text-sm font-medium">{t("nameservers.label", { domain })}</label>
      <textarea id={`ns-${domain}`} rows={4} className="w-full max-w-sm rounded-xl border border-slate-200 bg-white px-3 py-2 font-mono text-sm dark:border-slate-700 dark:bg-slate-900" value={value} onChange={(e) => setText(e.target.value)} />
      <p className="text-xs text-slate-500">{t("nameservers.help")}</p>
      <ErrorAlert error={save.error} />
      <Button type="submit" disabled={save.isPending || text === undefined}>{t("nameservers.save")}</Button>
    </form>
  );
}

/** The customer's domains bought here, with their name servers (ADR-0211). Hidden when there are none. */
export function MyDomainsCard() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["my-domains"], queryFn: () => unwrap(api.GET("/me/billing/domains")), retry: false });
  const [open, setOpen] = useState("");
  if (!q.data?.items.length) return null;
  return (
    <Card className="space-y-3">
      <CardTitle>{t("nameservers.myTitle")}</CardTitle>
      <ul className="space-y-3 text-sm">
        {q.data.items.map((d) => (
          <li key={d.domain} className="space-y-2">
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-medium">{d.domain}</span>
              <span className="text-slate-500">{t("nameservers.until", { date: fmtDate(d.expires_at) })}</span>
              {d.registrar && <Button variant="ghost" aria-expanded={open === d.domain} onClick={() => setOpen(open === d.domain ? "" : d.domain)}>{t("nameservers.edit")}</Button>}
            </div>
            {open === d.domain && <><NameserversEditor domain={d.domain} mine /><DomainControls domain={d.domain} mine locked={d.locked} privacy={d.privacy} /></>}
          </li>
        ))}
      </ul>
    </Card>
  );
}

const holderFields = ["name", "company", "address", "city", "region", "postcode", "country", "phone"] as const;

/** A domain's transfer lock, privacy, transfer code and holder, at the registrar (ADR-0223). mine: the customer's routes, else the admin's. */
export function DomainControls({ domain, mine, locked, privacy }: { domain: string; mine: boolean; locked?: boolean; privacy?: boolean }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const path = { params: { path: { domain } } };
  const done = () => void qc.invalidateQueries({ queryKey: [mine ? "my-domains" : "billing-domain-registrations"] });
  const protect = useMutation({
    mutationFn: (body: { locked?: boolean; privacy?: boolean }) => unwrap(mine
      ? api.PUT("/me/billing/domains/{domain}/protection", { ...path, body })
      : api.PUT("/billing/domain-registrations/{domain}/protection", { ...path, body })),
    onSuccess: done,
  });
  const code = useMutation({
    mutationFn: () => unwrap(mine ? api.POST("/me/billing/domains/{domain}/auth-code", path) : api.POST("/billing/domain-registrations/{domain}/auth-code", path)),
  });
  const [holder, setHolder] = useState<Record<string, string>>();
  const contact = useMutation({
    mutationFn: (h: Record<string, string>) => {
      const body = { contact: { name: h.name ?? "", company: h.company ?? "", address: h.address ?? "", city: h.city ?? "", region: h.region ?? "", postcode: h.postcode ?? "", country: (h.country ?? "").toUpperCase(), tax_id: "", phone: h.phone ?? "" }, email: h.email ?? "" };
      return unwrap(mine ? api.PUT("/me/billing/domains/{domain}/contact", { ...path, body }) : api.PUT("/billing/domain-registrations/{domain}/contact", { ...path, body }));
    },
    onSuccess: () => setHolder(undefined),
  });
  return (
    <div className="space-y-3 border-t border-slate-100 pt-3 text-sm dark:border-slate-800">
      <div className="flex flex-wrap gap-4">
        <label className="flex items-center gap-2"><input type="checkbox" checked={!!locked} disabled={protect.isPending} onChange={(e) => protect.mutate({ locked: e.target.checked })} />{t("domainCtl.locked")}</label>
        <label className="flex items-center gap-2"><input type="checkbox" checked={!!privacy} disabled={protect.isPending} onChange={(e) => protect.mutate({ privacy: e.target.checked })} />{t("domainCtl.privacy")}</label>
      </div>
      <ErrorAlert error={protect.error} />
      <div className="flex flex-wrap items-center gap-2">
        <Button variant="secondary" disabled={code.isPending} onClick={() => code.mutate()}>{t("domainCtl.authCode")}</Button>
        {code.data && <code className="rounded bg-slate-100 px-2 py-1 font-mono dark:bg-slate-800">{code.data.auth_code}</code>}
        {!holder && <Button variant="ghost" onClick={() => setHolder({})}>{t("domainCtl.changeHolder")}</Button>}
      </div>
      <ErrorAlert error={code.error} />
      {holder && (
        <form className="grid gap-2 sm:grid-cols-3" onSubmit={(e) => { e.preventDefault(); contact.mutate(holder); }}>
          {[...holderFields, "email" as const].map((k) => (
            <Field key={k} id={`dh-${domain}-${k}`} label={t(`domainCtl.f.${k}`)}><Input id={`dh-${domain}-${k}`} value={holder[k] ?? ""} onChange={(e) => setHolder({ ...holder, [k]: e.target.value })} /></Field>
          ))}
          <p className="text-xs text-slate-500 sm:col-span-3">{t("domainCtl.holderHelp")}</p>
          <div className="flex gap-2 sm:col-span-3">
            <Button type="submit" disabled={contact.isPending}>{t("domainCtl.saveHolder")}</Button>
            <Button type="button" variant="ghost" onClick={() => setHolder(undefined)}>{t("domainCtl.cancel")}</Button>
          </div>
          <div className="sm:col-span-3"><ErrorAlert error={contact.error} /></div>
        </form>
      )}
      {contact.isSuccess && <Alert kind="success">{t("domainCtl.holderSaved")}</Alert>}
    </div>
  );
}
