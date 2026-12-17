import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Button, Card, CardTitle, Field, Input, Spinner } from "../components/ui";
import { fmtDateTime } from "../lib/format";

/** Temporary support access: a link that gives a helper a time-limited staff login (ADM-SUP-02, ADR-0101). */
export function SupportLinksCard() {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: ["support-links"], queryFn: () => unwrap(api.GET("/support-links")), retry: false, refetchInterval: 30_000 });
  const [note, setNote] = useState("");
  const [hours, setHours] = useState(8);
  const [picked, setPicked] = useState<string[]>([]);
  const [made, setMade] = useState<string>();
  const refresh = () => void qc.invalidateQueries({ queryKey: ["support-links"] });
  const create = useMutation({
    mutationFn: () => unwrap(api.POST("/support-links", { body: { note, hours, areas: picked } })),
    onSuccess: (l) => { setMade(`${window.location.origin}/support/${l.token}`); setNote(""); setPicked([]); refresh(); },
  });
  const revoke = useMutation({ mutationFn: (id: string) => unwrap(api.DELETE("/support-links/{id}", { params: { path: { id } } })), onSuccess: refresh });
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  return (
    <Card id="support" className="space-y-3">
      <CardTitle>{t("support.title")}</CardTitle>
      <p className="text-sm text-slate-500">{t("support.help")}</p>
      {made && (
        <Alert kind="success">
          <div className="space-y-1">
            <div>{t("support.made")}</div>
            <div className="flex items-center gap-2">
              <input readOnly aria-label={t("support.link")} className="w-full rounded-xl border border-slate-300 bg-white px-2 py-1 font-mono text-xs dark:border-slate-700 dark:bg-slate-900" value={made} onFocus={(e) => e.target.select()} />
              <Button type="button" variant="secondary" onClick={() => void navigator.clipboard?.writeText(made)}>{t("support.copy")}</Button>
            </div>
          </div>
        </Alert>
      )}
      <form onSubmit={(e) => { e.preventDefault(); create.mutate(); }} className="space-y-3">
        <div className="grid gap-3 sm:grid-cols-3">
          <Field id="sp-note" label={t("support.note")}><Input id="sp-note" maxLength={200} value={note} onChange={(e) => setNote(e.target.value)} /></Field>
          <Field id="sp-hours" label={t("support.hours", { max: q.data.max_hours })}><Input id="sp-hours" type="number" min={1} max={q.data.max_hours} value={hours} onChange={(e) => setHours(Number(e.target.value))} /></Field>
        </div>
        <div className="flex flex-wrap gap-4">
          {q.data.areas.map((a) => (
            <label key={a} className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={picked.includes(a)} onChange={(e) => setPicked(e.target.checked ? [...picked, a] : picked.filter((x) => x !== a))} />
              {t(`staff.areas.${a}`)}
            </label>
          ))}
        </div>
        <ErrorAlert error={create.error} />
        <Button type="submit" disabled={create.isPending || picked.length === 0}>{t("support.make")}</Button>
      </form>
      {q.data.items.length > 0 && (
        <table className="w-full text-left text-sm">
          <thead className="border-b border-slate-200 text-slate-500 dark:border-slate-800">
            <tr>{["note", "areas", "state", "expires", ""].map((k) => <th key={k} className="py-2 pr-4 font-medium">{k && t(`support.col.${k}`)}</th>)}</tr>
          </thead>
          <tbody>
            {q.data.items.map((l) => (
              <tr key={l.id} className="border-b border-slate-100 dark:border-slate-900">
                <td className="py-2 pr-4">{l.note || "-"}</td>
                <td className="py-2 pr-4">{l.areas.map((a) => t(`staff.areas.${a}`)).join(", ")}</td>
                <td className="py-2 pr-4">{t(`support.states.${l.state}`)}{l.used_ip ? ` (${l.used_ip})` : ""}</td>
                <td className="py-2 pr-4">{fmtDateTime(l.expires_at)}</td>
                <td className="py-2 text-right">{(l.state === "waiting" || l.state === "in_use") && <Button variant="ghost" disabled={revoke.isPending} onClick={() => revoke.mutate(l.id)}>{t("support.revoke")}</Button>}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      <ErrorAlert error={revoke.error} />
    </Card>
  );
}
