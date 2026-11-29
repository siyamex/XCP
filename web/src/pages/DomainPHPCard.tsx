import { useMutation, useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";

type Domain = components["schemas"]["Domain"];
const selectClass = "rounded-md border border-slate-300 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

/** A domain's own PHP version and php.ini values (USR-DOM-09, USR-WEB-02). */
export function DomainPHPCard({ domains, onStarted }: { domains: Domain[]; onStarted: (r: { job_id?: string }) => void }) {
  const { t } = useTranslation();
  const own = domains.filter((d) => d.kind !== "alias");
  const [domainId, setDomainId] = useState("");
  const domain = own.find((d) => d.id === domainId) ?? own[0];
  const path = { params: { path: { id: domain?.id ?? "" } } };
  const q = useQuery({ queryKey: ["domain-php", domain?.id], queryFn: () => unwrap(api.GET("/domains/{id}/php", path)), enabled: !!domain, retry: false });
  const [version, setVersion] = useState("");
  const [ini, setIni] = useState<Record<string, string>>({});
  useEffect(() => {
    if (q.data) {
      setVersion(q.data.version);
      setIni(q.data.ini);
    }
  }, [q.data]);
  const save = useMutation({
    mutationFn: () => unwrap(api.PUT("/domains/{id}/php", { ...path, body: { version, ini } })),
    onSuccess: (r) => { void q.refetch(); onStarted(r); },
  });
  if (!domain) return null;
  return (
    <Card>
      <CardTitle id="php" className="scroll-mt-24">{t("domains.php.title")}</CardTitle>
      <p className="mb-3 text-sm text-slate-500">{t("domains.php.help")}</p>
      <Field id="php-domain" label={t("domains.web.domain")}>
        <select id="php-domain" className={selectClass} value={domain.id} onChange={(e) => setDomainId(e.target.value)}>
          {own.map((d) => <option key={d.id} value={d.id}>{d.display_name || d.name}</option>)}
        </select>
      </Field>
      {q.isPending && <Spinner />}
      <ErrorAlert error={q.error ?? save.error} />
      {q.data && (
        <form onSubmit={(e) => { e.preventDefault(); save.mutate(); }} className="mt-3 space-y-3">
          <Field id="php-version" label={t("domains.php.version")}>
            <select id="php-version" className={selectClass} value={version} onChange={(e) => setVersion(e.target.value)}>
              <option value="">{t("domains.php.accountVersion")}</option>
              {q.data.versions.map((v) => <option key={v} value={v}>PHP {v}</option>)}
            </select>
          </Field>
          <p className="text-xs text-slate-500">{t("domains.php.runs", { version: q.data.effective || "?" })}</p>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            {q.data.keys.map((k) => (
              <Field key={k} id={`ini-${k}`} label={k}>
                <Input id={`ini-${k}`} className="font-mono" placeholder={t("domains.php.default")} value={ini[k] ?? ""}
                  onChange={(e) => setIni({ ...ini, [k]: e.target.value })} />
              </Field>
            ))}
          </div>
          <Button type="submit" variant="secondary" disabled={save.isPending}>{t("common.save")}</Button>
        </form>
      )}
    </Card>
  );
}
