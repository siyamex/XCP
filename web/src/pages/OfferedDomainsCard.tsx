import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

/** The provider's own domains below which customers take a free name (ADR-0261). */
export function OfferedDomainsCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const key = ["offered-domains-admin"];
  const q = useQuery({ queryKey: key, queryFn: () => unwrap(api.GET("/server/offered-domains")), retry: false });
  const [name, setName] = useState("");
  const save = useMutation({
    mutationFn: (domains: string[]) => unwrap(api.PUT("/server/offered-domains", { body: { domains } })),
    onSuccess: (o) => { setName(""); qc.setQueryData(key, o); void qc.invalidateQueries({ queryKey: ["offered-domains"] }); },
  });
  const names = q.data?.items.map((d) => d.name) ?? [];
  return (
    <Card className="space-y-3">
      <CardTitle id="free-subdomains" className="scroll-mt-24">{t("offered.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("offered.help")}</p>
      <ErrorAlert error={save.error} />
      {q.isPending ? <Spinner /> : !q.data ? <ErrorAlert error={q.error} /> : (
        <ul className="divide-y divide-slate-100 text-sm dark:divide-slate-800">
          {q.data.items.map((d) => (
            <li key={d.name} className="space-y-1 py-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span><strong>*.{d.name}</strong> <span className={d.ready ? "text-emerald-700 dark:text-emerald-300" : "text-amber-700 dark:text-amber-300"}>{t(d.ready ? "offered.ready" : "offered.notReady")}</span></span>
                <span className="flex gap-1">
                  {!d.ready && <Button variant="secondary" disabled={q.isFetching} onClick={() => void q.refetch()}>{t("offered.checkAgain")}</Button>}
                  <Button variant="ghost" disabled={save.isPending} onClick={() => window.confirm(t("offered.confirmRemove", { name: d.name })) && save.mutate(names.filter((n) => n !== d.name))}>{t("billing.remove")}</Button>
                </span>
              </div>
              {!d.ready && <div className="text-slate-600 dark:text-slate-400">
                <p>{t(d.leads.length ? "offered.leads" : "offered.noRecord", { at: d.leads.join(", ") })}</p>
                <ul className="mt-1 font-mono text-xs">{q.data.addresses.map((a) => <li key={a}>{a.includes(":") ? "AAAA" : "A"} &nbsp; * &nbsp; {a}</li>)}</ul>
              </div>}
            </li>
          ))}
          {names.length === 0 && <li className="py-3 text-slate-500">{t("offered.none")}</li>}
        </ul>
      )}
      <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); save.mutate([...names, name]); }}>
        <div className="w-full max-w-sm"><Field id="offered-name" label={t("offered.domain")}><Input id="offered-name" required autoComplete="off" placeholder="example.com" value={name} onChange={(e) => setName(e.target.value)} /></Field></div>
        <Button type="submit" disabled={save.isPending || !q.data}>{t("offered.add")}</Button>
      </form>
    </Card>
  );
}
