import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import type { components } from "../api/schema";
import { ErrorAlert } from "../components/ErrorAlert";
import { Button, Card, CardTitle, Input, Spinner } from "../components/ui";
import { useFeature } from "../auth";

type Check = components["schemas"]["UptimeCheck"];

const selectClass = "rounded-xl border border-slate-200 bg-white px-3 py-2 text-sm dark:border-slate-700 dark:bg-slate-900";

const stateClass: Record<string, string> = {
  up: "bg-emerald-100 text-emerald-800 dark:bg-emerald-900/40 dark:text-emerald-200",
  down: "bg-red-100 text-red-800 dark:bg-red-900/40 dark:text-red-200",
  unknown: "bg-slate-200 text-slate-700 dark:bg-slate-800 dark:text-slate-300",
};

function pct(v: number | null | undefined) {
  return v == null ? "–" : `${v.toFixed(v === 100 ? 0 : 2)} %`;
}

/** Pages of the account's sites that the panel fetches every minute, with mail when one stops answering (USR-STAT-06, ADR-0103). */
/** Only when the package has the feature, so a customer without it is not refused in the page. */
export function UptimeCard(props: { accountId: string }) {
  return useFeature("uptime") ? <UptimeCardInner {...props} /> : null;
}

function UptimeCardInner({ accountId }: { accountId: string }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const path = { params: { path: { id: accountId } } };
  const list = useQuery({
    queryKey: ["uptime", accountId], queryFn: () => unwrap(api.GET("/accounts/{id}/uptime", path)), retry: false, refetchInterval: 30_000,
  });
  const domains = useQuery({ queryKey: ["domains", accountId], queryFn: () => unwrap(api.GET("/accounts/{id}/domains", path)), retry: false });
  const [domainId, setDomainId] = useState("");
  const [page, setPage] = useState("/");
  const refresh = () => void qc.invalidateQueries({ queryKey: ["uptime", accountId] });
  const add = useMutation({
    mutationFn: () => unwrap(api.POST("/accounts/{id}/uptime", { ...path, body: { domain_id: domainId, path: page } })),
    onSuccess: () => { setDomainId(""); setPage("/"); refresh(); },
  });
  if (list.isPending) return <Card><Spinner /></Card>;
  if (!list.data) return null; // the package does not have the feature
  const watched = new Set(list.data.items.map((c) => c.domain_id));
  const free = (domains.data?.items ?? []).filter((d) => !d.name.startsWith("*.") && !watched.has(d.id));
  return (
    <Card className="space-y-3">
      <CardTitle id="uptime" className="scroll-mt-24">{t("uptime.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("uptime.help")}</p>
      {list.data.items.length === 0 && <p className="text-sm text-slate-500">{t("uptime.none")}</p>}
      <ul className="space-y-3">
        {list.data.items.map((c) => <Row key={c.id} accountId={accountId} c={c} onChange={refresh} />)}
      </ul>
      {list.data.items.length < list.data.max && free.length > 0 && (
        <form className="flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); add.mutate(); }}>
          <select aria-label={t("uptime.domain")} className={selectClass} value={domainId} onChange={(e) => setDomainId(e.target.value)}>
            <option value="">{t("uptime.pick")}</option>
            {free.map((d) => <option key={d.id} value={d.id}>{d.display_name || d.name}</option>)}
          </select>
          <Input aria-label={t("uptime.path")} className="w-48" value={page} onChange={(e) => setPage(e.target.value)} placeholder="/" />
          <Button type="submit" disabled={!domainId || add.isPending}>{t("uptime.add")}</Button>
        </form>
      )}
      <ErrorAlert error={add.error} />
    </Card>
  );
}

function Row({ accountId, c, onChange }: { accountId: string; c: Check; onChange: () => void }) {
  const { t } = useTranslation();
  const p = { params: { path: { id: accountId, check: c.id } } };
  const samples = useQuery({
    queryKey: ["uptime-samples", accountId, c.id, c.last_at ?? ""],
    queryFn: () => unwrap(api.GET("/accounts/{id}/uptime/{check}/samples", { params: { path: p.params.path, query: { hours: 3 } } })),
    retry: false,
  });
  const now = useMutation({ mutationFn: () => unwrap(api.POST("/accounts/{id}/uptime/{check}/run", p)), onSuccess: onChange });
  const toggle = useMutation({
    mutationFn: () => unwrap(api.PUT("/accounts/{id}/uptime/{check}", { ...p, body: { enabled: !c.enabled } })),
    onSuccess: onChange,
  });
  const del = useMutation({ mutationFn: () => unwrap(api.DELETE("/accounts/{id}/uptime/{check}", p)), onSuccess: onChange });
  const state = c.enabled ? c.state : "unknown";
  const recent = (samples.data?.items ?? []).slice(-60);
  return (
    <li className="space-y-1 rounded-xl border border-slate-200 p-3 dark:border-slate-800">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-mono text-sm">{c.domain}{c.path}</span>
        <span className={`rounded px-2 py-0.5 text-xs font-medium ${stateClass[state] ?? stateClass.unknown}`}>
          {c.enabled ? t(`uptime.state.${c.state}`) : t("uptime.paused")}
        </span>
        <span className="ml-auto flex gap-2">
          <Button variant="secondary" disabled={now.isPending} onClick={() => now.mutate()}>{t("uptime.now")}</Button>
          <Button variant="ghost" disabled={toggle.isPending} onClick={() => toggle.mutate()}>{c.enabled ? t("uptime.pause") : t("uptime.resume")}</Button>
          <Button variant="ghost" disabled={del.isPending} onClick={() => del.mutate()}>{t("common.delete")}</Button>
        </span>
      </div>
      <p className="text-xs text-slate-500">
        {c.last_at ? t("uptime.last", { status: c.last_status || "–", ms: c.last_ms, when: new Date(c.last_at).toLocaleString() }) : t("uptime.notYet")}
        {" · "}{t("uptime.avail", { day: pct(c.uptime_24h), week: pct(c.uptime_7d) })}
        {c.avg_ms_24h > 0 && ` · ${t("uptime.avg", { ms: c.avg_ms_24h })}`}
      </p>
      {c.state === "down" && c.enabled && c.last_error && <p className="text-xs text-red-700 dark:text-red-300">{c.last_error}</p>}
      {recent.length > 0 && (
        <div className="flex h-4 items-end gap-px" role="img" aria-label={t("uptime.strip")}>
          {recent.map((s) => (
            <span key={s.at} title={`${new Date(s.at).toLocaleTimeString()} · ${s.ok ? `${s.status} · ${s.ms} ms` : t("uptime.failed")}`}
              className={`w-1 flex-1 rounded-sm ${s.ok ? "h-4 bg-emerald-500" : "h-4 bg-red-500"}`} />
          ))}
        </div>
      )}
      <ErrorAlert error={now.error ?? toggle.error ?? del.error} />
    </li>
  );
}
