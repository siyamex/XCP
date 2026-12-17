import { useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { ErrorAlert } from "../components/ErrorAlert";
import { Card, Input, Spinner } from "../components/ui";
import { cn } from "../lib/cn";

/* eslint-disable @typescript-eslint/no-explicit-any */
type Spec = { info?: { title?: string; version?: string }; paths: Record<string, Record<string, any>>; components?: { schemas?: Record<string, any> } };
type Op = { method: string; path: string; op: any; params: any[] };

const METHODS = ["get", "post", "put", "patch", "delete"];
const methodColor: Record<string, string> = {
  get: "bg-sky-100 text-sky-800 dark:bg-sky-950 dark:text-sky-200", post: "bg-emerald-100 text-emerald-800 dark:bg-emerald-950 dark:text-emerald-200",
  put: "bg-amber-100 text-amber-800 dark:bg-amber-950 dark:text-amber-200", patch: "bg-amber-100 text-amber-800 dark:bg-amber-950 dark:text-amber-200",
  delete: "bg-red-100 text-red-800 dark:bg-red-950 dark:text-red-200",
};

/** Resolves "#/components/..." references, a few levels deep, for display. */
function resolve(spec: Spec, v: any, depth = 0): any {
  if (depth > 4 || v === null || typeof v !== "object") return v;
  if (Array.isArray(v)) return v.map((x) => resolve(spec, x, depth + 1));
  if (typeof v.$ref === "string") {
    const name = v.$ref.split("/").pop()!;
    return { [`(${name})`]: resolve(spec, (spec.components?.schemas ?? {})[name] ?? {}, depth + 1) };
  }
  return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, resolve(spec, x, depth + 1)]));
}

/** The API explorer (ADM-DEV-04): every endpoint of the panel's API, from its description. */
export function ApiExplorerPage() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["openapi"], queryFn: async () => (await fetch("/api/v1/openapi.json")).json() as Promise<Spec>, staleTime: Infinity });
  const [search, setSearch] = useState("");
  const [open, setOpen] = useState<string>();
  const groups = useMemo(() => {
    const out: Record<string, Op[]> = {};
    for (const [path, item] of Object.entries(q.data?.paths ?? {})) {
      for (const method of METHODS) {
        const op = item[method];
        if (!op) continue;
        const tag = op.tags?.[0] ?? "other";
        (out[tag] ??= []).push({ method, path, op, params: [...(item.parameters ?? []), ...(op.parameters ?? [])] });
      }
    }
    return out;
  }, [q.data]);
  if (q.isPending) return <Spinner />;
  if (!q.data) return <ErrorAlert error={q.error} />;
  const spec = q.data;
  const s = search.toLowerCase();
  const origin = window.location.origin;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("apiDocs.title")}</h1>
      <p className="text-sm text-slate-500">{t("apiDocs.help", { base: `${origin}/api/v1` })}</p>
      <Input aria-label={t("apiDocs.search")} placeholder={t("apiDocs.search")} className="max-w-md" value={search} onChange={(e) => setSearch(e.target.value)} />
      {Object.entries(groups).sort(([a], [b]) => a.localeCompare(b)).map(([tag, ops]) => {
        const shown = ops.filter((o) => !s || o.path.toLowerCase().includes(s) || (o.op.summary ?? "").toLowerCase().includes(s));
        if (shown.length === 0) return null;
        return (
          <Card key={tag} className="space-y-1 p-3">
            <h2 className="px-1 pb-1 font-semibold">{tag}</h2>
            {shown.map((o) => {
              const key = `${o.method} ${o.path}`;
              const body = o.op.requestBody?.content?.["application/json"]?.schema;
              const ok = Object.entries(o.op.responses ?? {}).find(([code]) => code.startsWith("2"));
              return (
                <div key={key} className="rounded-xl border border-slate-100 dark:border-slate-800">
                  <button type="button" className="flex w-full items-center gap-2 px-2 py-1.5 text-left text-sm" onClick={() => setOpen(open === key ? undefined : key)}>
                    <span className={cn("w-16 rounded px-1.5 text-center font-mono text-xs uppercase", methodColor[o.method])}>{o.method}</span>
                    <span className="font-mono text-xs">{o.path}</span>
                    <span className="truncate text-slate-500">{o.op.summary}</span>
                  </button>
                  {open === key && (
                    <div className="space-y-2 border-t border-slate-100 px-3 py-2 text-sm dark:border-slate-800">
                      {o.op.description && <p className="whitespace-pre-line text-slate-600 dark:text-slate-300">{o.op.description}</p>}
                      {o.params.length > 0 && (
                        <table className="text-xs">
                          <tbody>
                            {o.params.map((p: any) => (
                              <tr key={`${p.in}-${p.name}`}><td className="pr-3 font-mono">{p.name}</td><td className="pr-3 text-slate-500">{p.in}{p.required ? ", required" : ""}</td><td className="pr-3 font-mono">{p.schema?.type}{p.schema?.enum ? `: ${p.schema.enum.join(" | ")}` : ""}</td><td>{p.description}</td></tr>
                            ))}
                          </tbody>
                        </table>
                      )}
                      {body && <details><summary className="cursor-pointer text-xs font-medium">{t("apiDocs.body")}</summary><pre className="overflow-x-auto font-mono text-xs">{JSON.stringify(resolve(spec, body), null, 2)}</pre></details>}
                      {ok && <details><summary className="cursor-pointer text-xs font-medium">{t("apiDocs.response", { code: ok[0] })}</summary><pre className="overflow-x-auto font-mono text-xs">{JSON.stringify(resolve(spec, ok[1]), null, 2)}</pre></details>}
                      <pre className="overflow-x-auto rounded-xl bg-slate-100 p-2 font-mono text-xs dark:bg-slate-800">{`curl -H "Authorization: Bearer xcp_..." ${o.method !== "get" ? `-X ${o.method.toUpperCase()} -H "Content-Type: application/json" -d '{...}' ` : ""}${origin}/api/v1${o.path}`}</pre>
                    </div>
                  )}
                </div>
              );
            })}
          </Card>
        );
      })}
    </div>
  );
}
