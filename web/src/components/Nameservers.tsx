import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "./ErrorAlert";
import { fmtDate } from "../lib/format";
import { Button, Card, CardTitle, Spinner } from "./ui";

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
            {open === d.domain && <NameserversEditor domain={d.domain} mine />}
          </li>
        ))}
      </ul>
    </Card>
  );
}
